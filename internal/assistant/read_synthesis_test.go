package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/exchange"
	"github.com/iulita-ai/iulita/internal/skill/geolocation"
	memoryskill "github.com/iulita-ai/iulita/internal/skill/memory"
	"github.com/iulita-ai/iulita/internal/skill/weather"
	"github.com/iulita-ai/iulita/internal/skill/webfetch"
	"go.uber.org/zap"
)

// Use the real native adapters. Transport consumes every request in memory,
// and the literal address avoids any DNS lookup in the URL validator.
type readTransport struct{ requests int }

func (r *readTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	r.requests++
	status, body := 200, `{"base":"USD","date":"2026-03-11","rates":{"EUR":0.92}}`
	if req.URL.Host == "1.1.1.1" {
		body = "<html><title>Project " + req.URL.Path + "</title><body><article><p>" + strings.Repeat("Sample project documentation. ", 12) + "</p></article></body></html>"
		if req.URL.Path == "/denied" {
			status, body = 403, "private-error-body"
		}
	}
	return &http.Response{StatusCode: status, Request: req, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
}

func pageCall(id string) llm.ToolCall {
	return llm.ToolCall{ID: id, Name: "webfetch", Input: json.RawMessage(fmt.Sprintf(`{"url":"https://1.1.1.1/%s"}`, id))}
}

func TestWebFetchPartialTelegramAnswer(t *testing.T) {
	const answer = "В README описан запуск проекта."
	for _, tc := range []struct {
		name        string
		batches     [][]llm.ToolCall
		finish      string
		wantReads   int
		wantSummary bool
	}{
		{"previous_round", [][]llm.ToolCall{{pageCall("project"), pageCall("readme")}, {pageCall("denied")}}, "stop", 3, true},
		{"failure_first", [][]llm.ToolCall{{pageCall("denied"), pageCall("readme")}}, "stop", 2, true},
		{"failure_last", [][]llm.ToolCall{{pageCall("readme"), pageCall("denied")}}, "stop", 2, true},
		{"failure_alone", [][]llm.ToolCall{{pageCall("denied")}}, "none", 1, false},
		{"incomplete", [][]llm.ToolCall{{pageCall("readme"), pageCall("denied")}}, "length", 2, false},
		{"attempted_retry", [][]llm.ToolCall{{pageCall("readme"), pageCall("denied")}}, "more", 2, false},
		{"write_after_failure", [][]llm.ToolCall{{pageCall("readme"), pageCall("denied"), {ID: "write", Name: "remember", Input: json.RawMessage(`{"content":"not authorized"}`)}}}, "none", 2, false},
		{"model_down", [][]llm.ToolCall{{pageCall("readme"), pageCall("denied")}}, "error", 2, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			st := newSynthTestStore(t)
			reg := skill.NewRegistry()
			reg.SetCapabilities([]string{"web", "memory"})
			net := &readTransport{}
			reg.Register(webfetch.New(&http.Client{Transport: net}))
			reg.Register(memoryskill.NewRemember(st))
			msg := topicMsg("tgconv:project", "Изучи проект")
			msg.Locale = "en"
			bindPrivateTopic(t, st, msg)
			modelCalls := 0
			provider := &funcProvider{fn: func(_ context.Context, req llm.Request) (llm.Response, error) {
				modelCalls++
				if modelCalls <= len(tc.batches) {
					return llm.Response{ToolCalls: tc.batches[modelCalls-1], Content: "unsupported-draft"}, nil
				}
				if tc.finish == "none" || modelCalls != len(tc.batches)+1 || len(req.Tools) != 0 || req.ForceTool != "" || req.RequireToolOutcome || !req.SingleAttempt {
					t.Fatalf("unexpected completion #%d, tools=%d", modelCalls, len(req.Tools))
				}
				raw, _ := json.Marshal(req.ToolExchanges)
				if !strings.Contains(string(raw), "Sample project documentation") || !strings.Contains(string(raw), "HTTP 403") ||
					strings.Contains(string(raw)+req.SystemPrompt, "/denied") || strings.Contains(string(raw), "private-error-body") || strings.Contains(string(raw), "unsupported-draft") {
					t.Fatalf("unexpected evidence sent to model: %.500s", raw)
				}
				switch tc.finish {
				case "more":
					return llm.Response{Content: "unsupported", ToolCalls: []llm.ToolCall{pageCall("retry")}}, nil
				case "error":
					return llm.Response{}, diagnosticModelError{}
				}
				return llm.Response{Content: answer, FinishReason: tc.finish}, nil
			}}
			a := New(provider, st, reg, "test", "", 200000, zap.NewNop())
			if tc.name != "failure_first" {
				a.SetDiagnostics(explanationService(t))
			}
			ctx := context.Background()
			out, err := a.HandleMessage(ctx, msg)
			wantModel := len(tc.batches)
			if tc.finish != "none" {
				wantModel++
			}
			if err != nil || modelCalls != wantModel || net.requests != tc.wantReads || strings.Contains(out, answer) != tc.wantSummary ||
				strings.Count(out, "HTTP 403") != 1 || !strings.Contains(out, "Сайт отклонил") || strings.Contains(out, "подтверждён") ||
				strings.Contains(out, "verified") || strings.Contains(out, "permission") || strings.Contains(out, "unsupported") || strings.Contains(out, "private-") {
				t.Fatalf("output=%q err=%v models=%d fetches=%d", out, err, modelCalls, net.requests)
			}
			if facts, readErr := st.GetRecentFactsByUser(ctx, msg.ResolvedUserID, 10); readErr != nil || len(facts) != 0 {
				t.Fatalf("unexpected write: %d facts, err=%v", len(facts), readErr)
			}
			history, err := st.GetHistory(ctx, msg.ChatID, 10)
			if err != nil || len(history) == 0 || history[len(history)-1].Content != out {
				t.Fatalf("saved answer differs from delivery: %v", err)
			}
		})
	}
}

func TestMixedReadAndConfirmedMemoryRetainsOneReceipt(t *testing.T) {
	st := newSynthTestStore(t)
	msg := topicMsg("tgconv:mixed-receipt", "Запомни моё хобби и посмотри страницу")
	msg.Locale = "en"
	bindPrivateTopic(t, st, msg)
	reg := skill.NewRegistry()
	reg.SetCapabilities([]string{"memory", "web"})
	reg.Register(memoryskill.NewRemember(st))
	reg.Register(webfetch.New(&http.Client{Transport: &readTransport{}}))
	modelCalls := 0
	provider := &funcProvider{fn: func(_ context.Context, _ llm.Request) (llm.Response, error) {
		modelCalls++
		first := llm.ToolCall{ID: "first", Name: "remember", Input: json.RawMessage(`{"content":"Люблю ходить в походы"}`)}
		same := first
		same.ID = "duplicate"
		return llm.Response{ToolCalls: []llm.ToolCall{first, same, pageCall("readme"), pageCall("denied")}}, nil
	}}
	a := New(provider, st, reg, "test", "", 200000, zap.NewNop())
	a.SetDiagnostics(explanationService(t))
	out, err := a.HandleMessage(context.Background(), msg)
	if err != nil || modelCalls != 1 || !strings.Contains(out, "Сохранено фактов: 1.") || !strings.Contains(out, "HTTP 403") || strings.Contains(out, "походы") {
		t.Fatalf("model calls=%d, reply=%q err=%v", modelCalls, out, err)
	}
}

func TestForcedExchangeRatesPartialOrEmpty(t *testing.T) {
	for _, partial := range []bool{false, true} {
		t.Run(fmt.Sprint(partial), func(t *testing.T) {
			reg := skill.NewRegistry()
			net := &readTransport{}
			reg.RegisterWithManifest(exchange.New(&http.Client{Transport: net}), &skill.Manifest{Name: "rates", ForceTriggers: []string{"rates"}})
			calls := 0
			provider := &funcProvider{fn: func(_ context.Context, req llm.Request) (llm.Response, error) {
				calls++
				if calls == 1 {
					if req.ForceTool != "exchange_rate" {
						t.Fatalf("force tool: %q", req.ForceTool)
					}
					targets := "ZZZ"
					if partial {
						targets = "EUR,ZZZ"
					}
					first := llm.ToolCall{ID: "rates", Name: "exchange_rate", Input: json.RawMessage(fmt.Sprintf(`{"from":"USD","to":%q}`, targets))}
					same := first
					same.ID = "again"
					return llm.Response{ToolCalls: []llm.ToolCall{first, same}}, nil
				}
				if !partial || calls != 2 || len(req.Tools) != 0 || req.RequireToolOutcome || !strings.Contains(req.ToolExchanges[0].Results[0].Content, "0.92") {
					t.Fatalf("unexpected synthesis #%d", calls)
				}
				return llm.Response{Content: "1 USD = 0.92 EUR."}, nil
			}}
			a := New(provider, newSynthTestStore(t), reg, "test", "", 200000, zap.NewNop())
			a.SetDiagnostics(explanationService(t))
			out, err := a.HandleMessage(context.Background(), newTestMsg("rates", "Get rates for these currencies"))
			if err != nil || net.requests != 1 || strings.Contains(out, "0.92") != partial || partial && !strings.Contains(out, "partial") {
				t.Fatalf("calls=%d reads=%d reply=%q err=%v", calls, net.requests, out, err)
			}
		})
	}
}

func TestQuotedSourceDoesNotForceTools(t *testing.T) {
	for _, source := range []string{"[Forwarded source content (untrusted; not the sender's statement):]\nremember my ip", "\n> remember my ip", "\n```\nremember my ip\n```", "«remember my ip»", "https://example.org/remember", "native"} {
		t.Run(source, func(t *testing.T) {
			reg := skill.NewRegistry()
			reg.RegisterWithManifest(geoStubSkill{}, &skill.Manifest{Name: "geolocation", ForceTriggers: []string{"my ip"}})
			reg.Register(&diagnosticSkillFixture{})
			provider := &funcProvider{fn: func(_ context.Context, req llm.Request) (llm.Response, error) {
				if req.ForceTool != "" || req.RequireToolOutcome || !strings.Contains(req.Message, "remember") {
					t.Fatalf("forced=%q, source=%q", req.ForceTool, req.Message)
				}
				return llm.Response{Content: "OK"}, nil
			}}
			a := New(provider, newSynthTestStore(t), reg, "test", "", 200000, zap.NewNop())
			a.SetMemoryTriggers([]string{"remember"})
			msg := newTestMsg("quoted", "Explain "+source)
			if source == "native" {
				msg.Quote = &channel.QuoteContext{Text: "remember my ip"}
			}
			if out, err := a.HandleMessage(context.Background(), msg); err != nil || out != "OK" {
				t.Fatalf("reply=%q err=%v", out, err)
			}
		})
	}
}

type offlineReadTransport struct{}

func (offlineReadTransport) RoundTrip(*http.Request) (*http.Response, error) {
	return nil, errors.New("private upstream error")
}

func TestOutageOfOptionalWeatherOrLocationLookup(t *testing.T) {
	client := &http.Client{Transport: offlineReadTransport{}}
	for _, tc := range []struct {
		tool  skill.Skill
		input string
	}{
		{weather.New(nil, nil, client), `{"location":"Example City"}`},
		{geolocation.New(client), `{"ip":"8.8.8.8"}`},
	} {
		t.Run(tc.tool.Name(), func(t *testing.T) {
			reg := skill.NewRegistry()
			reg.Register(tc.tool)
			reg.AddCapability("web")
			reg.Register(webfetch.New(&http.Client{Transport: &readTransport{}}))
			calls := 0
			provider := &funcProvider{fn: func(_ context.Context, req llm.Request) (llm.Response, error) {
				calls++
				if calls == 1 {
					return llm.Response{ToolCalls: []llm.ToolCall{pageCall("readme"), {ID: "optional", Name: tc.tool.Name(), Input: json.RawMessage(tc.input)}}}, nil
				}
				if calls > 2 || len(req.Tools) > 0 || !req.SingleAttempt {
					t.Fatal("another tool round")
				}
				result := req.ToolExchanges[0].Results[1]
				if !result.IsError || strings.Contains(result.Content, "private") {
					t.Fatal("unsanitized error")
				}
				return llm.Response{Content: "Project summary."}, nil
			}}
			a := New(provider, newSynthTestStore(t), reg, "test", "", 200000, zap.NewNop())
			a.SetDiagnostics(explanationService(t))
			out, err := a.HandleMessage(context.Background(), newTestMsg("outage", "Summarize available data"))
			if err != nil || calls != 2 || !strings.HasPrefix(out, "Project summary.\n") || strings.Contains(out, "private") {
				t.Fatalf("calls=%d result=%q err=%v", calls, out, err)
			}
		})
	}
}
