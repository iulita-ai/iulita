package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/gofrs/flock"
	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/uptrace/bun"
)

// ErrLegacyWorkspaceOwnership indicates that the old transcript could not be attributed to its owner.
var ErrLegacyWorkspaceOwnership = errors.New("legacy web history ownership cannot be established")

// ErrLegacyWorkspaceCapacity indicates that the source exceeds the bounded import size.
var ErrLegacyWorkspaceCapacity = errors.New("legacy web history exceeds the workspace import limit")

// WorkspaceHistory reads the original web-only transcript at a consistent
// SQLite snapshot. A conflicting row invalidates the entire import.
func (s *Store) WorkspaceHistory(ctx context.Context, owner string) ([]domain.ChatMessage, error) {
	if id, err := uuid.Parse(owner); err != nil || id == uuid.Nil || id.String() != owner {
		return nil, ErrLegacyWorkspaceOwnership
	}
	chatID := "web:" + owner
	rows, err := s.db.QueryContext(ctx, `SELECT id,COALESCE(user_id,''),role,content,created_at FROM chat_messages WHERE chat_id=? ORDER BY id`, chatID)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // Cleanup must preserve the operation result.
	var out []domain.ChatMessage
	hasOwner := false
	var size int64
	for rows.Next() {
		row := domain.ChatMessage{ChatID: chatID}
		if scanErr := rows.Scan(&row.ID, &row.UserID, &row.Role, &row.Content, &row.CreatedAt); scanErr != nil {
			return nil, scanErr
		}
		switch row.UserID {
		case owner:
			hasOwner = true
		case "":
			// Old assistant writes sometimes omitted the author. The exact
			// web route plus an owned row establishes the transcript binding.
			if row.Role != domain.RoleAssistant {
				return nil, ErrLegacyWorkspaceOwnership
			}
		default:
			return nil, ErrLegacyWorkspaceOwnership
		}
		if row.Role != domain.RoleUser && row.Role != domain.RoleAssistant {
			continue
		}
		size += int64(len(row.Content))
		if size > 60<<20 || len(out) >= 50000 || len(row.Content) > 1<<20 || !utf8.ValidString(row.Content) {
			return nil, ErrLegacyWorkspaceCapacity
		}
		out = append(out, row)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, rowsErr
	}
	if len(out) != 0 && !hasOwner {
		return nil, ErrLegacyWorkspaceOwnership
	}
	return out, nil
}

// ErrWorkspaceSwitching is returned before an old writer can begin. A frozen
// owner with no published alias can resume the same cutover after a restart.
var ErrWorkspaceSwitching = errors.New("web history is switching writers")

type webHistoryLocks struct {
	mu     sync.Mutex
	owners map[string]*webHistoryLock
}

type webHistoryLock struct {
	active    int
	switching bool
	ready     chan struct{}
	drained   chan struct{}
}

func (l *webHistoryLocks) lookup(owner string) *webHistoryLock {
	if l.owners == nil {
		l.owners = make(map[string]*webHistoryLock)
	}
	entry := l.owners[owner]
	if entry == nil {
		entry = &webHistoryLock{}
		l.owners[owner] = entry
	}
	return entry
}

func (s *Store) migrateWorkspaceHistory(ctx context.Context) error {
	return s.runWriteTransaction(ctx, func(ctx context.Context, tx bun.IDB) error {
		stmts := []string{
			`CREATE TABLE IF NOT EXISTS web_history_fences (chat_id TEXT PRIMARY KEY, created_at INTEGER NOT NULL)`,
			`CREATE TRIGGER IF NOT EXISTS web_history_fence_insert BEFORE INSERT ON chat_messages
			WHEN EXISTS(SELECT 1 FROM web_history_fences WHERE chat_id=NEW.chat_id)
			BEGIN SELECT RAISE(ABORT,'web_history_fenced'); END`,
			`CREATE TRIGGER IF NOT EXISTS web_history_fence_update BEFORE UPDATE ON chat_messages
			WHEN EXISTS(SELECT 1 FROM web_history_fences WHERE chat_id IN (OLD.chat_id,NEW.chat_id))
			BEGIN SELECT RAISE(ABORT,'web_history_fenced'); END`,
			`CREATE TRIGGER IF NOT EXISTS web_history_fence_delete BEFORE DELETE ON chat_messages
			WHEN EXISTS(SELECT 1 FROM web_history_fences WHERE chat_id=OLD.chat_id)
			BEGIN SELECT RAISE(ABORT,'web_history_fenced'); END`,
		}
		for _, q := range stmts {
			if _, err := tx.ExecContext(ctx, q); err != nil {
				return err
			}
		}
		return nil
	})
}

// WorkspaceHistoryFrozen reports whether the legacy source has been fenced against further writes.
func (s *Store) WorkspaceHistoryFrozen(ctx context.Context, owner string) (bool, error) {
	var frozen bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM web_history_fences WHERE chat_id=?)`, "web:"+owner).Scan(&frozen)
	return frozen, err
}

// Disk-backed stores also coordinate distinct processes using a stable lock
// next to the resolved account database. The kernel releases it on exit.
func (s *Store) workspaceFileLease(ctx context.Context, owner string, exclusive, wait bool) (func(), error) {
	if _, valid := domain.WebConversationOwner("web:" + owner); !valid {
		return nil, ErrLegacyWorkspaceOwnership
	}
	if s.filePath == "" || s.filePath == ":memory:" {
		return func() {}, nil
	}
	path, err := filepath.EvalSymlinks(s.filePath)
	if err != nil {
		return nil, err
	}
	lock := flock.New(path+".web-history-"+owner+".lock", flock.SetPermissions(0o600))
	const retry = 25 * time.Millisecond
	var ok bool
	switch {
	case exclusive:
		ok, err = lock.TryLockContext(ctx, retry)
	case wait:
		ok, err = lock.TryRLockContext(ctx, retry)
	default:
		ok, err = lock.TryRLock()
	}
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, ErrWorkspaceSwitching
	}
	return func() { _ = lock.Unlock() }, nil //nolint:errcheck // The locked section has finished; its outcome takes precedence over cleanup.
}

// BeginWorkspaceLegacyWrite reserves the entire legacy action, including its
// final message and compaction. Background senders may wait for a cutover;
// interactive admissions fail promptly. release is always safe to call once.
func (s *Store) BeginWorkspaceLegacyWrite(ctx context.Context, owner string, wait bool) (release func(), frozen bool, err error) {
	l := &s.webHistoryLocks
	for {
		l.mu.Lock()
		entry := l.lookup(owner)
		if !entry.switching {
			entry.active++
			l.mu.Unlock()
			release = sync.OnceFunc(func() {
				l.mu.Lock()
				defer l.mu.Unlock()
				entry.active--
				if entry.active == 0 {
					if entry.switching {
						close(entry.drained)
					} else {
						delete(l.owners, owner)
					}
				}
			})
			disk, leaseErr := s.workspaceFileLease(ctx, owner, false, wait)
			if leaseErr != nil {
				release()
				return nil, false, leaseErr
			}
			local := release
			release = sync.OnceFunc(func() { disk(); local() })
			frozen, err = s.WorkspaceHistoryFrozen(ctx, owner)
			if err != nil || frozen {
				release()
				return func() {}, frozen, err
			}
			return release, false, nil
		}
		ready := entry.ready
		l.mu.Unlock()
		if !wait {
			return nil, false, ErrWorkspaceSwitching
		}
		select {
		case <-ready:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
}

// WithWorkspaceHistoryFrozen first drains legacy actions, then commits the
// source fence before reading any rows. The target transaction is the sole
// publication point. On interruption the old source remains frozen for retry.
func (s *Store) WithWorkspaceHistoryFrozen(ctx context.Context, owner string, fn func(context.Context) error) error {
	l := &s.webHistoryLocks
	l.mu.Lock()
	entry := l.lookup(owner)
	if entry.switching {
		l.mu.Unlock()
		return ErrWorkspaceSwitching
	}
	entry.switching = true
	entry.ready, entry.drained = make(chan struct{}), make(chan struct{})
	if entry.active == 0 {
		close(entry.drained)
	}
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		entry.switching = false
		close(entry.ready)
		if entry.active == 0 {
			delete(l.owners, owner)
		}
	}()
	select {
	case <-entry.drained:
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	disk, err := s.workspaceFileLease(ctx, owner, true, true)
	if err != nil {
		return err
	}
	defer disk()
	_, err = s.db.ExecContext(ctx, `INSERT OR IGNORE INTO web_history_fences(chat_id,created_at) VALUES(?,?)`, "web:"+owner, time.Now().Unix())
	if err != nil {
		return err
	}
	return fn(ctx)
}

// UnfreezeWorkspaceHistory is only used inside a cutover whose target has
// definitely not been published, for example after an ownership conflict.
func (s *Store) UnfreezeWorkspaceHistory(ctx context.Context, owner string) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM web_history_fences WHERE chat_id=?`, "web:"+owner)
	return err
}

// WorkspaceHistoryReader projects canonical workspace messages into the old channel format.
type WorkspaceHistoryReader func(context.Context, string, int64, int) ([]domain.ChatMessage, error)

// SetWorkspaceHistoryReader installs the compatibility projection. Old readers
// fail closed after cutover when the projection is temporarily unavailable.
func (s *Store) SetWorkspaceHistoryReader(fn WorkspaceHistoryReader) { s.webHistoryReader.Store(&fn) }

func (s *Store) readWorkspaceHistory(ctx context.Context, chatID string, before int64, limit int) ([]domain.ChatMessage, bool, error) {
	owner, web := domain.WebConversationOwner(chatID)
	if !web {
		return nil, false, nil
	}
	frozen, err := s.WorkspaceHistoryFrozen(ctx, owner)
	if err != nil {
		return nil, true, err
	}
	if !frozen {
		return nil, false, nil
	}
	read := s.webHistoryReader.Load()
	if read == nil {
		return nil, true, ErrWorkspaceSwitching
	}
	rows, err := (*read)(ctx, owner, before, limit)
	return rows, true, err
}

// WorkspaceHistoryRequiresAdapter reports whether any old conversation has switched writers.
func (s *Store) WorkspaceHistoryRequiresAdapter(ctx context.Context) (bool, error) {
	var exists bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM web_history_fences)`).Scan(&exists)
	return exists, err
}

// WorkspaceHistoryHighWater returns the last issued legacy message number to prevent ID reuse.
func (s *Store) WorkspaceHistoryHighWater(ctx context.Context) (int64, error) {
	var id int64
	err := s.db.QueryRowContext(ctx, `SELECT COALESCE((SELECT seq FROM sqlite_sequence WHERE name='chat_messages'),0)`).Scan(&id)
	return id, err
}
