package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/iulita-ai/iulita/internal/domain"
)

func (s *Store) SaveFact(ctx context.Context, f *domain.Fact) error {
	if err := domain.CheckLegacyChatID(f.ChatID); err != nil {
		return err
	}
	if f.CreatedAt.IsZero() {
		f.CreatedAt = time.Now()
	}
	if f.LastAccessedAt.IsZero() {
		f.LastAccessedAt = f.CreatedAt
	}
	err := s.withConversationWrite(ctx, f.ChatID, func(db bun.IDB) error { _, e := db.NewInsert().Model(f).Exec(ctx); return e })
	if err != nil {
		return fmt.Errorf("inserting fact: %w", err)
	}

	// Auto-embed in background if embedding is configured.
	if s.embedFunc != nil && f.ID > 0 {
		go func(parentCtx context.Context, id int64, content, chat string) {
			bgCtx, cancelEmbedding := context.WithTimeout(context.WithoutCancel(parentCtx), 30*time.Second)
			defer cancelEmbedding()
			if e := conversationAvailable(bgCtx, s.db, chat); e != nil {
				return
			}
			vecs, err := s.embedFunc(bgCtx, []string{content})
			if err == nil && len(vecs) > 0 {
				s.SaveFactVector(bgCtx, id, vecs[0])
			}
		}(ctx, f.ID, f.Content, f.ChatID)
	}

	return nil
}

func (s *Store) SearchFacts(ctx context.Context, chatID, query string, limit int) ([]domain.Fact, error) {
	var facts []domain.Fact
	fetchLimit := limit * 3
	if fetchLimit < 20 {
		fetchLimit = 20
	}
	match := sanitizeFTS5Query(query)
	if match == "" {
		return nil, nil
	}
	err := s.db.NewSelect().
		Model(&facts).
		Where(legacyChatPredicate).
		Where("chat_id = ?", chatID).
		Where("id IN (SELECT rowid FROM facts_fts WHERE facts_fts MATCH ?)", match).
		OrderExpr("access_count DESC, last_accessed_at DESC").
		Limit(fetchLimit).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("searching facts: %w", err)
	}
	if s.halfLifeDays > 0 && len(facts) > 0 {
		if s.mmrLambda > 0 {
			sorted, scores := factDecayScores(facts, s.halfLifeDays)
			return applyMMRFacts(sorted, scores, s.mmrLambda, limit), nil
		}
		return rankFactsByDecay(facts, s.halfLifeDays, limit), nil
	}
	if len(facts) > limit {
		facts = facts[:limit]
	}
	return facts, nil
}

func (s *Store) DeleteFact(ctx context.Context, id int64, chatID string) error {
	res, err := s.db.NewDelete().
		Model((*domain.Fact)(nil)).
		Where(legacyChatPredicate).
		Where("id = ? AND chat_id = ?", id, chatID).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("deleting fact: %w", err)
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("fact #%d not found", id)
	}
	return nil
}

func (s *Store) DeleteFactByID(ctx context.Context, id int64) error {
	res, err := s.db.NewDelete().
		Model((*domain.Fact)(nil)).
		Where(legacyChatPredicate).
		Where("id = ?", id).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("deleting fact: %w", err)
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("fact #%d not found", id)
	}
	return nil
}

func (s *Store) UpdateFactContent(ctx context.Context, id int64, content string) error {
	return s.updateFactContent(ctx, "", id, content)
}

func (s *Store) updateFactContent(ctx context.Context, owner string, id int64, content string) error {
	err := s.runWriteTransaction(ctx, func(ctx context.Context, tx bun.IDB) error {
		f := new(domain.Fact)
		query := tx.NewSelect().Model(f).Where("id = ?", id)
		if owner != "" {
			query.Where("user_id = ?", owner).Where(legacyChatPredicate)
		}
		if e := query.Scan(ctx); e != nil {
			return e
		}
		if e := conversationAvailable(ctx, tx, f.ChatID); e != nil {
			return e
		}
		_, e := tx.NewUpdate().Model((*domain.Fact)(nil)).Set("content = ?", content).Set("last_accessed_at = ?", time.Now()).Where("id = ?", id).Exec(ctx)
		return e
	})
	if err != nil {
		return fmt.Errorf("updating fact content: %w", err)
	}

	// Re-embed if embedding is configured.
	if s.embedFunc != nil {
		go func(factID int64, text string) {
			bgCtx := context.Background()
			vecs, err := s.embedFunc(bgCtx, []string{text})
			if err == nil && len(vecs) > 0 {
				s.SaveFactVector(bgCtx, factID, vecs[0])
			}
		}(id, content)
	}

	return nil
}

func (s *Store) DeleteFactsByQuery(ctx context.Context, chatID, query string) (int, error) {
	match := sanitizeFTS5Query(query)
	if match == "" {
		return 0, nil // no usable tokens — never delete everything
	}
	res, err := s.db.NewDelete().
		Model((*domain.Fact)(nil)).
		Where(legacyChatPredicate).
		Where("chat_id = ?", chatID).
		Where("id IN (SELECT rowid FROM facts_fts WHERE facts_fts MATCH ?)", match).
		Exec(ctx)
	if err != nil {
		return 0, fmt.Errorf("deleting facts by query: %w", err)
	}
	rows, _ := res.RowsAffected()
	return int(rows), nil
}

func (s *Store) ReinforceFact(ctx context.Context, id int64) error {
	_, err := s.db.NewUpdate().
		Model((*domain.Fact)(nil)).
		Where(legacyChatPredicate).
		Set("access_count = access_count + 1").
		Set("last_accessed_at = ?", time.Now()).
		Where("id = ?", id).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("reinforcing fact: %w", err)
	}
	return nil
}

func (s *Store) GetRecentFacts(ctx context.Context, chatID string, limit int) ([]domain.Fact, error) {
	var facts []domain.Fact
	fetchLimit := limit * 3
	if fetchLimit < 30 {
		fetchLimit = 30
	}
	err := s.db.NewSelect().
		Model(&facts).
		Where(legacyChatPredicate).
		Where("chat_id = ?", chatID).
		Order("last_accessed_at DESC").
		Limit(fetchLimit).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("getting recent facts: %w", err)
	}
	if s.halfLifeDays > 0 && len(facts) > 0 {
		if s.mmrLambda > 0 {
			sorted, scores := factDecayScores(facts, s.halfLifeDays)
			return applyMMRFacts(sorted, scores, s.mmrLambda, limit), nil
		}
		return rankFactsByDecay(facts, s.halfLifeDays, limit), nil
	}
	if len(facts) > limit {
		facts = facts[:limit]
	}
	return facts, nil
}

func (s *Store) GetAllFacts(ctx context.Context, chatID string) ([]domain.Fact, error) {
	var facts []domain.Fact
	q := s.db.NewSelect().
		Model(&facts).
		Where(legacyChatPredicate).
		Order("created_at ASC")
	if chatID != "" {
		q = q.Where("chat_id = ?", chatID)
	}
	err := q.Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("getting all facts: %w", err)
	}
	return facts, nil
}

// MutateOwnedFact is the authenticated dashboard version of the legacy fact
// mutation. Ownership is checked inside the same writer transaction.
func (s *Store) MutateOwnedFact(ctx context.Context, owner string, id int64, content *string) error {
	if owner == "" {
		return sql.ErrNoRows
	}
	if content != nil {
		return s.updateFactContent(ctx, owner, id, *content)
	}
	return s.runWriteTransaction(ctx, func(ctx context.Context, tx bun.IDB) error {
		res, err := tx.NewDelete().Model((*domain.Fact)(nil)).Where(legacyChatPredicate).Where("id = ? AND user_id = ?", id, owner).Exec(ctx)
		if err != nil {
			return err
		}
		count, err := res.RowsAffected()
		if err == nil && count != 1 {
			return sql.ErrNoRows
		}
		return err
	})
}
