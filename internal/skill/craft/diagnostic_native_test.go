package craft

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
)

func TestNativeCraftMalformedOrRejectedResponseNeverConfirmsWrite(t *testing.T) {
	for _, fixture := range []struct {
		body   string
		status int
		want   diagnostics.Outcome
	}{
		{`{}`, 200, diagnostics.OutcomeUnknown},
		{`{"items":[{"id":""}]}`, 200, diagnostics.OutcomeUnknown},
		{`{"error":"private-token https://private.test/secret"}`, 200, diagnostics.OutcomeFailed},
		{`{"error":"private-token"}`, 401, diagnostics.OutcomeFailed},
	} {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(fixture.status)
			_, _ = w.Write([]byte(fixture.body))
		}))
		result, _ := skill.Invoke(context.Background(), NewWrite(NewClient(server.URL, "private-token", server.Client())), json.RawMessage(`{"title":"private title","content":"private content"}`))
		server.Close()
		if result.Diagnostic == nil || result.Diagnostic.Outcome != fixture.want || result.Diagnostic.Confirmed(diagnostics.VerifyProviderAck) {
			t.Fatalf("unexpected result: %+v", result.Diagnostic)
		}
		encoded, _ := json.Marshal(result.Observation)
		for _, secret := range []string{"private-token", "private.test", "private title", "private content"} {
			if strings.Contains(string(encoded), secret) {
				t.Fatalf("raw field leaked: %s", encoded)
			}
		}
	}
}

func TestNativeCraftAppendScopeStopsAtProtocolAck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(200) }))
	defer server.Close()
	result, err := skill.Invoke(context.Background(), NewWrite(NewClient(server.URL, "private-token", server.Client())), json.RawMessage(`{"document_id":"private-id","content":"private content"}`))
	if err != nil || !result.Diagnostic.Confirmed(diagnostics.VerifyProtocolResponse) || result.Diagnostic.Confirmed(diagnostics.VerifyProviderAck) || result.Diagnostic.EffectState != diagnostics.EffectStateUnknown {
		t.Fatalf("protocol ack became resource change: %+v %v", result.Diagnostic, err)
	}
}
