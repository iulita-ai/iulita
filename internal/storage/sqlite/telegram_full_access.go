package sqlite

import (
	"context"
	"errors"
	"strconv"

	"github.com/uptrace/bun"
)

// Keep this outside the ordinary user and channel settings APIs. Invalidate
// queued requests even if the same Telegram account is later linked again.
func (s *Store) migrateTelegramFullAccess(ctx context.Context) error {
	return s.runWriteTransaction(ctx, func(ctx context.Context, tx bun.IDB) error {
		for _, stmt := range []string{
			`CREATE TABLE IF NOT EXISTS telegram_full_access (
				owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
				external_id TEXT NOT NULL, enabled INTEGER NOT NULL CHECK(enabled IN (0,1)),
				revision INTEGER NOT NULL CHECK(revision>0), PRIMARY KEY(owner_id,external_id))`,
			`CREATE TRIGGER IF NOT EXISTS telegram_full_access_unlink AFTER DELETE ON user_channels
				WHEN OLD.channel_type='telegram' BEGIN
				UPDATE telegram_full_access SET enabled=0, revision=revision+1
				WHERE owner_id=OLD.user_id AND external_id=OLD.channel_user_id; END`,
			`CREATE TRIGGER IF NOT EXISTS telegram_full_access_rebind AFTER UPDATE OF user_id,channel_type,channel_user_id,enabled,channel_instance_id ON user_channels
				WHEN OLD.channel_type='telegram' AND (OLD.user_id<>NEW.user_id OR OLD.channel_type<>NEW.channel_type OR
				OLD.channel_user_id<>NEW.channel_user_id OR OLD.enabled<>NEW.enabled OR OLD.channel_instance_id<>NEW.channel_instance_id) BEGIN
				UPDATE telegram_full_access SET enabled=0, revision=revision+1
				WHERE owner_id=OLD.user_id AND external_id=OLD.channel_user_id; END`,
			`CREATE TRIGGER IF NOT EXISTS telegram_full_access_epoch AFTER UPDATE OF security_epoch ON users
				WHEN OLD.security_epoch<>NEW.security_epoch BEGIN
				UPDATE telegram_full_access SET enabled=0, revision=revision+1 WHERE owner_id=OLD.id; END`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return err
			}
		}
		return nil
	})
}

func telegramFullAccess(ctx context.Context, db bun.IDB, owner, externalID string) (enabled bool, revision int64, err error) {
	id, err := strconv.ParseInt(externalID, 10, 64)
	if owner == "" || err != nil || id <= 0 || strconv.FormatInt(id, 10) != externalID {
		return false, 0, errors.New("invalid Telegram identity")
	}
	err = db.QueryRowContext(ctx, `SELECT COALESCE(a.enabled,0),COALESCE(a.revision,0)
		FROM users u LEFT JOIN telegram_full_access a ON a.owner_id=u.id AND a.external_id=?
		WHERE u.id=? AND u.disabled=0 AND u.must_change_pass=0 AND EXISTS (
			SELECT 1 FROM user_channels WHERE user_id=u.id AND channel_type='telegram' AND channel_user_id=? AND enabled=1)`,
		externalID, owner, externalID).Scan(&enabled, &revision)
	return enabled, revision, err
}

// TelegramFullAccess applies across the owner's private bot topics, never to another account.
func (s *Store) TelegramFullAccess(ctx context.Context, owner, externalID string) (enabled bool, revision int64, err error) {
	return telegramFullAccess(ctx, s.db, owner, externalID)
}

// SetTelegramFullAccess rejects decisions made against a superseded setting.
func (s *Store) SetTelegramFullAccess(ctx context.Context, owner, externalID string, expectedRevision int64, enabled bool) error {
	return s.runWriteTransaction(ctx, func(ctx context.Context, tx bun.IDB) error {
		_, rev, err := telegramFullAccess(ctx, tx, owner, externalID)
		if err != nil {
			return err
		}
		if rev != expectedRevision {
			return errors.New("stale Telegram approval preference")
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO telegram_full_access(owner_id,external_id,enabled,revision)
			VALUES(?,?,?,1) ON CONFLICT(owner_id,external_id) DO UPDATE SET enabled=excluded.enabled,revision=revision+1`,
			owner, externalID, enabled)
		return err
	})
}
