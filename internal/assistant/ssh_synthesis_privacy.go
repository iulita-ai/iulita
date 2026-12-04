package assistant

import (
	"context"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
)

// A diagnostic fact alone is not continuing permission to share output.
func sshSynthesisRevalidate(ctx context.Context, call llm.ToolCall, result llm.ToolResult) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if !sshNativeReceipt(ctx, call, result) || (call.Name != "remote_exec" && call.Name != "remote_chain") || result.ModelOutputRevalidate == nil || !skill.RemoteOutputUsedInTurn(ctx) || !sshOutputAvailable(result.Diagnostic) || !sshOutputAvailable(&result.Observation.Result) {
		return diagnostics.ErrAuthorization
	}
	scope, ok := diagnostics.ScopeFrom(ctx)
	service := diagnostics.ServiceFrom(ctx)
	if !ok || service == nil {
		return diagnostics.ErrAuthorization
	}
	if err := service.ValidateScope(ctx, scope); err != nil {
		return err
	}
	if err := diagnostics.CheckAuthority(ctx); err != nil {
		return err
	}
	return result.ModelOutputRevalidate(ctx)
}
