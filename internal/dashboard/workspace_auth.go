package dashboard

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/google/uuid"
)

func workspaceRefreshValue(owner, session string, secret []byte) string {
	return strings.Join([]string{"w1", owner, session, base64.RawURLEncoding.EncodeToString(secret)}, ".")
}

func (s *Server) workspaceLogin(c *fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	var body struct{ Username, Password string }
	if c.BodyParser(&body) != nil || body.Username == "" || body.Password == "" {
		return c.Status(400).JSON(fiber.Map{"error": "invalid credentials"})
	}
	user, ttl, err := s.authService.WorkspacePassword(c.UserContext(), body.Username, body.Password)
	if err != nil || user == nil || user.Disabled {
		return c.Status(401).JSON(fiber.Map{"error": "invalid credentials"})
	}
	session := uuid.NewString()
	var secret [32]byte
	if _, err = rand.Read(secret[:]); err != nil {
		return s.errorResponse(c, err)
	}
	digest := sha256.Sum256(secret[:])
	if err = s.workspaceService.Repo.OpenBrowserFamily(c.UserContext(), user.ID, session, user.SecurityEpoch, digest[:], time.Now().Add(ttl)); err != nil {
		return s.errorResponse(c, err)
	}
	access, err := s.authService.WorkspaceAccess(user, session)
	if err != nil {
		return s.errorResponse(c, err)
	}
	return c.JSON(fiber.Map{"access_token": access, "refresh_token": workspaceRefreshValue(user.ID, session, secret[:]), "must_change_password": user.MustChangePass})
}

func (s *Server) workspaceRefresh(c *fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	unauthorized := func() error { return c.Status(401).JSON(fiber.Map{"error": "invalid refresh token"}) }
	var body struct {
		Token string `json:"refresh_token"`
	}
	if c.BodyParser(&body) != nil || len(body.Token) > 150 {
		return unauthorized()
	}
	parts := strings.Split(body.Token, ".")
	if len(parts) != 4 || parts[0] != "w1" {
		return unauthorized()
	}
	owner, session := parts[1], parts[2]
	for _, id := range []string{owner, session} {
		parsed, err := uuid.Parse(id)
		if err != nil || parsed == uuid.Nil || parsed.String() != id {
			return unauthorized()
		}
	}
	secret, err := base64.RawURLEncoding.DecodeString(parts[3])
	if err != nil || len(secret) != 32 {
		return unauthorized()
	}
	user, err := s.store.GetUser(c.UserContext(), owner)
	if err != nil || user == nil || user.Disabled || user.MustChangePass {
		return unauthorized()
	}
	next := s.authService.NextWorkspaceSecret(secret)
	oldDigest, nextDigest := sha256.Sum256(secret), sha256.Sum256(next)
	ok, err := s.workspaceService.Repo.RotateBrowserFamily(c.UserContext(), owner, session, user.SecurityEpoch, oldDigest[:], nextDigest[:])
	if err != nil {
		return s.errorResponse(c, err)
	}
	if !ok {
		return unauthorized()
	}
	access, err := s.authService.WorkspaceAccess(user, session)
	if err != nil {
		return s.errorResponse(c, err)
	}
	return c.JSON(fiber.Map{"access_token": access, "refresh_token": workspaceRefreshValue(owner, session, next)})
}
