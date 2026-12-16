package diagnostics

import (
	"context"
	"errors"
	"regexp"
	"time"
)

var opaquePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.:\-]{0,255}$`)
var codePattern = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,63}$`)

func opaqueID(value string) bool { return opaquePattern.MatchString(value) }

// Valid reports whether a scope has the structural requirements for private diagnostics.
func (s Scope) Valid() bool {
	return s.Private && opaqueID(s.OwnerID) && opaqueID(s.CallerID) && opaqueID(s.ConversationID) && (s.ResourceID == "" || opaqueID(s.ResourceID)) && (s.Domain == DomainPersonal || s.Domain == DomainMobile || s.Domain == DomainSecretary)
}

var families = map[Family]bool{FamilyLegacy: true, FamilyRequest: true, FamilyQueue: true, FamilyLLM: true, FamilySSH: true, FamilyHTTP: true, FamilyMCP: true, FamilyGoogle: true, FamilySlack: true, FamilyCraft: true, FamilyTasks: true, FamilyScheduler: true, FamilyStorage: true, FamilyWeather: true, FamilyMedia: true, FamilyDelivery: true, FamilyLocal: true, FamilyAgent: true, FamilySecretary: true, FamilyDiagnostic: true}
var categories = map[Category]bool{CategoryValidation: true, CategoryConfiguration: true, CategoryPolicy: true, CategoryConfirmation: true, CategoryAuthentication: true, CategoryAuthorization: true, CategoryNetwork: true, CategoryProtocol: true, CategoryProvider: true, CategoryRateLimit: true, CategoryAccountLimit: true, CategoryLocalResource: true, CategoryInternal: true, CategoryCancellation: true, CategoryUnknown: true}
var causeCodes = map[string]bool{}

func init() {
	for _, code := range []string{CodeWebSearchFailed, CodeWebFetchFailed, "ssh_tool_not_invoked", "ssh_request_invalid", "ssh_access_unavailable", "ssh_service_unavailable", "ssh_route_unavailable", "ssh_grant_denied", "ssh_model_output_denied", "ssh_identity_unavailable", "ssh_credential_unavailable", "ssh_vault_unavailable", "ssh_executor_unavailable", "ssh_intent_storage_unavailable", "ssh_concurrency_limit", "ssh_execution_quota", "ssh_plan_changed", "unknown_error", "request_failed", "access_unavailable", "invalid_request", "invalid_input", "unknown_timezone", "not_configured", "unsupported_diagnostic", "dns_failed", "tcp_refused", "connect_failed", "tls_validation_failed", "host_key_mismatch", "authentication_rejected", "authentication_failed", "worker_unavailable", "handshake_failed", "confirmation_required", "confirmation_expired", "confirmation_rejected", "confirmation_cancelled", "confirmation_unavailable", "scope_missing", "model_access_denied", "insufficient_balance", "quota_exhausted", "provider_rate_limited", "credential_product_mismatch", "provider_unavailable", "provider_rejected", "storage_busy", "storage_unavailable", "storage_full", "delivery_unconfirmed", "outcome_unknown", "history_incomplete", "context_too_large", "incomplete_response", "timeout", "cancelled", "resource_not_found", "unsupported_format", "input_too_large", "output_truncated", "queue_full", "execution_unavailable", "policy_denied", "credential_unavailable", "credential_invalid", "worker_outcome_unknown", "internal_error", "native_failure"} {
		causeCodes[code] = true
	}
}

// DefaultResult preserves invocation failure without inventing semantic success or effect knowledge.
func DefaultResult(err error) Result {
	r := Result{Outcome: OutcomeUnverified, DispatchState: DispatchUnknown, EffectKind: EffectUnknown, EffectState: EffectStateUnknown, Verification: VerificationUnverified}
	if err != nil {
		r.Outcome = OutcomeFailed
		r.Cause = &Cause{Category: CategoryUnknown, Code: "unknown_error"}
		if errors.Is(err, context.Canceled) {
			r.Outcome = OutcomeCancelled
			r.Cause = &Cause{Category: CategoryCancellation, Code: "cancelled"}
		}
		if errors.Is(err, context.DeadlineExceeded) {
			r.Cause = &Cause{Category: CategoryNetwork, Code: "timeout"}
		}
	}
	return r
}

// Normalize fails conservatively. Raw error text and unrecognized upstream
// codes are never retained as a fallback.
func Normalize(result Result) Result {
	if result.Validate() != nil {
		return DefaultResult(nil)
	}
	return result.Clone()
}

// Clone copies all mutable result fields so callers cannot change retained evidence.
func (result Result) Clone() Result {
	cloned := result
	cloned.Facts = append([]Fact(nil), result.Facts...)
	for i := range cloned.Facts {
		if result.Facts[i].Number != nil {
			n := *result.Facts[i].Number
			cloned.Facts[i].Number = &n
		}
		if result.Facts[i].Bool != nil {
			b := *result.Facts[i].Bool
			cloned.Facts[i].Bool = &b
		}
	}
	cloned.CauseEvidence = append([]Evidence(nil), result.CauseEvidence...)
	cloned.NextActions = append([]NextAction(nil), result.NextActions...)
	if result.Cause != nil {
		c := *result.Cause
		cloned.Cause = &c
	}
	if result.NativeRef != nil {
		r := *result.NativeRef
		cloned.NativeRef = &r
	}
	return cloned
}

// Validate checks the closed contract and rejects contradictory or unreviewed fields.
func (r Result) Validate() error {
	switch r.Outcome {
	case OutcomePending, OutcomeSucceeded, OutcomeFailed, OutcomePartial, OutcomeBlocked, OutcomeCancelled, OutcomeUnknown, OutcomeUnverified:
	default:
		return ErrInvalid
	}
	switch r.DispatchState {
	case NotDispatched, Dispatched, DispatchUnknown:
	default:
		return ErrInvalid
	}
	switch r.EffectKind {
	case EffectNone, EffectLocalWrite, EffectRemoteWrite, EffectMixed, EffectUnknown:
	default:
		return ErrInvalid
	}
	switch r.EffectState {
	case EffectStateNone, EffectConfirmed, EffectPartial, EffectStateUnknown:
	default:
		return ErrInvalid
	}
	switch r.Verification {
	case VerificationNotApplicable, VerificationUnverified, VerificationVerified, VerificationFailed:
	default:
		return ErrInvalid
	}
	if r.DispatchScope != "" && !codePattern.MatchString(r.DispatchScope) {
		return ErrInvalid
	}
	if r.VerificationScope != "" && !validVerificationScope(r.VerificationScope) {
		return ErrInvalid
	}
	if r.VerifierRef != "" && !codePattern.MatchString(r.VerifierRef) {
		return ErrInvalid
	}
	if r.Verification == VerificationVerified && (r.VerifierRef == "" || r.CheckedAt.IsZero() || r.VerificationScope == "") {
		return ErrInvalid
	}
	if r.Outcome == OutcomeSucceeded && r.Verification != VerificationVerified {
		return ErrInvalid
	}
	if r.EffectState == EffectConfirmed && (r.EffectKind == EffectNone || r.DispatchState == NotDispatched) {
		return ErrInvalid
	}
	if r.DispatchState == NotDispatched && r.EffectState != EffectStateNone {
		return ErrInvalid
	}
	if r.EffectState == EffectStateUnknown && r.Verification == VerificationVerified && r.VerificationScope != VerifyProtocolResponse && r.VerificationScope != VerifyProviderAck {
		return ErrInvalid
	}
	if r.Cause != nil && (!categories[r.Cause.Category] || !causeCodes[r.Cause.Code] || r.Cause.Hop < 0 || r.Cause.Hop > 8 || (r.Cause.Stage != "" && !codePattern.MatchString(r.Cause.Stage))) {
		return ErrInvalid
	}
	if len(r.Facts) > MaxFacts || len(r.CauseEvidence) > MaxEvidence || len(r.NextActions) > 8 {
		return ErrInvalid
	}
	for _, f := range r.Facts {
		if !validFact(f) {
			return ErrInvalid
		}
	}
	for _, e := range r.CauseEvidence {
		if !opaqueID(e.Ref) || !categories[e.Category] || !families[e.Source] || !codePattern.MatchString(e.Revision) || e.ObservedAt.IsZero() || !validVisibility(e.Visibility) || !validProvenance(e.Provenance) {
			return ErrInvalid
		}
	}
	for _, a := range r.NextActions {
		if !allowedAction(a.ID) || (a.ResourceRef != "" && !opaqueID(a.ResourceRef)) {
			return ErrInvalid
		}
	}
	if r.NativeRef != nil && (!allowedNativeKind(r.NativeRef.Kind) || !opaqueID(r.NativeRef.ID)) {
		return ErrInvalid
	}
	if r.UsageAttemptRef != "" && !opaqueID(r.UsageAttemptRef) {
		return ErrInvalid
	}
	return nil
}

func validVerificationScope(scope VerificationScope) bool {
	switch scope {
	case VerifyProtocolResponse, VerifyProviderAck, VerifyResourceReadback, VerifyChannelDelivery, VerifyAcceptancePredicate:
		return true
	}
	return false
}
func validVisibility(v Visibility) bool { return v == VisibilityOwner || v == VisibilityPrivate }
func validProvenance(v string) bool {
	switch v {
	case "runtime", "native_control", "provider_control", "private_output":
		return true
	}
	return false
}
func allowedNativeKind(v string) bool {
	switch v {
	case "ssh", "mcp", "http", "task", "job", "delivery", "llm", "translation", "artifact", "storage", "secretary", "diagnostic_plan":
		return true
	}
	return false
}
func allowedAction(v string) bool {
	switch v {
	case "inspect_operation", "check_settings", "check_balance", "check_credentials", "check_permissions", "await_confirmation", "reconcile", "retry_safe_read", "contact_owner":
		return true
	}
	return false
}

func validFact(f Fact) bool {
	if !validVisibility(f.Visibility) || !validProvenance(f.Provenance) {
		return false
	}
	count := 0
	if f.Number != nil {
		count++
	}
	if f.Bool != nil {
		count++
	}
	if f.Code != "" {
		count++
	}
	if count != 1 {
		return false
	}
	if f.Provenance == "private_output" && f.Visibility != VisibilityPrivate {
		return false
	}
	if _, ok := webSearchProviderNames[f.Key]; ok {
		return f.Provenance == "native_control" && f.Visibility == VisibilityOwner && (f.Number != nil && *f.Number >= 100 && *f.Number <= 599 ||
			f.Code == "timeout" || f.Code == "network" || f.Code == "bad_response" || f.Code == "unknown")
	}
	switch f.Key {
	case "http_status":
		return f.Number != nil && *f.Number >= 100 && *f.Number <= 599
	case "hop":
		return f.Number != nil && *f.Number >= 0 && *f.Number <= 8
	case "duration_ms", "retry_after_ms", "bytes", "exit_code", "attempts":
		return f.Number != nil && *f.Number >= 0 && *f.Number <= 1_000_000_000
	case "credential_configured", "scope_granted", "response_complete", "result_truncated", "command_started", "delivery_acknowledged", "tool_enabled", "tool_available", "model_output_available":
		return f.Bool != nil
	case "provider":
		return f.Code == "zai" || f.Code == "deepseek" || f.Code == "claude" || f.Code == "openai" || f.Code == "ollama"
	case "result_state":
		switch f.Code {
		case "completed", "failed", "unknown", "pending", "blocked", "cancelled", "partial":
			return true
		}
	}
	return false
}

// Confirmed reports whether the result proves exactly the requested verification scope.
func (r Result) Confirmed(scope VerificationScope) bool {
	return r.Validate() == nil && r.Outcome == OutcomeSucceeded && r.Verification == VerificationVerified && r.VerificationScope == scope && (r.EffectState != EffectStateUnknown || scope == VerifyProtocolResponse || scope == VerifyProviderAck)
}

// OwnerProjection does not inherit permission to expose facts derived from
// private originals. Their native routes retain separate sharing consent.
func OwnerProjection(result Result) Result {
	r := Normalize(result)
	privateCause := false
	facts := r.Facts[:0]
	for _, fact := range r.Facts {
		if fact.Visibility == VisibilityOwner && fact.Provenance != "private_output" {
			facts = append(facts, fact)
		} else {
			privateCause = true
		}
	}
	r.Facts = facts
	evidence := r.CauseEvidence[:0]
	for _, item := range r.CauseEvidence {
		if item.Visibility == VisibilityOwner && item.Provenance != "private_output" {
			evidence = append(evidence, item)
		} else {
			privateCause = true
		}
	}
	r.CauseEvidence = evidence
	if privateCause {
		r.Cause = nil
		r.NextActions = nil
		r.Verification = VerificationUnverified
		r.VerificationScope = ""
		r.VerifierRef = ""
		r.CheckedAt = time.Time{}
		if r.Outcome == OutcomeSucceeded {
			r.Outcome = OutcomeUnverified
		}
		if r.EffectKind != EffectNone {
			r.EffectState = EffectStateUnknown
		}
	}
	return r
}

// FamilyForTool handles only host-reviewed tool names. External names fall
// back to legacy instead of borrowing a trusted classifier by prefix alone.
func FamilyForTool(name string) Family {
	switch name {
	case "mcp_connections", "mcp_setup_link", "mcp_connection_draft", "mcp_connection_action", "mcp_search_tools", "mcp_describe_tool", "mcp_call_tool", "mcp_resources", "mcp_read_resource", "mcp_prompts", "mcp_get_prompt", "mcp_execution_status", "mcp_cancel":
		return FamilyMCP
	case "remote_exec", "remote_chain", "remote_status", "remote_cancel", "remote_files", "remote_background", "remote_runbook":
		return FamilySSH
	case "http_request", "http_attachment":
		return FamilyHTTP
	case "translate":
		return FamilyLLM
	case "calendar", "google_auth", "google_calendar", "google_contacts", "google_mail", "google_tasks":
		return FamilyGoogle
	case "slack_search", "slack_post":
		return FamilySlack
	case "craft_read", "craft_search", "craft_tasks", "craft_write":
		return FamilyCraft
	case "tasks":
		return FamilyTasks
	case "schedule", "reminders":
		return FamilyScheduler
	case "remember", "recall", "forget", "session_search", "directives", "list_insights", "dismiss_insight", "promote_insight":
		return FamilyStorage
	case "weather", "exchange_rate", "geolocation", "share_location":
		return FamilyWeather
	case "pdf_read", "file_summarize":
		return FamilyMedia
	case "delegate", "orchestrate":
		return FamilyAgent
	case "datetime", "skills", "ask_user", "set_language", "token_stats", "shell_exec", "websearch", "webfetch":
		return FamilyLocal
	case "diagnose", "diagnostic_plan":
		return FamilyDiagnostic
	}
	return FamilyLegacy
}
