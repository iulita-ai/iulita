package transcription

import (
	"errors"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

type privateDiagnosticError struct{}

func (privateDiagnosticError) Error() string {
	panic("diagnostic classifier must not inspect provider prose")
}

func TestTranscriptionDiagnosticClassificationUsesTypedStatus(t *testing.T) {
	for status, code := range map[int]string{401: "authentication_failed", 403: "scope_missing", 413: "input_too_large", 429: "provider_rate_limited", 503: "provider_unavailable"} {
		result := DiagnosticResult(&responseError{status: status, cause: privateDiagnosticError{}})
		if result.Validate() != nil || result.Cause == nil || result.Cause.Code != code || result.Outcome != diagnostics.OutcomeFailed {
			t.Fatal("typed ASR cause unavailable", status)
		}
	}
	result := DiagnosticResult(errors.New("API key / audio / private provider payload"))
	if result.Cause == nil || result.Cause.Code != "unknown_error" {
		t.Fatal("untyped prose became diagnostic evidence")
	}
}
