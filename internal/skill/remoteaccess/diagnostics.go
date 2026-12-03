package remoteaccess

import (
	"context"
	"encoding/json"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	engine "github.com/iulita-ai/iulita/internal/remoteaccess"
)

// RequiredDiagnosticProof declares the verification scope required by this tool.
func (s *Skill) RequiredDiagnosticProof(json.RawMessage) diagnostics.VerificationScope {
	if s.action == "status" {
		return diagnostics.VerifyResourceReadback
	}
	return diagnostics.VerifyAcceptancePredicate
}

// DiagnosticResult projects reviewed native control evidence without retaining private output.
func (s *Skill) DiagnosticResult(_ context.Context, _ json.RawMessage, text string, err error) *diagnostics.Result {
	r := diagnostics.DefaultResult(err)
	if err != nil && text == "" {
		return &r
	}
	if s.action == "status" {
		// Reading control metadata proves only that snapshot was obtained.
		r = diagnostics.Result{Outcome: diagnostics.OutcomeSucceeded, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationVerified, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: "ssh-snapshot-v1", CheckedAt: time.Now().UTC()}
		return &r
	}
	if s.action == "cancel" {
		return &r
	} // cancellation acknowledgement is not proof of a remote stop.
	var executions []engine.Execution
	if json.Unmarshal([]byte(text), &executions) != nil {
		var execution engine.Execution
		if json.Unmarshal([]byte(text), &execution) != nil || execution.ID == "" {
			return &r
		}
		executions = []engine.Execution{execution}
	}
	if len(executions) == 0 {
		return &r
	}
	defer func() {
		// A later hop/step failure cannot erase an earlier command dispatch
		// in the same chain, or authorize replaying the complete chain.
		for index := 0; index < len(executions)-1; index++ {
			prior := &executions[index]
			if prior.ExitCode != nil || prior.State == "unknown_outcome" {
				r.DispatchState, r.EffectKind, r.EffectState = diagnostics.Dispatched, diagnostics.EffectUnknown, diagnostics.EffectStateUnknown
				if r.Outcome == diagnostics.OutcomeFailed {
					r.Outcome = diagnostics.OutcomePartial
				}
				return
			}
		}
	}()
	x := executions[len(executions)-1]
	r.NativeRef = &diagnostics.NativeRef{Kind: "ssh", ID: x.ID}
	r.DispatchScope = "ssh_operation"
	r.EffectKind, r.EffectState = diagnostics.EffectUnknown, diagnostics.EffectStateUnknown
	if x.State == "unknown_outcome" {
		r.Outcome, r.DispatchState = diagnostics.OutcomeUnknown, diagnostics.Dispatched
		r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryUnknown, Code: "outcome_unknown"}
		return &r
	}
	if x.ExitCode != nil {
		r.DispatchState = diagnostics.Dispatched
		// An exit status cannot prove an arbitrary shell command's intended
		// postcondition. Preserve it without inventing health/effect success.
		n := int64(*x.ExitCode)
		if n >= 0 {
			r.Facts = []diagnostics.Fact{{Key: "exit_code", Number: &n, Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"}}
		}
		if *x.ExitCode != 0 {
			r.Outcome = diagnostics.OutcomeFailed
			r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryProvider, Code: "native_failure", Stage: "process"}
		}
		return &r
	}
	category, code := diagnostics.CategoryUnknown, "native_failure"
	known := true
	switch x.ErrorCode {
	case "authentication_rejected":
		category, code = diagnostics.CategoryAuthentication, "authentication_rejected"
		known = false
	case "host_key_mismatch":
		category, code = diagnostics.CategoryProtocol, "host_key_mismatch"
	case "dns_failed":
		category, code = diagnostics.CategoryNetwork, "dns_failed"
	case "connection_refused":
		category, code = diagnostics.CategoryNetwork, "tcp_refused"
	case "connection_timeout":
		category, code = diagnostics.CategoryNetwork, "timeout"
		known = false
	case "invalid_configuration", "invalid_timeout", "route_cycle", "invalid_route":
		category, code = diagnostics.CategoryConfiguration, "not_configured"
	case "credential_denied":
		category, code = diagnostics.CategoryAuthorization, "credential_unavailable"
	case "credential_invalid":
		category, code = diagnostics.CategoryAuthentication, "credential_invalid"
	case "cancelled":
		category, code = diagnostics.CategoryCancellation, "cancelled"
	case "connect_failed", "jump_failed", "handshake_failed":
		category, code, known = diagnostics.CategoryNetwork, "connect_failed", false
	default:
		known = false
	}
	r.Outcome = diagnostics.OutcomeFailed
	// Only the typed connection stages prove that no command was dispatched.
	if x.ErrorStage == "configuration" || x.ErrorStage == "connect" || x.ErrorStage == "jump" || x.ErrorStage == "handshake" {
		r.DispatchState, r.EffectKind, r.EffectState = diagnostics.NotDispatched, diagnostics.EffectNone, diagnostics.EffectStateNone
	}
	r.Cause = &diagnostics.Cause{Category: category, Code: code, Stage: x.ErrorStage, Hop: x.ErrorHop, RootCauseKnown: known}
	return &r
}
