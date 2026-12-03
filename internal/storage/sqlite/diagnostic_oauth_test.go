package sqlite

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
)

func TestOAuthRefreshFencePersistsAndAtomicGrantCAS(t *testing.T) {
	store, _, scope, path := diagnosticFixture(t)
	ctx := context.Background()
	account := &domain.GoogleAccount{UserID: scope.OwnerID, AccountEmail: "synthetic@example.test", EncryptedAccessToken: "expired", EncryptedRefreshToken: "synthetic-old", Scopes: "read", TokenExpiry: time.Now().Add(-time.Hour)}
	if err := store.SaveGoogleAccount(ctx, account); err != nil {
		t.Fatal(err)
	}
	account, err := store.GetGoogleAccount(ctx, account.ID)
	if err != nil {
		t.Fatal(err)
	}
	grant := credential.OAuthGrant{Provider: "google", OwnerID: scope.OwnerID, AccountID: account.ID, CreatedAt: account.CreatedAt, Scopes: account.Scopes, EncryptedRefreshToken: account.EncryptedRefreshToken}
	run, err := store.BeginOAuthRefresh(ctx, grant)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = store.BeginOAuthRefresh(ctx, grant); err == nil {
		t.Fatal("rotating token double spent")
	}
	reopened, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if blocked, e := reopened.OAuthRefreshBlocked(ctx, "google", scope.OwnerID, account.ID); e != nil || !blocked {
		t.Fatal("unknown effect lost after restart", blocked, e)
	}
	changed := grant
	changed.OwnerID = "foreign"
	if err = reopened.CompleteOAuthRefresh(ctx, changed, run, "new-access", "new-refresh", time.Now().Add(time.Hour)); !errors.Is(err, diagnostics.ErrStalePlan) {
		t.Fatal("foreign grant committed", err)
	}
	if err = reopened.CompleteOAuthRefresh(ctx, grant, run, "new-access", "new-refresh", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if blocked, e := store.OAuthRefreshBlocked(ctx, "google", scope.OwnerID, account.ID); e != nil || blocked {
		t.Fatal("verified persistence retained fence", blocked, e)
	}
	saved, err := store.GetGoogleAccount(ctx, account.ID)
	if err != nil || saved.EncryptedAccessToken != "new-access" || saved.EncryptedRefreshToken != "new-refresh" {
		t.Fatal("tokens not committed atomically", err)
	}
	if _, err = store.BeginOAuthRefresh(ctx, grant); !errors.Is(err, diagnostics.ErrStalePlan) {
		t.Fatal("old grant reused", err)
	}
}
