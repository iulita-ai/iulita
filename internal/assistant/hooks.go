package assistant

import (
	"context"

	"go.uber.org/zap"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
)

// PreprocessorHook runs before the LLM call, modifying the incoming message.
type PreprocessorHook interface {
	Name() string
	Process(ctx context.Context, msg *channel.IncomingMessage) error
}

// PostprocessorHook runs after the LLM call, modifying the response text.
type PostprocessorHook interface {
	Name() string
	Process(ctx context.Context, response *string) error
}

// runPreHooks executes all registered preprocessor hooks in order.
func (a *Assistant) runPreHooks(ctx context.Context, msg *channel.IncomingMessage) {
	for _, h := range a.preHooks {
		callCtx, observation := diagnostics.Begin(ctx, diagnostics.FamilyLocal, "preprocess")
		err := h.Process(callCtx, msg)
		diagnostics.End(callCtx, observation, diagnostics.DefaultResult(err))
		if err != nil {
			a.logger.Warn("pre-hook failed", zap.String("hook", h.Name()), zap.Error(err))
		}
	}
}

// runPostHooks executes all registered postprocessor hooks in order.
func (a *Assistant) runPostHooks(ctx context.Context, response *string) {
	if skill.RemoteOutputUsedInTurn(ctx) {
		return
	}
	for _, h := range a.postHooks {
		callCtx, observation := diagnostics.Begin(ctx, diagnostics.FamilyLocal, "postprocess")
		err := h.Process(callCtx, response)
		diagnostics.End(callCtx, observation, diagnostics.DefaultResult(err))
		if err != nil {
			a.logger.Warn("post-hook failed", zap.String("hook", h.Name()), zap.Error(err))
		}
	}
}
