package sqlite

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/uptrace/bun"

	"github.com/iulita-ai/iulita/internal/domain"
)

func (s *Store) SaveInsight(ctx context.Context, d *domain.Insight) error {
	if err := domain.CheckLegacyChatID(d.ChatID); err != nil {
		return err
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now()
	}
	err := s.withConversationWrite(ctx, d.ChatID, func(db bun.IDB) error { _, e := db.NewInsert().Model(d).Exec(ctx); return e })
	if err != nil {
		return fmt.Errorf("inserting insight: %w", err)
	}

	// Auto-embed in background if embedding is configured.
	if s.embedFunc != nil && d.ID > 0 {
		go func(parentCtx context.Context, id int64, content, chat string) {
			bgCtx, cancelEmbedding := context.WithTimeout(context.WithoutCancel(parentCtx), 30*time.Second)
			defer cancelEmbedding()
			if e := conversationAvailable(bgCtx, s.db, chat); e != nil {
				return
			}
			vecs, err := s.embedFunc(bgCtx, []string{content})
			if err == nil && len(vecs) > 0 {
				s.SaveInsightVector(bgCtx, id, vecs[0])
			}
		}(ctx, d.ID, d.Content, d.ChatID)
	}

	return nil
}

func (s *Store) GetRecentInsights(ctx context.Context, chatID string, limit int) ([]domain.Insight, error) {
	var insights []domain.Insight
	// Fetch extra candidates for temporal decay re-ranking.
	fetchLimit := limit * 3
	if fetchLimit < 20 {
		fetchLimit = 20
	}
	err := s.db.NewSelect().
		Model(&insights).
		Where(legacyChatPredicate).
		Where("chat_id = ?", chatID).
		Where("expires_at IS NULL OR expires_at > ?", time.Now()).
		OrderExpr("quality DESC, access_count DESC, created_at DESC").
		Limit(fetchLimit).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("getting recent insights: %w", err)
	}
	if s.halfLifeDays > 0 && len(insights) > 0 {
		if s.mmrLambda > 0 {
			sorted, scores := insightDecayScores(insights, s.halfLifeDays)
			return applyMMRInsights(sorted, scores, s.mmrLambda, limit), nil
		}
		return rankInsightsByDecay(insights, s.halfLifeDays, limit), nil
	}
	if len(insights) > limit {
		insights = insights[:limit]
	}
	return insights, nil
}

func (s *Store) DeleteExpiredInsights(ctx context.Context) error {
	_, err := s.db.NewDelete().
		Model((*domain.Insight)(nil)).
		Where(legacyChatPredicate).
		Where("expires_at IS NOT NULL AND expires_at < ?", time.Now()).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("deleting expired insights: %w", err)
	}
	return nil
}

func (s *Store) DeleteInsight(ctx context.Context, id int64, chatID string) error {
	res, err := s.db.NewDelete().
		Model((*domain.Insight)(nil)).
		Where(legacyChatPredicate).
		Where("id = ? AND chat_id = ?", id, chatID).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("deleting insight: %w", err)
	}
	rows, _ := res.RowsAffected()
	if rows == 0 {
		return fmt.Errorf("insight #%d not found", id)
	}
	return nil
}

// ReinforceInsight verifies that the internal insight reinforcement changed one live row.
func (s *Store) ReinforceInsight(ctx context.Context, id int64) error {
	query := s.db.NewUpdate().Model((*domain.Insight)(nil)).Where(legacyChatPredicate).Set("access_count=access_count+1").Set("last_accessed_at=?", time.Now()).Where("id=?", id)
	result, err := query.Exec(ctx)
	if err != nil {
		return fmt.Errorf("reinforcing insight: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return sql.ErrNoRows
	}
	return nil
}

// ReinforceInsightForOwner applies the authenticated account/chat predicate and
// verifies that a live row changed in the same canonical writer transaction.
func (s *Store) ReinforceInsightForOwner(ctx context.Context, id int64, owner, chat string) error {
	if owner == "" || chat == "" {
		return sql.ErrNoRows
	}
	return s.withConversationWrite(ctx, chat, func(db bun.IDB) error {
		result, err := db.NewUpdate().Model((*domain.Insight)(nil)).Where(legacyChatPredicate).Set("access_count=access_count+1").Set("last_accessed_at=?", time.Now()).Where("id=?", id).Where("(user_id=? OR (user_id='' AND chat_id=?))", owner, chat).Exec(ctx)
		if err != nil {
			return fmt.Errorf("reinforcing insight: %w", err)
		}
		affected, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if affected != 1 {
			return sql.ErrNoRows
		}
		return nil
	})
}

func (s *Store) SearchInsights(ctx context.Context, chatID, query string, limit int) ([]domain.Insight, error) {
	var insights []domain.Insight
	fetchLimit := limit * 3
	if fetchLimit < 20 {
		fetchLimit = 20
	}
	match := sanitizeFTS5Query(query)
	if match == "" {
		return nil, nil
	}
	err := s.db.NewSelect().
		Model(&insights).
		Where(legacyChatPredicate).
		Where("chat_id = ?", chatID).
		Where("id IN (SELECT rowid FROM insights_fts WHERE insights_fts MATCH ?)", match).
		Where("expires_at IS NULL OR expires_at > ?", time.Now()).
		OrderExpr("quality DESC, access_count DESC, created_at DESC").
		Limit(fetchLimit).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("searching insights: %w", err)
	}
	if s.halfLifeDays > 0 && len(insights) > 0 {
		if s.mmrLambda > 0 {
			sorted, scores := insightDecayScores(insights, s.halfLifeDays)
			return applyMMRInsights(sorted, scores, s.mmrLambda, limit), nil
		}
		return rankInsightsByDecay(insights, s.halfLifeDays, limit), nil
	}
	if len(insights) > limit {
		insights = insights[:limit]
	}
	return insights, nil
}

func (s *Store) CountInsights(ctx context.Context, chatID string) (int, error) {
	q := s.db.NewSelect().
		Model((*domain.Insight)(nil)).
		Where(legacyChatPredicate).
		Where("expires_at IS NULL OR expires_at > ?", time.Now())
	if chatID != "" {
		q = q.Where("chat_id = ?", chatID)
	}
	count, err := q.Count(ctx)
	if err != nil {
		return 0, fmt.Errorf("counting insights: %w", err)
	}
	return count, nil
}
