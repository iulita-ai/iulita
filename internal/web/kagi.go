package web

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
)

// KagiClient queries Kagi Search v1 when a billing-enabled API key is configured.
type KagiClient struct {
	mu     sync.RWMutex
	apiKey string
	client *http.Client
}

// NewKagiClient preserves the deployment transport and refuses redirects of billed requests.
func NewKagiClient(apiKey string, client *http.Client) *KagiClient {
	pinned := newSearchHTTPClient(client)
	return &KagiClient{apiKey: strings.TrimSpace(apiKey), client: pinned}
}

// UpdateAPIKey rotates the Kagi key or disables the provider when it is cleared.
func (c *KagiClient) UpdateAPIKey(key string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.apiKey = strings.TrimSpace(key)
}

// Search issues a single Kagi web-search request with the configured result limit.
func (c *KagiClient) Search(ctx context.Context, query string, count int) ([]SearchResult, error) {
	c.mu.RLock()
	key := c.apiKey
	c.mu.RUnlock()
	if key == "" {
		return nil, ErrProviderDisabled
	}
	query = strings.TrimSpace(query)
	if query == "" || len(query) > 8192 {
		return nil, invalidResponse(ProviderKagi)
	}
	type searchRequest struct {
		Query    string `json:"query"`
		Workflow string `json:"workflow"`
		Limit    int    `json:"limit"`
	}
	if count <= 0 {
		count = 5
	}
	count = min(count, 10)
	body, err := json.Marshal(searchRequest{Query: query, Workflow: "search", Limit: count})
	if err != nil {
		return nil, invalidResponse(ProviderKagi)
	}
	// Supply a single-use body. net/http may otherwise reconstruct it when retrying a broken pooled connection.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://kagi.com/api/v1/search", io.NopCloser(bytes.NewReader(body)))
	if err != nil {
		return nil, requestError(ProviderKagi, err)
	}
	req.ContentLength = int64(len(body))
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	resp, err := c.client.Do(req)
	if err != nil {
		return nil, requestError(ProviderKagi, err)
	}
	defer resp.Body.Close() //nolint:errcheck // A close error cannot alter an already received provider response.
	if resp.StatusCode != http.StatusOK {
		return nil, statusError(ProviderKagi, resp.StatusCode)
	}
	encoded, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes+1))
	if err != nil {
		return nil, requestError(ProviderKagi, err)
	}
	if len(encoded) > maxAPIResponseBytes {
		return nil, invalidResponse(ProviderKagi)
	}
	var response struct {
		Data struct {
			Search []struct {
				Title   string `json:"title"`
				URL     string `json:"url"`
				Snippet string `json:"snippet"`
			} `json:"search"`
		} `json:"data"`
	}
	if err = json.Unmarshal(encoded, &response); err != nil || response.Data.Search == nil {
		return nil, invalidResponse(ProviderKagi)
	}
	results := make([]SearchResult, 0, min(count, len(response.Data.Search)))
	for _, r := range response.Data.Search {
		title := strings.TrimSpace(r.Title)
		if title == "" || !validSearchURL(r.URL) {
			continue
		}
		results = append(results, SearchResult{Title: title, URL: r.URL, Description: r.Snippet})
		if len(results) == count {
			break
		}
	}
	if len(response.Data.Search) > 0 && len(results) == 0 {
		return nil, invalidResponse(ProviderKagi)
	}
	return results, nil
}
