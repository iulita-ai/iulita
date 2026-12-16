package agent

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"go.uber.org/zap"
	"golang.org/x/text/language"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
)

type runnerReadTool struct {
	stubSkill
	calls int
}

func (s *runnerReadTool) Execute(ctx context.Context, input json.RawMessage) (string, error) {
	s.calls++
	ctx, finish := skill.NativeAction(ctx, s.Name(), input)
	defer finish(nil)
	skill.NativeDispatch(ctx)
	switch {
	case s.Name() == "exchange_rate":
		skill.NativePartial(ctx)
	case strings.Contains(string(input), "private-url"):
		status := int64(403)
		native := diagnostics.DefaultResult(nil)
		native.Outcome, native.DispatchState = diagnostics.OutcomeFailed, diagnostics.Dispatched
		native.EffectKind, native.EffectState = diagnostics.EffectNone, diagnostics.EffectStateNone
		native.Cause = &diagnostics.Cause{Category: diagnostics.CategoryProvider, Code: diagnostics.CodeWebFetchFailed}
		native.Facts = []diagnostics.Fact{{Key: "http_status", Number: &status, Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"}}
		skill.RecordNativeResult(ctx, native)
		return "private-error", nil
	}
	return "usable result", nil
}

func TestRunnerSynthesizesOnlySafePartialReads(t *testing.T) {
	service, err := diagnostics.NewService(nil, nil, diagnostics.Options{Observe: true, Explain: true})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = service.Close(context.Background()) }()
	good := llm.ToolCall{ID: "a", Name: "webfetch", Input: json.RawMessage(`{"url":"https://example.test/ok"}`)}
	bad := llm.ToolCall{ID: "b", Name: "webfetch", Input: json.RawMessage(`{"url":"https://example.test/private-url"}`)}
	duplicate := bad
	duplicate.ID = "again"
	partial := llm.ToolCall{ID: "c", Name: "exchange_rate", Input: json.RawMessage(`{"from":"USD","to":"EUR,XXX"}`)}
	write := llm.ToolCall{ID: "d", Name: "tasks", Input: json.RawMessage(`{"action":"create","content":"new"}`)}
	denied := llm.ToolCall{ID: "e", Name: "weather", Input: json.RawMessage(`{}`)}
	for _, tt := range []struct {
		name                string
		batches             [][]llm.ToolCall
		reads, writes       int
		synthesize, success bool
	}{
		{"failed sibling first", [][]llm.ToolCall{{bad, good}}, 2, 0, true, true},
		{"failed sibling last", [][]llm.ToolCall{{good, bad}}, 2, 0, true, true},
		{"earlier page", [][]llm.ToolCall{{good}, {bad}}, 2, 0, true, true},
		{"native partial", [][]llm.ToolCall{{partial}}, 1, 0, true, true},
		{"duplicate sibling", [][]llm.ToolCall{{bad, duplicate}}, 1, 0, false, false},
		{"only failure", [][]llm.ToolCall{{bad}}, 1, 0, false, false},
		{"remote output", [][]llm.ToolCall{{good, bad}}, 2, 0, false, false},
		{"last turn", [][]llm.ToolCall{{good, bad}}, 2, 0, false, false},
		{"write after failure", [][]llm.ToolCall{{good, bad, write}}, 2, 0, false, false},
		{"earlier mutation", [][]llm.ToolCall{{write}, {good, bad}}, 2, 1, false, false},
		{"denied sibling", [][]llm.ToolCall{{bad, denied, good}}, 1, 0, false, false},
		{"extra tool requested", [][]llm.ToolCall{{good, bad}}, 2, 0, true, false},
		{"synthesis error", [][]llm.ToolCall{{good, bad}}, 2, 0, true, false},
		{"budget exhausted", [][]llm.ToolCall{{good, bad}}, 2, 0, true, false},
		{"guard revoked", [][]llm.ToolCall{{good, bad}}, 2, 0, true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			page := &runnerReadTool{stubSkill: stubSkill{name: "webfetch"}}
			rates := &runnerReadTool{stubSkill: stubSkill{name: "exchange_rate"}}
			tasks := &runnerReadTool{stubSkill: stubSkill{name: "tasks"}}
			providerCalls := 0
			revoked := false
			provider := guardProvider(func(ctx context.Context, req llm.Request) (llm.Response, error) {
				providerCalls++
				if providerCalls <= len(tt.batches) {
					return llm.Response{Content: "private-draft", ToolCalls: tt.batches[providerCalls-1], Usage: llm.Usage{InputTokens: 1}}, nil
				}
				if !tt.synthesize || providerCalls != len(tt.batches)+1 || len(req.Tools) != 0 || !req.SingleAttempt ||
					!strings.Contains(req.SystemPrompt, skill.ReadSynthesisInstruction) || len(req.ToolExchanges) != len(tt.batches) {
					t.Fatal("unexpected completion or tools enabled")
				}
				found := false
				for _, ex := range req.ToolExchanges {
					for i, res := range ex.Results {
						if strings.Contains(ex.AssistantText+string(ex.ToolCalls[i].Input)+res.Content, "private-") {
							t.Fatal("failure details or draft sent to model")
						}
						found = found || res.Content == "usable result"
					}
				}
				if !found {
					t.Fatal("lost verified content")
				}
				resp := llm.Response{Content: "private-final", Usage: llm.Usage{OutputTokens: 2}}
				switch tt.name {
				case "extra tool requested":
					resp.ToolCalls = []llm.ToolCall{write}
				case "synthesis error":
					return resp, errors.New("private-error")
				case "guard revoked":
					revoked = true
				case "budget exhausted":
				default:
					resp.Content = "Ответ по данным"
				}
				return resp, nil
			})
			r := NewRunner(provider, newTestRegistry(page, rates, tasks), nil, nil, "topic", zap.NewNop())
			r.SetDiagnostics(service)
			r.SetExecutionGuard(func(context.Context) error {
				if revoked {
					return context.Canceled
				}
				return nil
			})
			ctx := i18n.WithLocale(context.Background(), language.Russian)
			if tt.name == "remote output" {
				ctx = skill.WithTurnTaint(ctx)
				skill.MarkRemoteOutputUsed(ctx)
			}
			spec := AgentSpec{ID: "agent", Type: AgentTypeGeneric, Task: "read", Tools: []string{"webfetch", "exchange_rate", "tasks"}}
			budget := Budget{MaxTurns: 5}
			if tt.name == "last turn" {
				budget.MaxTurns = 1
			}
			var shared atomic.Int64
			shared.Store(100)
			if tt.name == "budget exhausted" {
				shared.Store(3)
			}
			result := r.Run(ctx, spec, budget, &shared)
			if page.calls+rates.calls != tt.reads || tasks.calls != tt.writes || (providerCalls == len(tt.batches)+1) != tt.synthesize ||
				(result.Err == nil) != tt.success || strings.Contains(result.Output, "private-") {
				t.Fatalf("reads=%d writes=%d calls=%d result=%+v", page.calls+rates.calls, tasks.calls, providerCalls, result)
			}
			if revoked {
				if result.Output != "" || !errors.Is(result.Err, context.Canceled) {
					t.Fatalf("revoked run returned %+v", result)
				}
				return
			}
			if tt.success && (!strings.Contains(result.Output, "Ответ по данным") || result.Tokens != int64(len(tt.batches)+2)) {
				t.Fatalf("missing answer or usage: %+v", result)
			}
			if tt.name == "native partial" {
				if !strings.Contains(result.Output, "частич") {
					t.Fatalf("missing partial notice: %s", result.Output)
				}
			} else if !strings.Contains(result.Output, "HTTP 403") {
				t.Fatalf("missing HTTP notice: %s", result.Output)
			}
		})
	}
}
