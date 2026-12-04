package remoteaccess

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	engine "github.com/iulita-ai/iulita/internal/remoteaccess"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

func TestModelOutputReceiptRequiresCurrentReleasedProjection(t *testing.T) {
	projection := func(text string) map[string]any {
		return map[string]any{"trust": "untrusted_remote_output", "stdout": map[string]any{"text": text}}
	}
	for _, test := range []struct {
		name, status string
		output       any
		want         bool
	}{
		{"released", "released", projection("node Ready"), true},
		{"private", "private", nil, false},
		{"withheld", "not_released", projection("node Ready"), false},
		{"empty", "released", projection(""), false},
		{"whitespace", "released", projection(" \n\t"), false},
		{"untrusted-shape", "released", map[string]any{"stdout": map[string]any{"text": "node Ready"}}, false},
		{"nested-json-not-authority", "private", projection(`{"model_output_status":"released","model_output_available":true}`), false},
	} {
		t.Run(test.name, func(t *testing.T) {
			text, err := json.Marshal(map[string]any{"id": "current-execution", "state": "completed", "exit_code": 0, "model_output_status": test.status, "model_output": test.output})
			if err != nil {
				t.Fatal(err)
			}
			native := New(nil, "exec").DiagnosticResult(context.Background(), nil, string(text), nil)
			if native == nil || native.Validate() != nil || native.NativeRef == nil || native.NativeRef.ID != "current-execution" || native.DispatchState != diagnostics.Dispatched {
				t.Fatalf("projection erased native metadata: %+v", native)
			}
			found := false
			for _, f := range native.Facts {
				if f.Key == "model_output_available" && f.Bool != nil && *f.Bool {
					found = true
				}
			}
			if found != test.want {
				t.Fatalf("output release: got %v want %v", found, test.want)
			}
			if native.Outcome == diagnostics.OutcomeSucceeded || native.Verification == diagnostics.VerificationVerified || native.EffectState != diagnostics.EffectStateUnknown {
				t.Fatalf("output release invented health: %+v", native)
			}
		})
	}
}

func TestModelOutputReceiptCannotUsePriorExecution(t *testing.T) {
	text := `[{"id":"earlier","model_output_status":"released","model_output":{"trust":"untrusted_remote_output","stdout":{"text":"node Ready"}}},{"id":"current","model_output_status":"private"}]`
	if modelOutputAvailable(text, "current") || modelOutputAvailable(text, "earlier") {
		t.Fatal("an earlier projection satisfied the last execution")
	}
}

func TestModelOutputFactNeverUpgradesCommandToHealthProof(t *testing.T) {
	text := `{"id":"current","state":"completed","exit_code":0,"model_output_status":"released","model_output":{"trust":"untrusted_remote_output","stdout":{"text":"node Ready"}}}`
	native := New(nil, "exec").DiagnosticResult(context.Background(), nil, text, nil)
	if native == nil || native.Validate() != nil || native.Verification == diagnostics.VerificationVerified || native.Outcome == diagnostics.OutcomeSucceeded {
		t.Fatalf("command gained health proof: %+v", native)
	}
	found := false
	for _, fact := range native.Facts {
		if fact.Key == "model_output_available" {
			found = true
		}
		if fact.Key == "model_output_available" && (fact.Bool == nil || !*fact.Bool || fact.Visibility != diagnostics.VisibilityOwner || fact.Provenance != "native_control") {
			t.Fatal("invalid output metadata", fact)
		}
		if strings.Contains(fact.Code, "node Ready") {
			t.Fatal("remote payload retained")
		}
	}
	if !found {
		t.Fatal("released projection not captured")
	}
}

func TestModelOutputNativeInvocationPreservesReceiptAndPrivacy(t *testing.T) {
	for _, shared := range []bool{false, true} {
		t.Run(map[bool]string{false: "private", true: "released"}[shared], func(t *testing.T) {
			svc, native, ctx, input, transport := fixture(t, "exec")
			ctx = skill.WithTurnTaint(ctx)
			var request engine.ExecuteRequest
			if err := json.Unmarshal(input, &request); err != nil {
				t.Fatal(err)
			}
			request.ModelOutput = shared
			input, _ = json.Marshal(request)
			if shared {
				enableModelGrant(t, svc)
				ctx = interact.WithConfirmer(ctx, &modelAnalysisConfirmer{approved: true})
			} else {
				ctx = interact.WithConfirmer(ctx, &confirmer{actor: "owner"})
			}
			transport.run = func(context.Context) (engine.TransportResult, error) {
				code := 0
				return engine.TransportResult{Dispatched: true, ExitCode: &code, Stdout: []byte("node-output-canary Ready")}, nil
			}
			result, err := skill.Invoke(ctx, native, input)
			if err != nil || transport.calls.Load() != 1 || result.Diagnostic == nil || result.Diagnostic.NativeRef == nil || result.Diagnostic.NativeRef.Kind != "ssh" || result.Diagnostic.DispatchState != diagnostics.Dispatched || result.Diagnostic.Verification == diagnostics.VerificationVerified || result.Diagnostic.Outcome == diagnostics.OutcomeSucceeded {
				t.Fatalf("native receipt lost or upgraded: result=%+v err=%v", result.Diagnostic, err)
			}
			found := false
			for _, fact := range result.Diagnostic.Facts {
				if fact.Key == "model_output_available" && fact.Bool != nil && *fact.Bool {
					found = true
				}
			}
			if found != shared {
				t.Fatal("private output became available or released output was lost")
			}
			encoded, _ := json.Marshal(result.Diagnostic)
			if strings.Contains(string(encoded), "node-output-canary") {
				t.Fatal("diagnostic retained remote content")
			}
		})
	}
}
