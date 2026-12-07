package channel

import (
	"context"
	"sync/atomic"
)

type replyIdentityKey struct{}

// WithReplyIdentity gives a channel handler a slot for the stable ID of its persisted response.
func WithReplyIdentity(ctx context.Context) (context.Context, *atomic.Int64) {
	id := new(atomic.Int64)
	return context.WithValue(ctx, replyIdentityKey{}, id), id
}

// SetReplyIdentity records the persisted response ID for the outgoing channel frame.
func SetReplyIdentity(ctx context.Context, id int64) {
	if value, ok := ctx.Value(replyIdentityKey{}).(*atomic.Int64); ok {
		value.Store(id)
	}
}
