package google

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"time"

	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
)

// DiagnosticAccountState exposes current stored grant metadata without tokens,
// addresses, account labels or access to env/config/ADC credentials.
type DiagnosticAccountState struct {
	BindingRevision                                  string
	Configured, Authorized, Healthy, RefreshPossible bool
}

func diagnosticGoogleRevision(a *domain.GoogleAccount) string {
	if a == nil {
		return ""
	}
	data, err := json.Marshal(struct {
		ID            int64
		Owner, Scopes string
		Created       time.Time
	}{a.ID, a.UserID, a.Scopes, a.CreatedAt})
	if err != nil {
		return ""
	}
	digest := sha256.Sum256(data)
	return "google-" + hex.EncodeToString(digest[:])
}

func googleRefreshGrant(a *domain.GoogleAccount) credential.OAuthGrant {
	return credential.OAuthGrant{Provider: "google", OwnerID: a.UserID, AccountID: a.ID, CreatedAt: a.CreatedAt, Scopes: a.Scopes, EncryptedRefreshToken: a.EncryptedRefreshToken}
}

func (c *Client) diagnosticAccount(ctx context.Context, owner, ref string) (*domain.GoogleAccount, error) {
	id, err := strconv.ParseInt(ref, 10, 64)
	if c == nil || c.store == nil || owner == "" || err != nil || id < 1 || strconv.FormatInt(id, 10) != ref || ctx.Err() != nil {
		return nil, diagnostics.ErrNotFound
	}
	a, err := c.store.GetGoogleAccount(ctx, id)
	if err != nil || a == nil || a.UserID != owner {
		return nil, diagnostics.ErrNotFound
	}
	return a, nil
}

// DiagnosticState authorizes an exact native row and reads local metadata only.
// Expiry is credential validity, never proof that a business API succeeded.
func (c *Client) DiagnosticState(ctx context.Context, owner, ref string) (DiagnosticAccountState, error) {
	a, err := c.diagnosticAccount(ctx, owner, ref)
	if err != nil {
		return DiagnosticAccountState{}, err
	}
	c.configMu.RLock()
	configured := c.oauthConfig != nil && c.oauthConfig.ClientID != "" && c.oauthConfig.ClientSecret != ""
	c.configMu.RUnlock()
	healthy := a.EncryptedAccessToken != "" && (a.TokenExpiry.IsZero() || a.TokenExpiry.After(time.Now().Add(10*time.Second)))
	guard, guarded := c.store.(credential.OAuthRefreshStore)
	blocked := true
	if guarded {
		blocked, err = guard.OAuthRefreshBlocked(ctx, "google", owner, a.ID)
		if err != nil {
			return DiagnosticAccountState{}, err
		}
	}
	return DiagnosticAccountState{BindingRevision: diagnosticGoogleRevision(a), Configured: configured, Authorized: a.Scopes != "", Healthy: healthy, RefreshPossible: guarded && !blocked && configured && !healthy && a.EncryptedRefreshToken != ""}, nil
}

// DiagnosticRefresh uses only the exact existing owner's stored grant. Shared
// token-source serialization prevents refresh-token double spend; every native
// token HTTP request consumes the original durable plan budget.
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
	source, err := c.tokenSource(ctx, a)
	if err != nil {
		return err
	}
	_, err = source.Token()
	return err
}
