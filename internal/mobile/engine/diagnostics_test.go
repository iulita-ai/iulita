package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/skill"
)

func TestRequiredNativeBusinessFailureAndUnknownNeverRetry(t *testing.T) {
	for _, native := range []diagnostics.Result{
		{Outcome: diagnostics.OutcomeFailed, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationFailed, Cause: &diagnostics.Cause{Category: diagnostics.CategoryAuthentication, Code: "authentication_rejected"}},
		diagnostics.DefaultResult(nil),
	} {
		t.Run(string(native.Outcome), func(t *testing.T) {
			var models, tools atomic.Int32
			tool := Tool{Definition: llm.ToolDefinition{Name: "native_action", InputSchema: json.RawMessage(`{"type":"object"}`)}, Revision: "native-v1", Effect: "mutating", Isolated: true, StrictDiagnosticProof: true,
				Execute: func(context.Context, conversations.Fence, json.RawMessage) (string, error) {
					t.Fatal("rich adapter fell back to legacy Execute")
					return "", nil
				},
				ExecuteResult: func(context.Context, conversations.Fence, json.RawMessage) (skill.Result, error) {
					tools.Add(1)
					return skill.Result{Text: "private-native-output", Diagnostic: &native}, nil
				},
				NormalizeResult: func(context.Context, json.RawMessage, string, error) *diagnostics.Result { return &native },
			}
			provider := providerFunc(func(context.Context, llm.Request) (llm.Response, error) {
				models.Add(1)
				return llm.Response{ToolCalls: []llm.ToolCall{{ID: "call", Name: "native_action", Input: json.RawMessage(`{}`)}}}, nil
			})
			e, owner, conversation := engineFixture(t, provider, []Tool{tool})
			e.SelectRequiredTool = func(string) string { return "native_action" }
			accepted(t, e, owner, conversation.ID, "perform the action")
			runOne(t, e, owner)
			if models.Load() != 1 || tools.Load() != 1 {
				t.Fatalf("native action repeated: models=%d tools=%d", models.Load(), tools.Load())
			}
			page, _, err := e.Repo.Messages(context.Background(), owner, conversation.ID, conversation.Generation, 20, "")
			if err != nil {
				t.Fatal(err)
			}
			for _, message := range page {
				if strings.Contains(message.Text, "private-native-output") {
					t.Fatal("private result reached failure explanation")
				}
			}
		})
	}
}

func TestMobileModelFailureKeepsNativeOwnerAndGenerationWithoutSynthesis(t *testing.T) {
	var calls int
	var seen diagnostics.Scope
	provider := providerFunc(func(ctx context.Context, _ llm.Request) (llm.Response, error) {
		calls++
		var valid bool
		seen, valid = diagnostics.ScopeFrom(ctx)
		if !valid || diagnostics.ServiceFrom(ctx) == nil || diagnostics.TraceFrom(ctx).Source != "mobile" {
			t.Fatal("mobile LLM send lost authenticated diagnostics context")
		}
		return llm.Response{}, &llm.DiagnosticHTTPError{Status: 401}
	})
	e, owner, conversation := engineFixture(t, provider, nil)
	service, err := diagnostics.NewService(nil, nil, diagnostics.Options{Observe: true, Explain: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close(context.Background()) })
	e.SetDiagnostics(service)
	accepted(t, e, owner, conversation.ID, "request")
	runOne(t, e, owner)
	if calls != 1 || seen.OwnerID != owner || seen.CallerID != owner || seen.ConversationID != conversation.ID || seen.Generation != conversation.Generation || seen.Domain != diagnostics.DomainMobile || !seen.Private {
		t.Fatalf("mobile diagnostics authority changed: calls=%d scope=%+v", calls, seen)
	}
	page, _, err := e.Repo.Messages(context.Background(), owner, conversation.ID, conversation.Generation, 20, "")
	if err != nil || len(page) != 2 || page[1].Role != "assistant" || page[1].Text == "" {
		t.Fatalf("provider failure had no deterministic owner response: %+v err=%v", page, err)
	}
}

func TestMobileDedupPreservesNativeProofAndOriginalObservation(t *testing.T) {
	checked := time.Now().UTC().Add(-time.Hour)
	native := diagnostics.Success(diagnostics.VerifyResourceReadback, "fixture-read-v1", checked)
	observation := diagnostics.Observation{AttemptID: "native-attempt", ObservedAt: checked, Result: native}
	tools, models := 0, 0
	tool := Tool{Definition: llm.ToolDefinition{Name: "native_read", InputSchema: json.RawMessage(`{"type":"object"}`)}, Revision: "native-v1", Effect: "read", Isolated: true,
		Execute: func(context.Context, conversations.Fence, json.RawMessage) (string, error) {
			t.Fatal("legacy executor called")
			return "", nil
		},
		ExecuteResult: func(context.Context, conversations.Fence, json.RawMessage) (skill.Result, error) {
			tools++
			return skill.Result{Text: "native result", Diagnostic: &native, Observation: &observation}, nil
		},
		NormalizeResult: func(context.Context, json.RawMessage, string, error) *diagnostics.Result {
			t.Fatal("cached output was reinterpreted as fresh evidence")
			return nil
		},
	}
	provider := providerFunc(func(_ context.Context, req llm.Request) (llm.Response, error) {
		models++
		if models < 3 {
			return llm.Response{ToolCalls: []llm.ToolCall{{ID: fmt.Sprint(models), Name: "native_read", Input: json.RawMessage(`{}`)}}}, nil
		}
		if len(req.ToolExchanges) != 2 {
			t.Fatal("missing original and cached exchanges")
		}
		original, cached := req.ToolExchanges[0].Results[0], req.ToolExchanges[1].Results[0]
		if cached.ToolCallID != "2" || cached.Diagnostic == nil || !cached.Diagnostic.CheckedAt.Equal(checked) || cached.Observation == nil || cached.Observation.AttemptID != original.Observation.AttemptID || !cached.Observation.ObservedAt.Equal(checked) {
			t.Fatalf("cached result lost proof or became fresh: %+v", cached)
		}
		return llm.Response{Content: "done"}, nil
	})
	e, owner, conversation := engineFixture(t, provider, []Tool{tool})
	accepted(t, e, owner, conversation.ID, "request")
	runOne(t, e, owner)
	if tools != 1 || models != 3 {
		t.Fatalf("native read repeated: tools=%d models=%d", tools, models)
	}
}
