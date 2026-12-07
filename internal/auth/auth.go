package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"golang.org/x/crypto/bcrypt"

	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/storage"
)

var (
	ErrInvalidCredentials = errors.New("invalid username or password")
	ErrUserNotFound       = errors.New("user not found")
	ErrPasswordRequired   = errors.New("password change required")
)

// Claims represents the JWT payload.
type Claims struct {
	UserID        string          `json:"user_id"`
	Username      string          `json:"username"`
	Role          domain.UserRole `json:"role"`
	SessionID     string          `json:"sid,omitempty"`
	TokenUse      string          `json:"token_use,omitempty"`
	SecurityEpoch uint64          `json:"security_epoch,omitempty"`
	jwt.RegisteredClaims
}

// Service handles authentication: JWT tokens, password hashing, user lookup.
type Service struct {
	store      storage.Repository
	jwtSecret  []byte
	tokenTTL   time.Duration
	refreshTTL time.Duration
}

// NewService creates an auth service. If jwtSecret is empty, a random one is generated.
func NewService(store storage.Repository, jwtSecret string, tokenExpiry, refreshExpiry time.Duration) *Service {
	secret := []byte(jwtSecret)
	if len(secret) == 0 {
		buf := make([]byte, 32)
		rand.Read(buf)
		secret = []byte(hex.EncodeToString(buf))
	}
	if tokenExpiry <= 0 {
		tokenExpiry = 24 * time.Hour
	}
	if refreshExpiry <= 0 {
		refreshExpiry = 7 * 24 * time.Hour
	}
	return &Service{
		store:      store,
		jwtSecret:  secret,
		tokenTTL:   tokenExpiry,
		refreshTTL: refreshExpiry,
	}
}

// Login validates credentials and returns an access token and refresh token.
func (s *Service) Login(ctx context.Context, username, password string) (accessToken, refreshToken string, mustChangePass bool, err error) {
	user, err := VerifyPasswordCredentials(ctx, s.store, username, password)
	if err != nil {
		return "", "", false, err
	}

	sid := uuid.NewString()
	accessToken, err = s.createToken(user, s.tokenTTL, "access", sid)
	if err != nil {
		return "", "", false, err
	}
	refreshToken, err = s.createToken(user, s.refreshTTL, "refresh", sid)
	if err != nil {
		return "", "", false, err
	}

	return accessToken, refreshToken, user.MustChangePass, nil
}

// RefreshToken validates a refresh token and returns a new access token.
func (s *Service) RefreshToken(ctx context.Context, tokenStr string) (string, error) {
	claims, err := s.ValidateToken(tokenStr)
	if err != nil {
		return "", fmt.Errorf("invalid refresh token: %w", err)
	}
	if claims.TokenUse != "" && claims.TokenUse != "refresh" {
		return "", ErrInvalidCredentials
	}
	user, err := s.store.GetUser(ctx, claims.UserID)
	if err != nil || user == nil || user.Disabled {
		return "", ErrUserNotFound
	}
	if claims.SecurityEpoch != 0 && claims.SecurityEpoch != user.SecurityEpoch {
		return "", ErrInvalidCredentials
	}
	// Refresh cannot upgrade a legacy/revoked session into a new account
	// capability. Only a fresh password login stamps the current epoch.
	refreshed := *user
	refreshed.SecurityEpoch = claims.SecurityEpoch
	use := ""
	if claims.TokenUse == "refresh" {
		use = "access"
	}
	return s.createToken(&refreshed, s.tokenTTL, use, claims.SessionID)
}

// ValidateToken parses and validates a JWT token, returning the claims.
func (s *Service) ValidateToken(tokenStr string) (*Claims, error) {
	token, err := jwt.ParseWithClaims(tokenStr, &Claims{}, func(t *jwt.Token) (any, error) {
		if _, ok := t.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected signing method: %v", t.Header["alg"])
		}
		return s.jwtSecret, nil
	})
	if err != nil {
		return nil, err
	}
	claims, ok := token.Claims.(*Claims)
	if !ok || !token.Valid {
		return nil, errors.New("invalid token claims")
	}
	return claims, nil
}

// HashPassword creates a bcrypt hash of the password.
func HashPassword(password string) (string, error) {
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	if err != nil {
		return "", fmt.Errorf("hashing password: %w", err)
	}
	return string(hash), nil
}

// ChangePassword validates the old password and sets a new one.
func (s *Service) ChangePassword(ctx context.Context, userID, oldPass, newPass string) error {
	user, err := s.store.GetUser(ctx, userID)
	if err != nil || user == nil || user.Disabled {
		return ErrUserNotFound
	}
	if err := bcrypt.CompareHashAndPassword([]byte(user.PasswordHash), []byte(oldPass)); err != nil {
		return ErrInvalidCredentials
	}
	hash, err := HashPassword(newPass)
	if err != nil {
		return err
	}
	user.PasswordHash = hash
	user.MustChangePass = false
	return s.store.UpdateUser(ctx, user)
}

func (s *Service) createToken(user *domain.User, ttl time.Duration, use, sid string) (string, error) {
	now := time.Now()
	claims := Claims{
		UserID:        user.ID,
		Username:      user.Username,
		Role:          user.Role,
		SecurityEpoch: user.SecurityEpoch,
		TokenUse:      use,
		SessionID:     sid,
		RegisteredClaims: jwt.RegisteredClaims{
			ExpiresAt: jwt.NewNumericDate(now.Add(ttl)),
			IssuedAt:  jwt.NewNumericDate(now),
			Subject:   user.ID,
		},
	}
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, claims)
	return token.SignedString(s.jwtSecret)
}
