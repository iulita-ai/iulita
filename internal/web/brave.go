package web

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
)

// SearchResult represents a single web search result.
type SearchResult struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Description string `json:"description"`
}

// BraveClient performs web searches via the Brave Search API.
type BraveClient struct {
	mu         sync.RWMutex
	apiKey     string
	httpClient *http.Client
}

// NewBraveClient creates a new Brave Search API client.
func NewBraveClient(apiKey string, httpClient *http.Client) *BraveClient {
	return &BraveClient{apiKey: strings.TrimSpace(apiKey), httpClient: newSearchHTTPClient(httpClient)}
}

// UpdateAPIKey updates the API key at runtime (hot-reload).
func (c *BraveClient) UpdateAPIKey(key string) {
	c.mu.Lock()
	c.apiKey = strings.TrimSpace(key)
	c.mu.Unlock()
}

func (c *BraveClient) getAPIKey() string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.apiKey
}

// Search performs a web search and returns up to count results.
func (c *BraveClient) Search(ctx context.Context, query string, count int) ([]SearchResult, error) {
	key := c.getAPIKey()
	if key == "" {
		return nil, ErrProviderDisabled
	}
	if count <= 0 {
		count = 5
	}
	count = min(count, 10)
	u, _ := url.Parse("https://api.search.brave.com/res/v1/web/search")
	q := u.Query()
	q.Set("q", query)
	q.Set("count", strconv.Itoa(count))
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, invalidResponse(ProviderBrave)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Subscription-Token", key)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, requestError(ProviderBrave, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, statusError(ProviderBrave, resp.StatusCode)
	}

	var body struct {
		Web *struct {
			Results []struct {
				Title       string `json:"title"`
				URL         string `json:"url"`
				Description string `json:"description"`
			} `json:"results"`
		} `json:"web"`
	}
	encoded, err := io.ReadAll(io.LimitReader(resp.Body, maxAPIResponseBytes+1))
	if err != nil {
		return nil, requestError(ProviderBrave, err)
	}
	if len(encoded) > maxAPIResponseBytes || json.Unmarshal(encoded, &body) != nil {
		return nil, invalidResponse(ProviderBrave)
	}
	if body.Web == nil {
		return nil, nil
	}
	results := make([]SearchResult, 0, min(len(body.Web.Results), count))
	for _, r := range body.Web.Results {
		if !validSearchURL(r.URL) || strings.TrimSpace(r.Title) == "" {
			continue
		}
		if len(results) >= count {
			break
		}
		results = append(results, SearchResult{
			Title:       r.Title,
			URL:         r.URL,
			Description: r.Description,
		})
	}
	if len(results) == 0 && len(body.Web.Results) > 0 {
		return nil, invalidResponse(ProviderBrave)
	}
	return results, nil
}
