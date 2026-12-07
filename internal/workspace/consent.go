package workspace

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/mobile/engine"
	"github.com/iulita-ai/iulita/internal/security"
	"github.com/iulita-ai/iulita/internal/skill"
)

// ViewVerifier checks that a proof is bound to the originating live browser view.
type ViewVerifier func(owner, session, proof, conversation string, generation uint64) bool

// SetViewVerifier connects the workspace runtime to the dashboard's active view registry.
func (s *Service) SetViewVerifier(verify ViewVerifier) { s.views.Store(&verify) }

// VerifiedView checks the current owner, browser session, conversation and generation.
func (s *Service) VerifiedView(owner, session, proof, conversation string, generation uint64) bool {
	verify := s.views.Load()
	return verify != nil && (*verify)(owner, session, proof, conversation, generation)
}

type browserPreview struct {
	owner, conversation, text string
	generation                uint64
}

func (s *Service) showBrowserPrompt(prompt conversations.Prompt, text string) func() {
	s.previews.Store(prompt.ID, browserPreview{prompt.OwnerID, prompt.ConversationID, text, prompt.Generation})
	s.changes.notify(prompt.OwnerID)
	return func() {
		s.previews.Delete(prompt.ID)
		s.changes.notify(prompt.OwnerID)
	}
}

// BrowserPreview returns an ephemeral consent preview while its operation still owns the view.
func (s *Service) BrowserPreview(p conversations.Prompt) (string, bool) {
	raw, ok := s.previews.Load(p.ID)
	if !ok {
		return "", false
	}
	value, ok := raw.(browserPreview)
	if !ok {
		return "", false
	}
	return value.text, value.owner == p.OwnerID && value.conversation == p.ConversationID && value.generation == p.Generation
}

type workspaceFactWriter interface {
	SaveWorkspaceAnswer(context.Context, string, string, string, string, uint64) (int64, error)
}

func rememberBrowserTool(registry *skill.Registry, writer workspaceFactWriter) (engine.Tool, bool) {
	registered, enabled := registry.Get("remember")
	if !enabled {
		return engine.Tool{}, false
	}
	binding, ok := registry.NativeBinding(registered)
	if !ok {
		return engine.Tool{}, false
	}
	decode := func(input json.RawMessage) string {
		var body struct {
			Fact string `json:"fact"`
		}
		if json.Unmarshal(input, &body) != nil || len(body.Fact) > 1200 {
			return ""
		}
		return strings.TrimSpace(security.RedactSensitiveText(body.Fact))
	}
	return engine.Tool{
		Definition: llm.ToolDefinition{Name: "remember", Description: "Save one exact fact to account memory after explicit user confirmation.",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"fact":{"type":"string","maxLength":1200}},"required":["fact"],"additionalProperties":false}`)},
		Effect: "mutating", Revision: "workspace-memory-v1:" + binding, InteractiveOnly: true,
		Actions: map[string]skill.ActionPolicy{"": {Effect: "mutating", Confirmation: true}}, RequiredScopes: []string{"chats:write"},
		Validate: func(input json.RawMessage) bool { return decode(input) != "" },
		Execute: func(ctx context.Context, f conversations.Fence, input json.RawMessage) (string, error) {
			active, enabled := registry.Get("remember")
			content := decode(input)
			if !enabled || active != registered || content == "" {
				return "", engine.Rejection{}
			}
			authority := engine.AuthorityFrom(ctx)
			if _, err := writer.SaveWorkspaceAnswer(ctx, f.OwnerID, f.ConversationID, f.TurnID+":"+engine.OperationID(ctx), content, authority.OwnerEpoch); err != nil {
				return "", err
			}
			return `{"state":"saved"}`, nil
		},
	}, true
}
