package remoteaccess

import (
	"context"
	"encoding/json"
	"strings"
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
	if rejected, typed := sshAdmissionResult(err); typed && text == "" {
		return &rejected
	}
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
	// executionResult shadows Execution.ModelOutput's bool with an optional
	// projection object. Ignore that field while reading native metadata.
	type executionEnvelope struct {
		engine.Execution
		ModelOutput json.RawMessage `json:"model_output"`
	}
	var envelopes []executionEnvelope
	if json.Unmarshal([]byte(text), &envelopes) != nil {
		var execution executionEnvelope
		if json.Unmarshal([]byte(text), &execution) != nil || execution.ID == "" {
			return &r
		}
		envelopes = []executionEnvelope{execution}
	}
	if len(envelopes) == 0 {
		return &r
	}
	executions := make([]engine.Execution, len(envelopes))
	for index := range envelopes {
		executions[index] = envelopes[index].Execution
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
	if modelOutputAvailable(text, x.ID) {
		available := true
		r.Facts = append(r.Facts, diagnostics.Fact{Key: "model_output_available", Bool: &available, Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"})
	}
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
			r.Facts = append(r.Facts, diagnostics.Fact{Key: "exit_code", Number: &n, Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"})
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

// modelOutputAvailable reads only this registered skill's own executionResult
// envelope. Remote text stays inside the projection and cannot set its outer
// release status or execution identity. This proves usable output was released,
// never command success, cluster health or the truth of remote text.
func modelOutputAvailable(text, executionID string) bool {
	if executionID == "" {
		return false
	}
	type releasedExecution struct {
		ID                string           `json:"id"`
		ModelOutputStatus string           `json:"model_output_status"`
		ModelOutput       *modelProjection `json:"model_output"`
	}
	var records []releasedExecution
	if json.Unmarshal([]byte(text), &records) != nil {
		var single releasedExecution
		if json.Unmarshal([]byte(text), &single) != nil {
			return false
		}
		records = []releasedExecution{single}
	}
	if len(records) == 0 {
		return false
	}
	last := records[len(records)-1]
	if last.ID != executionID || last.ModelOutputStatus != "released" || last.ModelOutput == nil || last.ModelOutput.Trust != "untrusted_remote_output" {
		return false
	}
	return strings.TrimSpace(last.ModelOutput.Stdout.Text) != "" || strings.TrimSpace(last.ModelOutput.Stderr.Text) != ""
}

// sshAdmissionResult accepts typed native evidence only. A missing execution ID
// or a legacy ErrDenied alone can never establish that dispatch did not occur.
func sshAdmissionResult(err error) (diagnostics.Result, bool) {
	reason, ok := engine.AdmissionReasonOf(err)
	if !ok {
		return diagnostics.Result{}, false
	}
	category, stage, next := diagnostics.CategoryConfiguration, "admission", "check_settings"
	switch reason {
	case engine.AdmissionRequestInvalid:
		category, stage = diagnostics.CategoryValidation, "validation"
	case engine.AdmissionAccessUnavailable, engine.AdmissionGrantDenied:
		category, stage, next = diagnostics.CategoryAuthorization, "authorization", "check_permissions"
	case engine.AdmissionModelOutputDenied:
		category, stage, next = diagnostics.CategoryPolicy, "authorization", "check_permissions"
	case engine.AdmissionIdentityUnavailable, engine.AdmissionAuthMaterialUnavailable, engine.AdmissionVaultUnavailable:
		stage, next = "credentials", "check_credentials"
	case engine.AdmissionIntentStorageUnavailable, engine.AdmissionConcurrencyLimit, engine.AdmissionExecutionQuota:
		category, stage = diagnostics.CategoryLocalResource, "admission"
	case engine.AdmissionPlanChanged, engine.AdmissionConfirmationUnavailable, engine.AdmissionConfirmationExpired:
		category, stage, next = diagnostics.CategoryConfirmation, "confirmation", "await_confirmation"
	}
	return diagnostics.Result{Outcome: diagnostics.OutcomeBlocked, DispatchState: diagnostics.NotDispatched, DispatchScope: "ssh_operation", EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationNotApplicable, Cause: &diagnostics.Cause{Category: category, Code: string(reason), Stage: stage, RootCauseKnown: true}, NextActions: []diagnostics.NextAction{{ID: next}}}, true
}

func sshAdmissionWithPrior(err error, prior []engine.Execution) (diagnostics.Result, bool) {
	rejected, typed := sshAdmissionResult(err)
	if !typed || len(prior) == 0 {
		return rejected, typed
	}
	rejected.Outcome = diagnostics.OutcomePartial
	rejected.DispatchState = diagnostics.DispatchUnknown
	rejected.EffectKind, rejected.EffectState = diagnostics.EffectUnknown, diagnostics.EffectStateUnknown
	for i := range prior {
		if prior[i].ExitCode != nil || prior[i].State == "unknown_outcome" {
			rejected.DispatchState = diagnostics.Dispatched
		}
	}
	return rejected, true
}
