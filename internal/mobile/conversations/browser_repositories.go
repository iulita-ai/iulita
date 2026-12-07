package conversations

import (
	"context"
	"database/sql"
	"errors"
)

func (r *Repository) initBrowserRepositories(ctx context.Context) error {
	return r.execWriter(ctx, `CREATE TABLE IF NOT EXISTS web_coding_selection(
		owner_id TEXT NOT NULL, conversation_id TEXT NOT NULL, generation INTEGER NOT NULL,
		repository_id TEXT NOT NULL, binding TEXT NOT NULL,
		PRIMARY KEY(owner_id,conversation_id),
		FOREIGN KEY(owner_id,conversation_id) REFERENCES mobile_conversations(owner_id,id) ON DELETE CASCADE)`)
}

// BrowserRepositorySelection reads the selected source for an active account-memory conversation.
func (r *Repository) BrowserRepositorySelection(ctx context.Context, owner, conversation string) (id, binding string, err error) {
	if !r.browser || !validID(owner) || !validID(conversation) {
		return "", "", ErrNotFound
	}
	err = r.authorityReads.QueryRowContext(ctx, `SELECT COALESCE(s.repository_id,''), COALESCE(s.binding,'')
		FROM mobile_conversations c LEFT JOIN web_coding_selection s ON s.owner_id=c.owner_id
		  AND s.conversation_id=c.id AND s.generation=c.generation
		WHERE c.owner_id=? AND c.id=? AND c.memory_mode='account' AND c.archived=0
		  AND NOT EXISTS (SELECT 1 FROM web_drafts WHERE conversation_id=c.id)`, owner, conversation).Scan(&id, &binding)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", ErrNotFound
	}
	return id, binding, err
}

// SelectBrowserRepository binds an authorized repository to the current conversation generation.
func (r *Repository) SelectBrowserRepository(ctx context.Context, owner, conversation, id, binding string) error {
	if !r.browser || !validID(owner) || !validID(conversation) || id == "" || len(id) > 32 || len(binding) != 64 {
		return ErrInvalid
	}
	tx, err := r.begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // Cleanup must preserve the operation result.
	res, err := tx.ExecContext(ctx, `INSERT INTO web_coding_selection(owner_id,conversation_id,generation,repository_id,binding)
		SELECT c.owner_id,c.id,c.generation,?,? FROM mobile_conversations c
		WHERE c.owner_id=? AND c.id=? AND c.memory_mode='account' AND c.archived=0
		  AND NOT EXISTS (SELECT 1 FROM web_drafts WHERE conversation_id=c.id)
		ON CONFLICT(owner_id,conversation_id) DO UPDATE SET generation=excluded.generation,
		  repository_id=excluded.repository_id,binding=excluded.binding`, id, binding, owner, conversation)
	if err != nil {
		return err
	}
	if affected, err := res.RowsAffected(); err != nil || affected != 1 {
		if err != nil {
			return err
		}
		return ErrNotFound
	}
	return tx.Commit()
}
