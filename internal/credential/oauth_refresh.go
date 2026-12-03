package credential

import (
	"context"
	"time"
)

// OAuthGrant pins the canonical encrypted stored grant for native token
// rotation. This is executor state, never a diagnostic observation or DTO.
type OAuthGrant struct {
	Provider, OwnerID, Scopes, EncryptedRefreshToken string
	AccountID                                        int64
	CreatedAt                                        time.Time
}

// OAuthRefreshStore preserves unresolved refresh fences across restart and
// commits token rotation only while the exact owner/grant remains canonical.
// A pending fence is never automatically cleared or retried.
type OAuthRefreshStore interface {
	BeginOAuthRefresh(context.Context, OAuthGrant) (string, error)
	CompleteOAuthRefresh(context.Context, OAuthGrant, string, string, string, time.Time) error
	OAuthRefreshBlocked(context.Context, string, string, int64) (bool, error)
}

// OAuthRefreshAborter releases only this invocation's pre-dispatch reservation.
// Once any native send is admitted, uncertainty must preserve the durable fence.
type OAuthRefreshAborter interface {
	AbortOAuthRefresh(context.Context, OAuthGrant, string) error
}
