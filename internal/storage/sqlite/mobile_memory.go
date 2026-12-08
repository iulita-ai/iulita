package sqlite

import (
	"context"
	"strings"

	"github.com/iulita-ai/iulita/internal/storage"
)

// ReadMobileRelevantKnowledge augments the bounded baseline with FTS matches
// from this owner's saved facts. Legacy namespace exclusions stay in force.
func (s *Store) ReadMobileRelevantKnowledge(ctx context.Context, owner, query string) (string, error) {
	allowed, err := storage.PersonalMemoryOwner(ctx, s, owner)
	if err != nil || !allowed {
		return "", err
	}
	baseline, err := s.readMobileSavedKnowledge(ctx, owner)
	if err != nil {
		return "", err
	}
	words := strings.Fields(query)
	if len(words) > 32 {
		words = words[:32]
	}
	match := sanitizeFTS5Query(strings.Join(words, " "))
	if match == "" {
		return baseline, nil
	}
	var values []string
	if checkErr := s.db.NewRaw(`SELECT substr(content,1,1024) FROM facts WHERE user_id=? AND `+legacyChatPredicate+` AND `+storage.ConsistentMemorySourceSQL+` AND id IN (SELECT rowid FROM facts_fts WHERE facts_fts MATCH ?) ORDER BY last_accessed_at DESC,id DESC LIMIT 4`, owner, owner, owner, owner, match).Scan(ctx, &values); checkErr != nil {
		return "", checkErr
	}
	for _, value := range values {
		if len(baseline)+len(value)+1 <= 24<<10 {
			baseline += value + "\n"
		}
	}
	return baseline, nil
}

// ReadMobileSavedKnowledge is an explicit account-memory snapshot, never a
// mobile namespace opt-out. LIMIT and substring caps apply in SQL, before any
// large legacy row enters RAM. No history search or memory writes are performed.
func (s *Store) ReadMobileSavedKnowledge(ctx context.Context, owner string) (string, error) {
	allowed, err := storage.PersonalMemoryOwner(ctx, s, owner)
	if err != nil || !allowed {
		return "", err
	}
	return s.readMobileSavedKnowledge(ctx, owner)
}

func (s *Store) readMobileSavedKnowledge(ctx context.Context, owner string) (string, error) {
	var out strings.Builder
	queries := []string{
		`SELECT CASE WHEN length(CAST(content AS BLOB))<=16384 THEN content ELSE substr(content,1,4096) END FROM (SELECT user_id,content,updated_at,1 priority FROM account_directives UNION ALL SELECT user_id,content,updated_at,0 priority FROM directives WHERE ` + legacyChatPredicate + ` AND ` + storage.ConsistentMemorySourceSQL + `) WHERE user_id=? ORDER BY priority DESC,updated_at DESC LIMIT 1`,
		`SELECT substr(content,1,1024) FROM facts WHERE user_id=? AND ` + legacyChatPredicate + ` AND ` + storage.ConsistentMemorySourceSQL + ` ORDER BY id DESC LIMIT 8`,
	}
	for _, query := range queries {
		var values []string
		if err := s.db.NewRaw(query, owner, owner, owner, owner).Scan(ctx, &values); err != nil {
			return "", err
		}
		for _, value := range values {
			if out.Len()+len(value)+1 <= 24<<10 {
				out.WriteString(value)
				out.WriteByte('\n')
			}
		}
	}
	return out.String(), nil
}
