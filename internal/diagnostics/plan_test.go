package diagnostics

import (
	"context"
	"errors"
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
	if err != nil || time.Since(started) > time.Second || finished.State != PlanInterrupted {
		t.Fatalf("deadline extended: %+v %v", finished, err)
	}
}
