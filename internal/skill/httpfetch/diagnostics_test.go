package httpfetch

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	engine "github.com/iulita-ai/iulita/internal/httpfetch"
)

func TestHTTPDiagnosticProtocolAndEffectAreSeparate(t *testing.T) {
	for _, method := range []string{"GET", "POST"} {
		n := engine.RunResult{Version: 1, OperationID: "operation-1", Outcome: engine.OutcomeHTTPError, Steps: []engine.StepResult{{Method: method, Status: 401, Outcome: engine.OutcomeHTTPError, URL: "https://PRIVATE-CANARY", Body: &engine.BodyView{Text: "SECRET-CANARY"}}}}
		raw, _ := json.Marshal(n)
		r := (&Skill{}).DiagnosticResult(context.Background(), nil, string(raw), nil)
		if r.Validate() != nil || r.VerificationScope != diagnostics.VerifyProtocolResponse || r.Verification != diagnostics.VerificationVerified {
			t.Fatalf("%+v", r)
		}
		if method == "GET" && r.Outcome != diagnostics.OutcomeSucceeded {
			t.Fatal(r)
		}
		if method == "POST" && (r.Outcome != diagnostics.OutcomeUnverified || r.EffectState != diagnostics.EffectStateUnknown) {
			t.Fatal(r)
		}
		b, _ := json.Marshal(r)
		if strings.Contains(string(b), "CANARY") {
			t.Fatal("raw response retained")
		}
	}
}

func TestHTTPDiagnosticNilErrorIsNotSuccess(t *testing.T) {
	for _, outcome := range []engine.Outcome{engine.OutcomeValidationError, engine.OutcomePolicyDenied, engine.OutcomeConfirmationRequired, engine.OutcomeOutcomeUnknown, engine.OutcomeTransportError} {
		n := engine.RunResult{Version: 1, OperationID: "operation-1", Outcome: outcome}
		if outcome == engine.OutcomeOutcomeUnknown {
			n.Steps = []engine.StepResult{{Method: "POST", Outcome: outcome}}
		}
		b, _ := json.Marshal(n)
		r := (&Skill{}).DiagnosticResult(context.Background(), nil, string(b), nil)
		if r.Validate() != nil || r.Outcome == diagnostics.OutcomeSucceeded {
			t.Fatalf("%s %+v", outcome, r)
		}
		if outcome == engine.OutcomeOutcomeUnknown && (r.EffectState != diagnostics.EffectStateUnknown || r.DispatchState != diagnostics.Dispatched) {
			t.Fatal(r)
		}
	}
}
