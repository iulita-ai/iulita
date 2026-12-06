package web

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/iulita-ai/iulita/internal/skill"
)

// Provider identifies a built-in web search source.
type Provider string

// Provider names are fixed at the built-in transport boundary.
const (
	ProviderBrave      Provider = "brave"
	ProviderDuckDuckGo Provider = "duckduckgo"
	ProviderKagi       Provider = "kagi"
	ProviderExa        Provider = "exa"
)

// FailureReason classifies a source without keeping request or response content.
type FailureReason string

// Search failure categories are safe for diagnostics and logs.
const (
	FailureHTTP        FailureReason = "http"
	FailureTimeout     FailureReason = "timeout"
	FailureNetwork     FailureReason = "network"
	FailureBadResponse FailureReason = "bad_response"
	FailureUnknown     FailureReason = "unknown"
)

// ErrProviderDisabled is returned before dispatch when a source is not configured.
var ErrProviderDisabled = errors.New("search provider is disabled")

var errSearchAdmission = errors.New("search request admission denied")

const maxAPIResponseBytes = 1 << 20

// ProviderError describes a single provider failure without exposing the URL, payload or credential.
type ProviderError struct {
	Provider Provider
	Reason   FailureReason
	Status   int
}

func (e *ProviderError) Error() string {
	if e.Status != 0 {
		return fmt.Sprintf("%s returned HTTP %d", e.Provider, e.Status)
	}
	if e.Provider == "" {
		return "search provider unavailable"
	}
	return fmt.Sprintf("%s search failed (%s)", e.Provider, e.Reason)
}

// SearchError keeps the failures of all providers attempted by the fallback chain.
type SearchError struct {
	Failures []ProviderError
}

func (e *SearchError) Error() string {
	details := make([]string, 0, len(e.Failures))
	for i := range e.Failures {
		details = append(details, e.Failures[i].Error())
	}
	return "web search failed: " + strings.Join(details, ", ")
}

func statusError(provider Provider, status int) error {
	return &ProviderError{Provider: provider, Reason: FailureHTTP, Status: status}
}

func requestError(provider Provider, err error) error {
	switch {
	case errors.Is(err, errSearchAdmission):
		return errSearchAdmission
	case errors.Is(err, context.Canceled):
		return context.Canceled
	case errors.Is(err, context.DeadlineExceeded):
		return &ProviderError{Provider: provider, Reason: FailureTimeout}
	}
	var networkError net.Error
	if errors.As(err, &networkError) && networkError.Timeout() {
		return &ProviderError{Provider: provider, Reason: FailureTimeout}
	}
	return &ProviderError{Provider: provider, Reason: FailureNetwork}
}

func invalidResponse(provider Provider) error {
	return &ProviderError{Provider: provider, Reason: FailureBadResponse}
}

func validSearchURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Hostname() != "" && u.User == nil
}

func newSearchHTTPClient(base *http.Client) *http.Client {
	if base == nil {
		base = http.DefaultClient
	}
	client := *base
	client.Jar = nil
	transport := base.Transport
	if transport == nil {
		transport = http.DefaultTransport
	}
	client.Transport = searchTransport{transport}
	// All provider endpoints are fixed. In particular custom authentication
	// headers must never be copied to a redirect target.
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return &client
}

type searchTransport struct{ base http.RoundTripper }

// RoundTrip checks cancellation and reserves this provider request before dispatch.
func (t searchTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.Context().Err() != nil {
		return nil, req.Context().Err()
	}
	if err := skill.NativeReserve(req.Context()); err != nil {
		return nil, errSearchAdmission
	}
	return t.base.RoundTrip(req)
}
