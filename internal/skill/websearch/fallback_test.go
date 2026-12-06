package websearch

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/web"
)

type stubSearch func(context.Context, string, int) ([]web.SearchResult, error)

func (f stubSearch) Search(ctx context.Context, query string, count int) ([]web.SearchResult, error) {
	return f(ctx, query, count)
}

type testTransport func(*http.Request) (*http.Response, error)

func (f testTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestDuckDuckGo202FallbackAndDiagnostic(t *testing.T) {
	for _, backupFails := range []bool{false, true} {
		name := "backup_returns_links"
		if backupFails {
			name = "all_fail"
		}
		t.Run(name, func(t *testing.T) {
			client := &http.Client{Transport: testTransport(func(req *http.Request) (*http.Response, error) {
				if req.URL.Host != "html.duckduckgo.com" || req.Method != http.MethodPost {
					t.Fatalf("unexpected DDG request: %s %s", req.Method, req.URL.Host)
				}
				return &http.Response{StatusCode: 202, Body: io.NopCloser(strings.NewReader("private upstream error detail")), Request: req}, nil
			})}
			fallback := stubSearch(func(_ context.Context, query string, count int) ([]web.SearchResult, error) {
				if query != "официальный сайт Go" || count != 5 {
					t.Fatal("fallback changed the search")
				}
				if backupFails {
					return nil, &web.ProviderError{Provider: web.ProviderExa, Reason: web.FailureHTTP, Status: 429}
				}
				return []web.SearchResult{{Title: "The Go Programming Language", URL: "https://go.dev/"}}, nil
			})
			search := New(web.NewFallbackSearcher(web.NewBraveClient("", client), web.NewDDGClient(client), fallback), nil)
			result, err := skill.Invoke(context.Background(), search, json.RawMessage(`{"query":"официальный сайт Go"}`))
			if !backupFails {
				if err != nil || !strings.Contains(result.Text, "https://go.dev/") ||
					result.Diagnostic == nil || result.Diagnostic.Outcome != diagnostics.OutcomeSucceeded {
					t.Fatalf("fallback failed: %+v %v", result, err)
				}
				return
			}
			var failure *web.SearchError
			if !errors.As(err, &failure) || result.Diagnostic == nil || result.Diagnostic.Validate() != nil ||
				result.Diagnostic.Cause == nil || result.Diagnostic.Cause.Code != diagnostics.CodeWebSearchFailed {
				t.Fatalf("unstructured search failure: %+v %v", result, err)
			}
			got := diagnostics.RenderResult(*result.Diagnostic, "ru")
			want := "Веб-поиск не удался. DuckDuckGo вернул HTTP 202 вместо результатов. Exa ограничил число запросов (HTTP 429)."
			if got != want || strings.Contains(err.Error(), "private upstream") || strings.Contains(err.Error(), "официальный") {
				t.Fatalf("diagnostic %q, error %v", got, err)
			}
		})
	}
}
