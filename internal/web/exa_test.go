package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type exaTestRoundTrip func(*http.Request) (*http.Response, error)

func (f exaTestRoundTrip) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestExaKeylessPublicSmoke(t *testing.T) {
	if os.Getenv("IULITA_TEST_EXA_LIVE") != "1" {
		t.Skip("set IULITA_TEST_EXA_LIVE=1 to contact the hosted public search provider")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
	defer cancel()
	results, err := NewExaClient(nil).Search(ctx, "Go programming language official website", 3)
	if err != nil || len(results) == 0 || len(results) > 3 {
		t.Fatalf("public search returned %d results, err %v", len(results), err)
	}
	for _, result := range results {
		t.Logf("%s", result.URL)
	}
}

func TestExaDisabled(t *testing.T) {
	dispatched := false
	c := NewExaClient(&http.Client{Transport: exaTestRoundTrip(func(*http.Request) (*http.Response, error) {
		dispatched = true
		return nil, errors.New("sensitive underlying transport error")
	})})
	c.UpdateEnabled(false)
	if _, err := c.Search(t.Context(), "query", 1); !errors.Is(err, ErrProviderDisabled) || dispatched {
		t.Fatalf("disabled provider dispatched=%v err=%v", dispatched, err)
	}
	c.UpdateEnabled(true)
	_, err := c.Search(t.Context(), "query", 1)
	var failure *ProviderError
	if !dispatched || !errors.As(err, &failure) || failure.Reason != FailureNetwork || strings.Contains(err.Error(), "sensitive") {
		t.Fatalf("reenabled provider dispatched=%v err=%v", dispatched, err)
	}
}

func TestExaToolExchange(t *testing.T) {
	const payload = `{"content":[{"type":"text","text":"Title: Alpha\nURL: https://example.com/a\nPublished: N/A\nAuthor: Anonymous\nHighlights:\nПример\n\n---\n\nTitle: Beta\nURL: https://example.com/b\nPublished: N/A\nAuthor: N/A\nText: More text"}]}`
	for _, tc := range []struct {
		name    string
		mime    string
		payload string
		status  int
		sse     bool
		reason  FailureReason
	}{
		{name: "json", mime: "application/json", payload: payload},
		{name: "event stream", mime: "text/event-stream", payload: payload, sse: true},
		{name: "rpc tool error", mime: "application/json", payload: `{"content":[{"type":"text","text":"keep secret"}],"isError":true}`, reason: FailureBadResponse},
		{name: "oversized JSON body", mime: "application/json", payload: strings.Repeat("x", maxAPIResponseBytes+1), reason: FailureBadResponse},
		{name: "oversized SSE event", mime: "text/event-stream", sse: true, payload: strings.Repeat("x", maxAPIResponseBytes+1), reason: FailureBadResponse},
		{name: "redirect", status: http.StatusTemporaryRedirect, reason: FailureHTTP},
		{name: "throttled", status: http.StatusTooManyRequests, reason: FailureHTTP},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var methods []string
			client := NewExaClient(&http.Client{Transport: exaTestRoundTrip(func(req *http.Request) (*http.Response, error) {
				if req.URL.String() != exaEndpoint || req.Method != http.MethodPost || req.Header.Get("Authorization") != "" {
					t.Errorf("unexpected destination, authentication or method")
				}
				var rpc struct {
					ID     json.RawMessage
					Method string
					Params struct {
						Name      string
						Arguments map[string]any
					}
				}
				if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
					t.Error(err)
				}
				methods = append(methods, rpc.Method)
				mime := "application/json"
				status := http.StatusOK
				body := ""
				switch rpc.Method {
				case "initialize":
					body = `{"jsonrpc":"2.0","id":` + string(rpc.ID) + `,"result":{"protocolVersion":"2025-03-26","serverInfo":{"name":"fixture","version":"1"},"capabilities":{"tools":{}}}}`
				case "notifications/initialized":
					status = http.StatusAccepted
				case "tools/call":
					if rpc.Params.Name != "web_search_exa" || len(rpc.Params.Arguments) != 2 || rpc.Params.Arguments["query"] != "public query" || rpc.Params.Arguments["numResults"] != float64(10) {
						t.Errorf("unexpected tool arguments %+v", rpc.Params)
					}
					if tc.status != 0 {
						status = tc.status
					}
					mime = tc.mime
					body = `{"jsonrpc":"2.0","id":` + string(rpc.ID) + `,"result":` + tc.payload + "}"
					if tc.sse {
						body = "event: message\ndata: " + body + "\n\n"
					}
				default:
					t.Errorf("unexpected MCP method %s", rpc.Method)
				}
				header := make(http.Header)
				header.Set("Content-Type", mime)
				if status == http.StatusTemporaryRedirect {
					header.Set("Location", "https://redirect.invalid/keep-secret")
				}
				return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body)), ContentLength: -1}, nil
			})})
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			results, err := client.Search(ctx, " public query ", 12)
			if tc.reason != "" {
				var failure *ProviderError
				if !errors.As(err, &failure) || failure.Provider != ProviderExa || failure.Reason != tc.reason || failure.Status != tc.status || strings.Contains(err.Error(), "secret") {
					t.Fatalf("unexpected error %v", err)
				}
			} else if err != nil || len(results) != 2 || results[0].Description != "Пример" || results[1].Title != "Beta" || results[1].Description != "More text" {
				t.Fatalf("unexpected results %+v, %v", results, err)
			}
			if strings.Join(methods, ",") != "initialize,notifications/initialized,tools/call" {
				t.Fatalf("unexpected MCP exchange %s", methods)
			}
		})
	}
}

func TestExaStructuredResults(t *testing.T) {
	items := []any{
		map[string]any{"title": "Malformed URL", "url": "javascript:alert(1)"},
		map[string]any{"title": "Credentials", "url": "https://secret:pwd@example.com"},
		map[string]any{"title": strings.Repeat("я", 300), "url": "https://go.dev", "text": "fallback", "highlights": []any{strings.Repeat("ы", 1200)}},
		map[string]any{"title": "Dropped", "url": "https://example.com"},
	}
	for _, content := range []any{items, map[string]any{"results": items}} {
		results, err := parseExaResults(&mcp.CallToolResult{StructuredContent: content}, 1)
		if err != nil || len(results) != 1 || results[0].URL != "https://go.dev" || utf8.RuneCountInString(results[0].Title) != 256 || utf8.RuneCountInString(results[0].Description) != 1000 {
			t.Fatalf("bad structured result %v, %v", results, err)
		}
	}
	for _, validEmpty := range []*mcp.CallToolResult{
		{StructuredContent: []any{}},
		{StructuredContent: map[string]any{"results": []any{}}},
		{Content: []mcp.Content{&mcp.TextContent{Text: "No search results found. Please try a different query."}}},
	} {
		results, err := parseExaResults(validEmpty, 1)
		if err != nil || len(results) != 0 {
			t.Fatalf("unexpected error or results on empty search: %v %v", results, err)
		}
	}
	for _, invalid := range []*mcp.CallToolResult{nil, {}, {StructuredContent: []any{nil}}, {StructuredContent: map[string]any{"results": nil}}, {Content: []mcp.Content{&mcp.TextContent{Text: "An internal error contained a secret"}}}} {
		if _, err := parseExaResults(invalid, 1); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatalf("unexpected invalid result err=%v", err)
		}
	}
}

func TestExaAttemptControlsSession(t *testing.T) {
	type markerKey struct{}
	for _, cancelDuring := range []string{"tools/call", "DELETE"} {
		t.Run(cancelDuring, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.WithValue(t.Context(), markerKey{}, "admitted search"))
			defer cancel()
			entered := make(chan struct{})
			interrupted := make(chan struct{})
			shortTimeout := time.Second
			client := NewExaClient(&http.Client{Timeout: shortTimeout, Transport: exaTestRoundTrip(func(req *http.Request) (*http.Response, error) {
				if req.Context().Value(markerKey{}) != "admitted search" {
					t.Errorf("admission context lost during %s", req.Method)
				}
				var rpc struct {
					ID     json.RawMessage
					Method string
				}
				if req.Method == http.MethodDelete {
					rpc.Method = "DELETE"
				} else if err := json.NewDecoder(req.Body).Decode(&rpc); err != nil {
					t.Error(err)
				}
				if rpc.Method == cancelDuring {
					close(entered)
					<-req.Context().Done()
					close(interrupted)
					return nil, req.Context().Err()
				}

				header := make(http.Header)
				header.Set("Content-Type", "application/json")
				status := http.StatusOK
				body := ""
				switch rpc.Method {
				case "initialize":
					header.Set("Mcp-Session-Id", "public-test-session")
					body = `{"jsonrpc":"2.0","id":` + string(rpc.ID) + `,"result":{"protocolVersion":"2025-03-26","serverInfo":{"name":"fixture","version":"1"},"capabilities":{"tools":{}}}}`
				case "notifications/initialized":
					status = http.StatusAccepted
				case "tools/call":
					body = `{"jsonrpc":"2.0","id":` + string(rpc.ID) + `,"result":{"content":[],"structuredContent":{"results":[]}}}`
				default:
					t.Errorf("unexpected dispatch after cancellation: %s", rpc.Method)
				}
				return &http.Response{StatusCode: status, Header: header, Body: io.NopCloser(strings.NewReader(body))}, nil
			})})
			done := make(chan error, 1)
			go func() {
				_, err := client.Search(ctx, "public query", 2)
				done <- err
			}()
			select {
			case <-entered:
			case <-time.After(2 * time.Second):
				t.Fatal("expected MCP request was never sent")
			}
			cancel()
			select {
			case <-interrupted:
			case <-time.After(shortTimeout / 2):
				t.Fatal("HTTP dispatch outlived its search context")
			}
			select {
			case err := <-done:
				if cancelDuring == "tools/call" && !errors.Is(err, context.Canceled) {
					t.Fatalf("want context cancellation, got %v", err)
				}
			case <-time.After(shortTimeout / 2):
				t.Fatal("search did not return promptly after cancellation")
			}
		})
	}
}
