package remoteaccess

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	engine "github.com/iulita-ai/iulita/internal/remoteaccess"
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
