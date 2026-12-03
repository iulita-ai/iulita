package slack

import (
	"context"
	"strconv"
	"time"

	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
)

// DiagnosticAccountState exposes grant/expiry metadata without Slack identifiers
// or tokens. Healthy means a stored credential is current, not API success.
type DiagnosticAccountState struct {
	BindingRevision                                  string
	Configured, Authorized, Healthy, RefreshPossible bool
}

func (c *Client) diagnosticAccount(ctx context.Context, owner, ref string) (*domain.SlackAccount, error) {
	id, err := strconv.ParseInt(ref, 10, 64)
	if c == nil || c.store == nil || owner == "" || err != nil || id < 1 || strconv.FormatInt(id, 10) != ref || ctx.Err() != nil {
		return nil, diagnostics.ErrNotFound
	}
	a, err := c.store.GetSlackAccountByUserID(ctx, owner)
	if err != nil || a == nil || a.UserID != owner || a.ID != id {
		return nil, diagnostics.ErrNotFound
	}
	return a, nil
}

// DiagnosticState reads only an exact owner-authorized canonical connection.
func (c *Client) DiagnosticState(ctx context.Context, owner, ref string) (DiagnosticAccountState, error) {
	a, err := c.diagnosticAccount(ctx, owner, ref)
	if err != nil {
		return DiagnosticAccountState{}, err
	}
	healthy := a.EncryptedAccessToken != "" && (a.TokenExpiry.IsZero() || a.TokenExpiry.After(time.Now().Add(time.Minute)))
	guard, guarded := c.store.(credential.OAuthRefreshStore)
	blocked := true
	if guarded {
		blocked, err = guard.OAuthRefreshBlocked(ctx, "slack", owner, a.ID)
		if err != nil {
			return DiagnosticAccountState{}, err
		}
	}
	return DiagnosticAccountState{BindingRevision: nativeRevision(a), Configured: c.Configured(), Authorized: a.Scopes != "", Healthy: healthy, RefreshPossible: guarded && !blocked && c.Configured() && !healthy && !a.TokenExpiry.IsZero() && a.EncryptedRefreshToken != ""}, nil
}

// DiagnosticRefresh uses native rotating-token serialization and persists the
// result before its separate expiry readback verifier can report recovery.
func (c *Client) DiagnosticRefresh(ctx context.Context, owner, ref string) error {
	if !diagnostics.HasDispatchBudget(ctx) {
		return diagnostics.ErrAuthorization
	}
	a, err := c.diagnosticAccount(ctx, owner, ref)
	if err != nil {
		return err
	}
	state, err := c.DiagnosticState(ctx, owner, ref)
	if err != nil {
		return err
	}
	if state.Healthy {
		return nil
	}
	if !state.RefreshPossible || !state.Authorized {
		return diagnostics.ErrAuthorization
	}
	_, err = c.userToken(ctx, owner, nativeRevision(a))
	return err
}
