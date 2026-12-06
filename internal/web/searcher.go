package web

import (
	"context"
	"errors"
	"time"
)

// Searcher is the common interface for all search providers.
type Searcher interface {
	Search(ctx context.Context, query string, count int) ([]SearchResult, error)
}

// FallbackSearcher tries each provider once, returning the first non-empty search.
type FallbackSearcher struct {
	providers       []Searcher
	providerTimeout time.Duration
}

// NewFallbackSearcher creates a searcher that tries each provider in order.
func NewFallbackSearcher(providers ...Searcher) *FallbackSearcher {
	return &FallbackSearcher{providers: providers, providerTimeout: 6 * time.Second}
}

// Search shares the caller's lifetime and a separate timeout per provider.
// A slow provider cannot consume the time available to its fallback.
func (f *FallbackSearcher) Search(ctx context.Context, query string, count int) ([]SearchResult, error) {
	var failures []ProviderError
	for _, provider := range f.providers {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		attempt, cancel := context.WithTimeout(ctx, f.providerTimeout)
		results, err := provider.Search(attempt, query, count)
		cancel()
		switch {
		case ctx.Err() != nil:
			return nil, ctx.Err()
		case err == nil && len(results) > 0:
			return results, nil
		case err == nil || errors.Is(err, ErrProviderDisabled):
			continue
		case errors.Is(err, errSearchAdmission), errors.Is(err, context.Canceled):
			return nil, err
		}

		var failure *ProviderError
		if errors.As(err, &failure) {
			failures = append(failures, *failure)
		} else {
			failures = append(failures, ProviderError{Reason: FailureUnknown})
		}
	}
	if len(failures) != 0 {
		return nil, &SearchError{Failures: failures}
	}
	return nil, nil
}
