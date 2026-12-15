package conversations

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/iulita-ai/iulita/internal/mobile/securetoken"
)

type browserCursor struct {
	Owner, Query, ID string
	Archived         bool
	Updated, Expires int64
	Revision         uint64
}

// BrowserCatalog lists published chats for one owner using a catalog revision and a page cursor.
func (r *Repository) BrowserCatalog(ctx context.Context, owner, query string, archived bool, limit int, token string) ([]Conversation, string, error) {
	if !r.browser || !validID(owner) {
		return nil, "", ErrNotFound
	}
	query = strings.ToLower(strings.TrimSpace(query))
	if len(query) > 400 || !utf8.ValidString(query) {
		return nil, "", ErrInvalid
	}
	limit, err := pageSize(limit)
	if err != nil {
		return nil, "", err
	}
	tx, err := r.authorityReads.BeginTx(ctx, nil)
	if err != nil {
		return nil, "", err
	}
	defer tx.Rollback() //nolint:errcheck // Cleanup must preserve the operation result.
	var revision uint64
	err = tx.QueryRowContext(ctx, `SELECT revision FROM mobile_conversation_catalog WHERE owner_id=?`, owner).Scan(&revision)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, "", err
	}
	cursor := browserCursor{Owner: owner, Query: query, Archived: archived, Revision: revision, Expires: time.Now().Add(15 * time.Minute).Unix()}
	if token != "" {
		if r.cursors.Open("web.catalog.v1", token, &cursor) != nil || cursor.Owner != owner ||
			cursor.Archived != archived || cursor.Query != query || cursor.Revision != revision || cursor.Expires <= time.Now().Unix() {
			return nil, "", securetoken.ErrCursor
		}
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+columns+`,EXISTS(
		SELECT 1 FROM web_full_access a WHERE a.owner_id=mobile_conversations.owner_id
		AND a.conversation_id=mobile_conversations.id AND a.generation=mobile_conversations.generation
	) FROM mobile_conversations
	WHERE owner_id=? AND archived=? AND NOT EXISTS (SELECT 1 FROM web_drafts WHERE conversation_id=mobile_conversations.id)
	AND (?='' OR (updated_at,id)<(?,?)) ORDER BY updated_at DESC,id DESC`, owner, archived, cursor.ID, cursor.Updated, cursor.ID)
	if err != nil {
		return nil, "", err
	}
	defer rows.Close() //nolint:errcheck // Cleanup must preserve the operation result.
	result := make([]Conversation, 0, limit)
	for rows.Next() {
		var chat Conversation
		var created, updated int64
		if scanErr := rows.Scan(&chat.ID, &chat.OwnerID, &chat.Title, &chat.Settings.ProfileID, &chat.Settings.MemoryMode, &chat.Version, &chat.Generation, &chat.Archived, &chat.MessageSeq, &chat.ReadSeq, &created, &updated, &chat.FullAccess); scanErr != nil {
			return nil, "", scanErr
		}
		if !strings.Contains(strings.ToLower(chat.Title), query) {
			continue
		}
		if len(result) == limit {
			last := result[len(result)-1]
			cursor.ID, cursor.Updated = last.ID, last.UpdatedAt.UnixMilli()
			next, err := r.cursors.Seal("web.catalog.v1", cursor)
			return result, next, err
		}
		chat.CreatedAt, chat.UpdatedAt = time.UnixMilli(created).UTC(), time.UnixMilli(updated).UTC()
		result = append(result, chat)
	}
	return result, "", rows.Err()
}
