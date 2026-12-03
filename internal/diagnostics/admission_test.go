package diagnostics

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
)

type admissionControl struct {
	*memoryControl
	denied atomic.Bool
}

func (s *admissionControl) CheckDiagnosticAdmission(ctx context.Context) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if s.denied.Load() {
		return ErrCapacity
	}
	return nil
}

func TestStorageAdmissionRechecksEverySendAndPreservesLocalSettlement(t *testing.T) {
	store := &admissionControl{memoryControl: newControl()}
	registry := NewCheckRegistry()
	var sends atomic.Int32
	definition := syntheticDefinition(func(ctx context.Context, _ Scope, _ string, budget *DispatchBudget) (Result, error) {
		if err := budget.Reserve(ctx, 0); err != nil {
			return DefaultResult(err), err
		}
		sends.Add(1)
		store.denied.Store(true)
		if err := budget.Reserve(context.Background(), 0); !errors.Is(err, ErrCapacity) {
			t.Fatalf("low headroom did not stop next send: %v", err)
		}
		return DefaultResult(ErrCapacity), ErrCapacity
	})
	definition.MaxDispatches = 2
	if err := registry.Register(definition); err != nil {
		t.Fatal(err)
	}
	plans, err := NewPlanService(store, newTestCipher(t), registry, func(context.Context, Scope, Plan, CheckDefinition) error { return nil }, PlanOptions{Active: true})
	if err != nil {
		t.Fatal(err)
	}
	first, err := plans.Propose(context.Background(), testScope(), "admission-run", []StepRequest{{DefinitionID: definition.ID}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	waiting, err := plans.Propose(context.Background(), testScope(), "admission-waiting", []StepRequest{{DefinitionID: definition.ID}}, 0)
	if err != nil {
		t.Fatal(err)
	}
	finished, err := plans.Execute(context.Background(), testScope(), first.ID)
	if err != nil || finished.Dispatches != 1 || sends.Load() != 1 || finished.State != PlanInterrupted {
		t.Fatal("low-space run outcome lost", finished, err)
	}
	if _, err = plans.Get(context.Background(), testScope(), first.ID); err != nil {
		t.Fatal("low space blocked status", err)
	}
	canceled, err := plans.Cancel(context.Background(), testScope(), waiting.ID)
	if err != nil || canceled.State != PlanCancelled {
		t.Fatal("low space blocked cancellation", canceled, err)
	}
	if _, err = plans.Propose(context.Background(), testScope(), "admission-new", []StepRequest{{DefinitionID: definition.ID}}, 0); !errors.Is(err, ErrCapacity) {
		t.Fatal("low space admitted a new plan", err)
	}
	record, err := store.GetControl(context.Background(), testScope(), first.ID)
	if err != nil || record.Terminal {
		t.Fatal("storage admission erased uncertain native fence", err)
	}
}
