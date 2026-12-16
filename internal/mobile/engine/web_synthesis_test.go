package engine

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/webfetch"
)

func TestStrictMobilePageFailureAllowsOnlyOneFinalText(t *testing.T) {
	for _, tc := range []struct {
		name       string
		rounds     int
		keepAnswer bool
	}{
		{"prior read", 2, true},
		{"extra call", 2, false},
		{"no data", 1, false},
		{"not reviewed", 1, false},
		{"binding changed", 1, false},
		{"missing required tool", 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reg := skill.NewRegistry()
			reg.AddCapability("web")
			reg.Register(webfetch.New(nil)) // Builtin identity only. All I/O is stubbed.
			good := llm.ToolCall{ID: "one", Name: "webfetch", Input: json.RawMessage(`{"url":"https://a.example"}`)}
			failed := llm.ToolCall{ID: "two", Name: "webfetch", Input: json.RawMessage(`{"url":"https://private-url.example"}`)}
			reads, models := 0, 0
			tool := Tool{Definition: llm.ToolDefinition{Name: "webfetch"}, Revision: "fixture-v1", Effect: "read", Isolated: true, StrictDiagnosticProof: true,
				Execute: func(context.Context, conversations.Fence, json.RawMessage) (string, error) {
					t.Fatal("fallback executor reached")
					return "", nil
				},
				ExecuteResult: func(_ context.Context, _ conversations.Fence, input json.RawMessage) (skill.Result, error) {
					reads++
					if string(input) == string(good.Input) {
						proof := diagnostics.Success(diagnostics.VerifyResourceReadback, "fixture-read", time.Now())
						return skill.Result{Text: "verified data", Diagnostic: &proof}, nil
					}
					status := int64(403)
					failure := diagnostics.Result{
						Outcome: diagnostics.OutcomeFailed, DispatchState: diagnostics.Dispatched,
						EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationFailed,
						Cause: &diagnostics.Cause{Category: diagnostics.CategoryProvider, Code: diagnostics.CodeWebFetchFailed},
						Facts: []diagnostics.Fact{{Key: "http_status", Number: &status, Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"}},
					}
					return skill.Result{Text: "private-body", Diagnostic: &failure}, nil
				},
			}
			if tc.name != "not reviewed" {
				tool.PrepareWebSynthesis = func(req *llm.Request) (string, bool) { return skill.PrepareReadSynthesis(reg, req, "ru") }
			}
			calls := []llm.ToolCall{good, failed}
			if tc.name == "no data" {
				calls = calls[1:]
			}
			provider := providerFunc(func(_ context.Context, req llm.Request) (llm.Response, error) {
				models++
				if models == 1 {
					return llm.Response{ToolCalls: calls}, nil
				}
				if !req.SingleAttempt || len(req.Tools) != 0 || req.ForceTool != "" || req.RequireToolOutcome || !strings.Contains(req.SystemPrompt, skill.ReadSynthesisInstruction) {
					t.Fatal("additional actions available during final synthesis")
				}
				ex := req.ToolExchanges[0]
				if len(ex.Results) != 2 || ex.Results[0].Content != "verified data" || !ex.Results[1].IsError || strings.Contains(ex.Results[1].Content, "private-") || strings.Contains(string(ex.ToolCalls[1].Input), "private-") {
					t.Fatal("evidence was lost or failed source escaped")
				}
				if tc.name == "extra call" {
					return llm.Response{Content: "private-bad-answer", ToolCalls: []llm.ToolCall{failed}}, nil
				}
				return llm.Response{Content: "partial answer"}, nil
			})
			e, owner, chat := engineFixture(t, provider, nil)
			e.Catalog = func(context.Context, string) ([]Tool, error) {
				if tc.name == "binding changed" && reads == 2 {
					tool.Revision = "fixture-v2"
				}
				tools := []Tool{tool}
				if tc.name == "missing required tool" {
					required := tool
					required.Definition.Name = "required"
					tools = append(tools, required)
				}
				return tools, nil
			}
			if tc.name == "missing required tool" {
				e.SelectRequiredTool = func(string) string { return "required" }
			}
			accepted(t, e, owner, chat.ID, "read two pages")
			runOne(t, e, owner)
			page, _, err := e.Repo.Messages(t.Context(), owner, chat.ID, chat.Generation, 20, "")
			if err != nil || len(page) != 2 || models != tc.rounds || reads != len(calls) {
				t.Fatalf("unexpected execution: models=%d reads=%d messages=%d err=%v", models, reads, len(page), err)
			}
			if text := page[1].Text; strings.Contains(text, "partial answer") != tc.keepAnswer || strings.Contains(text, "private-") || strings.Count(text, "HTTP 403") != 1 {
				t.Fatalf("unexpected final result: %q", text)
			}
		})
	}
}
