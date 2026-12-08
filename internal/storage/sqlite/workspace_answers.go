package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/uptrace/bun"

	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/storage"
)

// ErrWorkspaceAnswerOwner reports that the account cannot currently save a workspace answer.
var ErrWorkspaceAnswerOwner = errors.New("workspace account is unavailable")

// SaveWorkspaceAnswer copies an explicitly selected reply into the owner's
// account memory. The receipt and fact share one transaction so repeating the
// request after a lost response returns the existing fact.
func (s *Store) SaveWorkspaceAnswer(ctx context.Context, owner, conversation, message, text string, epoch uint64) (int64, error) {
	var factID int64
	err := s.runWriteTransaction(ctx, func(ctx context.Context, tx bun.IDB) error {
		var allowed bool
		if err := tx.QueryRowContext(ctx, storage.PersonalMemoryOwnerSQL, owner, owner).Scan(&allowed); err != nil {
			return err
		}
		if !allowed {
			return ErrWorkspaceAnswerOwner
		}
		var active bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=? AND security_epoch=? AND disabled=0 AND must_change_pass=0)`, owner, epoch).Scan(&active); err != nil {
			return err
		}
		if !active {
			return ErrWorkspaceAnswerOwner
		}
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS web_answer_facts (
      owner_id TEXT NOT NULL, message_id TEXT NOT NULL, fact_id INTEGER NOT NULL,
      PRIMARY KEY (owner_id,message_id)
   )`); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `SELECT saved.fact_id FROM web_answer_facts saved JOIN facts f ON f.id=saved.fact_id AND f.user_id=saved.owner_id WHERE saved.owner_id=? AND saved.message_id=?`, owner, message).Scan(&factID)
		if err == nil {
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		now := time.Now()
		fact := &domain.Fact{ChatID: "workspace:" + conversation, UserID: owner, Content: text, SourceType: "bookmark", CreatedAt: now, LastAccessedAt: now}
		if _, err = tx.NewInsert().Model(fact).Exec(ctx); err != nil {
			return err
		}
		factID = fact.ID
		_, err = tx.ExecContext(ctx, `INSERT INTO web_answer_facts(owner_id,message_id,fact_id) VALUES(?,?,?)
    ON CONFLICT(owner_id,message_id) DO UPDATE SET fact_id=excluded.fact_id`, owner, message, factID)
		return err
	})
	return factID, err
}
