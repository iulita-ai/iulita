package conversations

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/domain"
)

func (r *Repository) initBrowserMain(ctx context.Context) error {
	for _, stmt := range []string{
		`CREATE TABLE IF NOT EXISTS web_main_writer(owner_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
		 conversation_id TEXT NOT NULL UNIQUE REFERENCES mobile_conversations(id) ON DELETE CASCADE,
		 last_legacy_id INTEGER NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS web_main_message_ids(owner_id TEXT NOT NULL REFERENCES web_main_writer(owner_id) ON DELETE CASCADE,
		 legacy_id INTEGER NOT NULL, message_id TEXT NOT NULL UNIQUE REFERENCES mobile_messages(id) ON DELETE CASCADE,
		 PRIMARY KEY(owner_id,legacy_id))`,
		`CREATE TABLE IF NOT EXISTS web_main_deliveries(owner_id TEXT NOT NULL REFERENCES web_main_writer(owner_id) ON DELETE CASCADE,
		 operation_id TEXT NOT NULL, digest BLOB NOT NULL, PRIMARY KEY(owner_id,operation_id))`,
		`CREATE TRIGGER IF NOT EXISTS web_main_message_number AFTER INSERT ON mobile_messages
		 WHEN EXISTS(SELECT 1 FROM web_main_writer WHERE owner_id=NEW.owner_id AND conversation_id=NEW.conversation_id)
		 BEGIN
		   UPDATE web_main_writer SET last_legacy_id=last_legacy_id+1 WHERE owner_id=NEW.owner_id;
		   INSERT INTO web_main_message_ids(owner_id,legacy_id,message_id)
		     SELECT owner_id,last_legacy_id,NEW.id FROM web_main_writer WHERE owner_id=NEW.owner_id;
		 END`,
	} {
		if err := r.execWriter(ctx, stmt); err != nil {
			return err
		}
	}
	return nil
}

// BrowserMain finds the owner's authoritative replacement for the legacy web conversation.
func (r *Repository) BrowserMain(ctx context.Context, owner string) (Conversation, error) {
	if !r.browser || !validID(owner) {
		return Conversation{}, ErrNotFound
	}
	tx, err := r.authorityReads.BeginTx(ctx, nil)
	if err != nil {
		return Conversation{}, err
	}
	defer tx.Rollback() //nolint:errcheck // Cleanup must preserve the operation result.
	var id string
	err = tx.QueryRowContext(ctx, `SELECT conversation_id FROM web_main_writer WHERE owner_id=?`, owner).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, ErrNotFound
	}
	if err != nil {
		return Conversation{}, err
	}
	return r.getFull(ctx, tx, owner, id)
}

// BrowserLegacyPage projects the active generation onto stable legacy IDs.
func (r *Repository) BrowserLegacyPage(ctx context.Context, owner string, before int64, limit int) ([]domain.ChatMessage, error) {
	if !validID(owner) || !r.browser {
		return nil, ErrNotFound
	}
	limit, err := pageSize(limit)
	if err != nil {
		return nil, err
	}
	rows, err := r.authorityReads.QueryContext(ctx, `SELECT ids.legacy_id,m.role,m.text,m.created_at FROM web_main_message_ids ids
	 JOIN web_main_writer w ON w.owner_id=ids.owner_id
	 JOIN mobile_conversations c ON c.owner_id=w.owner_id AND c.id=w.conversation_id
	 JOIN mobile_messages m ON m.id=ids.message_id AND m.owner_id=c.owner_id AND m.conversation_id=c.id AND m.generation=c.generation
	 WHERE ids.owner_id=? AND (?=0 OR ids.legacy_id<?) ORDER BY ids.legacy_id DESC LIMIT ?`, owner, before, before, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // Cleanup must preserve the operation result.
	result := make([]domain.ChatMessage, 0, limit)
	for rows.Next() {
		item := domain.ChatMessage{ChatID: "web:" + owner, UserID: owner}
		var stamp int64
		if err := rows.Scan(&item.ID, &item.Role, &item.Content, &stamp); err != nil {
			return nil, err
		}
		item.CreatedAt = time.UnixMilli(stamp).UTC()
		result = append(result, item)
	}
	for i, j := 0, len(result)-1; i < j; i, j = i+1, j-1 {
		result[i], result[j] = result[j], result[i]
	}
	return result, rows.Err()
}

// BrowserLegacyMessageID resolves the stable numeric ID used by the legacy client.
func (r *Repository) BrowserLegacyMessageID(ctx context.Context, owner, message string) (int64, error) {
	var id int64
	err := r.authorityReads.QueryRowContext(ctx, `SELECT legacy_id FROM web_main_message_ids WHERE owner_id=? AND message_id=?`, owner, message).Scan(&id)
	return id, err
}

// BrowserLegacyAnswer resolves an old numeric bookmark to the canonical
// assistant message within the owner's currently active main generation.
func (r *Repository) BrowserLegacyAnswer(ctx context.Context, owner string, legacyID int64) (conversation, message, text string, err error) {
	err = r.authorityReads.QueryRowContext(ctx, `SELECT c.id,m.id,m.text FROM web_main_message_ids ids
		JOIN web_main_writer w ON w.owner_id=ids.owner_id
		JOIN mobile_conversations c ON c.owner_id=w.owner_id AND c.id=w.conversation_id
		JOIN mobile_messages m ON m.id=ids.message_id AND m.owner_id=c.owner_id AND m.conversation_id=c.id AND m.generation=c.generation
		WHERE ids.owner_id=? AND ids.legacy_id=? AND m.role='assistant'`, owner, legacyID).Scan(&conversation, &message, &text)
	if errors.Is(err, sql.ErrNoRows) {
		err = ErrNotFound
	}
	return
}

// AppendBrowserDelivery makes the transcript append and its delivery receipt
// a single commit. It never schedules a model turn.
func (r *Repository) AppendBrowserDelivery(ctx context.Context, owner, operation, text string, digest []byte) (bool, error) {
	if !r.browser || !validID(owner) || operation == "" || len(operation) > 180 || strings.TrimSpace(text) == "" || len(text) > 1<<20 || !utf8.ValidString(text) || len(digest) != 32 {
		return false, ErrInvalid
	}
	tx, err := r.begin(ctx)
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // Cleanup must preserve the operation result.
	var id string
	err = tx.QueryRowContext(ctx, `SELECT conversation_id FROM web_main_writer WHERE owner_id=?`, owner).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ErrNotFound
	}
	if err != nil {
		return false, err
	}
	var recorded []byte
	err = tx.QueryRowContext(ctx, `SELECT digest FROM web_main_deliveries WHERE owner_id=? AND operation_id=?`, owner, operation).Scan(&recorded)
	if err == nil {
		if !bytes.Equal(recorded, digest) {
			return false, ErrIdempotency
		}
		return false, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	chat, err := get(ctx, tx, owner, id)
	if err != nil {
		return false, err
	}
	var size int64
	if scanErr := tx.QueryRowContext(ctx, `SELECT COALESCE(SUM(length(CAST(text AS BLOB))),0) FROM mobile_messages WHERE owner_id=?`, owner).Scan(&size); scanErr != nil {
		return false, scanErr
	}
	if size+int64(len(text)) > 64<<20 {
		return false, ErrQueueFull
	}
	var turnSeq, messageSeq uint64
	if queryErr := tx.QueryRowContext(ctx, `UPDATE mobile_conversations SET next_turn_seq=next_turn_seq+1,message_seq=message_seq+1,updated_at=?
		WHERE owner_id=? AND id=? RETURNING next_turn_seq,message_seq`, time.Now().UnixMilli(), owner, id).Scan(&turnSeq, &messageSeq); queryErr != nil {
		return false, queryErr
	}
	turn, message := uuid.NewString(), uuid.NewString()
	if _, err = tx.ExecContext(ctx, `INSERT INTO mobile_transcript_turns(id,owner_id,conversation_id,generation,turn_seq) VALUES(?,?,?,?,?)`, turn, owner, id, chat.Generation, turnSeq); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO mobile_messages(id,owner_id,conversation_id,generation,turn_id,turn_seq,message_seq,role,text,created_at)
		VALUES(?,?,?,?,?,?,?,'assistant',?,?)`, message, owner, id, chat.Generation, turn, turnSeq, messageSeq, text, time.Now().UnixMilli()); err != nil {
		return false, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO web_main_deliveries(owner_id,operation_id,digest) VALUES(?,?,?)`, owner, operation, digest); err != nil {
		return false, err
	}
	if checkErr := r.event(ctx, tx, owner, id, chat.Generation, "", 0, "", "conversation.changed"); checkErr != nil {
		return false, checkErr
	}
	if checkErr := bump(ctx, tx, owner); checkErr != nil {
		return false, checkErr
	}
	return true, tx.Commit()
}
