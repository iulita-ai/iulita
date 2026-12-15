package conversations

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

// SyncBrowserOwner stores the current epoch in the browser-only database. The
// caller authenticates against the real accounts independently of this mirror.
// The monotonic update prevents an overlapping older request from rolling back
// the execution stamp.
func (r *Repository) SyncBrowserOwner(ctx context.Context, owner string, epoch uint64) error {
	if !validID(owner) || epoch == 0 {
		return ErrInvalid
	}
	// Reads are frequent in the workspace. Avoid queuing a write unless this
	// is a new account or its epoch has advanced.
	var current uint64
	err := r.authorityReads.QueryRowContext(ctx, `SELECT security_epoch FROM users WHERE id=?`, owner).Scan(&current)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if current == epoch {
		return nil
	}
	if current > epoch {
		return ErrFenced
	}
	err = r.execWriter(ctx, `INSERT INTO users (id,security_epoch) VALUES(?,?)
 ON CONFLICT(id) DO UPDATE SET security_epoch=excluded.security_epoch
 WHERE excluded.security_epoch>users.security_epoch`, owner, epoch)
	return err
}

// BrowserState returns recent history and recent executions in one consistent
// read. The optional keyset excludes newer messages while loading older pages.
func (r *Repository) BrowserState(ctx context.Context, owner, id string, before uint64, limit int) (Conversation, []Message, []Turn, []Prompt, error) {
	var messages []Message
	var turns []Turn
	limit, err := pageSize(limit)
	if err != nil {
		return Conversation{}, nil, nil, nil, err
	}
	tx, err := r.authorityReads.BeginTx(ctx, nil)
	if err != nil {
		return Conversation{}, nil, nil, nil, err
	}
	defer tx.Rollback() //nolint:errcheck // Read-only cleanup.
	c, err := r.getFull(ctx, tx, owner, id)
	if err != nil {
		return c, nil, nil, nil, err
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,turn_id,turn_seq,message_seq,role,text,created_at FROM mobile_messages
 WHERE owner_id=? AND conversation_id=? AND generation=? AND (?=0 OR message_seq<?)
 ORDER BY message_seq DESC LIMIT ?`, owner, id, c.Generation, before, before, limit)
	if err != nil {
		return c, nil, nil, nil, err
	}
	defer rows.Close() //nolint:errcheck // Reclaim the cursor on early returns.
	bytes := 0
	for rows.Next() {
		var m Message
		var created int64
		if scanErr := rows.Scan(&m.ID, &m.TurnID, &m.TurnSeq, &m.MessageSeq, &m.Role, &m.Text, &created); scanErr != nil {
			return c, nil, nil, nil, scanErr
		}
		m.ConversationID, m.Generation, m.CreatedAt = id, c.Generation, time.UnixMilli(created).UTC()
		if len(messages) > 0 && bytes+len(m.Text) > 1536<<10 {
			break
		}
		bytes += len(m.Text)
		messages = append(messages, m)
	}
	if rowsErr := errors.Join(rows.Err(), rows.Close()); rowsErr != nil {
		return c, nil, nil, nil, rowsErr
	}
	for i, j := 0, len(messages)-1; i < j; i, j = i+1, j-1 {
		messages[i], messages[j] = messages[j], messages[i]
	}
	var prompts []Prompt
	if before == 0 {
		rows, err := tx.QueryContext(ctx, `SELECT id FROM mobile_turns WHERE owner_id=? AND conversation_id=? AND generation=? ORDER BY turn_seq DESC LIMIT 10`, owner, id, c.Generation)
		if err != nil {
			return c, nil, nil, nil, err
		}
		defer rows.Close() //nolint:errcheck // Reclaim the cursor on early returns.
		var ids []string
		for rows.Next() {
			var tid string
			if scanErr := rows.Scan(&tid); scanErr != nil {
				return c, nil, nil, nil, scanErr
			}
			ids = append(ids, tid)
		}
		if rowsErr := errors.Join(rows.Err(), rows.Close()); rowsErr != nil {
			return c, nil, nil, nil, rowsErr
		}
		for _, tid := range ids {
			t, readErr := scanTurn(tx.QueryRowContext(ctx, `SELECT `+turnColumns+` FROM mobile_turns WHERE owner_id=? AND conversation_id=? AND id=?`, owner, id, tid))
			if readErr != nil {
				return c, nil, nil, nil, readErr
			}
			if checkErr := readBrowserSkills(ctx, tx, &t); checkErr != nil {
				return c, nil, nil, nil, checkErr
			}
			turns = append(turns, t)
		}
		prompts, err = r.prompts(ctx, tx, owner, id, c.Generation)
		if err != nil {
			return c, nil, nil, nil, err
		}
	}
	return c, messages, turns, prompts, tx.Commit()
}

// EnableBrowserDrafts is called once before serving a separate workspace DB.
func (r *Repository) EnableBrowserDrafts(ctx context.Context) error {
	if err := r.execWriter(ctx, `CREATE TABLE IF NOT EXISTS web_drafts (
   conversation_id TEXT PRIMARY KEY REFERENCES mobile_conversations(id) ON DELETE CASCADE,
   expires_at INTEGER NOT NULL
  )`); err != nil {
		return err
	}
	if err := r.execWriter(ctx, `CREATE TABLE IF NOT EXISTS web_revoked_sessions (
 owner_id TEXT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
 session_id TEXT NOT NULL,
 PRIMARY KEY (owner_id,session_id)
 )`); err != nil {
		return err
	}
	if err := r.execWriter(ctx, `CREATE TABLE IF NOT EXISTS web_legacy_imports (
		owner_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		conversation_id TEXT NOT NULL UNIQUE REFERENCES mobile_conversations(id) ON DELETE CASCADE
	 )`); err != nil {
		return err
	}
	if err := r.execWriter(ctx, `CREATE TABLE IF NOT EXISTS web_legacy_messages (
		owner_id TEXT NOT NULL REFERENCES web_legacy_imports(owner_id) ON DELETE CASCADE,
		legacy_id INTEGER NOT NULL,
		message_id TEXT NOT NULL UNIQUE REFERENCES mobile_messages(id) ON DELETE CASCADE,
		PRIMARY KEY(owner_id,legacy_id)
	 )`); err != nil {
		return err
	}
	if err := r.execWriter(ctx, `CREATE TABLE IF NOT EXISTS web_skill_results (
		turn_id TEXT NOT NULL REFERENCES mobile_turns(id) ON DELETE CASCADE,
		kind TEXT NOT NULL, skill_id TEXT NOT NULL, state TEXT NOT NULL,
		PRIMARY KEY(turn_id,kind,skill_id)
	 )`); err != nil {
		return err
	}
	if err := r.execWriter(ctx, `CREATE TABLE IF NOT EXISTS web_full_access (
		owner_id TEXT NOT NULL, conversation_id TEXT NOT NULL, generation INTEGER NOT NULL,
		enabled_version INTEGER NOT NULL CHECK(enabled_version>0),
		PRIMARY KEY(owner_id,conversation_id),
		FOREIGN KEY(owner_id,conversation_id) REFERENCES mobile_conversations(owner_id,id) ON DELETE CASCADE
	 )`); err != nil {
		return err
	}
	if err := r.execWriter(ctx, `CREATE TRIGGER IF NOT EXISTS web_revoke_full_access_on_epoch
		AFTER UPDATE OF security_epoch ON users WHEN NEW.security_epoch<>OLD.security_epoch
		BEGIN
			UPDATE mobile_conversations SET version=version+1 WHERE owner_id=NEW.id
				AND id IN (SELECT conversation_id FROM web_full_access WHERE owner_id=NEW.id);
			DELETE FROM web_full_access WHERE owner_id=NEW.id;
		END`); err != nil {
		return err
	}
	if err := r.initBrowserRefresh(ctx); err != nil {
		return err
	}
	if err := r.initBrowserRepositories(ctx); err != nil {
		return err
	}
	if err := r.initBrowserMain(ctx); err != nil {
		return err
	}
	r.browser = true
	return nil
}

type browserDraftKey struct{}

// SetBrowserChangeHook installs a nonblocking notification hook before serving
// requests or starting the browser runtime. Rolled back writes never notify.
func (r *Repository) SetBrowserChangeHook(notify func(string)) {
	if r.browser {
		r.browserChange = notify
	}
}

// CreateBrowserDraft leaves the conversation hidden until the first accepted turn.
func (r *Repository) CreateBrowserDraft(ctx context.Context, owner, title string, settings Settings) (Conversation, error) {
	if !r.browser {
		return Conversation{}, ErrInvalid
	}
	tx, err := r.begin(ctx)
	if err != nil {
		return Conversation{}, err
	}
	defer tx.Rollback() //nolint:errcheck // Transaction cleanup.
	if checkErr := r.pruneBrowserDrafts(ctx, tx, owner); checkErr != nil {
		return Conversation{}, checkErr
	}
	child := ctx
	if ctx.Value(transactionKey{}) == nil {
		root := &repoRequest{repository: r, tx: tx}
		child = context.WithValue(ctx, transactionKey{}, root)
		defer func() { root.done = true }()
	}
	c, err := r.Create(context.WithValue(child, browserDraftKey{}, true), owner, title, settings)
	if err != nil {
		return c, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO web_drafts(conversation_id,expires_at) VALUES(?,?)`, c.ID, time.Now().Add(24*time.Hour).Unix()); err != nil {
		return c, err
	}
	return c, tx.Commit()
}

// NameBrowserDraft publishes an empty, unexpired browser draft explicitly.
func (r *Repository) NameBrowserDraft(ctx context.Context, owner, id string, version uint64, title string) (Conversation, error) {
	if !r.browser || version == 0 || !validTitle(title) {
		return Conversation{}, ErrInvalid
	}
	return r.mutate(ctx, owner, id, version, 0, func(tx *repoTx, chat Conversation) error {
		var exists bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM web_drafts WHERE conversation_id=?)`, chat.ID).Scan(&exists); err != nil {
			return err
		}
		if !exists {
			return ErrConflict
		}
		if err := r.publishBrowserDraft(ctx, tx, chat.ID); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE mobile_conversations SET title=?,version=version+1,updated_at=? WHERE owner_id=? AND id=?`, title, time.Now().UnixMilli(), owner, id)
		return err
	})
}

func (r *Repository) pruneBrowserDrafts(ctx context.Context, tx *repoTx, owner string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM mobile_conversations WHERE owner_id=? AND id IN (
    SELECT conversation_id FROM web_drafts WHERE expires_at<=?
  ) AND NOT EXISTS(SELECT 1 FROM mobile_turns WHERE conversation_id=mobile_conversations.id)`, owner, time.Now().Unix())
	return err
}

func (r *Repository) publishBrowserDraft(ctx context.Context, tx *repoTx, id string) error {
	var expires int64
	err := tx.QueryRowContext(ctx, `SELECT expires_at FROM web_drafts WHERE conversation_id=?`, id).Scan(&expires)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if expires <= time.Now().Unix() {
		return ErrDraftExpired
	}
	_, err = tx.ExecContext(ctx, `DELETE FROM web_drafts WHERE conversation_id=?`, id)
	return err
}

// ErrDraftExpired reports that a reserved browser conversation must be recreated.
var ErrDraftExpired = errors.New("browser conversation draft expired")

// ArchiveBrowser serializes the active-execution check with the archive write.
func (r *Repository) ArchiveBrowser(ctx context.Context, owner, id string, version uint64, archived bool) (Conversation, error) {
	if !r.browser || version == 0 {
		return Conversation{}, ErrInvalid
	}
	return r.mutate(ctx, owner, id, version, 0, func(tx *repoTx, c Conversation) error {
		running, err := browserTurnActive(ctx, tx, owner, id, c.Generation)
		if err != nil {
			return err
		}
		if archived && running {
			return ErrConflict
		}
		if archived {
			if revokeErr := revokeBrowserFullAccess(ctx, tx, owner, id); revokeErr != nil {
				return revokeErr
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE mobile_conversations SET archived=?,version=version+1,updated_at=? WHERE owner_id=? AND id=?`, archived, time.Now().UnixMilli(), owner, id)
		return err
	})
}

// BrowserSessionRevoked uses the independent WAL reader so it can also verify
// authority from inside an execution transaction.
func (r *Repository) BrowserSessionRevoked(ctx context.Context, owner, session string) (bool, error) {
	if !validID(owner) || !validID(session) || !r.browser {
		return true, ErrInvalid
	}
	var found bool
	err := r.authorityReads.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM web_revoked_sessions WHERE owner_id=? AND session_id=?)`, owner, session).Scan(&found)
	return found, err
}

// RevokeBrowserSession marks the session family revoked for subsequent reads, tickets and execution.
func (r *Repository) RevokeBrowserSession(ctx context.Context, owner, session string) error {
	if !validID(owner) || !validID(session) || !r.browser {
		return ErrInvalid
	}
	return r.execWriter(ctx, `INSERT OR IGNORE INTO web_revoked_sessions(owner_id,session_id) VALUES(?,?)`, owner, session)
}

// BrowserAnswer loads a persisted assistant response for explicit memory export.
func (r *Repository) BrowserAnswer(ctx context.Context, owner, conversation, message string) (string, error) {
	if !validID(owner) || !validID(conversation) || !validID(message) || !r.browser {
		return "", ErrNotFound
	}
	var text string
	err := r.authorityReads.QueryRowContext(ctx, `SELECT m.text FROM mobile_messages m
 JOIN mobile_conversations c ON c.owner_id=m.owner_id AND c.id=m.conversation_id AND c.generation=m.generation
 WHERE m.owner_id=? AND m.conversation_id=? AND m.id=? AND m.role='assistant'`, owner, conversation, message).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNotFound
	}
	return text, err
}

// ErrBrowserTurnActive reports that the conversation already has an unfinished turn.
var ErrBrowserTurnActive = errors.New("browser conversation already has an active turn")

func browserTurnActive(ctx context.Context, tx *repoTx, owner, id string, generation uint64) (bool, error) {
	var running bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM mobile_turns WHERE owner_id=? AND conversation_id=? AND generation=?
   AND state IN ('queued','accepted','running','awaiting_prompt'))`, owner, id, generation).Scan(&running)
	return running, err
}
