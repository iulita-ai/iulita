package dashboard

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/security"
	"github.com/iulita-ai/iulita/internal/workspace"
)

type workspacePrompt struct {
	ID          string                 `json:"id"`
	Turn        string                 `json:"turn"`
	Generation  uint64                 `json:"generation"`
	Question    string                 `json:"question"`
	Choices     []conversations.Choice `json:"choices"`
	AllowText   bool                   `json:"allow_text"`
	ExpiresAt   time.Time              `json:"expires_at"`
	Kind        string                 `json:"kind"`
	Preview     string                 `json:"preview,omitempty"`
	Operation   string                 `json:"operation,omitempty"`
	Nonce       string                 `json:"nonce,omitempty"`
	Fingerprint []byte                 `json:"fingerprint,omitempty"`
	CanReissue  bool                   `json:"can_reissue,omitempty"`
}

func (w workspaceAPI) visibleWorkspacePrompts(c *fiber.Ctx, prompts []conversations.Prompt) []workspacePrompt {
	out := make([]workspacePrompt, 0, len(prompts))
	claims := auth.GetClaims(c)
	view := c.Get("X-Iulita-View")
	for i := range prompts {
		p := &prompts[i]
		item := workspacePrompt{ID: p.ID, Turn: p.TurnID, Generation: p.Generation, ExpiresAt: p.ExpiresAt, Kind: p.Kind}
		if p.Kind == "confirmation" {
			preview, available := w.service.BrowserPreview(*p)
			current := w.server.workspaceViews.permits(claims, view, p.ConversationID, p.Generation)
			if available && current && p.ExpectedDevice == view && p.ExpectedFamily == claims.SessionID {
				item.Question = security.RedactSensitiveText(p.Question)
				item.Preview = security.RedactSensitiveText(preview)
				item.Operation, item.Nonce, item.Fingerprint = p.OperationID, p.Nonce, p.Fingerprint
			} else if available && current {
				item.CanReissue = !w.service.VerifiedView(p.OwnerID, p.ExpectedFamily, p.ExpectedDevice, p.ConversationID, p.Generation)
			}
			out = append(out, item)
			continue
		}
		item.Choices = make([]conversations.Choice, len(p.Choices))
		for i, choice := range p.Choices {
			item.Choices[i] = conversations.Choice{ID: choice.ID, Label: security.RedactSensitiveText(choice.Label)}
		}
		item.Question, item.AllowText = security.RedactSensitiveText(p.Question), p.AllowText
		out = append(out, item)
	}
	return out
}

func (w workspaceAPI) answerPrompt(c *fiber.Ctx) error {
	var input struct {
		Generation uint64  `json:"generation"`
		Choice     *string `json:"choice"`
		Text       *string `json:"text"`
	}
	if len(c.Body()) > 8192 || json.Unmarshal(c.Body(), &input) != nil || (input.Choice == nil) == (input.Text == nil) || input.Generation == 0 {
		return w.fail(c, conversations.ErrInvalid)
	}
	user := workspaceOwner(c)
	claims := auth.GetClaims(c)
	authority := workspace.Authority(user, claims.ExpiresAt.Time, claims.SessionID, "")
	conversation, turn, id := c.Params("id"), c.Params("turn"), c.Params("prompt")
	body, encodeErr := json.Marshal([]any{conversation, turn, id, input})
	if encodeErr != nil {
		return w.fail(c, encodeErr)
	}
	result, _, err := w.service.Repo.Operation(c.UserContext(), user.ID, "dashboard-web", "AnswerPrompt", c.Get("Idempotency-Key"), body, func(ctx context.Context) ([]byte, error) {
		p, err := w.service.Repo.Prompt(ctx, user.ID, conversation, turn, id)
		if err != nil {
			return nil, err
		}
		if p.Kind != "choice" {
			return nil, conversations.ErrNotFound
		}
		var decision string
		switch {
		case input.Choice != nil:
			for _, choice := range p.Choices {
				if choice.ID == *input.Choice {
					decision = choice.ID
					break
				}
			}
		case p.AllowText:
			decision = strings.TrimSpace(security.RedactSensitiveText(*input.Text))
		}
		if decision == "" || len(decision) > 4096 {
			return nil, conversations.ErrInvalid
		}
		_, err = w.service.Repo.Decide(ctx, user.ID, authority.DeviceID, conversation, turn, id, input.Generation, decision, "", "", nil, conversations.ApprovalAuthority(authority))
		if err != nil {
			return nil, err
		}
		return []byte(`{"state":"answered"}`), nil
	}, conversation)
	if err != nil {
		return w.fail(c, err)
	}
	c.Type("json")
	return c.Send(result)
}

func (w workspaceAPI) decidePrompt(c *fiber.Ctx) error  { return w.confirmPrompt(c, false) }
func (w workspaceAPI) reissuePrompt(c *fiber.Ctx) error { return w.confirmPrompt(c, true) }

func (w workspaceAPI) confirmPrompt(c *fiber.Ctx, reissue bool) error {
	if _, ok := workspaceOrigin(c); !ok {
		return c.Status(403).JSON(fiber.Map{"error": "workspace_origin_required"})
	}
	var input struct {
		Generation  uint64 `json:"generation"`
		Decision    string `json:"decision"`
		Operation   string `json:"operation"`
		Nonce       string `json:"nonce"`
		Fingerprint []byte `json:"fingerprint"`
	}
	if len(c.Body()) > 8192 || json.Unmarshal(c.Body(), &input) != nil || input.Generation == 0 {
		return w.fail(c, conversations.ErrInvalid)
	}
	user, claims := workspaceOwner(c), auth.GetClaims(c)
	conversation, turn, id := c.Params("id"), c.Params("turn"), c.Params("prompt")
	view := c.Get("X-Iulita-View")
	if !w.server.workspaceViews.permits(claims, view, conversation, input.Generation) {
		return c.Status(403).JSON(fiber.Map{"error": "workspace_view_required"})
	}
	bound := workspace.Authority(user, claims.ExpiresAt.Time, claims.SessionID, view)
	actor := conversations.ApprovalAuthority(bound)
	body, encodeErr := json.Marshal([]any{conversation, turn, id, input})
	if encodeErr != nil {
		return w.fail(c, encodeErr)
	}
	method := "DecideBrowserPrompt"
	if reissue {
		method = "ReissueBrowserPrompt"
	}
	result, _, err := w.service.Repo.Operation(c.UserContext(), user.ID, "dashboard-web", method, c.Get("Idempotency-Key"), body, func(ctx context.Context) ([]byte, error) {
		if reissue {
			err := w.service.Repo.ReissueBrowserPrompt(ctx, user.ID, conversation, turn, id, input.Generation, actor, func(p conversations.Prompt) bool {
				_, available := w.service.BrowserPreview(p)
				return available && w.server.workspaceViews.permits(claims, view, conversation, input.Generation) &&
					!w.service.VerifiedView(p.OwnerID, p.ExpectedFamily, p.ExpectedDevice, p.ConversationID, p.Generation)
			})
			return []byte(`{"state":"reissued"}`), err
		}
		p, err := w.service.Repo.Prompt(ctx, user.ID, conversation, turn, id)
		if err != nil {
			return nil, err
		}
		_, available := w.service.BrowserPreview(p)
		if p.Kind != "confirmation" || !available || p.ExpectedDevice != view || p.ExpectedFamily != claims.SessionID ||
			!w.server.workspaceViews.permits(claims, view, conversation, input.Generation) {
			return nil, conversations.ErrApproval
		}
		_, err = w.service.Repo.Decide(ctx, user.ID, view, conversation, turn, id, input.Generation, input.Decision, input.Operation, input.Nonce, input.Fingerprint, actor)
		return []byte(`{"state":"decided"}`), err
	}, conversation)
	if err != nil {
		return w.fail(c, err)
	}
	c.Type("json")
	return c.Send(result)
}
