package skill

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/llm"
)

func TestReadSynthesisOnlyAdmitsReviewedReads(t *testing.T) {
	for _, tc := range []struct {
		name, input string
		want        bool
	}{
		{"tasks", `{"action":"overview"}`, true},
		{"tasks", `{"action":"provider"}`, false},
		{"tasks", `{"action":"list","Action":"create"}`, false},
		{"tasks", `{"action":"create","action":null}`, false},
		{"reminders", `{"action":"list"}`, true},
		{"reminders", `{"action":"delete"}`, false},
		{"google_tasks", `{"action":"list"}`, true},
		{"google_tasks", `{"action":"create"}`, false},
		{"google_calendar", `{"action":"today"}`, true},
		{"google_auth", `{"action":"list_accounts"}`, false},
		{"todoist", `{"action":"list"}`, true},
		{"todoist", `{"action":"complete"}`, false},
		{"slack_search", `{}`, true},
		{"craft_read", `{}`, true},
		{"craft_write", `{}`, false},
		{"weather", `{}`, true},
		{"geolocation", `{"query":"Rome"}`, true},
		{"remember", `{}`, false},
		{"remote_exec", `{}`, false},
		{"mcp_connections", `{}`, false},
		{"http_request", `{"method":"GET"}`, false},
	} {
		reg := NewRegistry()
		s := &mockSkill{name: tc.name}
		call := llm.ToolCall{ID: "first", Name: tc.name, Input: json.RawMessage(tc.input)}
		reg.RegisterExternalWithManifest(s, nil)
		if IsSynthesisRead(reg, call) {
			t.Fatalf("external %s trusted", tc.name)
		}
		reg.Register(s)
		if IsSynthesisRead(reg, call) != tc.want {
			t.Errorf("unexpected classification for %s %s", tc.name, tc.input)
		}
		reg.DisableSkill(s.Name())
		if IsSynthesisRead(reg, call) {
			t.Fatalf("disabled %s trusted", tc.name)
		}
	}
}

func TestReadSynthesisRejectsUnprovenOrRestrictedData(t *testing.T) {
	reg := NewRegistry()
	reg.Register(&mockSkill{name: "slack_search"})
	good := diagnostics.Success(diagnostics.VerifyResourceReadback, "fixture-v1", time.Now())
	failed := diagnostics.Result{Outcome: diagnostics.OutcomeFailed, DispatchState: diagnostics.Dispatched,
		EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationFailed,
		Cause: &diagnostics.Cause{Category: diagnostics.CategoryRateLimit, Code: "provider_rate_limited"}}
	for _, tc := range []string{"allowed", "pending", "error", "empty", "identity", "opaque", "private", "cancelled", "permission", "unverified", "weak", "different_effect", "no_proof", "verbatim"} {
		t.Run(tc, func(t *testing.T) {
			d, f := good.Clone(), failed.Clone()
			source := llm.ToolResult{ToolCallID: "read", Content: "evidence", Diagnostic: &d}
			switch tc {
			case "pending":
				source.PendingApproval = true
			case "error":
				source.IsError = true
			case "empty":
				source.Content = " "
			case "identity":
				source.ToolCallID = "missing"
			case "opaque":
				source.Terminal = true
			case "private":
				source.ModelOutputRevalidate = func(context.Context) error { return nil }
			case "cancelled":
				f = diagnostics.DefaultResult(context.Canceled)
			case "permission":
				f.Cause = &diagnostics.Cause{Category: diagnostics.CategoryAuthorization, Code: "scope_missing"}
			case "unverified":
				d = diagnostics.DefaultResult(nil)
			case "weak":
				d.VerificationScope = diagnostics.VerifyProviderAck
			case "different_effect":
				d.EffectKind, d.EffectState = diagnostics.EffectRemoteWrite, diagnostics.EffectConfirmed
			case "no_proof":
				source.Diagnostic = nil
			case "verbatim":
				source.Verbatim = true
			}
			req := llm.Request{Tools: []llm.ToolDefinition{{Name: "slack_search"}}, ToolExchanges: []llm.ToolExchange{{
				ToolCalls: []llm.ToolCall{{ID: "read", Name: "slack_search"}, {ID: "failed", Name: "slack_search", Input: json.RawMessage(`{"query":"secret"}`)}},
				Results:   []llm.ToolResult{source, {ToolCallID: "failed", Content: "secret error", Diagnostic: &f}},
			}}}
			notice, ok := PrepareReadSynthesis(reg, &req, "ru")
			if ok != (tc == "allowed") {
				t.Fatalf("got %t, %q", ok, notice)
			}
			if ok {
				ex := req.ToolExchanges[0]
				if !req.SingleAttempt || len(req.Tools) > 0 || !ex.Results[1].IsError || ex.Results[1].Content != notice || strings.Contains(string(ex.ToolCalls[1].Input)+notice, "secret") {
					t.Fatal("unsafe or repeatable synthesis")
				}
			} else if req.SingleAttempt || len(req.Tools) == 0 {
				t.Fatal("failed validation modified request")
			}
		})
	}
}
