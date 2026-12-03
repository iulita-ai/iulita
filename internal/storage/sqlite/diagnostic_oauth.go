package sqlite

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/uptrace/bun"
)

func oauthAccountTable(provider string) string {
	switch provider {
	case "google":
		return "google_accounts"
	case "slack":
		return "slack_accounts"
	}
	return ""
}

// BeginOAuthRefresh durably fences an exact current stored grant before any
// token request. Unknown outcomes survive restart and conversation erasure.
func (s *Store) BeginOAuthRefresh(ctx context.Context, grant credential.OAuthGrant) (run string, err error) {
	table := oauthAccountTable(grant.Provider)
	if table == "" || grant.OwnerID == "" || grant.AccountID < 1 {
		return "", diagnostics.ErrInvalid
	}
	run = uuid.NewString()
	err = s.runWriteTransaction(ctx, func(ctx context.Context, db bun.IDB) error {
		var matches int
		if e := db.NewSelect().TableExpr(table).ColumnExpr("COUNT(*)").Where("id=? AND user_id=? AND scopes=? AND encrypted_refresh_token=?", grant.AccountID, grant.OwnerID, grant.Scopes, grant.EncryptedRefreshToken).Scan(ctx, &matches); e != nil {
			return e
		}
		if matches != 1 {
			return diagnostics.ErrStalePlan
		}
		var global, owner int
		if e := db.NewRaw(`SELECT COUNT(*),COALESCE(SUM(owner_id=?),0) FROM native_oauth_refresh_fences`, grant.OwnerID).Scan(ctx, &global, &owner); e != nil {
			return e
		}
		if global >= 500 || owner >= 100 {
			return diagnostics.ErrCapacity
		}
		_, e := db.ExecContext(ctx, `INSERT INTO native_oauth_refresh_fences(provider,account_id,owner_id,run_id,started_at) VALUES(?,?,?,?,?)`, grant.Provider, grant.AccountID, grant.OwnerID, run, time.Now().UnixNano())
		return e
	})
	return run, err
}

// CompleteOAuthRefresh atomically persists encrypted tokens against the exact
// pre-send grant and releases its fence. Failed writes leave the fence intact.
func (s *Store) CompleteOAuthRefresh(ctx context.Context, grant credential.OAuthGrant, run, access, refresh string, expiry time.Time) error {
	table := oauthAccountTable(grant.Provider)
	if table == "" || !diagnosticUUID(run) || access == "" || refresh == "" || expiry.IsZero() {
		return diagnostics.ErrInvalid
	}
	return s.runWriteTransaction(ctx, func(ctx context.Context, db bun.IDB) error {
		var active int
		if e := db.NewRaw(`SELECT COUNT(*) FROM native_oauth_refresh_fences WHERE provider=? AND account_id=? AND owner_id=? AND run_id=?`, grant.Provider, grant.AccountID, grant.OwnerID, run).Scan(ctx, &active); e != nil {
			return e
		}
		if active != 1 {
			return diagnostics.ErrStalePlan
		}
		result, e := db.NewUpdate().TableExpr(table).Set("encrypted_access_token=?", access).Set("encrypted_refresh_token=?", refresh).Set("token_expiry=?", expiry).Set("updated_at=?", time.Now()).Where("id=? AND user_id=? AND scopes=? AND encrypted_refresh_token=?", grant.AccountID, grant.OwnerID, grant.Scopes, grant.EncryptedRefreshToken).Exec(ctx)
		if e != nil {
			return e
		}
		n, e := result.RowsAffected()
		if e != nil {
			return e
		}
		if n != 1 {
			return diagnostics.ErrStalePlan
		}
		_, e = db.ExecContext(ctx, `DELETE FROM native_oauth_refresh_fences WHERE provider=? AND account_id=? AND owner_id=? AND run_id=?`, grant.Provider, grant.AccountID, grant.OwnerID, run)
		return e
	})
}

// OAuthRefreshBlocked reports a native unresolved token rotation, without
// exposing the original request, credentials or other accounts' state.
func (s *Store) OAuthRefreshBlocked(ctx context.Context, provider, owner string, id int64) (bool, error) {
	if oauthAccountTable(provider) == "" || owner == "" || id < 1 {
		return true, diagnostics.ErrInvalid
	}
	var count int
	err := s.db.NewRaw(`SELECT COUNT(*) FROM native_oauth_refresh_fences WHERE provider=? AND account_id=? AND owner_id=?`, provider, id, owner).Scan(ctx, &count)
	return count > 0, err
}

// AbortOAuthRefresh removes only an exact never-dispatched refresh claim. The
// native client must prove no transport admission before invoking this method.
func (s *Store) AbortOAuthRefresh(ctx context.Context, grant credential.OAuthGrant, run string) error {
	if oauthAccountTable(grant.Provider) == "" || grant.OwnerID == "" || grant.AccountID < 1 || !diagnosticUUID(run) {
		return diagnostics.ErrInvalid
	}
	return s.runWriteTransaction(ctx, func(ctx context.Context, db bun.IDB) error {
		_, err := db.ExecContext(ctx, `DELETE FROM native_oauth_refresh_fences WHERE provider=? AND account_id=? AND owner_id=? AND run_id=?`, grant.Provider, grant.AccountID, grant.OwnerID, run)
		return err
	})
}
