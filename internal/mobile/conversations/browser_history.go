package conversations

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/domain"
)

type importedRow struct {
	turn, message, role, text string
	created                   int64
}

// ImportBrowserHistory reconciles an earlier snapshot with the serialization
// point in the old store, then publishes the alias and the new writer together.
func (r *Repository) ImportBrowserHistory(ctx context.Context, owner, title, profile string, source []domain.ChatMessage, sourceHigh int64) (Conversation, error) {
	if !r.browser || !validID(owner) || !validTitle(title) || !validSettings(Settings{ProfileID: profile, MemoryMode: "account"}) {
		return Conversation{}, ErrInvalid
	}
	tx, err := r.begin(ctx)
	if err != nil {
		return Conversation{}, err
	}
	defer tx.Rollback() //nolint:errcheck // Cleanup must preserve the operation result.
	var destination string
	err = tx.QueryRowContext(ctx, `SELECT conversation_id FROM web_main_writer WHERE owner_id=?`, owner).Scan(&destination)
	if err == nil {
		return r.getFull(ctx, tx, owner, destination)
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return Conversation{}, err
	}
	err = tx.QueryRowContext(ctx, `SELECT conversation_id FROM web_legacy_imports WHERE owner_id=?`, owner).Scan(&destination)
	var chat Conversation
	switch {
	case err == nil:
		chat, err = r.getFull(ctx, tx, owner, destination)
	case errors.Is(err, sql.ErrNoRows):
		request := &repoRequest{repository: r, tx: tx}
		defer func() { request.done = true }()
		chat, err = r.Create(context.WithValue(ctx, transactionKey{}, request), owner, title, Settings{ProfileID: profile, MemoryMode: "account"})
		if err == nil {
			_, err = tx.ExecContext(ctx, `INSERT INTO web_legacy_imports(owner_id,conversation_id) VALUES(?,?)`, owner, chat.ID)
		}
	}
	if err != nil {
		return chat, err
	}
	if chat.Generation != 1 {
		return chat, ErrConflict
	}
	if active, e := browserTurnActive(ctx, tx, owner, chat.ID, chat.Generation); e != nil || active {
		if e != nil {
			return chat, e
		}
		return chat, ErrBrowserTurnActive
	}
	old, err := readImportedRows(ctx, tx, owner, chat.ID)
	if err != nil {
		return chat, err
	}
	if checkErr := moveImportedPrefix(ctx, tx, chat, len(old), len(source)); checkErr != nil {
		return chat, checkErr
	}
	var prev int64
	for i, row := range source {
		if row.ChatID != "web:"+owner || (row.UserID != owner && (row.UserID != "" || row.Role != domain.RoleAssistant)) ||
			row.ID <= prev || (row.Role != domain.RoleUser && row.Role != domain.RoleAssistant) {
			return chat, ErrInvalid
		}
		prev = row.ID
		record, matched := old[row.ID]
		if !matched || record.role != string(row.Role) || record.text != row.Content || record.created != row.CreatedAt.UnixMilli() {
			record = importedRow{turn: uuid.NewString(), message: uuid.NewString()}
		}
		seq := i + 1
		if _, err = tx.ExecContext(ctx, `INSERT INTO mobile_transcript_turns(id,owner_id,conversation_id,generation,turn_seq) VALUES(?,?,?,?,?)`, record.turn, owner, chat.ID, chat.Generation, seq); err != nil {
			return chat, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO mobile_messages(id,owner_id,conversation_id,generation,turn_id,turn_seq,message_seq,role,text,created_at) VALUES(?,?,?,?,?,?,?,?,?,?)`, record.message, owner, chat.ID, chat.Generation, record.turn, seq, seq, row.Role, row.Content, row.CreatedAt.UnixMilli()); err != nil {
			return chat, err
		}
		if _, err = tx.ExecContext(ctx, `INSERT INTO web_legacy_messages(owner_id,legacy_id,message_id) VALUES(?,?,?)`, owner, row.ID, record.message); err != nil {
			return chat, err
		}
	}
	high := max(prev, sourceHigh)
	if chat.MessageSeq > math.MaxInt64 {
		return chat, ErrInvalid
	}
	tail := int64(chat.MessageSeq) - int64(len(old))
	if tail < 0 || high >= math.MaxInt64-tail {
		return chat, ErrInvalid
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO web_main_writer(owner_id,conversation_id,last_legacy_id) VALUES(?,?,?)`, owner, chat.ID, high+tail); err != nil {
		return chat, err
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO web_main_message_ids(owner_id,legacy_id,message_id)
		SELECT m.owner_id,COALESCE(imported.legacy_id,?+m.message_seq-?),m.id FROM mobile_messages m
		LEFT JOIN web_legacy_messages imported ON imported.message_id=m.id
		WHERE m.owner_id=? AND m.conversation_id=? AND m.generation=?`, high, len(source), owner, chat.ID, chat.Generation); err != nil {
		return chat, err
	}
	if checkErr := bump(ctx, tx, owner); checkErr != nil {
		return chat, checkErr
	}
	if checkErr := r.event(ctx, tx, owner, chat.ID, chat.Generation, "", 0, "", "conversation.changed"); checkErr != nil {
		return chat, checkErr
	}
	chat, err = r.getFull(ctx, tx, owner, chat.ID)
	if err != nil {
		return chat, err
	}
	return chat, tx.Commit()
}

func readImportedRows(ctx context.Context, tx *repoTx, owner, id string) (map[int64]importedRow, error) {
	rows, err := tx.QueryContext(ctx, `SELECT legacy.legacy_id,m.turn_id,m.id,m.role,m.text,m.created_at FROM web_legacy_messages legacy
		JOIN mobile_messages m ON m.owner_id=legacy.owner_id AND m.id=legacy.message_id
		WHERE legacy.owner_id=? AND m.conversation_id=?`, owner, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // Cleanup must preserve the operation result.
	out := make(map[int64]importedRow)
	for rows.Next() {
		var id int64
		var m importedRow
		if scanErr := rows.Scan(&id, &m.turn, &m.message, &m.role, &m.text, &m.created); scanErr != nil {
			return nil, scanErr
		}
		out[id] = m
	}
	return out, rows.Err()
}

// Existing v1 UUIDs, turns and decisions survive a changed legacy prefix.
func moveImportedPrefix(ctx context.Context, tx *repoTx, chat Conversation, oldCount, newCount int) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM mobile_transcript_turns WHERE owner_id=? AND conversation_id=? AND id IN (
		SELECT m.turn_id FROM web_legacy_messages legacy JOIN mobile_messages m ON m.id=legacy.message_id WHERE legacy.owner_id=?)`,
		chat.OwnerID, chat.ID, chat.OwnerID); err != nil {
		return err
	}
	delta := int64(newCount - oldCount)
	if delta != 0 {
		var tail int64
		if err := tx.QueryRowContext(ctx, `SELECT next_turn_seq FROM mobile_conversations WHERE owner_id=? AND id=?`, chat.OwnerID, chat.ID).Scan(&tail); err != nil {
			return err
		}
		// Defer composite foreign keys while both sides of each turn key move.
		if _, err := tx.ExecContext(ctx, `PRAGMA defer_foreign_keys=ON`); err != nil {
			return err
		}
		if chat.MessageSeq > math.MaxInt64 || max(tail, int64(chat.MessageSeq)) > math.MaxInt64-int64(newCount)-1 {
			return ErrInvalid
		}
		offset := max(tail, int64(chat.MessageSeq)) + int64(newCount) + 1
		for _, shift := range []int64{offset, delta - offset} {
			for _, q := range []string{
				`UPDATE mobile_transcript_turns SET turn_seq=turn_seq+? WHERE owner_id=? AND conversation_id=? AND generation=?`,
				`UPDATE mobile_turns SET turn_seq=turn_seq+? WHERE owner_id=? AND conversation_id=? AND generation=?`,
			} {
				if _, err := tx.ExecContext(ctx, q, shift, chat.OwnerID, chat.ID, chat.Generation); err != nil {
					return err
				}
			}
			if _, err := tx.ExecContext(ctx, `UPDATE mobile_messages SET turn_seq=turn_seq+?,message_seq=message_seq+?
				WHERE owner_id=? AND conversation_id=? AND generation=?`, shift, shift, chat.OwnerID, chat.ID, chat.Generation); err != nil {
				return err
			}
		}
	}
	_, err := tx.ExecContext(ctx, `UPDATE mobile_conversations SET next_turn_seq=next_turn_seq+?,message_seq=message_seq+?,
		read_seq=CASE WHEN read_seq<=? THEN ? ELSE read_seq+? END,version=version+1,updated_at=? WHERE owner_id=? AND id=?`,
		delta, delta, oldCount, newCount, delta, time.Now().UnixMilli(), chat.OwnerID, chat.ID)
	return err
}
