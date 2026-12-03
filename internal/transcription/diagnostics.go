package transcription

import (
	"errors"
	"net"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

type responseError struct {
	status int
	cause  error
}

func (e *responseError) Error() string { return e.cause.Error() }
func (e *responseError) Unwrap() error { return e.cause }

// DiagnosticResult projects only typed status and cancellation/network evidence.
// Audio, model/endpoint labels, response bodies and raw errors are never copied.
func DiagnosticResult(err error) diagnostics.Result {
	result := diagnostics.DefaultResult(err)
	result.EffectKind, result.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
	result.DispatchScope = "transcription_request"
	var response *responseError
	if errors.As(err, &response) && response != nil {
		result.DispatchState = diagnostics.Dispatched
		category, code := diagnostics.CategoryProvider, "provider_rejected"
		switch response.status {
		case 401:
			category, code = diagnostics.CategoryAuthentication, "authentication_failed"
		case 403:
			category, code = diagnostics.CategoryAuthorization, "scope_missing"
		case 413:
			category, code = diagnostics.CategoryValidation, "input_too_large"
		case 429:
			category, code = diagnostics.CategoryRateLimit, "provider_rate_limited"
		case 500, 502, 503, 504:
			code = "provider_unavailable"
		}
		result.Cause = &diagnostics.Cause{Category: category, Code: code, Stage: "transcription"}
		return result
	}
	var network net.Error
	if errors.As(err, &network) {
		result.Cause = &diagnostics.Cause{Category: diagnostics.CategoryNetwork, Code: "provider_unavailable", Stage: "transcription"}
	}
	return result
}
