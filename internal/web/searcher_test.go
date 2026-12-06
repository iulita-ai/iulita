package web

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"
)

type mockSearcher struct {
	results []SearchResult
	err     error
}

func (m *mockSearcher) Search(_ context.Context, _ string, _ int) ([]SearchResult, error) {
	return m.results, m.err
}

func TestFallbackSearcher_FirstSuccess(t *testing.T) {
	primary := &mockSearcher{results: []SearchResult{{Title: "Primary", URL: "https://example.com"}}}
	fallback := &mockSearcher{results: []SearchResult{{Title: "Fallback", URL: "https://fallback.com"}}}

	fs := NewFallbackSearcher(primary, fallback)
	results, err := fs.Search(context.Background(), "test", 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].Title != "Primary" {
		t.Errorf("expected Primary result, got %v", results)
	}
}

func TestFallbackSearcher_FallsThrough(t *testing.T) {
	primary := &mockSearcher{err: errors.New("rate limited")}
	fallback := &mockSearcher{results: []SearchResult{{Title: "Fallback", URL: "https://fallback.com"}}}

	fs := NewFallbackSearcher(primary, fallback)
	results, err := fs.Search(context.Background(), "test", 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].Title != "Fallback" {
		t.Errorf("expected Fallback result, got %v", results)
	}
}

func TestFallbackSearcher_AllFail(t *testing.T) {
	p1 := &mockSearcher{err: statusError(ProviderDuckDuckGo, 202)}
	p2 := &mockSearcher{err: statusError(ProviderExa, 429)}

	fs := NewFallbackSearcher(p1, p2)
	_, err := fs.Search(context.Background(), "test", 5)
	var failure *SearchError
	if !errors.As(err, &failure) || len(failure.Failures) != 2 || failure.Failures[0].Status != 202 || failure.Failures[1].Status != 429 {
		t.Fatalf("expected both errors, got %v", err)
	}
}

func TestFallbackSearcher_EmptyResultsFallThrough(t *testing.T) {
	primary := &mockSearcher{results: nil} // no error but empty
	fallback := &mockSearcher{results: []SearchResult{{Title: "Got it"}}}

	fs := NewFallbackSearcher(primary, fallback)
	results, err := fs.Search(context.Background(), "test", 5)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(results) != 1 || results[0].Title != "Got it" {
		t.Errorf("expected fallback result, got %v", results)
	}
}

type searchFunc func(context.Context, string, int) ([]SearchResult, error)

func (f searchFunc) Search(ctx context.Context, query string, count int) ([]SearchResult, error) {
	return f(ctx, query, count)
}

func TestFallbackAllowsNextProviderAfterTimeout(t *testing.T) {
	slow := searchFunc(func(ctx context.Context, _ string, _ int) ([]SearchResult, error) {
		<-ctx.Done()
		return nil, requestError(ProviderDuckDuckGo, ctx.Err())
	})
	last := searchFunc(func(ctx context.Context, query string, count int) ([]SearchResult, error) {
		if ctx.Err() != nil || query != "forecast" || count != 3 {
			t.Fatalf("fallback got a finished deadline or wrong arguments: %v %q %d", ctx.Err(), query, count)
		}
		return []SearchResult{{Title: "Fallback"}}, nil
	})
	chain := NewFallbackSearcher(slow, last)
	chain.providerTimeout = 5 * time.Millisecond
	got, err := chain.Search(context.Background(), "forecast", 3)
	if err != nil || len(got) != 1 {
		t.Fatal(got, err)
	}
}

func TestFallbackStopsAtCancelledOrDeniedAdmission(t *testing.T) {
	for _, denial := range []error{context.Canceled, errSearchAdmission} {
		first := &mockSearcher{err: denial}
		last := searchFunc(func(context.Context, string, int) ([]SearchResult, error) {
			t.Fatal("fallback executed after request lost authority")
			return nil, nil
		})
		if _, err := NewFallbackSearcher(first, last).Search(context.Background(), "q", 4); !errors.Is(err, denial) {
			t.Fatal(err)
		}
	}
}

func TestFallbackOmitsDisabledAndUnsafeErrorText(t *testing.T) {
	disabled := &mockSearcher{err: ErrProviderDisabled}
	unknown := &mockSearcher{err: errors.New("sensitive full URL and query")}
	_, err := NewFallbackSearcher(disabled, unknown).Search(context.Background(), "q", 4)
	var failure *SearchError
	if !errors.As(err, &failure) || len(failure.Failures) != 1 || strings.Contains(err.Error(), "sensitive") {
		t.Fatal(err)
	}
}
