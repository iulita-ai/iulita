package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"time"

	"github.com/iulita-ai/iulita/internal/domain"
)

// WorkspacePassword validates an interactive dashboard login before a browser session is issued.
func (s *Service) WorkspacePassword(ctx context.Context, username, password string) (*domain.User, time.Duration, error) {
	user, err := VerifyPasswordCredentials(ctx, s.store, username, password)
	return user, s.refreshTTL, err
}

// WorkspaceAccess issues a dashboard access JWT bound to the workspace session and account epoch.
func (s *Service) WorkspaceAccess(user *domain.User, session string) (string, error) {
	return s.createToken(user, s.tokenTTL, "access", session)
}

// NextWorkspaceSecret derives the same successor for a short response-retry
// window. Only secret hashes are persisted by the refresh family store.
func (s *Service) NextWorkspaceSecret(previous []byte) []byte {
	hash := hmac.New(sha256.New, s.jwtSecret)
	hash.Write([]byte("iulita.workspace.refresh.v1\x00"))
	hash.Write(previous)
	return hash.Sum(nil)
}

type channelSessionKey struct{}

// WithChannelSession carries a server-verified transport identity without
// exposing the token or binding it to model input.
func WithChannelSession(ctx context.Context, claims *Claims) context.Context {
	return context.WithValue(ctx, channelSessionKey{}, claims)
}

// ChannelSession returns the authenticated claims associated with the current channel request.
func ChannelSession(ctx context.Context) *Claims {
	claims, ok := ctx.Value(channelSessionKey{}).(*Claims)
	if !ok {
		return nil
	}
	return claims
}
