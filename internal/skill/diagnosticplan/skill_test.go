package diagnosticplan_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnosticruntime"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/diagnosticplan"
	"github.com/iulita-ai/iulita/internal/skill/interact"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

type planner struct {
	plan       diagnostics.Plan
	executions int
	proposals  []diagnosticruntime.Request
}

func (p *planner) Propose(_ context.Context, _ diagnostics.Scope, r diagnosticruntime.Request) (diagnostics.Plan, error) {
	p.proposals = append(p.proposals, r)
	return p.plan, nil
}
func (p *planner) Get(context.Context, diagnostics.Scope, string) (diagnostics.Plan, error) {
	return p.plan, nil
}
func (p *planner) Execute(_ context.Context, _ diagnostics.Scope, id, hash string, revision uint64, _ string) (diagnostics.Plan, error) {
	if id != p.plan.ID || hash != p.plan.Hash || revision != p.plan.Revision {
		return diagnostics.Plan{}, diagnostics.ErrAuthorization
	}
	p.executions++
	return p.plan, nil
}
func (p *planner) Cancel(context.Context, diagnostics.Scope, string) (diagnostics.Plan, error) {
	return p.plan, nil
}

type confirmer func(context.Context, interact.Confirmation, interact.Actor) (interact.Decision, error)

func (f confirmer) Confirm(ctx context.Context, c interact.Confirmation, a interact.Actor) (interact.Decision, error) {
	return f(ctx, c, a)
}

func TestDiagnosticPlanExactNativeConfirmation(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	owner := uuid.NewString()
	if err = store.CreateUser(ctx, &domain.User{ID: owner, Username: owner}); err != nil {
		t.Fatal(err)
	}
	cipher, err := config.NewEncryptor(bytes.Repeat([]byte{26}, 32))
	if err != nil {
		t.Fatal(err)
	}
	options := diagnostics.DefaultOptions()
	options.Observe = true
	options.Persist = true
	options.Explain = true
	service, err := diagnostics.NewService(store.DiagnosticRepository(), cipher, options)
	if err != nil {
		t.Fatal(err)
	}
	ctx = skill.WithUserID(ctx, owner)
	ctx, err = service.BindScope(ctx, diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: "web:" + owner, Domain: diagnostics.DomainPersonal, Private: true})
	if err != nil {
		t.Fatal(err)
	}
	ctx = diagnostics.WithTrace(ctx, diagnostics.Trace{RootID: uuid.NewString()})
	host := &planner{plan: diagnostics.Plan{ID: uuid.NewString(), Hash: "server-hash", Revision: 1, State: diagnostics.PlanAwaiting, ExpiresAt: time.Now().Add(time.Minute), Steps: []diagnostics.PlanStep{{DefinitionID: "oauth_refresh", Repair: true, External: true, MaxDispatches: 2, CostKnown: true}}}}
	tool := diagnosticplan.New(service, host)
	input := json.RawMessage(`{"action":"execute","plan_id":"` + host.plan.ID + `"}`)
	if _, err = tool.Execute(ctx, input); !errors.Is(err, diagnostics.ErrAuthorization) || host.executions != 0 {
		t.Fatal("missing confirmer dispatched")
	}
	wrong := interact.WithConfirmer(ctx, confirmer(func(_ context.Context, _ interact.Confirmation, _ interact.Actor) (interact.Decision, error) {
		return interact.Decision{Approved: true, Actor: interact.Actor{UserID: uuid.NewString()}}, nil
	}))
	if _, err = tool.Execute(wrong, input); !errors.Is(err, diagnostics.ErrAuthorization) || host.executions != 0 {
		t.Fatal("foreign approval dispatched")
	}
	approved := interact.WithConfirmer(ctx, confirmer(func(_ context.Context, c interact.Confirmation, a interact.Actor) (interact.Decision, error) {
		if c.Fingerprint != host.plan.Hash || c.OperationID != host.plan.ID || c.Reason != interact.ConfirmDiagnosticPlan || c.Nonce == "" || a.UserID != owner {
			t.Fatal("unbound confirmation")
		}
		return interact.Decision{Approved: true, Actor: a}, nil
	}))
	if _, err = tool.Execute(approved, input); err != nil || host.executions != 1 {
		t.Fatalf("valid approval failed=%v", err)
	}
	tainted := skill.WithTurnTaint(approved)
	skill.MarkRemoteOutputUsed(tainted)
	if _, err = tool.Execute(tainted, input); !errors.Is(err, diagnostics.ErrAuthorization) || host.executions != 1 {
		t.Fatal("SSH output could trigger a repair")
	}
	for range 2 {
		if _, err = tool.Execute(ctx, json.RawMessage(`{"action":"propose","target":{},"intent":"inspect"}`)); err != nil {
			t.Fatal(err)
		}
	}
	if len(host.proposals) != 2 || host.proposals[0].IdempotencyKey != host.proposals[1].IdempotencyKey {
		t.Fatal("same root proposal changed idempotency key")
	}
	nativeResult, invokeErr := skill.Invoke(ctx, tool, json.RawMessage(`{"action":"propose","target":{},"intent":"inspect"}`))
	if invokeErr != nil || nativeResult.Diagnostic == nil || !nativeResult.Diagnostic.Confirmed(diagnostics.VerifyResourceReadback) || nativeResult.Diagnostic.DispatchScope != "diagnostic_plan_control" || nativeResult.Diagnostic.EffectKind != diagnostics.EffectNone || nativeResult.Diagnostic.NativeRef == nil || nativeResult.Diagnostic.NativeRef.ID != host.plan.ID {
		t.Fatalf("plan native control projection lost=%+v err=%v", nativeResult, invokeErr)
	}
	if tool.RequiredDiagnosticProof(json.RawMessage(`{"action":"propose"}`)) != "" {
		t.Fatal("control readback promoted to original goal proof")
	}
	clearContext := interact.WithConfirmer(ctx, confirmer(func(_ context.Context, _ interact.Confirmation, a interact.Actor) (interact.Decision, error) {
		if clearErr := store.ClearHistory(context.Background(), "web:"+owner); clearErr != nil {
			t.Fatal(clearErr)
		}
		return interact.Decision{Approved: true, Actor: a}, nil
	}))
	if _, err = tool.Execute(clearContext, input); err == nil || host.executions != 1 {
		t.Fatal("cleared scope dispatched after confirmation")
	}
}
