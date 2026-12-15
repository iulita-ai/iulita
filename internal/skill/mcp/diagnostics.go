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
func (s *Skill) DiagnosticResult(_ context.Context, input json.RawMessage, text string, err error) *diagnostics.Result {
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
	case "connection_draft", "connection_action":
		r = connectionResult(s.Action, input, text)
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

// Create and Action return the locally committed connection. Its state can
// prove a settings change, never the effects of a remote tool invocation.
func connectionResult(tool string, input json.RawMessage, text string) diagnostics.Result {
	unknown := diagnostics.DefaultResult(nil)
	var c mcpclient.Connection
	if json.Unmarshal([]byte(text), &c) != nil || c.ID == "" || c.Revision < 1 {
		return unknown
	}
	saved := diagnostics.Success(diagnostics.VerifyAcceptancePredicate, "mcp-connection-state-v1", time.Now())
	saved.EffectKind, saved.EffectState = diagnostics.EffectLocalWrite, diagnostics.EffectConfirmed
	if tool == "connection_draft" {
		if c.Desired != "draft" || c.Health != "stopped" || c.ErrorCode != "" || !c.CheckedAt.IsZero() {
			return unknown
		}
		return saved
	}
	var in struct {
		ID     string `json:"connection_id"`
		Action string `json:"action"`
	}
	if json.Unmarshal(input, &in) != nil || in.ID != c.ID {
		return unknown
	}
	switch in.Action {
	case "disconnect":
		// A previous discovery error can remain after a successful stop.
		if c.Desired == "disabled" && c.Health == "stopped" {
			return saved
		}
		return unknown
	case "connect", "reconnect":
		if c.Desired != "enabled" {
			return unknown
		}
	case "check", "refresh_catalog":
		// A probe does not change the desired state.
	default:
		return unknown
	}
	if c.CheckedAt.IsZero() {
		return unknown
	}
	if c.Health == "ready" && c.ErrorCode == "" {
		return saved
	}
	if c.Health == "degraded" && (c.ErrorCode == "discovery_failed" || c.ErrorCode == "auth_required") {
		cause := &diagnostics.Cause{Category: diagnostics.CategoryProtocol, Code: "native_failure", Stage: "discovery"}
		if c.ErrorCode == "auth_required" {
			cause.Category, cause.Code = diagnostics.CategoryAuthentication, "authentication_rejected"
		}
		// Action persisted the failure even though it returned no Go error.
		return diagnostics.Result{
			Outcome: diagnostics.OutcomeFailed, DispatchState: diagnostics.Dispatched,
			EffectKind: diagnostics.EffectLocalWrite, EffectState: diagnostics.EffectConfirmed,
			Verification: diagnostics.VerificationFailed,
			Cause:        cause,
		}
	}
	return unknown
}
