package sqlite

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"

	"github.com/iulita-ai/iulita/internal/storage"
)

func (s *Store) migratePersonalMemory(ctx context.Context) error {
	return s.runWriteTransaction(ctx, func(ctx context.Context, tx bun.IDB) error {
		for _, stmt := range []string{
			`CREATE TABLE IF NOT EXISTS personal_memory_boundary (
				id INTEGER PRIMARY KEY CHECK(id=1), history_high_water INTEGER NOT NULL,
				version INTEGER NOT NULL DEFAULT 1)`,
			`INSERT OR IGNORE INTO personal_memory_boundary(id, history_high_water)
				SELECT 1, COALESCE((SELECT seq FROM sqlite_sequence WHERE name='chat_messages'),0)`,
			`CREATE TABLE IF NOT EXISTS personal_memory_blocked_owners (owner_id TEXT PRIMARY KEY)`,
			`INSERT OR IGNORE INTO personal_memory_blocked_owners(owner_id)
				SELECT user_id FROM user_channels WHERE channel_type='telegram'
				GROUP BY user_id HAVING COUNT(DISTINCT channel_user_id)>1`,
			`CREATE TRIGGER IF NOT EXISTS block_ambiguous_memory_insert AFTER INSERT ON user_channels
				WHEN new.channel_type='telegram' BEGIN
				INSERT OR IGNORE INTO personal_memory_blocked_owners(owner_id)
				SELECT user_id FROM user_channels WHERE user_id=new.user_id AND channel_type='telegram'
				GROUP BY user_id HAVING COUNT(DISTINCT channel_user_id)>1;
				END`,
			`CREATE TRIGGER IF NOT EXISTS block_ambiguous_memory_update AFTER UPDATE OF user_id,channel_type,channel_user_id ON user_channels
				WHEN new.channel_type='telegram' BEGIN
				INSERT OR IGNORE INTO personal_memory_blocked_owners(owner_id)
				SELECT user_id FROM user_channels WHERE user_id=new.user_id AND channel_type='telegram'
				GROUP BY user_id HAVING COUNT(DISTINCT channel_user_id)>1;
				END`,
		} {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("migrating personal memory boundary: %w", err)
			}
		}
		for _, stmt := range append(append([]string(nil), profileSchema...), profileMigrationSchema...) {
			if _, err := tx.ExecContext(ctx, stmt); err != nil {
				return fmt.Errorf("migrating profile schema: %w", err)
			}
		}
		return nil
	})
}

// CanUsePersonalMemory keeps old mixed identities quarantined after a rebind.
func (s *Store) CanUsePersonalMemory(ctx context.Context, owner string) (bool, error) {
	var allowed bool
	err := s.db.QueryRowContext(ctx, storage.PersonalMemoryOwnerSQL, owner, owner).Scan(&allowed)
	return allowed, err
}
