package engine

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

// confirmTool runs BEFORE StartTool. Denial/timeout never marks a mutation as
// dispatched. A web chat can authorize the action through its live preference.
func (e *Engine) confirmTool(ctx context.Context, f conversations.Fence, t Tool, a skill.ActionPolicy, payload []byte) (func(context.Context) error, error) {
	authority := AuthorityFrom(ctx)
	if authority.PrincipalType == "service" || authority.OwnerID != f.OwnerID || authority.DeviceID == "" || authority.FamilyID == "" {
		return nil, conversations.ErrApproval
	}
	if e.Browser && interact.FullAccess(ctx, f.OwnerID) {
		// StartTool runs this verifier again inside its write transaction.
		return func(call context.Context) error {
			if !interact.FullAccess(call, f.OwnerID) {
				return conversations.ErrApproval
			}
			return nil
		}, nil
	}
	if t.RequiresFullAccess {
		return nil, conversations.ErrApproval
	}
	preview := string(payload)
	if len(preview) > 4000 {
		return nil, conversations.ErrInvalid
	} // Never confirm a truncated mutation.
	if !utf8.ValidString(preview) {
		return nil, conversations.ErrInvalid
	}
	fingerprint := sha256.Sum256(payload)
	expires := time.Now().Add(90 * time.Second)
	if deadline, ok := ctx.Deadline(); ok && deadline.Before(expires) {
		expires = deadline
	}
	prompt := conversations.Prompt{Kind: "confirmation", OperationID: uuid.NewString(), Question: "Подтвердить действие «" + t.Definition.Name + "»?", Preview: preview,
		Fingerprint: fingerprint[:], ExpiresAt: expires, RequiredScopes: append(append([]string(nil), t.RequiredScopes...), a.Scopes...)}
	if e.Browser {
		if e.VerifyBrowserView == nil || e.ShowBrowserPrompt == nil || !e.VerifyBrowserView(authority, f) {
			return nil, conversations.ErrApproval
		}
		prompt.ExpectedDevice, prompt.ExpectedFamily = authority.DeviceID, authority.FamilyID
		prompt.Preview = ""
	}
	p, err := e.Repo.OpenPrompt(ctx, f, prompt)
	if err != nil {
		return nil, err
	}
	if e.Browser {
		hide := e.ShowBrowserPrompt(p, preview)
		defer hide()
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
			if e.Repo.CheckFence(ctx, f) != nil {
				return nil, conversations.ErrFenced
			}
			current, err := e.Repo.Prompt(ctx, f.OwnerID, f.ConversationID, f.TurnID, p.ID)
			if err != nil {
				return nil, err
			}
			switch current.State {
			case "open":
				continue
			case "answered":
				if current.Decision != "approve" || current.Approver == nil || current.Approver.OwnerID != f.OwnerID || e.VerifyAuthority == nil {
					return nil, conversations.ErrApproval
				}
				check := func(ctx context.Context) error {
					return e.Repo.PhoneConsent(ctx, f, p.OperationID, fingerprint[:], func(a conversations.ApprovalAuthority) error {
						if e.Browser && !e.VerifyBrowserView(Authority(a), f) {
							return conversations.ErrApproval
						}
						return e.VerifyAuthority(ctx, Authority(a))
					})
				}
				if verifyErr := check(ctx); verifyErr != nil {
					return nil, verifyErr
				}
				return check, nil
			default:
				return nil, errors.New("native action was not approved")
			}
		}
	}
}
