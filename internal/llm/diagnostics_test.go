package llm

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/anthropics/anthropic-sdk-go"
	"github.com/iulita-ai/iulita/internal/diagnostics"
)

type diagnosticErrorFixture struct {
	code   string
	status int
}

func (diagnosticErrorFixture) Error() string            { panic("raw provider text must not be read") }
func (e diagnosticErrorFixture) ModelErrorCode() string { return e.code }
func (e diagnosticErrorFixture) StatusCode() int        { return e.status }

func TestDiagnosticResultClassifiesTrustedCodesWithoutErrorText(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code string
	}{
		{diagnosticErrorFixture{code: "insufficient_balance", status: 429}, "insufficient_balance"},
		{diagnosticErrorFixture{code: "model_access_denied", status: 403}, "model_access_denied"},
		{diagnosticErrorFixture{code: "private-untrusted-code", status: 429}, "provider_rate_limited"},
		{&anthropic.Error{StatusCode: 401}, "authentication_failed"},
		{&anthropic.Error{StatusCode: 403}, "scope_missing"},
		{&DiagnosticHTTPError{Status: 404}, "resource_not_found"},
		{&DiagnosticHTTPError{Status: 503}, "provider_unavailable"},
		{context.DeadlineExceeded, "timeout"},
		{ErrIncompleteResponse, "incomplete_response"},
	} {
		result := DiagnosticResult(tc.err)
		if result.Validate() != nil || result.Cause == nil || result.Cause.Code != tc.code {
			t.Fatalf("unexpected category: %+v", result)
		}
		b, _ := json.Marshal(result)
		if strings.Contains(string(b), "private-untrusted-code") {
			t.Fatal("raw provider code leaked")
		}
	}
}

func TestDiagnosticResultUnsentAndUnknownRemainConservative(t *testing.T) {
	result := DiagnosticResult(&UnsentRequestError{Cause: errors.New("private credential detail")})
	if result.DispatchState != diagnostics.NotDispatched || result.EffectState != diagnostics.EffectStateNone || result.Validate() != nil {
		t.Fatalf("local rejection became a sent request: %+v", result)
	}
	unknown := DiagnosticResult(errors.New("HTTP 401 insufficient_balance private payload"))
	if unknown.Cause == nil || unknown.Cause.Code != "unknown_error" || unknown.DispatchState != diagnostics.DispatchUnknown {
		t.Fatal("plain error text was interpreted as provider evidence")
	}
	if isRetryable(&DiagnosticHTTPError{Status: 429}) {
		t.Fatal("diagnostic metadata enabled a new upstream retry")
	}
}

func TestToolResultDiagnosticCarrierNeverSerializes(t *testing.T) {
	result := DiagnosticResult(errors.New("failure"))
	encoded, err := json.Marshal(ToolResult{ToolCallID: "call", Content: "visible", Diagnostic: &result, Observation: &diagnostics.Observation{Scope: diagnostics.Scope{OwnerID: "private-owner"}}})
	if err != nil || strings.Contains(string(encoded), "private-owner") || strings.Contains(string(encoded), "Diagnostic") || strings.Contains(string(encoded), "unknown_error") {
		t.Fatalf("host-only metadata reached model JSON: %s %v", encoded, err)
	}
}
