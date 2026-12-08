package storage

import "context"

// PersonalMemoryOwner admits only owners accepted by the current storage policy.
func PersonalMemoryOwner(ctx context.Context, store Repository, owner string) (bool, error) {
	scoped, ok := store.(interface {
		CanUsePersonalMemory(context.Context, string) (bool, error)
	})
	if !ok || owner == "" {
		return false, nil
	}
	return scoped.CanUsePersonalMemory(ctx, owner)
}

// PersonalMemoryOwnerSQL is shared by the legacy store and the mobile writer
// on the primary SQLite file. Both placeholders are the verified account ID.
const PersonalMemoryOwnerSQL = `SELECT EXISTS(SELECT 1 FROM users WHERE id=? AND disabled=0)
 AND NOT EXISTS(SELECT 1 FROM personal_memory_blocked_owners WHERE owner_id=?)
 AND EXISTS(SELECT 1 FROM personal_memory_boundary WHERE id=1 AND version=1)`

type modelHistoryKey struct{}

// WithModelHistory restricts history projected into a model turn. User-facing
// transcript endpoints keep the original history.
func WithModelHistory(ctx context.Context, owner string) context.Context {
	return context.WithValue(ctx, modelHistoryKey{}, owner)
}

// ModelHistoryOwner returns the verified replay scope of a model turn.
func ModelHistoryOwner(ctx context.Context) (string, bool) {
	owner, scoped := ctx.Value(modelHistoryKey{}).(string)
	return owner, scoped
}

// ConsistentMemorySourceSQL drops records whose named source is known to belong
// to a different account. Empty source IDs remain valid for explicit saves.
const ConsistentMemorySourceSQL = `(substr(chat_id,1,4)<>'web:' OR chat_id='web:' || ?)
 AND chat_id NOT IN (SELECT conversation_id FROM telegram_conversation_routes WHERE owner_id<>?)
 AND chat_id NOT IN (SELECT channel_user_id FROM user_channels WHERE channel_type='telegram' AND user_id<>?)`
