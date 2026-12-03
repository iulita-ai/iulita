package sqlite

import (
	"context"
	"fmt"

	"github.com/uptrace/bun"
)

// Diagnostic schema is additive. Neither migration nor retention rewrites any
// native authority, credentials, history or canonical operation records.
func (s *Store) migrateDiagnostics(ctx context.Context) error {
	for _, statement := range []string{
		`CREATE TABLE IF NOT EXISTS native_oauth_refresh_fences(provider TEXT NOT NULL,account_id INTEGER NOT NULL,owner_id TEXT NOT NULL,run_id TEXT NOT NULL,started_at INTEGER NOT NULL,PRIMARY KEY(provider,account_id))`,
		`CREATE TABLE IF NOT EXISTS diagnostic_operations (
 attempt_id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, conversation_id TEXT NOT NULL,
 scope_key TEXT NOT NULL, generation INTEGER NOT NULL, root_id TEXT NOT NULL,
 operation_id TEXT NOT NULL, parent_attempt_id TEXT NOT NULL DEFAULT '', sequence INTEGER NOT NULL,
 started_at INTEGER NOT NULL, observed_at INTEGER NOT NULL, expires_at INTEGER NOT NULL,
 terminal_at INTEGER NOT NULL DEFAULT 0, ciphertext TEXT NOT NULL,
 reserved_bytes INTEGER NOT NULL CHECK(reserved_bytes>0))`,
		`CREATE INDEX IF NOT EXISTS diagnostic_owner_conversation ON diagnostic_operations(owner_id,conversation_id,started_at,attempt_id)`,
		`CREATE INDEX IF NOT EXISTS diagnostic_owner_root ON diagnostic_operations(owner_id,root_id,started_at,attempt_id)`,
		`CREATE INDEX IF NOT EXISTS diagnostic_expiry ON diagnostic_operations(expires_at,attempt_id)`,
		`CREATE INDEX IF NOT EXISTS diagnostic_scope_terminal_prune ON diagnostic_operations(owner_id,conversation_id,scope_key,generation,started_at,attempt_id) WHERE terminal_at>0`,
		`CREATE TABLE IF NOT EXISTS diagnostic_scope_epochs(conversation_id TEXT PRIMARY KEY,epoch INTEGER NOT NULL CHECK(epoch>0))`,
		`CREATE TABLE IF NOT EXISTS diagnostic_owner_tombstones(owner_id TEXT PRIMARY KEY)`,
		`CREATE TABLE IF NOT EXISTS diagnostic_usage(scope_id TEXT PRIMARY KEY,row_count INTEGER NOT NULL,bytes INTEGER NOT NULL)`,
		`CREATE TRIGGER IF NOT EXISTS diagnostic_usage_insert AFTER INSERT ON diagnostic_operations BEGIN
 INSERT INTO diagnostic_usage(scope_id,row_count,bytes) VALUES('global',1,NEW.reserved_bytes) ON CONFLICT(scope_id) DO UPDATE SET row_count=row_count+1,bytes=bytes+NEW.reserved_bytes;
 INSERT INTO diagnostic_usage(scope_id,row_count,bytes) VALUES(NEW.owner_id,1,NEW.reserved_bytes) ON CONFLICT(scope_id) DO UPDATE SET row_count=row_count+1,bytes=bytes+NEW.reserved_bytes;
 END`,
		`CREATE TRIGGER IF NOT EXISTS diagnostic_usage_delete AFTER DELETE ON diagnostic_operations BEGIN
 UPDATE diagnostic_usage SET row_count=row_count-1,bytes=bytes-OLD.reserved_bytes WHERE scope_id IN ('global',OLD.owner_id);
 END`,
		`CREATE TRIGGER IF NOT EXISTS diagnostic_usage_update AFTER UPDATE OF reserved_bytes ON diagnostic_operations BEGIN
 UPDATE diagnostic_usage SET bytes=bytes+NEW.reserved_bytes-OLD.reserved_bytes WHERE scope_id IN ('global',OLD.owner_id);
 END`,
		`CREATE TABLE IF NOT EXISTS diagnostic_controls (
 id TEXT PRIMARY KEY,owner_id TEXT NOT NULL,conversation_id TEXT NOT NULL,scope_key TEXT NOT NULL,
 generation INTEGER NOT NULL,revision INTEGER NOT NULL,run_id TEXT NOT NULL DEFAULT '',
 created_at INTEGER NOT NULL,expires_at INTEGER NOT NULL,terminal_at INTEGER NOT NULL DEFAULT 0,
 ciphertext TEXT NOT NULL,reserved_bytes INTEGER NOT NULL CHECK(reserved_bytes>0))`,
		`CREATE INDEX IF NOT EXISTS diagnostic_control_owner ON diagnostic_controls(owner_id,conversation_id,id)`,
		`CREATE INDEX IF NOT EXISTS diagnostic_control_expiry ON diagnostic_controls(terminal_at,expires_at,id)`,
		`CREATE TABLE IF NOT EXISTS diagnostic_control_usage(scope_id TEXT PRIMARY KEY,bytes INTEGER NOT NULL,terminal_count INTEGER NOT NULL,unresolved INTEGER NOT NULL)`,
		`CREATE TRIGGER IF NOT EXISTS diagnostic_control_insert AFTER INSERT ON diagnostic_controls BEGIN
 INSERT INTO diagnostic_control_usage(scope_id,bytes,terminal_count,unresolved) VALUES('global',NEW.reserved_bytes,NEW.terminal_at>0,NEW.terminal_at=0) ON CONFLICT(scope_id) DO UPDATE SET bytes=bytes+NEW.reserved_bytes,terminal_count=terminal_count+(NEW.terminal_at>0),unresolved=unresolved+(NEW.terminal_at=0);
 INSERT INTO diagnostic_control_usage(scope_id,bytes,terminal_count,unresolved) VALUES(NEW.owner_id,NEW.reserved_bytes,NEW.terminal_at>0,NEW.terminal_at=0) ON CONFLICT(scope_id) DO UPDATE SET bytes=bytes+NEW.reserved_bytes,terminal_count=terminal_count+(NEW.terminal_at>0),unresolved=unresolved+(NEW.terminal_at=0);
 END`,
		`CREATE TRIGGER IF NOT EXISTS diagnostic_control_delete AFTER DELETE ON diagnostic_controls BEGIN
 UPDATE diagnostic_control_usage SET bytes=bytes-OLD.reserved_bytes,terminal_count=terminal_count-(OLD.terminal_at>0),unresolved=unresolved-(OLD.terminal_at=0) WHERE scope_id IN ('global',OLD.owner_id);
 END`,
		`CREATE TRIGGER IF NOT EXISTS diagnostic_control_update AFTER UPDATE OF reserved_bytes,terminal_at ON diagnostic_controls BEGIN
 UPDATE diagnostic_control_usage SET bytes=bytes+NEW.reserved_bytes-OLD.reserved_bytes,terminal_count=terminal_count+(NEW.terminal_at>0)-(OLD.terminal_at>0),unresolved=unresolved+(NEW.terminal_at=0)-(OLD.terminal_at=0) WHERE scope_id IN ('global',OLD.owner_id);
 END`,
	} {
		if _, err := s.db.ExecContext(ctx, statement); err != nil {
			return fmt.Errorf("creating diagnostic schema: %w", err)
		}
	}
	return nil
}

// The same writer reservation/transaction as canonical clear/delete is the
// authority fence. This cannot race a late queue flush which checked an epoch
// before waiting for SQLite's writer.
func invalidateDiagnosticConversation(ctx context.Context, db bun.IDB, conversation string) error {
	exists, err := tableExists(ctx, db, "diagnostic_operations")
	if err != nil || !exists {
		return err
	}
	if _, err = db.ExecContext(ctx, `INSERT INTO diagnostic_scope_epochs(conversation_id,epoch) VALUES(?,2) ON CONFLICT(conversation_id) DO UPDATE SET epoch=epoch+1`, conversation); err != nil {
		return err
	}
	_, err = db.ExecContext(ctx, `DELETE FROM diagnostic_operations WHERE conversation_id=?`, conversation)
	if err != nil {
		return err
	}
	// Retain replay fences/opaque native run references, but erase details.
	_, err = db.ExecContext(ctx, `UPDATE diagnostic_controls SET ciphertext='',reserved_bytes=length(id)+length(owner_id)+length(conversation_id)+length(scope_key)+length(run_id)+512 WHERE conversation_id=?`, conversation)
	return err
}
