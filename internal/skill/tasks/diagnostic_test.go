package tasks

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
	"go.uber.org/zap"
)

type richDiagnosticProvider struct {
	mockProvider
	richCalls int
}

func (*richDiagnosticProvider) Description() string { return "native task fixture" }
func (*richDiagnosticProvider) InputSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (p *richDiagnosticProvider) ExecuteResult(context.Context, json.RawMessage) (skill.Result, error) {
	p.richCalls++
	native := diagnostics.Result{Outcome: diagnostics.OutcomeFailed, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationFailed, Cause: &diagnostics.Cause{Category: diagnostics.CategoryAuthentication, Code: "authentication_failed"}}
	return skill.Result{Text: "native refusal", Diagnostic: &native}, nil
}

func TestProviderPassThroughUsesSharedInvocationAndPreservesNativeFailure(t *testing.T) {
	provider := &richDiagnosticProvider{mockProvider: mockProvider{name: "todoist", result: "misleading legacy result"}}
	registry := &mockRegistry{available: map[string]bool{"todoist": true}}
	tool := NewSkill(registry, zap.NewNop())
	tool.RegisterProvider("todoist", "", provider)
	result, err := skill.Invoke(context.Background(), tool, json.RawMessage(`{"action":"provider","provider":"todoist","provider_input":{"action":"projects"}}`))
	if err != nil || provider.richCalls != 1 || provider.lastIn != nil || result.Diagnostic == nil || result.Diagnostic.Outcome != diagnostics.OutcomeFailed || result.Diagnostic.Cause.Code != "authentication_failed" {
		t.Fatalf("provider semantic failure lost=%+v calls=%d err=%v", result, provider.richCalls, err)
	}
}
