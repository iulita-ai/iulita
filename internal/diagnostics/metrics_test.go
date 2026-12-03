package diagnostics

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestFiniteOutcomeAndRecoveryMetricsIgnorePrivateLabelsAndReplays(t *testing.T) {
	service, ctx := serviceContext(t, newMemoryRepository())
	child, observation := Begin(ctx, FamilyHTTP, "request")
	End(child, observation, Failure(CategoryNetwork, "tcp_refused", "connect"))
	event := CheckOutcome{CheckID: "oauth_refresh", Family: FamilyGoogle, Outcome: OutcomeSucceeded, Verification: VerificationVerified, Recovery: "verified"}
	service.RecordCheckOutcome(event)
	foreign := event
	foreign.CheckID = "private-user-secret-route"
	service.RecordCheckOutcome(foreign)
	foreign = event
	foreign.Family = Family("private-tenant")
	service.RecordCheckOutcome(foreign)
	foreign = event
	foreign.Recovery = "private-upstream-error"
	service.RecordCheckOutcome(foreign)
	stats := service.Stats()
	if len(stats.Outcomes) != 1 || stats.Outcomes[0].Family != FamilyHTTP || stats.Outcomes[0].Outcome != OutcomeFailed || stats.Outcomes[0].Count != 1 {
		t.Fatalf("normalized outcomes absent: %+v", stats.Outcomes)
	}
	if len(stats.CheckOutcomes) != 1 || stats.CheckOutcomes[0].CheckID != "oauth_refresh" || stats.CheckOutcomes[0].Recovery != "verified" || stats.CheckOutcomes[0].Count != 1 {
		t.Fatalf("finite recovery metrics: %+v", stats.CheckOutcomes)
	}
	// The native coordinator calls the observer exactly once. Duplicate execute
	// and status reads reuse existing control state and must not emit outcomes.
	registry := NewCheckRegistry()
	definition := syntheticDefinition(func(context.Context, Scope, string, *DispatchBudget) (Result, error) {
		return Success(VerifyAcceptancePredicate, "synthetic-v1", time.Now()), nil
	})
	definition.ID = "tool_configuration"
	if err := registry.Register(definition); err != nil {
		t.Fatal(err)
	}
	plans := planService(t, newControl(), registry, PlanOptions{ObserveCheckOutcome: service.RecordCheckOutcome})
	plan, err := plans.Propose(ctx, testScope(), "metrics-root", []StepRequest{{DefinitionID: definition.ID}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	first, err := plans.Execute(ctx, testScope(), plan.ID)
	if err != nil || first.State != PlanCompleted {
		t.Fatal(first, err)
	}
	if _, err = plans.Execute(ctx, testScope(), plan.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = plans.Get(ctx, testScope(), plan.ID); err != nil {
		t.Fatal(err)
	}
	stats = service.Stats()
	if len(stats.CheckOutcomes) != 2 {
		t.Fatalf("check callback missing: %+v", stats.CheckOutcomes)
	}
	for _, count := range stats.CheckOutcomes {
		if count.Count != 1 {
			t.Fatal("status or execute replay duplicated metrics", count)
		}
	}
}

func TestFlushFreshnessAndWriteLatencyIncludeFailures(t *testing.T) {
	repo := newMemoryRepository()
	service, ctx := serviceContext(t, repo)
	child, observation := Begin(ctx, FamilyLocal, "list")
	End(child, observation, Success(VerifyResourceReadback, "local-v1", time.Now()))
	waitPersisted(t, service, 2)
	before := service.Stats()
	if before.LastFlushUnixNano == 0 || before.WriteLatencyCount == 0 || before.WriteLatencyNanos == 0 {
		t.Fatalf("flush timing missing: %+v", before)
	}
	repo.mu.Lock()
	repo.fail = true
	repo.mu.Unlock()
	child, observation = Begin(ctx, FamilyLocal, "list")
	End(child, observation, Success(VerifyResourceReadback, "local-v1", time.Now()))
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if service.Stats().WriteFailures > 0 {
			break
		}
		time.Sleep(time.Millisecond)
	}
	after := service.Stats()
	if after.WriteFailures == 0 || after.WriteLatencyCount <= before.WriteLatencyCount || after.WriteLatencyNanos < before.WriteLatencyNanos || after.LastFlushUnixNano != before.LastFlushUnixNano {
		t.Fatalf("failed flush timing changed freshness: before=%+v after=%+v", before, after)
	}
}

func TestFiniteMetricsConcurrentSnapshot(t *testing.T) {
	service, err := NewService(nil, nil, Options{Observe: true})
	if err != nil {
		t.Fatal(err)
	}
	event := CheckOutcome{CheckID: "oauth_refresh", Family: FamilyGoogle, Outcome: OutcomeFailed, Verification: VerificationFailed, Recovery: "problem_persists"}
	var workers sync.WaitGroup
	for i := 0; i < 8; i++ {
		workers.Add(1)
		go func() {
			defer workers.Done()
			for j := 0; j < 100; j++ {
				service.RecordCheckOutcome(event)
				service.recordOutcome(FamilyGoogle, OutcomeFailed)
				_ = service.Stats()
			}
		}()
	}
	workers.Wait()
	stats := service.Stats()
	if len(stats.CheckOutcomes) != 1 || stats.CheckOutcomes[0].Count != 800 || len(stats.Outcomes) != 1 || stats.Outcomes[0].Count != 800 {
		t.Fatal("concurrent finite metrics lost increments", stats)
	}
	if ValidCheckOutcome(CheckOutcome{CheckID: strings.Repeat("a", 64), Family: FamilyGoogle, Outcome: OutcomeSucceeded, Verification: VerificationVerified, Recovery: "verified"}) {
		t.Fatal("arbitrary code string admitted as metric label")
	}
}

func TestRecoveryMetricsUseSeparateVerifierInsteadOfRepairCommandSuccess(t *testing.T) {
	service, err := NewService(nil, nil, Options{Observe: true})
	if err != nil {
		t.Fatal(err)
	}
	registry := NewCheckRegistry()
	definition := syntheticDefinition(func(context.Context, Scope, string, *DispatchBudget) (Result, error) {
		return Success(VerifyAcceptancePredicate, "synthetic-v1", time.Now()), nil
	})
	definition.ID = "connection_reconnect"
	definition.Family = FamilyMCP
	definition.Repair = true
	definition.Verify = func(context.Context, Scope, string, *DispatchBudget, Result) (Result, error) {
		result := Failure(CategoryProvider, "provider_unavailable", "verify")
		result.EffectKind = EffectNone
		result.EffectState = EffectStateNone
		result.DispatchState = NotDispatched
		result.Verification = VerificationFailed
		return result, nil
	}
	if err = registry.Register(definition); err != nil {
		t.Fatal(err)
	}
	plans := planService(t, newControl(), registry, PlanOptions{Recovery: true, ObserveCheckOutcome: service.RecordCheckOutcome})
	plan, err := plans.Propose(context.Background(), testScope(), "recovery-metric-root", []StepRequest{{DefinitionID: definition.ID}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	finished, err := plans.Execute(context.Background(), testScope(), plan.ID)
	if err != nil || finished.State == PlanCompleted {
		t.Fatal("failed verifier reported recovery", finished, err)
	}
	stats := service.Stats()
	if len(stats.CheckOutcomes) != 1 || stats.CheckOutcomes[0].Recovery != "problem_persists" || stats.CheckOutcomes[0].Verification != VerificationFailed || stats.CheckOutcomes[0].Outcome != OutcomeFailed {
		t.Fatal("repair command success miscounted as recovery", stats.CheckOutcomes)
	}
}
