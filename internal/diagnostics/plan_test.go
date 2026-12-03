package diagnostics

import (
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memoryControl struct {
	mu      sync.Mutex
	records map[string]ControlRecord
}

func newControl() *memoryControl { return &memoryControl{records: map[string]ControlRecord{}} }
func (m *memoryControl) CreateControl(_ context.Context, r ControlRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, exists := m.records[r.ID]; exists {
		return ErrCapacity
	}
	m.records[r.ID] = r
	return nil
}
func (m *memoryControl) GetControl(_ context.Context, scope Scope, id string) (ControlRecord, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[id]
	if !ok || r.Scope != scope {
		return ControlRecord{}, ErrNotFound
	}
	return r, nil
}
func (m *memoryControl) CompareAndSwapControl(_ context.Context, scope Scope, id string, revision uint64, next ControlRecord) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.records[id]
	if !ok || r.Scope != scope {
		return false, ErrNotFound
	}
	if r.Revision != revision {
		return false, nil
	}
	if next.Revision != revision+1 || next.ID != id || next.Scope != scope || r.RunID != "" && r.RunID != next.RunID || r.Terminal && !next.Terminal {
		return false, ErrInvalid
	}
	m.records[id] = next
	return true, nil
}
func syntheticDefinition(run func(context.Context, Scope, string, *DispatchBudget) (Result, error)) CheckDefinition {
	return CheckDefinition{ID: "synthetic_check", Revision: "v1", Family: FamilyLocal, CostKnown: true, VerificationScope: VerifyAcceptancePredicate, VerifierRef: "synthetic-v1", ResourceRevision: func(context.Context, Scope, string) (string, error) { return "generation-1", nil }, Run: run}
}
func planService(t *testing.T, store *memoryControl, registry *CheckRegistry, options PlanOptions) *PlanService {
	t.Helper()
	options.Active = true
	p, err := NewPlanService(store, newTestCipher(t), registry, func(context.Context, Scope, Plan, CheckDefinition) error { return nil }, options)
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func proposeSynthetic(t *testing.T, p *PlanService, budget int64) Plan {
	t.Helper()
	plan, err := p.Propose(context.Background(), testScope(), "root-operation", []StepRequest{{DefinitionID: "synthetic_check"}}, budget)
	if err != nil {
		t.Fatal(err)
	}
	return plan
}

func TestPlanExecuteHasOneDurableRunAcrossDuplicatesAndRestart(t *testing.T) {
	store := newControl()
	registry := NewCheckRegistry()
	var calls atomic.Int32
	entered := make(chan struct{})
	release := make(chan struct{})
	def := syntheticDefinition(func(ctx context.Context, _ Scope, _ string, b *DispatchBudget) (Result, error) {
		calls.Add(1)
		if err := b.Reserve(ctx, 0); err != nil {
			return DefaultResult(err), err
		}
		close(entered)
		<-release
		return Success(VerifyAcceptancePredicate, "synthetic-v1", time.Now()), nil
	})
	def.MaxDispatches = 1
	if err := registry.Register(def); err != nil {
		t.Fatal(err)
	}
	p := planService(t, store, registry, PlanOptions{})
	plan := proposeSynthetic(t, p, 0)
	done := make(chan Plan, 1)
	go func() {
		result, err := p.Execute(context.Background(), testScope(), plan.ID)
		if err != nil {
			t.Error(err)
		}
		done <- result
	}()
	<-entered
	duplicate, err := p.Execute(context.Background(), testScope(), plan.ID)
	if err != nil || duplicate.State != PlanRunning || duplicate.RunID == "" {
		t.Fatalf("duplicate lost run: %+v %v", duplicate, err)
	}
	restarted, err := NewPlanService(store, p.cipher, registry, p.authorize, PlanOptions{Active: true})
	if err != nil {
		t.Fatal(err)
	}
	unknown, err := restarted.Execute(context.Background(), testScope(), plan.ID)
	if err != nil || unknown.State != PlanInterrupted || unknown.RunID != duplicate.RunID || calls.Load() != 1 {
		t.Fatalf("restart replayed: %+v %v", unknown, err)
	}
	close(release)
	finished := <-done
	if finished.State != PlanCompleted || finished.Dispatches != 1 || calls.Load() != 1 {
		t.Fatalf("wrong plan result: %+v", finished)
	}
	again, err := p.Execute(context.Background(), testScope(), plan.ID)
	if err != nil || again.RunID != finished.RunID || calls.Load() != 1 {
		t.Fatal("terminal execute replayed")
	}
}

func TestPlanCancelStopsLaterSendsAndKeepsUnknownFence(t *testing.T) {
	store := newControl()
	registry := NewCheckRegistry()
	entered := make(chan struct{})
	var sends atomic.Int32
	def := syntheticDefinition(func(ctx context.Context, _ Scope, _ string, b *DispatchBudget) (Result, error) {
		if err := b.Reserve(ctx, 0); err != nil {
			return DefaultResult(err), err
		}
		sends.Add(1)
		close(entered)
		<-ctx.Done()
		if err := b.Reserve(ctx, 0); err == nil {
			sends.Add(1)
		}
		return DefaultResult(ctx.Err()), ctx.Err()
	})
	def.MaxDispatches = 2
	if err := registry.Register(def); err != nil {
		t.Fatal(err)
	}
	p := planService(t, store, registry, PlanOptions{})
	plan := proposeSynthetic(t, p, 0)
	done := make(chan struct{})
	go func() { _, _ = p.Execute(context.Background(), testScope(), plan.ID); close(done) }()
	<-entered
	cancelled, err := p.Cancel(context.Background(), testScope(), plan.ID)
	if err != nil || cancelled.State != PlanCancelled {
		t.Fatalf("cancel failed %+v %v", cancelled, err)
	}
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cancel did not signal executor")
	}
	if sends.Load() != 1 {
		t.Fatal("send after cancellation")
	}
	record, err := store.GetControl(context.Background(), testScope(), plan.ID)
	if err != nil || record.Terminal {
		t.Fatal("unknown external effect fence became disposable")
	}
}

func TestTransitiveDispatchAndCostBudgetsAreDurable(t *testing.T) {
	store := newControl()
	registry := NewCheckRegistry()
	var sends atomic.Int32
	def := syntheticDefinition(func(ctx context.Context, _ Scope, _ string, _ *DispatchBudget) (Result, error) {
		for i := 0; i < 3; i++ {
			if err := ReserveDispatch(ctx, 1); err != nil {
				return DefaultResult(err), err
			}
			sends.Add(1)
		}
		return Success(VerifyAcceptancePredicate, "synthetic-v1", time.Now()), nil
	})
	def.MaxDispatches = 2
	def.MaxCostMicros = 2
	if err := registry.Register(def); err != nil {
		t.Fatal(err)
	}
	p := planService(t, store, registry, PlanOptions{})
	plan := proposeSynthetic(t, p, 2)
	finished, err := p.Execute(context.Background(), testScope(), plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if sends.Load() != 2 || finished.Dispatches != 2 || finished.ReservedCostMicros != 2 || finished.State != PlanInterrupted {
		t.Fatalf("budget bypass: %+v sends=%d", finished, sends.Load())
	}
	if err := ReserveDispatch(context.Background(), 0); !errors.Is(err, ErrAuthorization) {
		t.Fatal("unscoped send gained budget")
	}
}

func TestPlanExpiryAndResourceRevisionPreventDispatch(t *testing.T) {
	store := newControl()
	registry := NewCheckRegistry()
	now := time.Now().UTC()
	var calls atomic.Int32
	revision := "generation-1"
	def := syntheticDefinition(func(context.Context, Scope, string, *DispatchBudget) (Result, error) {
		calls.Add(1)
		return Success(VerifyAcceptancePredicate, "synthetic-v1", time.Now()), nil
	})
	def.ResourceRevision = func(context.Context, Scope, string) (string, error) { return revision, nil }
	if err := registry.Register(def); err != nil {
		t.Fatal(err)
	}
	p := planService(t, store, registry, PlanOptions{Clock: func() time.Time { return now }})
	plan := proposeSynthetic(t, p, 0)
	revision = "generation-2"
	if _, err := p.Execute(context.Background(), testScope(), plan.ID); !errors.Is(err, ErrStalePlan) {
		t.Fatal("changed binding accepted")
	}
	current, err := p.Get(context.Background(), testScope(), plan.ID)
	if err != nil || current.State != PlanStale {
		t.Fatal("stale plan was not durably closed")
	}
	revision = "generation-1"
	plan = proposeSynthetic(t, p, 0)
	now = now.Add(11 * time.Minute)
	if _, err := p.Execute(context.Background(), testScope(), plan.ID); !errors.Is(err, ErrStalePlan) || calls.Load() != 0 {
		t.Fatal("expired plan dispatched")
	}
}

func TestRepairNeedsReviewedActionAndIndependentVerifier(t *testing.T) {
	registry := NewCheckRegistry()
	def := syntheticDefinition(func(context.Context, Scope, string, *DispatchBudget) (Result, error) {
		return Success(VerifyAcceptancePredicate, "repair-command-v1", time.Now()), nil
	})
	def.Repair = true
	if registry.Register(def) == nil {
		t.Fatal("unreviewed arbitrary repair accepted")
	}
	def.ID = "connection_reconnect"
	if registry.Register(def) == nil {
		t.Fatal("repair without independent verifier accepted")
	}
	def.Verify = func(context.Context, Scope, string, *DispatchBudget, Result) (Result, error) {
		return Failure(CategoryNetwork, "connect_failed", "connect"), nil
	}
	if err := registry.Register(def); err != nil {
		t.Fatal(err)
	}
	p := planService(t, newControl(), registry, PlanOptions{Recovery: true})
	plan, err := p.Propose(context.Background(), testScope(), "root-operation", []StepRequest{{DefinitionID: def.ID}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	finished, err := p.Execute(context.Background(), testScope(), plan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if finished.State == PlanCompleted {
		t.Fatal("repair command success was mistaken for problem recovery")
	}
	unknown := syntheticDefinition(def.Run)
	unknown.CostKnown = false
	if registry.Register(unknown) == nil {
		t.Fatal("unknown price contract accepted")
	}
}

func TestAuthorizationAndDeadlineAreNotExtendedByConfirmationWait(t *testing.T) {
	registry := NewCheckRegistry()
	def := syntheticDefinition(func(ctx context.Context, _ Scope, _ string, _ *DispatchBudget) (Result, error) {
		<-ctx.Done()
		return DefaultResult(ctx.Err()), ctx.Err()
	})
	if err := registry.Register(def); err != nil {
		t.Fatal(err)
	}
	var allowed atomic.Bool
	p, err := NewPlanService(newControl(), newTestCipher(t), registry, func(context.Context, Scope, Plan, CheckDefinition) error {
		if !allowed.Load() {
			return ErrAuthorization
		}
		return nil
	}, PlanOptions{Active: true, ExecutionTimeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	plan := proposeSynthetic(t, p, 0)
	if plan.State != PlanAwaiting {
		t.Fatal("missing consent did not wait")
	}
	if _, err = p.Execute(context.Background(), testScope(), plan.ID); !errors.Is(err, ErrAuthorization) {
		t.Fatal("awaiting plan executed")
	}
	allowed.Store(true)
	if _, err = p.Authorize(context.Background(), testScope(), plan.ID); err != nil {
		t.Fatal(err)
	}
	started := time.Now()
	finished, err := p.Execute(context.Background(), testScope(), plan.ID)
	if err != nil || time.Since(started) > time.Second || finished.State != PlanFailed {
		t.Fatalf("deadline extended: %+v %v", finished, err)
	}
}

func TestProposalKeySurvivesExpiryRestartAndCleanupWithoutReauthorizingOldHash(t *testing.T) {
	store := newControl()
	registry := NewCheckRegistry()
	def := syntheticDefinition(func(context.Context, Scope, string, *DispatchBudget) (Result, error) {
		return Success(VerifyAcceptancePredicate, "synthetic-v1", time.Now()), nil
	})
	if err := registry.Register(def); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	options := PlanOptions{TTL: time.Second, Clock: func() time.Time { return now }}
	p := planService(t, store, registry, options)
	key := "4fd427da-3261-45b7-9e83-9ac7da834ded" // # gitleaks:allow -- public synthetic UUID used only as an idempotency key
	digest := strings.Repeat("a", 64)
	requests := []StepRequest{{DefinitionID: def.ID}}
	first, err := p.ProposeWithKey(context.Background(), testScope(), "root-operation", requests, 0, key, digest)
	if err != nil {
		t.Fatal(err)
	}
	now = now.Add(2 * time.Minute)
	restarted := planService(t, store, registry, options)
	again, err := restarted.ProposeWithKey(context.Background(), testScope(), "new-root", requests, 0, key, digest)
	if err != nil || again.ID != first.ID || again.Hash != first.Hash {
		t.Fatalf("expired key rebound: %+v %v", again, err)
	}
	if _, err = restarted.ProposeWithKey(context.Background(), testScope(), "root-operation", requests, 0, key, strings.Repeat("b", 64)); !errors.Is(err, ErrPlanConflict) {
		t.Fatal("same key changed intent", err)
	}
	if _, err = restarted.Execute(context.Background(), testScope(), first.ID); !errors.Is(err, ErrStalePlan) {
		t.Fatal("expired plan executed", err)
	}
	// A terminal retention cleanup may remove the lookup. Even with the same
	// client key a new creation timestamp/root/step identity changes the hash.
	store.mu.Lock()
	delete(store.records, first.ID)
	store.mu.Unlock()
	recreated, err := restarted.ProposeWithKey(context.Background(), testScope(), "new-root", requests, 0, key, digest)
	if err != nil || recreated.ID != first.ID || recreated.Hash == first.Hash {
		t.Fatalf("old confirmation reused after retention: %+v %v", recreated, err)
	}
}

func TestExternalCheckBoundAndDetachedTransportDeadline(t *testing.T) {
	store := newControl()
	registry := NewCheckRegistry()
	now := time.Now().UTC()
	def := syntheticDefinition(func(ctx context.Context, _ Scope, _ string, budget *DispatchBudget) (Result, error) {
		now = now.Add(time.Second)
		// Native transports sometimes derive their own bounded contexts. Even if
		// the original caller deadline value is lost, the durable claim deadline
		// and its original authorization context must fence the send.
		err := budget.Reserve(context.Background(), 0)
		if !errors.Is(err, ErrStalePlan) {
			t.Fatalf("detached send survived deadline: %v", err)
		}
		return DefaultResult(err), err
	})
	def.MaxDispatches = 1
	def.External = true
	if err := registry.Register(def); err != nil {
		t.Fatal(err)
	}
	p := planService(t, store, registry, PlanOptions{ExecutionTimeout: time.Millisecond, Clock: func() time.Time { return now }})
	if _, err := p.Propose(context.Background(), testScope(), "root-operation", []StepRequest{{DefinitionID: def.ID}, {DefinitionID: def.ID}, {DefinitionID: def.ID}}, 0); !errors.Is(err, ErrCapacity) {
		t.Fatal("three external checks admitted", err)
	}
	plan := proposeSynthetic(t, p, 0)
	finished, err := p.Execute(context.Background(), testScope(), plan.ID)
	if err != nil || finished.Dispatches != 0 || finished.State != PlanFailed {
		t.Fatalf("deadline result: %+v %v", finished, err)
	}
}

func TestValidateScopeDoesNotDependOnExplanation(t *testing.T) {
	repo := newMemoryRepository()
	service, err := NewService(repo, newTestCipher(t), Options{Observe: true})
	if err != nil {
		t.Fatal(err)
	}
	scope := testScope()
	if err = service.ValidateScope(context.Background(), scope); err != nil {
		t.Fatal("delivery required explanation feature", err)
	}
	if err = service.CheckScope(context.Background(), scope); !errors.Is(err, ErrStaleScope) {
		t.Fatal(err)
	}
	if err = repo.Purge(context.Background(), scope); err != nil {
		t.Fatal(err)
	}
	if err = service.ValidateScope(context.Background(), scope); !errors.Is(err, ErrStaleScope) {
		t.Fatal("old generation delivered", err)
	}
}

func TestZeroDispatchFailureHasTerminalCleanupSlotAndCannotReplay(t *testing.T) {
	store := newControl()
	registry := NewCheckRegistry()
	calls := 0
	def := syntheticDefinition(func(context.Context, Scope, string, *DispatchBudget) (Result, error) {
		calls++
		return DefaultResult(context.DeadlineExceeded), context.DeadlineExceeded
	})
	if err := registry.Register(def); err != nil {
		t.Fatal(err)
	}
	service := planService(t, store, registry, PlanOptions{})
	plan := proposeSynthetic(t, service, 0)
	finished, err := service.Execute(context.Background(), testScope(), plan.ID)
	if err != nil || finished.State != PlanFailed || finished.Steps[0].State != StepFailed || finished.Dispatches != 0 {
		t.Fatalf("zero-dispatch failure unresolved=%+v %v", finished, err)
	}
	record, err := store.GetControl(context.Background(), testScope(), plan.ID)
	if err != nil || !record.Terminal {
		t.Fatalf("harmless check permanently consumes unknown slot: %+v %v", record, err)
	}
	if _, err = service.Execute(context.Background(), testScope(), plan.ID); err != nil || calls != 1 {
		t.Fatal("terminal no-send check replayed", err, calls)
	}
}

func TestInactiveRestartAllowsLocalStatusAndCancelButNoNewAuthorityOrDispatch(t *testing.T) {
	store := newControl()
	registry := NewCheckRegistry()
	entered := make(chan struct{})
	var captured *DispatchBudget
	definition := syntheticDefinition(func(ctx context.Context, _ Scope, _ string, budget *DispatchBudget) (Result, error) {
		captured = budget
		if err := budget.Reserve(ctx, 0); err != nil {
			return DefaultResult(err), err
		}
		close(entered)
		<-ctx.Done()
		return Result{Outcome: OutcomeUnknown, DispatchState: DispatchUnknown, EffectKind: EffectRemoteWrite, EffectState: EffectStateUnknown, Verification: VerificationUnverified}, ctx.Err()
	})
	definition.MaxDispatches = 1
	if err := registry.Register(definition); err != nil {
		t.Fatal(err)
	}
	active := planService(t, store, registry, PlanOptions{})
	plan := proposeSynthetic(t, active, 0)
	done := make(chan struct{})
	go func() { _, _ = active.Execute(context.Background(), testScope(), plan.ID); close(done) }()
	<-entered
	active.Close()
	<-done
	inactive, err := NewPlanService(store, active.cipher, registry, active.authorize, PlanOptions{Active: false})
	if err != nil {
		t.Fatal(err)
	}
	status, err := inactive.Get(context.Background(), testScope(), plan.ID)
	if err != nil || status.RunID == "" || status.Dispatches != 1 || status.State != PlanInterrupted {
		t.Fatalf("read disabled with actions: %+v %v", status, err)
	}
	if _, err = inactive.Cancel(context.Background(), testScope(), plan.ID); err != nil {
		t.Fatal("local cancel disabled", err)
	}
	if _, err = inactive.Execute(context.Background(), testScope(), plan.ID); !errors.Is(err, ErrDisabled) {
		t.Fatal("inactive replay admitted", err)
	}
	if _, err = inactive.Authorize(context.Background(), testScope(), plan.ID); !errors.Is(err, ErrDisabled) {
		t.Fatal("inactive consent admitted", err)
	}
	if _, err = inactive.ProposeWithKey(context.Background(), testScope(), "new-root", []StepRequest{{DefinitionID: definition.ID}}, 0, "4fd427da-3261-45b7-9e83-9ac7da834ded", strings.Repeat("a", 64)); !errors.Is(err, ErrDisabled) {
		t.Fatal("inactive proposal admitted", err)
	}
	if err = captured.Reserve(context.Background(), 0); err == nil {
		t.Fatal("closed original run reserved a send")
	}
	record, err := store.GetControl(context.Background(), testScope(), plan.ID)
	if err != nil || record.Terminal {
		t.Fatal("read/cancel erased unknown replay fence", err)
	}
}
