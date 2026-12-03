package remoteaccess

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	engine "github.com/iulita-ai/iulita/internal/remoteaccess"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

func TestSSHDiagnosticCauseAndChainEffect(t *testing.T) {
	failure := engine.Execution{ID: "exec-2", State: "failed", ErrorCode: "authentication_rejected", ErrorStage: "handshake", ErrorHop: 2}
	raw, _ := json.Marshal([]engine.Execution{failure})
	r := (&Skill{action: "exec"}).DiagnosticResult(context.Background(), nil, string(raw), nil)
	if r.Validate() != nil || r.Cause.Code != "authentication_rejected" || r.Cause.Hop != 2 || r.DispatchState != diagnostics.NotDispatched {
		t.Fatalf("%+v", r)
	}
	zero := 0
	raw, _ = json.Marshal([]engine.Execution{{ID: "exec-1", State: "completed", ExitCode: &zero}, failure})
	r = (&Skill{action: "chain"}).DiagnosticResult(context.Background(), nil, string(raw), nil)
	if r.Validate() != nil || r.Outcome != diagnostics.OutcomePartial || r.DispatchState != diagnostics.Dispatched || r.EffectState != diagnostics.EffectStateUnknown {
		t.Fatalf("%+v", r)
	}
}

func TestSSHExitZeroDoesNotProveHealth(t *testing.T) {
	zero := 0
	raw, _ := json.Marshal([]engine.Execution{{ID: "exec-1", State: "completed", ExitCode: &zero}})
	r := (&Skill{action: "exec"}).DiagnosticResult(context.Background(), nil, string(raw), nil)
	if r.Validate() != nil || r.Outcome == diagnostics.OutcomeSucceeded || r.Verification == diagnostics.VerificationVerified {
		t.Fatalf("%+v", r)
	}
}

func TestInvokeAdmissionPreservesTypedCauseAndDoesNotExposeRequest(t *testing.T) {
	for _, test := range []struct {
		name, code string
		input      json.RawMessage
	}{
		{"route", "ssh_route_unavailable", json.RawMessage(`{"route_id":"PRIVATE-ROUTE-CANARY","command":"PRIVATE-COMMAND-CANARY"}`)},
		{"request", "ssh_request_invalid", json.RawMessage(`{"route_id":"PRIVATE-ROUTE-CANARY","command":"PRIVATE-COMMAND-CANARY","timeout_seconds":301}`)},
		{"decode", "ssh_request_invalid", json.RawMessage(`{"route_id":123,"command":"PRIVATE-COMMAND-CANARY"}`)},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, s, ctx, _, transport := fixture(t, "exec")
			result, err := skill.Invoke(ctx, s, test.input)
			if !errors.Is(err, engine.ErrDenied) || transport.calls.Load() != 0 || result.Diagnostic == nil || result.Observation == nil {
				t.Fatal("missing source evidence", result, err)
			}
			native := result.Diagnostic
			if native.Validate() != nil || native.Outcome != diagnostics.OutcomeBlocked || native.DispatchState != diagnostics.NotDispatched || native.EffectKind != diagnostics.EffectNone || native.EffectState != diagnostics.EffectStateNone || native.Cause == nil || native.Cause.Code != test.code || !native.Cause.RootCauseKnown || result.Observation.Result.Cause.Code != test.code {
				t.Fatalf("typed refusal lost at Invoke: %+v", native)
			}
			raw, _ := json.Marshal(result.Observation)
			for _, locale := range []string{"en", "ru"} {
				rendered := diagnostics.RenderResult(*native, locale)
				if strings.Contains(rendered, "Reconcile") || strings.Contains(rendered, "сверить возможный") || strings.Contains(rendered, "connection failed") {
					t.Fatal("local refusal became uncertain remote execution", rendered)
				}
				if test.name == "route" && (!strings.Contains(rendered, "remote_status") || !strings.Contains(rendered, "id")) {
					t.Fatal("no route refresh guidance", rendered)
				}
				for _, visible := range []string{rendered, string(raw), err.Error(), result.Text} {
					if strings.Contains(visible, "PRIVATE-") {
						t.Fatal("request data escaped source boundary")
					}
				}
			}
		})
	}
}

func TestInvokeChainLaterAdmissionRetainsPriorEffects(t *testing.T) {
	for _, later := range []string{`{"route_id":"missing","command":"printf test"}`, `{"route_id":"missing","command":"printf test","model_output":true}`} {
		_, s, ctx, first, transport := fixture(t, "chain")
		ctx = interact.WithConfirmer(ctx, &confirmer{actor: "owner"})
		input := json.RawMessage(`{"steps":[` + string(first) + `,` + later + `]}`)
		result, _ := skill.Invoke(ctx, s, input)
		native := result.Diagnostic
		if transport.calls.Load() != 1 || native == nil || native.Validate() != nil || native.Outcome != diagnostics.OutcomePartial || native.DispatchState != diagnostics.Dispatched || native.EffectKind != diagnostics.EffectUnknown || native.EffectState != diagnostics.EffectStateUnknown || native.Cause == nil || !native.Cause.RootCauseKnown {
			t.Fatalf("later refusal erased prior execution: calls=%d result=%+v", transport.calls.Load(), native)
		}
		expected := "ssh_route_unavailable"
		if strings.Contains(later, "model_output") {
			expected = "ssh_model_output_denied"
		}
		if native.Cause.Code != expected || result.Observation.Result.Cause.Code != expected {
			t.Fatal("lost final admission cause", native.Cause)
		}
		for _, locale := range []string{"en", "ru"} {
			rendered := diagnostics.RenderResult(*native, locale)
			if strings.Contains(rendered, "The action was not dispatched") || strings.Contains(rendered, "Действие не отправлялось") {
				t.Fatal("partial chain described as wholly unexecuted", rendered)
			}
			if !strings.Contains(rendered, "Reconcile") && !strings.Contains(rendered, "сверить возможный") {
				t.Fatal("prior effect uncertainty erased", rendered)
			}
		}
	}
}

func TestLegacySSHErrorWithoutNativeProofRemainsConservative(t *testing.T) {
	for _, err := range []error{engine.ErrDenied, errors.New("remote access admission rejected: ssh_route_unavailable")} {
		native := New(nil, "exec").DiagnosticResult(context.Background(), nil, "", err)
		if native.DispatchState != diagnostics.DispatchUnknown || native.EffectState != diagnostics.EffectStateUnknown || native.Cause == nil || native.Cause.Code != "unknown_error" || native.Cause.RootCauseKnown {
			t.Fatal("historical error gained invented no-dispatch proof", native)
		}
	}
}
