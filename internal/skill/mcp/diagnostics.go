package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/mcpclient"
)

// RequiredDiagnosticProof declares the verification scope required by this tool.
func (s *Skill) RequiredDiagnosticProof(json.RawMessage) diagnostics.VerificationScope {
	switch s.Action {
	case "connections", "setup_link", "search_tools", "describe_tool", "resources", "prompts", "execution_status":
		return diagnostics.VerifyResourceReadback
	case "read_resource", "get_prompt":
		return diagnostics.VerifyProviderAck
	default:
		return diagnostics.VerifyAcceptancePredicate
	}
}

// DiagnosticResult projects reviewed native control evidence without retaining private output.
func (s *Skill) DiagnosticResult(_ context.Context, _ json.RawMessage, text string, err error) *diagnostics.Result {
	r := diagnostics.DefaultResult(err)
	if err != nil {
		var category diagnostics.Category
		var code string
		switch {
		case errors.Is(err, mcpclient.ErrConfirmationExpired):
			category, code = diagnostics.CategoryConfirmation, "confirmation_expired"
		case errors.Is(err, mcpclient.ErrConfirmationRejected):
			category, code = diagnostics.CategoryConfirmation, "confirmation_rejected"
		case errors.Is(err, mcpclient.ErrConfirmationCancelled):
			category, code = diagnostics.CategoryConfirmation, "confirmation_cancelled"
		case errors.Is(err, mcpclient.ErrConfirmationUnavailable):
			category, code = diagnostics.CategoryConfirmation, "confirmation_unavailable"
		case errors.Is(err, mcpclient.ErrApproval):
			category, code = diagnostics.CategoryConfirmation, "confirmation_required"
		case errors.Is(err, mcpclient.ErrDenied):
			category, code = diagnostics.CategoryAuthorization, "policy_denied"
		case errors.Is(err, mcpclient.ErrInvalid):
			category, code = diagnostics.CategoryValidation, "invalid_input"
		case errors.Is(err, mcpclient.ErrUnavailable):
			category, code = diagnostics.CategoryConfiguration, "execution_unavailable"
		default:
			return &r
		}
		r.Cause = &diagnostics.Cause{Category: category, Code: code, RootCauseKnown: true}
		if category == diagnostics.CategoryConfirmation || category == diagnostics.CategoryAuthorization || category == diagnostics.CategoryValidation {
			r.Outcome, r.DispatchState, r.EffectKind, r.EffectState = diagnostics.OutcomeBlocked, diagnostics.NotDispatched, diagnostics.EffectNone, diagnostics.EffectStateNone
		}
		return &r
	}
	switch s.Action {
	case "connections", "setup_link", "search_tools", "describe_tool", "resources", "prompts", "execution_status":
		r = diagnostics.Result{Outcome: diagnostics.OutcomeSucceeded, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationVerified, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: "mcp-control-read-v1", CheckedAt: time.Now().UTC()}
		return &r
	case "call_tool", "read_resource", "get_prompt":
		var x mcpclient.Execution
		if json.Unmarshal([]byte(text), &x) != nil {
			return &r
		}
		if x.ID == "" {
			// The adapter can return its own owner-confirmation card instead of
			// dispatching. Only this fixed envelope establishes pending state.
			var pending struct {
				State  string `json:"state"`
				PlanID string `json:"plan_id"`
			}
			if json.Unmarshal([]byte(text), &pending) == nil && pending.State == "approval_pending" && pending.PlanID != "" {
				r.Outcome, r.DispatchState, r.EffectKind, r.EffectState = diagnostics.OutcomePending, diagnostics.NotDispatched, diagnostics.EffectNone, diagnostics.EffectStateNone
				r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryConfirmation, Code: "confirmation_required", RootCauseKnown: true}
			}
			return &r
		}
		r.NativeRef = &diagnostics.NativeRef{Kind: "mcp", ID: x.ID}
		r.DispatchScope = "mcp_execution"
		if x.SideEffectState == "not_started" {
			r.DispatchState, r.EffectKind, r.EffectState = diagnostics.NotDispatched, diagnostics.EffectNone, diagnostics.EffectStateNone
		} else {
			r.DispatchState = diagnostics.Dispatched
		}
		switch x.State {
		case "succeeded":
			// The remote MCP protocol acknowledges completion; an arbitrary
			// external tool's business postcondition is still unknown.
			r.Outcome = diagnostics.OutcomeUnverified
			r.Verification, r.VerificationScope = diagnostics.VerificationVerified, diagnostics.VerifyProviderAck
			r.VerifierRef, r.CheckedAt = "mcp-protocol-ack-v1", time.Now().UTC()
			if s.Action != "call_tool" {
				r.Outcome, r.EffectKind, r.EffectState = diagnostics.OutcomeSucceeded, diagnostics.EffectNone, diagnostics.EffectStateNone
			}
		case "failed":
			r.Outcome = diagnostics.OutcomeFailed
		case "unknown_outcome":
			r.Outcome = diagnostics.OutcomeUnknown
		case "running":
			r.Outcome = diagnostics.OutcomePending
		case "result_unavailable":
			r.Outcome = diagnostics.OutcomePartial
		}
		if x.ErrorCode != "" {
			category, code := diagnostics.CategoryUnknown, "native_failure"
			switch x.ErrorCode {
			case "connection_failed":
				category, code = diagnostics.CategoryNetwork, "connect_failed"
			case "result_unverified":
				code = "outcome_unknown"
			case "tool_error":
				category, code = diagnostics.CategoryProvider, "provider_rejected"
			case "result_too_large":
				category, code = diagnostics.CategoryLocalResource, "input_too_large"
			case "artifact_quota":
				category, code = diagnostics.CategoryLocalResource, "quota_exhausted"
			}
			r.Cause = &diagnostics.Cause{Category: category, Code: code}
		}
	}
	return &r
}
