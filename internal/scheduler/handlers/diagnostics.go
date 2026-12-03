package handlers

import (
	"context"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/llm"
)

func diagnosticComplete(ctx context.Context, provider llm.Provider, request llm.Request) (llm.Response, error) {
	ctx, observation := diagnostics.Begin(ctx, diagnostics.FamilyLLM, "background_completion")
	response, err := provider.Complete(ctx, request)
	diagnostics.End(ctx, observation, llm.DiagnosticResult(err))
	if service := diagnostics.ServiceFrom(ctx); service != nil {
		if _, valid := diagnostics.ScopeFrom(ctx); !valid && err != nil {
			service.ObserveAggregate(diagnostics.FamilyLLM, diagnostics.CategoryUnknown)
		}
	}
	return response, err
}

func diagnosticEmbedding(ctx context.Context, provider llm.EmbeddingProvider, texts []string) ([][]float32, error) {
	ctx, observation := diagnostics.Begin(ctx, diagnostics.FamilyLLM, "background_embedding")
	vectors, err := provider.Embed(ctx, texts)
	diagnostics.End(ctx, observation, llm.DiagnosticResult(err))
	if service := diagnostics.ServiceFrom(ctx); service != nil {
		if _, valid := diagnostics.ScopeFrom(ctx); !valid && err != nil {
			service.ObserveAggregate(diagnostics.FamilyLLM, diagnostics.CategoryUnknown)
		}
	}
	return vectors, err
}
