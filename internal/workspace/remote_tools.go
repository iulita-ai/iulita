package workspace

import (
	"context"
	"encoding/json"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/mobile/engine"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
	"github.com/iulita-ai/iulita/internal/skill/mcp"
	"github.com/iulita-ai/iulita/internal/skill/remoteaccess"
)

// remoteTools exposes only Iulita's built-in owner-scoped dispatchers.
// The chat opt-in is independent of permission to read account memory.
func remoteTools(registry *skill.Registry) []engine.Tool {
	var tools []engine.Tool
	for _, registered := range registry.EnabledSkills() {
		effect := "unknown"
		var instructions string
		switch s := registered.(type) {
		case *remoteaccess.Skill:
			switch s.Name() {
			case "remote_status":
				effect = "read"
				instructions = remoteaccess.Manifest().SystemPrompt
			case "remote_exec", "remote_chain", "remote_files", "remote_background", "remote_runbook", "remote_cancel":
			default:
				continue
			}
		case *mcp.Skill:
			if s.Service == nil {
				continue
			}
			effect = s.NativePolicy().Actions[""].Effect
			if s.Action == "connections" {
				instructions = mcp.Manifest().SystemPrompt
			}
		default:
			continue
		}
		binding, ok := registry.NativeBinding(registered)
		if !ok {
			continue
		}
		tool := engine.Tool{
			Definition: llm.ToolDefinition{Name: registered.Name(), Description: registered.Description(), InputSchema: registered.InputSchema()},
			Revision:   "workspace-remote-v1:" + binding, Effect: effect, Isolated: true, InteractiveOnly: true,
			RequiredScopes: []string{"chats:write"}, RequiresFullAccess: true, InternalConfirmations: true,
			Instructions: instructions, StrictDiagnosticProof: true,
			ExecuteResult: func(ctx context.Context, f conversations.Fence, input json.RawMessage) (skill.Result, error) {
				a := engine.AuthorityFrom(ctx)
				current, enabled := registry.NativeBinding(registered)
				if !enabled || current != binding || a.PrincipalType != principal || a.OwnerID != f.OwnerID ||
					!interact.FullAccess(ctx, f.OwnerID) {
					return skill.Result{}, engine.Rejection{}
				}
				ctx = skill.WithUserID(ctx, f.OwnerID)
				ctx = mcpclient.WithScope(ctx, mcpclient.Scope{OwnerID: f.OwnerID, CallerID: "native", ConversationID: "workspace:" + f.ConversationID, Private: true})
				result, err := skill.Invoke(ctx, registered, input)
				if err != nil && result.Diagnostic != nil && result.Diagnostic.DispatchState == diagnostics.NotDispatched {
					return skill.Result{}, engine.Rejection{}
				}
				return result, err
			},
		}
		tool.Execute = func(ctx context.Context, f conversations.Fence, input json.RawMessage) (string, error) {
			result, err := tool.ExecuteResult(ctx, f, input)
			return result.Text, err
		}
		tools = append(tools, tool)
	}
	return tools
}
