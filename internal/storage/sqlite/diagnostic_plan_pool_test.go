package sqlite

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// Final outcome bookkeeping must remain bounded when a concurrent diagnostic
// reader owns the single SQLite connection after a native check returns.
func TestDiagnosticPlanCompletionReadPoolBound(t *testing.T) {
	store, repository, scope, _ := diagnosticFixture(t)
	cipher, err := config.NewEncryptor(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	registry := diagnostics.NewCheckRegistry()
	entered, release := make(chan struct{}), make(chan struct{})
	var releaseOnce sync.Once
	releasePool := func() { releaseOnce.Do(func() { close(release) }) }
	t.Cleanup(releasePool)
	err = registry.Register(diagnostics.CheckDefinition{
		ID: "completion_read_fixture", Revision: "v1", Family: diagnostics.FamilyLocal,
		CostKnown: true, VerificationScope: diagnostics.VerifyAcceptancePredicate, VerifierRef: "fixture-v1",
		ResourceRevision: func(context.Context, diagnostics.Scope, string) (string, error) { return "fixture-v1", nil },
		Run: func(ctx context.Context, _ diagnostics.Scope, _ string, _ *diagnostics.DispatchBudget) (diagnostics.Result, error) {
			// Simulate a competing diagnostic reader owning the one pooled connection.
			conn, e := store.diagnosticDB.Conn(context.Background())
			if e != nil {
				return diagnostics.Result{}, e
			}
			go func() { <-release; _ = conn.Close() }()
			close(entered)
			<-ctx.Done()
			return diagnostics.DefaultResult(ctx.Err()), ctx.Err()
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	plans, err := diagnostics.NewPlanService(repository.(diagnostics.ControlRepository), cipher, registry, func(context.Context, diagnostics.Scope, diagnostics.Plan, diagnostics.CheckDefinition) error {
		return nil
	}, diagnostics.PlanOptions{Active: true, ExecutionTimeout: 20 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	defer plans.Close()
	plan, err := plans.Propose(context.Background(), scope, uuid.NewString(), []diagnostics.StepRequest{{DefinitionID: "completion_read_fixture"}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	started := time.Now()
	go func() { _, e := plans.Execute(ctx, scope, plan.ID); done <- e }()
	select {
	case <-entered:
	case e := <-done:
		t.Fatalf("native check was not entered: %v", e)
	case <-time.After(time.Second):
		t.Fatal("native check admission did not finish")
	}
	select {
	case e := <-done:
		releasePool()
		if e == nil {
			t.Fatal("completion should report unavailable bookkeeping after its cleanup deadline")
		}
		t.Logf("bounded completion: elapsed=%v err=%v", time.Since(started), e)
	case <-time.After(500 * time.Millisecond):
		releasePool()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("fixture did not release")
		}
		t.Fatal("post-check read exceeded the execution/caller deadline and bounded cleanup margin")
	}
}
