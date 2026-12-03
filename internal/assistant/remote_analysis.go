package assistant

import (
	"context"
	"encoding/json"

	"github.com/iulita-ai/iulita/internal/llm"
)

// Remote output is untrusted even after redaction. Restrict subsequent tools
// server-side so injected text cannot write memory, send data or delegate work.
func remoteAnalysisToolAllowed(name string) bool {
	switch name {
	case "remote_exec", "remote_chain", "remote_status", "remote_cancel", "datetime", "ask_user":
		return true
	}
	return false
}

func remoteAnalysisTools(tools []llm.ToolDefinition) []llm.ToolDefinition {
	out := make([]llm.ToolDefinition, 0, len(tools))
	for _, tool := range tools {
		if remoteAnalysisToolAllowed(tool.Name) || tool.Name == "diagnose" {
			out = append(out, tool)
		}
	}
	return out
}

// remoteAnalysisInvocationAllowed narrows diagnostic reads to tool-proved native scope.
func (a *Assistant) remoteAnalysisInvocationAllowed(ctx context.Context, call llm.ToolCall) bool {
	if remoteAnalysisToolAllowed(call.Name) {
		return true
	}
	if call.Name != "diagnose" {
		return false
	}
	registered, ok := a.registry.Get(call.Name)
	if !ok {
		return false
	}
	scoped, ok := registered.(interface {
		AllowRemoteAnalysis(context.Context, json.RawMessage) bool
	})
	return ok && scoped.AllowRemoteAnalysis(ctx, call.Input)
}
