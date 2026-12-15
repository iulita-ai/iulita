package engine

import (
	"context"

	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

type workspaceTurnKey struct{}

// WithWorkspaceTurn identifies the dashboard chat entry point. The database
// supplies the actual grant in the same transaction that accepts the turn.
func WithWorkspaceTurn(ctx context.Context) context.Context {
	return context.WithValue(ctx, workspaceTurnKey{}, true)
}

func workspacePrincipal(a Authority, owner string) bool {
	return a.PrincipalType == "dashboard-web" && owner != "" && a.OwnerID == owner &&
		a.FamilyID != "" && a.DeviceID != "" && a.OwnerEpoch != 0 && hasScopes(a, []string{"chats:write"})
}

func (e *Engine) withBrowserFullAccess(ctx context.Context, f conversations.Fence, p policy) context.Context {
	if !p.FullAccess || !e.Browser || !workspacePrincipal(p.Authority, f.OwnerID) ||
		p.ExternalBinding != "" || e.VerifyAuthority == nil {
		return interact.WithFullAccess(ctx, nil)
	}
	return interact.WithFullAccess(ctx, func(call context.Context, owner string) bool {
		if owner != f.OwnerID || e.VerifyAuthority(call, p.Authority) != nil {
			return false
		}
		enabled, err := e.Repo.BrowserFullAccess(call, f)
		return err == nil && enabled
	})
}
