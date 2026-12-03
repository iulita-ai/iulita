package llm

import (
	"context"
	"errors"
	"net"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// DiagnosticHTTPError retains a protocol status at adapters that otherwise
// return a string. It intentionally does not implement HTTPStatusError: adding
// diagnostic evidence must not silently enable new retries or fallback sends.
type DiagnosticHTTPError struct{ Status int }

func (*DiagnosticHTTPError) Error() string { return "model provider rejected the request" }

// DiagnosticResult projects trusted error types only. It never calls Error,
// parses prose, reads response bodies or copies request URLs/credentials.
// LLM usage and possible charges remain owned by the existing attempt ledger.
func DiagnosticResult(err error) diagnostics.Result {
	result := diagnostics.DefaultResult(err)
	result.EffectKind, result.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
	result.DispatchScope = "provider_request"
	if err == nil {
		return result
	}
	var unsent interface{ NoCharge() bool }
	if errors.As(err, &unsent) && unsent.NoCharge() {
		result.DispatchState = diagnostics.NotDispatched
		result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryPolicy, Code: "access_unavailable", Stage: "admission"}
		return result
	}
	var coded interface{ ModelErrorCode() string }
	if errors.As(err, &coded) {
		category := diagnostics.CategoryProvider
		code := coded.ModelErrorCode()
		switch code {
		case "insufficient_balance", "quota_exhausted":
			category = diagnostics.CategoryAccountLimit
		case "authentication_failed":
			category = diagnostics.CategoryAuthentication
		case "model_access_denied", "credential_product_mismatch":
			category = diagnostics.CategoryAuthorization
		case "provider_rate_limited":
			category = diagnostics.CategoryRateLimit
		default:
			code = ""
		}
		if code != "" {
			result.DispatchState = diagnostics.Dispatched
			result.Cause = &diagnostics.Cause{Category: category, Code: code, Stage: "completion", RootCauseKnown: true}
			return result
		}
	}
	status := 0
	var sdk *anthropic.Error
	var protocol *DiagnosticHTTPError
	var httpError HTTPStatusError
	switch {
	case errors.As(err, &sdk) && sdk != nil:
		status = sdk.StatusCode
	case errors.As(err, &protocol) && protocol != nil:
		status = protocol.Status
	case errors.As(err, &httpError):
		status = httpError.StatusCode()
	}
	if status >= 100 && status <= 599 {
		result.DispatchState = diagnostics.Dispatched
		category, code := diagnostics.CategoryProvider, "provider_rejected"
		switch status {
		case 401:
			category, code = diagnostics.CategoryAuthentication, "authentication_failed"
		case 403:
			category, code = diagnostics.CategoryAuthorization, "scope_missing"
		case 404:
			category, code = diagnostics.CategoryProtocol, "resource_not_found"
		case 429:
			category, code = diagnostics.CategoryRateLimit, "provider_rate_limited"
		case 500, 502, 503, 504, 529:
			code = "provider_unavailable"
		}
		result.Cause = &diagnostics.Cause{Category: category, Code: code, Stage: "completion"}
		return result
	}
	switch {
	case errors.Is(err, ErrContextTooLarge):
		result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryValidation, Code: "context_too_large", Stage: "completion"}
	case errors.Is(err, ErrIncompleteResponse):
		result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryProtocol, Code: "incomplete_response", Stage: "completion"}
	default:
		var available *AvailabilityError
		var network net.Error
		if errors.As(err, &available) || errors.As(err, &network) {
			result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryNetwork, Code: "provider_unavailable", Stage: "completion"}
		}
		if errors.Is(err, context.DeadlineExceeded) {
			result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryNetwork, Code: "timeout", Stage: "completion"}
		}
	}
	return result
}
