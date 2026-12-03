package geolocation

import (
	"context"
	"encoding/json"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
)

type diagnosticKey struct{}
type diagnosticCapture struct{ result *diagnostics.Result }

// RequiredDiagnosticProof declares the verification scope required by this tool.
func (s *Skill) RequiredDiagnosticProof(json.RawMessage) diagnostics.VerificationScope {
	return diagnostics.VerifyResourceReadback
}

// ExecuteResult preserves native execution evidence alongside the existing response.
func (s *Skill) ExecuteResult(ctx context.Context, raw json.RawMessage) (skill.Result, error) {
	capture := &diagnosticCapture{}
	text, err := s.Execute(context.WithValue(ctx, diagnosticKey{}, capture), raw)
	if capture.result == nil {
		r := diagnostics.DefaultResult(err)
		r.EffectKind, r.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
		capture.result = &r
	}
	return skill.Result{Text: text, Diagnostic: capture.result}, err
}
func geolocationDiagnostic(ctx context.Context, outcome string) {
	capture, ok := ctx.Value(diagnosticKey{}).(*diagnosticCapture)
	if !ok || capture == nil {
		return
	}
	r := diagnostics.DefaultResult(nil)
	r.EffectKind, r.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
	if outcome == "ok" {
		r.Outcome, r.DispatchState = diagnostics.OutcomeSucceeded, diagnostics.Dispatched
		r.Verification, r.VerificationScope = diagnostics.VerificationVerified, diagnostics.VerifyResourceReadback
		r.VerifierRef, r.CheckedAt = "geolocation-response-v1", time.Now().UTC()
	} else {
		r.Outcome = diagnostics.OutcomeFailed
		r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryProvider, Code: "provider_rejected"}
		switch outcome {
		case "disabled":
			r.Outcome, r.DispatchState = diagnostics.OutcomeBlocked, diagnostics.NotDispatched
			r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryConfiguration, Code: "not_configured"}
		case "invalid":
			r.DispatchState = diagnostics.NotDispatched
			r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryValidation, Code: "invalid_input"}
		case "throttled":
			r.Outcome, r.DispatchState = diagnostics.OutcomeBlocked, diagnostics.NotDispatched
			r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryRateLimit, Code: "native_failure"}
		}
	}
	capture.result = &r
}
