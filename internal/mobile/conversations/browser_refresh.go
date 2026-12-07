package conversations

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"time"
)

func (r *Repository) initBrowserRefresh(ctx context.Context) error {
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS web_refresh_family(
		   owner TEXT NOT NULL, session TEXT NOT NULL, epoch INTEGER NOT NULL,
		   current BLOB NOT NULL, expires INTEGER NOT NULL,
		   PRIMARY KEY(owner,session))`,
		`CREATE TABLE IF NOT EXISTS web_refresh_spent(
		   owner TEXT NOT NULL, session TEXT NOT NULL, digest BLOB NOT NULL,
		   successor BLOB NOT NULL, retriable_until INTEGER NOT NULL,
		   PRIMARY KEY(owner,session,digest),
		   FOREIGN KEY(owner,session) REFERENCES web_refresh_family(owner,session) ON DELETE CASCADE)`,
	} {
		if err := r.execWriter(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// OpenBrowserFamily records the hashed refresh secret for a new browser session family.
func (r *Repository) OpenBrowserFamily(ctx context.Context, owner, session string, epoch uint64, digest []byte, expires time.Time) error {
	if !r.browser || !validID(owner) || !validID(session) || epoch == 0 || len(digest) != 32 {
		return ErrInvalid
	}
	tx, err := r.begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // Cleanup must preserve the operation result.
	if _, err = tx.ExecContext(ctx, `DELETE FROM web_refresh_family WHERE expires<=?`, time.Now().Unix()); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO web_refresh_family(owner,session,epoch,current,expires) VALUES(?,?,?,?,?)`, owner, session, epoch, digest, expires.Unix()); err != nil {
		return err
	}
	return tx.Commit()
}

// RotateBrowserFamily permits a bounded retry for a just-used secret. A known
// spent secret outside that window revokes the family. Unknown guesses cannot.
func (r *Repository) RotateBrowserFamily(ctx context.Context, owner, session string, epoch uint64, old, next []byte) (bool, error) {
	if !r.browser || !validID(owner) || !validID(session) || len(old) != 32 || len(next) != 32 {
		return false, ErrInvalid
	}
	tx, err := r.begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // Cleanup must preserve the operation result.
	var current []byte
	var expires int64
	var storedEpoch uint64
	var revoked bool
	err = tx.QueryRowContext(ctx, `SELECT current,expires,epoch,EXISTS(SELECT 1 FROM web_revoked_sessions v WHERE v.owner_id=f.owner AND v.session_id=f.session)
		FROM web_refresh_family f WHERE owner=? AND session=?`, owner, session).Scan(&current, &expires, &storedEpoch, &revoked)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && (expires <= time.Now().Unix() || storedEpoch != epoch || revoked)) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if bytes.Equal(current, old) {
		if _, err = tx.ExecContext(ctx, `INSERT INTO web_refresh_spent(owner,session,digest,successor,retriable_until) VALUES(?,?,?,?,?)`, owner, session, old, next, time.Now().Add(20*time.Second).UnixMilli()); err != nil {
			return false, err
		}
		if _, err = tx.ExecContext(ctx, `UPDATE web_refresh_family SET current=? WHERE owner=? AND session=?`, next, owner, session); err != nil {
			return false, err
		}
		return true, tx.Commit()
	}
	var successor []byte
	var retryUntil int64
	err = tx.QueryRowContext(ctx, `SELECT successor,retriable_until FROM web_refresh_spent WHERE owner=? AND session=? AND digest=?`, owner, session, old).Scan(&successor, &retryUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if retryUntil > time.Now().UnixMilli() && bytes.Equal(successor, current) && bytes.Equal(successor, next) {
		return true, nil
	}
	if _, err = tx.ExecContext(ctx, `INSERT OR IGNORE INTO web_revoked_sessions(owner_id,session_id) VALUES(?,?)`, owner, session); err != nil {
		return false, err
	}
	return false, tx.Commit()
}
