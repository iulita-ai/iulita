package websearch

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"

	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/web"
)

// SynthesisRouteHint implements skill.SynthesisModelDeclarer.
func (s *Skill) SynthesisRouteHint() string { return llm.RouteHintCheap }

// Skill performs web searches via configurable search providers.
type Skill struct {
	client   web.Searcher
	brave    *web.BraveClient
	kagi     *web.KagiClient
	exa      *web.ExaClient
	cfgStore configReader
	reloadMu sync.Mutex
}

type configReader interface {
	GetEffective(key string) (string, bool)
}

// New creates a websearch skill with the given searcher and optional Brave client for hot-reload.
func New(client web.Searcher, brave *web.BraveClient) *Skill {
	return &Skill{client: client, brave: brave}
}

// SetReloader resolves all provider settings after config and credential sources have been registered.
func (s *Skill) SetReloader(store configReader, kagi *web.KagiClient, exa *web.ExaClient) {
	s.cfgStore, s.kagi, s.exa = store, kagi, exa
	s.OnConfigChanged("", "")
}

// OnConfigChanged resolves effective settings so deletion also reapplies a lower-priority source or clears the old token.
func (s *Skill) OnConfigChanged(_, _ string) {
	s.reloadMu.Lock()
	defer s.reloadMu.Unlock()
	if s.cfgStore == nil {
		return
	}
	if s.brave != nil {
		key, _ := s.cfgStore.GetEffective("skills.web.api_key")
		s.brave.UpdateAPIKey(key)
	}
	if s.kagi != nil {
		key, _ := s.cfgStore.GetEffective("skills.web.kagi_api_key")
		s.kagi.UpdateAPIKey(key)
	}
	if s.exa != nil {
		value, _ := s.cfgStore.GetEffective("skills.web.exa_enabled")
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "false", "0", "no", "off":
			s.exa.UpdateEnabled(false)
		default:
			s.exa.UpdateEnabled(true)
		}
	}
}

func (s *Skill) Name() string { return "websearch" }

func (s *Skill) Description() string {
	return "Search the web for current information. Returns titles, URLs, and descriptions of matching pages."
}

func (s *Skill) InputSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"query": {
				"type": "string",
				"description": "Search query"
			},
			"count": {
				"type": "integer",
				"description": "Number of results (1-10, default 5)"
			}
		},
		"required": ["query"]
	}`)
}

func (s *Skill) RequiredCapabilities() []string {
	return []string{"web"}
}

type input struct {
	Query string `json:"query"`
	Count int    `json:"count"`
}

// Execute validates and performs the native action with bounded diagnostic evidence.
func (s *Skill) Execute(ctx context.Context, raw json.RawMessage) (nativeText string, nativeErr error) {
	ctx, finishNative := skill.NativeAction(ctx, s.Name(), raw)
	defer func() { finishNative(nativeErr) }()
	var in input
	if err := json.Unmarshal(raw, &in); err != nil {
		skill.NativeBlocked(ctx, diagnostics.CategoryValidation, "invalid_input")
		return "", fmt.Errorf("invalid input: %w", err)
	}

	in.Query = strings.TrimSpace(in.Query)
	if in.Query == "" || len(in.Query) > 4096 {
		skill.NativeBlocked(ctx, diagnostics.CategoryValidation, "invalid_input")
		return "", fmt.Errorf("search query must contain 1–4096 bytes")
	}

	count := in.Count
	if count <= 0 {
		count = 5
	}
	if count > 10 {
		count = 10
	}

	results, err := s.client.Search(ctx, in.Query, count)
	if err != nil {
		recordSearchFailure(ctx, err)
		return "", err
	}

	if len(results) == 0 {
		return "No results found.", nil
	}

	var b strings.Builder
	for i, r := range results {
		fmt.Fprintf(&b, "%d. **%s**\n   %s\n   %s\n\n", i+1, r.Title, r.URL, r.Description)
	}
	return b.String(), nil
}

// Search diagnostics retain only fixed provider identities and observed failure categories.
func recordSearchFailure(ctx context.Context, err error) {
	var chain *web.SearchError
	var provider *web.ProviderError
	var failures []web.ProviderError
	switch {
	case errors.As(err, &chain):
		failures = chain.Failures
	case errors.As(err, &provider):
		failures = []web.ProviderError{*provider}
	default:
		return // Preserve cancellation and host admission diagnostics on their existing path.
	}

	r := diagnostics.DefaultResult(err)
	r.EffectKind, r.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
	r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryProvider, Code: diagnostics.CodeWebSearchFailed}
	for _, failure := range failures {
		switch failure.Provider {
		case web.ProviderBrave, web.ProviderDuckDuckGo, web.ProviderKagi, web.ProviderExa:
		default:
			continue
		}
		fact := diagnostics.Fact{Key: "websearch_" + string(failure.Provider), Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"}
		if failure.Status >= 100 && failure.Status <= 599 {
			status := int64(failure.Status)
			fact.Number = &status
			r.DispatchState = diagnostics.Dispatched // A protocol status proves a response.
		} else {
			fact.Code = string(failure.Reason)
		}
		r.Facts = append(r.Facts, fact)
	}
	skill.RecordNativeResult(ctx, r)
}
