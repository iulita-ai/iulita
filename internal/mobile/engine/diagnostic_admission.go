package engine

import (
	"context"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/llm"
)

func mobileAdmissionResult(ctx context.Context, call llm.ToolCall, message, code string) llm.ToolResult {
	category := diagnostics.CategoryPolicy
	if code == "invalid_input" {
		category = diagnostics.CategoryValidation
	}
	native := diagnostics.Result{Outcome: diagnostics.OutcomeBlocked, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationUnverified, Cause: &diagnostics.Cause{Category: category, Code: code}}
	callCtx, observation := diagnostics.Begin(ctx, diagnostics.FamilyForTool(call.Name), "admission")
	finished := diagnostics.End(callCtx, observation, native)
	return llm.ToolResult{ToolCallID: call.ID, Content: message, IsError: true, Diagnostic: &native, Observation: &finished}
}
