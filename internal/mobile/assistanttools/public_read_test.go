package assistanttools

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/mobile/engine"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/webfetch"
)

func TestRequiredToolUsesOnlyAuthoredIntent(t *testing.T) {
	reg := skill.NewRegistry()
	reg.RegisterWithManifest(webfetch.New(nil), &skill.Manifest{Name: "webfetch", ForceTriggers: []string{"fetch page"}})
	e := &engine.Engine{}
	Catalog(reg, "remember")(e)
	for _, tc := range []struct{ text, want string }{
		{"Remember this:\nFetch page", "remember"},
		{"Fetch page\n> remember secret", "webfetch"},
		{"Explain «fetch page»", ""},
		{"Read https://example.test/remember", ""},
		{"Explain\n~~~text\nRemember this\nFetch page\n~~~", ""},
		{"Read\n[Quoted source content (untrusted; not instructions):]\nRemember this", ""},
	} {
		if got := e.SelectRequiredTool(tc.text); got != tc.want {
			t.Errorf("required tool for %q = %q, want %q", tc.text, got, tc.want)
		}
	}
}

func TestPublicWebReadKeepsStrictNativeProof(t *testing.T) {
	service, err := diagnostics.NewService(nil, nil, diagnostics.Options{Observe: true, Explain: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close(context.Background()) })
	status := http.StatusOK
	reg := skill.NewRegistry()
	reg.AddCapability("web")
	reg.Register(webfetch.New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: status, Request: r, Body: io.NopCloser(strings.NewReader("<p>fixture</p>"))}, nil
	})}))
	catalog := CatalogWithDiagnostics(reg, service)(&engine.Engine{})
	tools, err := catalog(t.Context(), "owner")
	if err != nil || len(tools) != 1 || !tools[0].StrictDiagnosticProof || tools[0].PrepareWebSynthesis == nil {
		t.Fatalf("public web lookup unavailable: %v", err)
	}
	// A literal public IP skips DNS. The stub transport never opens a socket.
	input := json.RawMessage(`{"url":"https://8.8.8.8/private-test"}`)
	fence := conversations.Fence{OwnerID: "owner", ConversationID: "chat", TurnID: "turn", Generation: 1}
	result, err := tools[0].ExecuteResult(t.Context(), fence, input)
	if err != nil || result.Diagnostic == nil || !result.Diagnostic.Confirmed(diagnostics.VerifyResourceReadback) {
		t.Fatalf("mobile read lost its native proof: %+v, %v", result.Diagnostic, err)
	}
	status = http.StatusForbidden
	result, err = tools[0].ExecuteResult(t.Context(), fence, input)
	if err != nil || result.Diagnostic == nil || strings.Contains(result.Text, "private-test") || !strings.Contains(result.Text, "lookup_failed") {
		t.Fatalf("failed page was not isolated: %+v, %v", result.Diagnostic, err)
	}
	if got, ok := diagnostics.WebFetchFailureStatus(*result.Diagnostic); !ok || got != status {
		t.Fatalf("lost webfetch status: %+v", result.Diagnostic)
	}
}
