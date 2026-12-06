package web

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
)

type kagiTestTransport func(*http.Request) (*http.Response, error)

func (f kagiTestTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func kagiTestResponse(req *http.Request, status int, body string) *http.Response {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header), Request: req}
}

func TestKagiV1RequestAndKeyLifecycle(t *testing.T) {
	calls := 0
	client := NewKagiClient("", &http.Client{Transport: kagiTestTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if req.Method != http.MethodPost || req.URL.String() != "https://kagi.com/api/v1/search" || req.Header.Get("Authorization") != "Bearer rotated" || req.Header.Get("Content-Type") != "application/json" || req.GetBody != nil {
			t.Fatalf("incorrect native Kagi envelope")
		}
		var payload map[string]any
		if err := json.NewDecoder(req.Body).Decode(&payload); err != nil {
			t.Fatal(err)
		}
		if len(payload) != 3 || payload["query"] != "question" || payload["workflow"] != "search" || payload["limit"] != float64(1) {
			t.Fatalf("incorrect Kagi request: %v", payload)
		}
		return kagiTestResponse(req, 200, `{"data":{"related_search":[{"title":"not a page"}],"search":[{"title":"unsafe","url":"javascript:alert()"},{"title":" Title ","url":"https://example.com/","snippet":"summary"},{"title":"second","url":"https://example.org/"}]}}`), nil
	})})
	ctx := context.Background()
	if _, err := client.Search(ctx, "question", 1); !errors.Is(err, ErrProviderDisabled) {
		t.Fatalf("missing key: %v", err)
	}
	client.UpdateAPIKey(" rotated ")
	result, err := client.Search(ctx, "question", 1)
	if err != nil || len(result) != 1 || result[0] != (SearchResult{Title: "Title", URL: "https://example.com/", Description: "summary"}) {
		t.Fatalf("unexpected mapping %v %v", result, err)
	}
	client.UpdateAPIKey("")
	if _, err = client.Search(ctx, "question", 1); !errors.Is(err, ErrProviderDisabled) || calls != 1 {
		t.Fatalf("deleted key still invoked provider %d %v", calls, err)
	}
}

func TestKagiNoRedirectOrResponseDisclosure(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		empty  bool
	}{
		{"redirect with original body", 307, "secret-canary", false}, {"redirect as GET", 302, "secret-canary", false}, {"revoked", 401, "secret-canary", false}, {"billing", 402, "secret-canary", false}, {"rate limit", 429, "secret-canary", false},
		{"malformed", 200, "secret-canary", false}, {"absent search", 200, `{"data":{}}`, false}, {"unusable", 200, `{"data":{"search":[{"url":"file:///bad","title":"bad"}]}}`, false}, {"oversize", 200, strings.Repeat("x", maxAPIResponseBytes+1), false}, {"empty", 200, `{"data":{"search":[]}}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			c := NewKagiClient("secret-canary", &http.Client{Transport: kagiTestTransport(func(req *http.Request) (*http.Response, error) {
				calls++
				r := kagiTestResponse(req, tc.status, tc.body)
				if tc.status == 307 || tc.status == 302 {
					r.Header.Set("Location", "/api/v1/search?redirected=true")
				}
				return r, nil
			})})
			results, err := c.Search(context.Background(), "secret-canary", 5)
			if calls != 1 || len(results) != 0 || tc.empty != (err == nil) || err != nil && strings.Contains(err.Error(), "secret-canary") {
				t.Fatalf("unexpected result calls=%d empty=%v err=%v", calls, tc.empty, err)
			}
		})
	}
}
