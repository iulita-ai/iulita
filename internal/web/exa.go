package web

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

const exaEndpoint = "https://mcp.exa.ai/mcp?tools=web_search_exa"

// ExaClient searches Exa's hosted, keyless MCP using its public web search tool.
type ExaClient struct {
	client  *http.Client
	enabled atomic.Bool
}

// NewExaClient preserves the deployment transport and enables the keyless fallback.
func NewExaClient(base *http.Client) *ExaClient {
	client := newSearchHTTPClient(base)
	c := &ExaClient{client: client}
	c.UpdateEnabled(true)
	return c
}

// UpdateEnabled controls whether new searches can dispatch to Exa.
func (c *ExaClient) UpdateEnabled(enabled bool) { c.enabled.Store(enabled) }

// Search calls only web_search_exa and returns ordinary web search results.
func (c *ExaClient) Search(ctx context.Context, query string, count int) ([]SearchResult, error) {
	if !c.enabled.Load() {
		return nil, ErrProviderDisabled
	}
	query = strings.TrimSpace(query)
	if query == "" || len(query) > 8192 {
		return nil, invalidResponse(ProviderExa)
	}
	if count <= 0 {
		count = 5
	}
	count = min(count, 10)
	// The MCP SDK treats HTTP status codes as protocol errors. Keep the status
	// at the HTTP boundary so an operator can distinguish throttling from a bad payload.
	transport := &exaTransport{attempt: ctx, base: c.client.Transport}
	httpClient := *c.client
	httpClient.Transport = transport
	client := mcp.NewClient(&mcp.Implementation{Name: "iulita", Version: "1"}, &mcp.ClientOptions{
		Logger:         slog.New(slog.NewTextHandler(io.Discard, nil)),
		Capabilities:   &mcp.ClientCapabilities{},
		MultiRoundTrip: &mcp.MultiRoundTripOptions{Disabled: true},
	})
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{
		Endpoint:             exaEndpoint,
		HTTPClient:           &httpClient,
		DisableStandaloneSSE: true,
		MaxRetries:           -1,
		MaxEventSize:         maxAPIResponseBytes,
	}, &mcp.ClientSessionOptions{ProtocolVersion: "2025-03-26"})
	if err != nil {
		return nil, transport.failure(ctx)
	}
	defer session.Close() //nolint:errcheck // Session cleanup cannot invalidate a decoded search result.
	resp, err := session.CallTool(ctx, &mcp.CallToolParams{
		Name:      "web_search_exa",
		Arguments: map[string]any{"query": query, "numResults": count},
	})
	if err != nil {
		return nil, transport.failure(ctx)
	}
	return parseExaResults(resp, count)
}

type exaTransport struct {
	attempt context.Context
	base    http.RoundTripper
	mu      sync.Mutex
	err     error
}

// RoundTrip keeps every SDK request, including session teardown, inside the search attempt.
func (t *exaTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := t.attempt.Err(); err != nil {
		return nil, err
	}
	if err := req.Context().Err(); err != nil {
		return nil, err
	}
	// The SDK deliberately detaches the session context from Connect's cancellation.
	// Retain the admission values and timeout of the calling search, while respecting
	// shorter SDK deadlines (e.g. Close) and the configured http.Client.Timeout.
	ctx, cancel := context.WithCancel(t.attempt)
	stop := context.AfterFunc(req.Context(), cancel)
	release := func() { stop(); cancel() }
	resp, err := t.base.RoundTrip(req.WithContext(ctx))
	switch {
	case err != nil:
		err = requestError(ProviderExa, err)
	case resp.StatusCode < 200 || resp.StatusCode >= 300:
		resp.Body.Close() //nolint:errcheck,gosec // Preserve the upstream status.
		err = statusError(ProviderExa, resp.StatusCode)
	case resp.ContentLength > maxAPIResponseBytes:
		resp.Body.Close() //nolint:errcheck,gosec // The response is already invalid.
		err = invalidResponse(ProviderExa)
	default:
		// Cap the complete wire response as well as the SDK's individual SSE event.
		resp.Body = &exaBody{ReadCloser: http.MaxBytesReader(nil, resp.Body, maxAPIResponseBytes), release: release}
		return resp, nil
	}
	release()
	t.mu.Lock()
	if t.err == nil {
		t.err = err
	}
	t.mu.Unlock()
	return nil, err
}

type exaBody struct {
	io.ReadCloser
	release func()
}

// Close releases both contexts when the SDK finishes consuming a response.
func (b *exaBody) Close() error {
	b.release()
	return b.ReadCloser.Close()
}

func (t *exaTransport) failure(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return requestError(ProviderExa, err)
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.err != nil {
		return t.err
	}
	// A malformed frame, a JSON-RPC error or an unsupported protocol version
	// may contain provider-controlled text or the original query.
	return invalidResponse(ProviderExa)
}

func parseExaResults(resp *mcp.CallToolResult, count int) ([]SearchResult, error) {
	if resp == nil || resp.IsError || resp.NeedsInput() {
		return nil, invalidResponse(ProviderExa)
	}
	structured := resp.StructuredContent
	if obj, ok := structured.(map[string]any); ok {
		structured = obj["results"]
	}
	var results []SearchResult
	if items, ok := structured.([]any); ok {
		if len(items) == 0 {
			return nil, nil
		}
		for _, raw := range items {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			snippet := exaString(item["text"])
			if highlights, ok := item["highlights"].([]any); ok && len(highlights) > 0 {
				var parts []string
				for _, entry := range highlights {
					if part, ok := entry.(string); ok {
						parts = append(parts, part)
					}
				}
				if len(parts) != 0 {
					snippet = strings.Join(parts, " ")
				}
			}
			results = appendExaResult(results, exaString(item["title"]), exaString(item["url"]), snippet)
			if len(results) == count {
				break
			}
		}
	} else {
		// The keyless service also returns a single text block containing several
		// search records. Titles and URLs occupy the first two lines of each record.
		for _, block := range resp.Content {
			content, ok := block.(*mcp.TextContent)
			if !ok || content == nil {
				continue
			}
			data := strings.TrimSpace(strings.ReplaceAll(content.Text, "\r\n", "\n"))
			if data == "No search results found. Please try a different query." {
				if len(resp.Content) == 1 {
					return nil, nil
				}
				continue
			}
			for record := range strings.SplitSeq(data, "\n\n---\n\n") {
				title, rest, _ := strings.Cut(record, "\n")
				url, metadata, _ := strings.Cut(rest, "\n")
				title, hasTitle := strings.CutPrefix(title, "Title: ")
				url, hasURL := strings.CutPrefix(url, "URL: ")
				if !hasTitle || !hasURL {
					continue
				}
				_, snippet, ok := strings.Cut("\n"+metadata, "\nHighlights:\n")
				if !ok {
					_, snippet, _ = strings.Cut("\n"+metadata, "\nText: ")
				}
				results = appendExaResult(results, title, url, snippet)
				if len(results) == count {
					return results, nil
				}
			}
		}
	}
	if len(results) == 0 {
		return nil, invalidResponse(ProviderExa)
	}
	return results, nil
}

func appendExaResult(results []SearchResult, title, url, snippet string) []SearchResult {
	title = strings.TrimSpace(title)
	url = strings.TrimSpace(url)
	if title == "" || len(url) > 4096 || !validSearchURL(url) {
		return results
	}
	return append(results, SearchResult{
		Title: boundedExaText(title, 256), URL: url, Description: boundedExaText(snippet, 1000),
	})
}

func exaString(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}

func boundedExaText(value string, maxRunes int) string {
	value = strings.TrimSpace(value)
	for end := range value {
		if maxRunes == 0 {
			return value[:end]
		}
		maxRunes--
	}
	return value
}
