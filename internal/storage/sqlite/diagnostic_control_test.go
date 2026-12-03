package sqlite

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
)

func diagnosticControl(t *testing.T, scope diagnostics.Scope) diagnostics.ControlRecord {
	t.Helper()
	projection := diagnosticRecord(t, scope)
	created := projection.StartedAt.Add(137 * time.Nanosecond)
	return diagnostics.ControlRecord{ID: uuid.NewString(), Scope: scope, Revision: 1, CreatedAt: created, ExpiresAt: created.Add(10 * time.Minute), Ciphertext: projection.Ciphertext}
}

// Only fixture admission of a local encrypted record is retried under race
// instrumentation. No external effect is executed here; the runtime writer
// retains its 50ms budget and does not retry control/dispatch transactions.
func createDiagnosticControlFixture(ctx context.Context, repo diagnostics.ControlRepository, record diagnostics.ControlRecord) error {
	for attempt := 0; ; attempt++ {
		err := repo.CreateControl(ctx, record)
		if !diagnosticRaceInstrumentation || !errors.Is(err, diagnostics.ErrUnavailable) || attempt >= 4 {
			return err
		}
		// A lost commit acknowledgement must not cause another plan identity.
		if got, e := repo.GetControl(ctx, record.Scope, record.ID); e == nil && got.Revision == record.Revision && got.Ciphertext == record.Ciphertext {
			return nil
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestDiagnosticControlCASReplayAndPrivacyFence(t *testing.T) {
	s, projection, scope, _ := diagnosticFixture(t)
	repo := projection.(diagnostics.ControlRepository)
	ctx := context.Background()
	record := diagnosticControl(t, scope)
	record.ReservedBytes = 1
	if err := createDiagnosticControlFixture(ctx, repo, record); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateControl(ctx, record); !errors.Is(err, diagnostics.ErrInvalid) {
		t.Fatalf("duplicate plan ID: %v", err)
	}
	stored, err := repo.GetControl(ctx, scope, record.ID)
	if err != nil || stored.ReservedBytes != diagnosticControlReservation {
		t.Fatalf("upfront reservation: %+v %v", stored, err)
	}
	if !stored.CreatedAt.Equal(record.CreatedAt) || !stored.ExpiresAt.Equal(record.ExpiresAt) {
		t.Fatal("nanosecond timestamps changed the encrypted plan/hash identity")
	}
	claim := record
	claim.Revision = 2
	claim.RunID = uuid.NewString()
	if ok, e := repo.CompareAndSwapControl(ctx, scope, record.ID, 1, claim); e != nil || !ok {
		t.Fatal(ok, e)
	}
	if ok, e := repo.CompareAndSwapControl(ctx, scope, record.ID, 1, claim); e != nil || ok {
		t.Fatalf("execute replay claimed twice: %t %v", ok, e)
	}
	changedRun := claim
	changedRun.Revision = 3
	changedRun.RunID = uuid.NewString()
	if _, e := repo.CompareAndSwapControl(ctx, scope, record.ID, 2, changedRun); !errors.Is(e, diagnostics.ErrInvalid) {
		t.Fatal("claimed RunID replaced", e)
	}
	// Unknown/in-flight control is kept as an opaque fence on clear, while all
	// encrypted plan facts disappear. The native outcome is not declared none.
	if err = s.ClearHistory(ctx, scope.ConversationID); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.GetControl(ctx, scope, record.ID); !errors.Is(err, diagnostics.ErrStaleScope) {
		t.Fatal("old plan remained readable", err)
	}
	var fence struct {
		RunID, Ciphertext string
		TerminalAt        int64
	}
	if err = s.db.NewRaw(`SELECT run_id,ciphertext,terminal_at FROM diagnostic_controls WHERE id=?`, record.ID).Scan(ctx, &fence); err != nil || fence.Ciphertext != "" || fence.RunID != claim.RunID || fence.TerminalAt != 0 {
		t.Fatalf("privacy erased authority or retained details: %+v %v", fence, err)
	}
	scope.Generation = 2
	record.Scope = scope
	if err = repo.CreateControl(ctx, record); !errors.Is(err, diagnostics.ErrInvalid) {
		t.Fatal("cleared control ID was rebound", err)
	}
	if n, e := projection.Cleanup(ctx, time.Now().Add(60*24*time.Hour), 100); e != nil || n != 0 {
		t.Fatalf("unknown fence TTL deleted: %d %v", n, e)
	}
}

func TestDiagnosticControlConcurrentClaimAndTerminalFence(t *testing.T) {
	_, projection, scope, _ := diagnosticFixture(t)
	repo := projection.(diagnostics.ControlRepository)
	ctx := context.Background()
	record := diagnosticControl(t, scope)
	if err := createDiagnosticControlFixture(ctx, repo, record); err != nil {
		t.Fatal(err)
	}
	var wins atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			claim := record
			claim.Revision = 2
			claim.RunID = uuid.NewString()
			ok, e := repo.CompareAndSwapControl(ctx, scope, record.ID, 1, claim)
			if e != nil && !errors.Is(e, diagnostics.ErrUnavailable) {
				t.Error(e)
			}
			if ok {
				wins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("concurrent claims: %d", wins.Load())
	}
	stored, err := repo.GetControl(ctx, scope, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	stored.Revision++
	stored.Terminal = true
	if ok, e := repo.CompareAndSwapControl(ctx, scope, record.ID, 2, stored); e != nil || !ok {
		t.Fatal(ok, e)
	}
	stored.Revision++
	stored.Terminal = false
	if _, e := repo.CompareAndSwapControl(ctx, scope, record.ID, 3, stored); !errors.Is(e, diagnostics.ErrInvalid) {
		t.Fatal("terminal control revived", e)
	}
}

func TestDiagnosticControlFullOwnerStillSettlesReservedCompletion(t *testing.T) {
	s, projection, scope, _ := diagnosticFixture(t)
	repo := projection.(diagnostics.ControlRepository)
	ctx := context.Background()
	record := diagnosticControl(t, scope)
	if err := repo.CreateControl(ctx, record); err != nil {
		t.Fatal(err)
	}
	// Fill the remaining actual owner byte capacity with terminal controls.
	// The admitted unresolved record has already reserved its largest result.
	rows := diagnosticControlOwnerBytes/diagnosticControlReservation - 1
	_, err := s.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?) INSERT INTO diagnostic_controls(id,owner_id,conversation_id,scope_key,generation,revision,created_at,expires_at,terminal_at,ciphertext,reserved_bytes) SELECT printf('terminal-%d',i),?,?,?,1,1,1,1,1,?,? FROM n`, rows, scope.OwnerID, scope.ConversationID, diagnosticScopeKey(scope), record.Ciphertext, diagnosticControlReservation)
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.CreateControl(ctx, diagnosticControl(t, scope)); !errors.Is(err, diagnostics.ErrCapacity) {
		t.Fatalf("owner control byte quota: %v", err)
	}
	cipher, e := config.NewEncryptor(bytes.Repeat([]byte{7}, 32))
	if e != nil {
		t.Fatal(e)
	}
	completion := record
	completion.Revision = 2
	completion.RunID = uuid.NewString()
	completion.Terminal = true
	completion.Ciphertext, e = cipher.Encrypt(strings.Repeat("x", diagnostics.MaxRecordBytes))
	if e != nil {
		t.Fatal(e)
	}
	if ok, e := repo.CompareAndSwapControl(ctx, scope, record.ID, 1, completion); e != nil || !ok {
		t.Fatalf("full store blocked already-reserved completion: %t %v", ok, e)
	}
	other := scope
	other.OwnerID = uuid.NewString()
	other.CallerID = other.OwnerID
	other.ConversationID = "web:" + other.OwnerID
	if err = s.CreateUser(ctx, &domain.User{ID: other.OwnerID, Username: other.OwnerID, PasswordHash: "synthetic"}); err != nil {
		t.Fatal(err)
	}
	if err = repo.CreateControl(ctx, diagnosticControl(t, other)); err != nil {
		t.Fatalf("one owner blocked another: %v", err)
	}
	// Expired terminal details are reclaimed in the SAME <=100-row batch;
	// ordinary unresolved records remain protected regardless of their age.
	cleanupLimit := 100
	if diagnosticRaceInstrumentation {
		cleanupLimit = 10
	}
	if n, e := projection.Cleanup(ctx, time.Now().Add(30*24*time.Hour), cleanupLimit); e != nil || n != cleanupLimit {
		t.Fatalf("bounded terminal control cleanup %d: %v", n, e)
	}
}

func TestDiagnosticControlUnknownCapsDoNotEvict(t *testing.T) {
	s, projection, scope, _ := diagnosticFixture(t)
	repo := projection.(diagnostics.ControlRepository)
	ctx := context.Background()
	record := diagnosticControl(t, scope)
	for i := 0; i < 5; i++ {
		owner := scope.OwnerID
		if i > 0 {
			owner = uuid.NewString()
		}
		_, err := s.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<?) INSERT INTO diagnostic_controls(id,owner_id,conversation_id,scope_key,generation,revision,run_id,created_at,expires_at,terminal_at,ciphertext,reserved_bytes) SELECT printf(? || '-%d',i),?,?,?,1,1,?,1,1,0,?,? FROM n`, diagnosticControlOwnerUnresolved, owner, owner, scope.ConversationID, diagnosticScopeKey(scope), uuid.NewString(), record.Ciphertext, diagnosticControlReservation)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 {
			if err = repo.CreateControl(ctx, record); !errors.Is(err, diagnostics.ErrCapacity) {
				t.Fatalf("owner unresolved cap: %v", err)
			}
		}
	}
	fresh := scope
	fresh.OwnerID = uuid.NewString()
	fresh.CallerID = fresh.OwnerID
	fresh.ConversationID = "web:" + fresh.OwnerID
	if err := s.CreateUser(ctx, &domain.User{ID: fresh.OwnerID, Username: fresh.OwnerID, PasswordHash: "synthetic"}); err != nil {
		t.Fatal(err)
	}
	if err := repo.CreateControl(ctx, diagnosticControl(t, fresh)); !errors.Is(err, diagnostics.ErrCapacity) {
		t.Fatalf("global unresolved cap: %v", err)
	}
	if n, e := projection.Cleanup(ctx, time.Now().Add(60*24*time.Hour), 100); e != nil || n != 0 {
		t.Fatalf("unknown records evicted: %d %v", n, e)
	}
	var count int
	if err := s.db.NewRaw(`SELECT COUNT(*) FROM diagnostic_controls WHERE terminal_at=0`).Scan(ctx, &count); err != nil || count != diagnosticControlGlobalUnresolved {
		t.Fatalf("unknown fences lost %d: %v", count, err)
	}
}

func TestDiagnosticPlanServiceRealEncryptedSQLiteReplay(t *testing.T) {
	_, projection, scope, _ := diagnosticFixture(t)
	cipher, err := config.NewEncryptor(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	registry := diagnostics.NewCheckRegistry()
	var calls atomic.Int32
	err = registry.Register(diagnostics.CheckDefinition{ID: "local_status", Revision: "v1", Family: diagnostics.FamilyLocal, CostKnown: true, VerificationScope: diagnostics.VerifyAcceptancePredicate, VerifierRef: "local_status_v1",
		ResourceRevision: func(context.Context, diagnostics.Scope, string) (string, error) { return "synthetic_v1", nil },
		Run: func(context.Context, diagnostics.Scope, string, *diagnostics.DispatchBudget) (diagnostics.Result, error) {
			calls.Add(1)
			return diagnostics.Result{Outcome: diagnostics.OutcomeSucceeded, DispatchScope: "local_check", DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationVerified, VerificationScope: diagnostics.VerifyAcceptancePredicate, VerifierRef: "local_status_v1", CheckedAt: time.Now().UTC()}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	planner, err := diagnostics.NewPlanService(projection.(diagnostics.ControlRepository), cipher, registry, func(context.Context, diagnostics.Scope, diagnostics.Plan, diagnostics.CheckDefinition) error {
		return nil
	}, diagnostics.PlanOptions{Active: true})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := planner.Propose(context.Background(), scope, uuid.NewString(), []diagnostics.StepRequest{{DefinitionID: "local_status"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = planner.Get(context.Background(), scope, plan.ID); err != nil {
		t.Fatalf("encrypted timestamp/hash identity: %v", err)
	}
	finished, err := planner.Execute(context.Background(), scope, plan.ID)
	if err != nil || finished.State != diagnostics.PlanCompleted {
		t.Fatalf("local plan: %+v %v", finished, err)
	}
	repeated, err := planner.Execute(context.Background(), scope, plan.ID)
	if err != nil || repeated.RunID != finished.RunID || calls.Load() != 1 {
		t.Fatalf("durable replay duplicated callback: calls=%d %v", calls.Load(), err)
	}
}
