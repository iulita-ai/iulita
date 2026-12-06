package web

import (
	"context"
	"errors"
	"time"

	"go.uber.org/zap"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// Searcher is the common interface for all search providers.
type Searcher interface {
	Search(ctx context.Context, query string, count int) ([]SearchResult, error)
}

// FallbackSearcher tries each provider once, returning the first non-empty search.
type FallbackSearcher struct {
	providers       []Searcher
	providerTimeout time.Duration
	logger          *zap.Logger
}

// NewFallbackSearcher creates a searcher that tries each provider in order.
func NewFallbackSearcher(providers ...Searcher) *FallbackSearcher {
	return &FallbackSearcher{providers: providers, providerTimeout: 6 * time.Second}
}

// WithLogger returns a chain that records successful failovers without logging queries or results.
func (f *FallbackSearcher) WithLogger(logger *zap.Logger) *FallbackSearcher {
	configured := *f
	configured.logger = logger
	return &configured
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
			f.logFallback(ctx, provider, failures)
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

func (f *FallbackSearcher) logFallback(ctx context.Context, provider Searcher, failures []ProviderError) {
	if f.logger == nil || len(failures) == 0 {
		return
	}
	var source Provider
	switch provider.(type) {
	case *BraveClient:
		source = ProviderBrave
	case *DDGClient:
		source = ProviderDuckDuckGo
	case *KagiClient:
		source = ProviderKagi
	case *ExaClient:
		source = ProviderExa
	default:
		return
	}
	previous := make([]string, 0, len(failures))
	for i := range failures {
		previous = append(previous, failures[i].Error())
	}
	f.logger.Info("web search fallback succeeded",
		zap.String("provider", string(source)),
		zap.Strings("previous_failures", previous),
		zap.String("root_operation_id", diagnostics.TraceFrom(ctx).RootID),
	)
}
