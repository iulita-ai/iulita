package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
	"go.uber.org/zap"
)

type diagnosticSkillFixture struct {
	calls   int
	outcome diagnostics.Result
}

func (*diagnosticSkillFixture) Name() string        { return "remember" }
func (*diagnosticSkillFixture) Description() string { return "fixture" }
func (*diagnosticSkillFixture) InputSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (s *diagnosticSkillFixture) Execute(context.Context, json.RawMessage) (string, error) {
	s.calls++
	return `{"status":"returned","private":"private-fixture-content"}`, nil
}
func (s *diagnosticSkillFixture) DiagnosticResult(context.Context, json.RawMessage, string, error) *diagnostics.Result {
	cloned := diagnostics.Normalize(s.outcome)
	return &cloned
}
func (*diagnosticSkillFixture) RequiredDiagnosticProof(json.RawMessage) diagnostics.VerificationScope {
	return diagnostics.VerifyResourceReadback
}

type diagnosticModelError struct{}

type unknownWriteFixture struct{ diagnosticSkillFixture }

func (*unknownWriteFixture) Name() string                            { return "http_request" }
func (*unknownWriteFixture) SkipLedgerDedup() bool                   { return true }
func (*unknownWriteFixture) SafeInputSummary(json.RawMessage) string { return "POST" }
func (*unknownWriteFixture) SuppressResultPreview() bool             { return true }

func TestNonForcedUnknownWriteCannotRunAnotherToolRound(t *testing.T) {
	for _, dispatch := range []diagnostics.DispatchState{diagnostics.Dispatched, diagnostics.DispatchUnknown} {
		for _, outcome := range []diagnostics.Outcome{diagnostics.OutcomeUnknown, diagnostics.OutcomePartial, diagnostics.OutcomeFailed, diagnostics.OutcomeUnverified} {
			t.Run(string(dispatch)+"/"+string(outcome), func(t *testing.T) {
				tool := &unknownWriteFixture{diagnosticSkillFixture{outcome: diagnostics.Result{Outcome: outcome, DispatchState: dispatch, EffectKind: diagnostics.EffectRemoteWrite, EffectState: diagnostics.EffectStateUnknown, Verification: diagnostics.VerificationUnverified}}}
				registry := skill.NewRegistry()
				registry.Register(tool)
				calls := 0
				provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
					calls++
					return llm.Response{ToolCalls: []llm.ToolCall{{ID: "call", Name: "http_request", Input: json.RawMessage(`{}`)}}}, nil
				}}
				a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
				a.SetDiagnostics(explanationService(t))
				_, err := a.HandleMessage(context.Background(), newTestMsg("chat", "perform the operation"))
				if err != nil || calls != 1 || tool.calls != 1 {
					t.Fatalf("ambiguous write repeated: model=%d tool=%d %v", calls, tool.calls, err)
				}
			})
		}
	}
}

func (diagnosticModelError) Error() string          { return "private-fixture-provider-payload" }
func (diagnosticModelError) ModelErrorCode() string { return "insufficient_balance" }

func explanationService(t *testing.T) *diagnostics.Service {
	t.Helper()
	service, err := diagnostics.NewService(nil, nil, diagnostics.Options{Observe: true, Explain: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close(context.Background()) })
	return service
}

func TestRequiredNativeNilErrorFailureStopsBeforeSynthesisOrRetry(t *testing.T) {
	tool := &diagnosticSkillFixture{outcome: diagnostics.Result{Outcome: diagnostics.OutcomeFailed, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationFailed, Cause: &diagnostics.Cause{Category: diagnostics.CategoryAuthentication, Code: "authentication_rejected"}}}
	registry := skill.NewRegistry()
	registry.Register(tool)
	providerCalls := 0
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		providerCalls++
		return llm.Response{ToolCalls: []llm.ToolCall{{ID: "call", Name: "remember", Input: json.RawMessage(`{}`)}}}, nil
	}}
	a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
	a.SetDiagnostics(explanationService(t))
	a.SetMemoryTriggers([]string{"remember"})
	text, err := a.HandleMessage(context.Background(), newTestMsg("chat", "remember my preference"))
	if err != nil || providerCalls != 1 || tool.calls != 1 || !strings.Contains(text, "authentication") || strings.Contains(text, "private-fixture-content") {
		t.Fatalf("native failure became success/retry or leaked output: %q err=%v models=%d tools=%d", text, err, providerCalls, tool.calls)
	}
}

func TestRequiredUnknownAndWeakerProofNeverTriggerAnotherCall(t *testing.T) {
	for _, outcome := range []diagnostics.Result{
		diagnostics.DefaultResult(nil),
		{Outcome: diagnostics.OutcomePending, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationNotApplicable},
		{Outcome: diagnostics.OutcomeSucceeded, DispatchState: diagnostics.Dispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationVerified, VerificationScope: diagnostics.VerifyProviderAck, VerifierRef: "provider_ack_v1", CheckedAt: time.Now().UTC()},
	} {
		tool := &diagnosticSkillFixture{outcome: outcome}
		registry := skill.NewRegistry()
		registry.Register(tool)
		calls := 0
		provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
			calls++
			return llm.Response{ToolCalls: []llm.ToolCall{{ID: "call", Name: "remember", Input: json.RawMessage(`{}`)}}}, nil
		}}
		a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
		a.SetDiagnostics(explanationService(t))
		a.SetMemoryTriggers([]string{"remember"})
		text, err := a.HandleMessage(context.Background(), newTestMsg("chat", "remember my preference"))
		if err != nil || calls != 1 || tool.calls != 1 || strings.Contains(text, "was verified") || strings.Contains(text, "private-fixture-content") {
			t.Fatalf("unverified mandatory action retried or promoted: %q err=%v models=%d tools=%d", text, err, calls, tool.calls)
		}
	}
}

func TestModelDownExplainsWithoutAnotherModelCall(t *testing.T) {
	for _, afterTool := range []bool{false, true} {
		t.Run(map[bool]string{false: "initial", true: "synthesis"}[afterTool], func(t *testing.T) {
			tool := &diagnosticSkillFixture{outcome: diagnostics.Result{Outcome: diagnostics.OutcomeSucceeded, DispatchState: diagnostics.Dispatched, EffectKind: diagnostics.EffectLocalWrite, EffectState: diagnostics.EffectConfirmed, Verification: diagnostics.VerificationVerified, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: "fixture_save_v1", CheckedAt: time.Now().UTC()}}
			registry := skill.NewRegistry()
			registry.Register(tool)
			calls := 0
			provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				if afterTool && calls == 1 {
					return llm.Response{ToolCalls: []llm.ToolCall{{ID: "call", Name: "remember", Input: json.RawMessage(`{}`)}}}, nil
				}
				return llm.Response{}, diagnosticModelError{}
			}}
			a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
			a.SetDiagnostics(explanationService(t))
			text, err := a.HandleMessage(context.Background(), newTestMsg("chat", "a request"))
			wantModels, wantTools := 1, 0
			if afterTool {
				wantModels, wantTools = 2, 1
			}
			if err != nil || calls != wantModels || tool.calls != wantTools || !strings.Contains(text, "balance") || strings.Contains(text, "private-fixture") {
				t.Fatalf("model failure was retried or leaked: %q err=%v models=%d tools=%d", text, err, calls, tool.calls)
			}
			if afterTool && !strings.Contains(text, "verified") {
				t.Fatal("confirmed effect was lost after synthesis failure")
			}
		})
	}
}

func TestDiagnosticDedupFreezesNativeProofAndOriginalTime(t *testing.T) {
	ledger := NewExplorationLedger()
	checked := time.Now().UTC().Add(-time.Hour)
	result := diagnostics.Result{Outcome: diagnostics.OutcomeUnknown, DispatchState: diagnostics.Dispatched, EffectKind: diagnostics.EffectRemoteWrite, EffectState: diagnostics.EffectStateUnknown, Verification: diagnostics.VerificationUnverified, CheckedAt: checked, NativeRef: &diagnostics.NativeRef{Kind: "mcp", ID: "original-native-id"}}
	observation := diagnostics.Observation{AttemptID: "original-attempt", ObservedAt: checked, Result: result}
	call := llm.ToolCall{ID: "first", Name: "fixture", Input: json.RawMessage(`{}`)}
	ledger.Record(call, llm.ToolResult{ToolCallID: call.ID, Content: "returned", Diagnostic: &result, Observation: &observation})
	result.NativeRef.ID = "mutated"
	observation.ObservedAt = time.Now()
	cloned, duplicate := ledger.DuplicateResult(llm.ToolCall{ID: "next", Name: call.Name, Input: call.Input})
	if !duplicate || cloned.ToolCallID != "next" || cloned.Diagnostic.NativeRef.ID != "original-native-id" || !cloned.Observation.ObservedAt.Equal(checked) || toolInvocationSatisfied(cloned) {
		t.Fatalf("cached unknown result became fresh or successful: %+v", cloned)
	}
}

type admissionEpochRepository struct {
	diagnostics.Repository
	bound bool
}

func (r *admissionEpochRepository) Epoch(context.Context, diagnostics.Scope) (uint64, error) {
	r.bound = true
	return 1, nil
}

func TestRootScopeIsBoundBeforeCancelledLifecycleAdmission(t *testing.T) {
	repo := &admissionEpochRepository{}
	cipher, err := config.NewEncryptor(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	service, err := diagnostics.NewService(repo, cipher, diagnostics.Options{Observe: true, Persist: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close(context.Background()) })
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		t.Fatal("cancelled admission reached the provider")
		return llm.Response{}, nil
	}}
	a := New(provider, newSynthTestStore(t), skill.NewRegistry(), "test", "", 200000, zap.NewNop())
	a.SetDiagnostics(service)
	msg := newTestMsg("web:owner", "request")
	msg.ResolvedUserID = "owner"
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.HandleMessage(ctx, msg); !errors.Is(err, context.Canceled) || !repo.bound {
		t.Fatalf("root scope did not precede lifecycle rejection: err=%v bound=%t", err, repo.bound)
	}
}

func TestOrdinaryReadNativeFailureCannotBecomeModelDone(t *testing.T) {
	tool := &diagnosticSkillFixture{outcome: diagnostics.Result{Outcome: diagnostics.OutcomeFailed, DispatchState: diagnostics.Dispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationFailed, Cause: &diagnostics.Cause{Category: diagnostics.CategoryAuthentication, Code: "authentication_failed"}}}
	registry := skill.NewRegistry()
	registry.Register(tool)
	calls := 0
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		calls++
		if calls == 1 {
			return llm.Response{ToolCalls: []llm.ToolCall{{ID: "read", Name: "remember", Input: json.RawMessage(`{}`)}}}, nil
		}
		return llm.Response{Content: "Done!"}, nil
	}}
	assistant := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
	assistant.SetDiagnostics(explanationService(t))
	text, err := assistant.HandleMessage(context.Background(), newTestMsg("chat", "check available information"))
	if err != nil || calls != 1 || tool.calls != 1 || strings.Contains(text, "Done!") || !strings.Contains(text, "authentication") {
		t.Fatalf("known native failure synthesized as success=%q models=%d err=%v", text, calls, err)
	}
}

type failedReadAfterWrite struct{ diagnosticSkillFixture }

func (*failedReadAfterWrite) Name() string { return "google_tasks" }

func TestRootFailureSummaryPreservesEarlierConfirmedWrite(t *testing.T) {
	write := &diagnosticSkillFixture{outcome: diagnostics.Result{Outcome: diagnostics.OutcomeSucceeded, DispatchState: diagnostics.Dispatched, EffectKind: diagnostics.EffectLocalWrite, EffectState: diagnostics.EffectConfirmed, Verification: diagnostics.VerificationVerified, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: "synthetic-write-v1", CheckedAt: time.Now().UTC()}}
	read := &failedReadAfterWrite{diagnosticSkillFixture{outcome: diagnostics.Result{Outcome: diagnostics.OutcomeFailed, DispatchState: diagnostics.Dispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationFailed, Cause: &diagnostics.Cause{Category: diagnostics.CategoryAuthentication, Code: "authentication_failed"}}}}
	registry := skill.NewRegistry()
	registry.Register(write)
	registry.Register(read)
	calls := 0
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		calls++
		return llm.Response{ToolCalls: []llm.ToolCall{{ID: "write", Name: "remember", Input: json.RawMessage(`{}`)}, {ID: "read", Name: "google_tasks", Input: json.RawMessage(`{"action":"list"}`)}}}, nil
	}}
	assistant := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
	assistant.SetDiagnostics(explanationService(t))
	text, err := assistant.HandleMessage(context.Background(), newTestMsg("chat", "gather information"))
	if err != nil || calls != 1 || write.calls != 1 || read.calls != 1 || !strings.Contains(text, "verified") || !strings.Contains(text, "authentication") || strings.Count(text, "authentication") != 1 {
		t.Fatalf("root summary lost evidence or duplicated failure=%q models=%d err=%v", text, calls, err)
	}
}
