package agent

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/iulita-ai/iulita/internal/llm"
	"go.uber.org/zap"
)

func TestUnattendedActionPolicyBlocksWritesWithDiagnosticsDisabled(t *testing.T) {
	for _, name := range []string{"google_tasks", "google_calendar", "todoist", "craft_tasks", "tasks"} {
		t.Run(name, func(t *testing.T) {
			native := &guardSkill{name: name}
			runner := NewRunner(nil, newTestRegistry(native), nil, nil, "private-chat", zap.NewNop())
			runner.allowedTools = map[string]bool{name: true}
			for _, action := range []string{"create", "update", "delete", "complete", "invented"} {
				result, err := runner.executeToolChecked(WithReadOnlyTools(context.Background()), llm.ToolCall{ID: "call", Name: name, Input: json.RawMessage(`{"action":"` + action + `"}`)})
				if err != nil || !result.IsError || native.calls != 0 {
					t.Fatalf("unattended write invoked=%d action=%s err=%v", native.calls, action, err)
				}
			}
			readAction := "list"
			if name == "google_calendar" {
				readAction = "today"
			}
			result, err := runner.executeToolChecked(WithReadOnlyTools(context.Background()), llm.ToolCall{ID: "read", Name: name, Input: json.RawMessage(`{"action":"` + readAction + `"}`)})
			if err != nil || result.IsError || native.calls != 1 {
				t.Fatalf("reviewed read rejected=%d %s %v", native.calls, result.Content, err)
			}
		})
	}
}
