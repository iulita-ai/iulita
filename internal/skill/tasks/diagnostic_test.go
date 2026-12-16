package tasks

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
	"go.uber.org/zap"
)

type richDiagnosticProvider struct {
	mockProvider
	richCalls   int
	unavailable bool
}

func (*richDiagnosticProvider) Description() string { return "native task fixture" }
func (*richDiagnosticProvider) InputSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (p *richDiagnosticProvider) ExecuteResult(context.Context, json.RawMessage) (skill.Result, error) {
	p.richCalls++
	native := diagnostics.Result{Outcome: diagnostics.OutcomeFailed, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationFailed, Cause: &diagnostics.Cause{Category: diagnostics.CategoryAuthentication, Code: "authentication_failed"}}
	if p.unavailable {
		native.DispatchState = diagnostics.Dispatched
		native.Cause = &diagnostics.Cause{Category: diagnostics.CategoryProvider, Code: "provider_unavailable"}
	}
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

func TestOverviewRetainsOnlyVerifiedProviderData(t *testing.T) {
	for _, action := range []string{"overview", "list"} {
		t.Run(action, func(t *testing.T) {
			good := &mockProvider{name: "todoist", result: "buy milk"}
			bad := &mockProvider{name: "google_tasks", result: "raw payload", err: errors.New("https://private.test/?token=secret")}
			refusal := &richDiagnosticProvider{mockProvider: mockProvider{name: "craft_tasks"}, unavailable: true}
			tool, reg := setupSkill(good, bad)
			reg.available[refusal.name] = true
			tool.RegisterProvider(refusal.name, "", refusal)
			input := json.RawMessage(`{"action":"` + action + `"}`)
			for _, keepGood := range []bool{true, false} {
				reg.available[good.name] = keepGood
				res, err := skill.Invoke(context.Background(), tool, input)
				if err != nil || skill.IsPartialRead(tool.Name(), input, *res.Diagnostic) != keepGood ||
					strings.Contains(res.Text, "buy milk") != keepGood || strings.Contains(res.Text, "raw payload") ||
					strings.Contains(res.Text, "private.test") || strings.Contains(res.Text, "native refusal") ||
					strings.Count(res.Text, "Task list unavailable.") != 2 {
					t.Fatalf("keepGood=%t: %+v %q %v", keepGood, res.Diagnostic, res.Text, err)
				}
				if !keepGood && res.Diagnostic.Outcome != diagnostics.OutcomeFailed {
					t.Fatalf("all failed: %+v", res.Diagnostic)
				}
			}
			if refusal.richCalls != 2 {
				t.Fatalf("unexpected provider calls: %d", refusal.richCalls)
			}
		})
	}
}

func TestTaskOverviewDoesNotMaskLostAuthorization(t *testing.T) {
	tool, reg := setupSkill(&mockProvider{name: "todoist", result: "buy milk"})
	refusal := &richDiagnosticProvider{mockProvider: mockProvider{name: "google_tasks"}}
	reg.available[refusal.name] = true
	tool.RegisterProvider(refusal.name, "", refusal)
	res, err := skill.Invoke(context.Background(), tool, json.RawMessage(`{"action":"overview"}`))
	if err != nil || res.Text != "" || res.Diagnostic.Outcome != diagnostics.OutcomeFailed || res.Diagnostic.Cause.Code != "authentication_failed" {
		t.Fatalf("authorization failure lost: %+v %q %v", res.Diagnostic, res.Text, err)
	}
}
