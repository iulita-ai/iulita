package dashboard

import (
	"context"
	"errors"

	"github.com/gofiber/fiber/v2"

	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/profile"
)

func (s *Server) handleProfile(c *fiber.Ctx) error {
	claims := auth.GetClaims(c)
	if claims == nil {
		return c.SendStatus(fiber.StatusUnauthorized)
	}
	reader, ok := s.store.(profile.Repository)
	if !ok {
		return c.SendStatus(fiber.StatusServiceUnavailable)
	}
	entries, err := reader.ProfileEntries(c.UserContext(), claims.UserID)
	if err != nil {
		return profileHTTPError(c, err)
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(entries)
}

func (s *Server) handleProfileEvidence(c *fiber.Ctx) error {
	claims := auth.GetClaims(c)
	if claims == nil {
		return c.SendStatus(fiber.StatusUnauthorized)
	}
	reader, ok := s.store.(profile.Repository)
	if !ok {
		return c.SendStatus(fiber.StatusServiceUnavailable)
	}
	evidence, err := reader.ProfileEvidence(c.UserContext(), claims.UserID, c.Params("id"), c.Query("revision"))
	if err != nil {
		return profileHTTPError(c, err)
	}
	out := make([]fiber.Map, 0, len(evidence))
	for i := range evidence {
		item := &evidence[i]
		out = append(out, fiber.Map{"source": item.Source.Kind, "chat": item.Source.Chat, "at": item.Source.At, "text": item.Text})
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(out)
}

func (s *Server) handleProfileDecision(c *fiber.Ctx) error {
	claims := auth.GetClaims(c)
	if claims == nil {
		return c.SendStatus(fiber.StatusUnauthorized)
	}
	writer, ok := s.store.(profile.Repository)
	if !ok {
		return c.SendStatus(fiber.StatusServiceUnavailable)
	}
	var change struct {
		Action   string `json:"action"`
		Revision string `json:"revision"`
		Value    string `json:"value"`
	}
	if err := c.BodyParser(&change); err != nil {
		return c.SendStatus(fiber.StatusBadRequest)
	}
	if err := writer.ProfileDecision(c.UserContext(), claims.UserID, c.Params("id"), change.Revision, change.Action, change.Value); err != nil {
		return profileHTTPError(c, err)
	}
	c.Set("Cache-Control", "no-store")
	return c.SendStatus(fiber.StatusNoContent)
}

func (s *Server) handleProfileMigration(c *fiber.Ctx) error {
	reporter, ok := s.store.(interface {
		ProfileMigrationCounts(context.Context) (map[string]int64, error)
	})
	if !ok {
		return c.SendStatus(fiber.StatusServiceUnavailable)
	}
	out, err := reporter.ProfileMigrationCounts(c.UserContext())
	if err != nil {
		return c.SendStatus(fiber.StatusServiceUnavailable)
	}
	c.Set("Cache-Control", "no-store")
	return c.JSON(out)
}

func profileHTTPError(c *fiber.Ctx, err error) error {
	switch {
	case errors.Is(err, profile.ErrInvalid):
		return c.SendStatus(fiber.StatusBadRequest)
	case errors.Is(err, profile.ErrConflict):
		return c.SendStatus(fiber.StatusConflict)
	case errors.Is(err, profile.ErrNotFound):
		return c.SendStatus(fiber.StatusNotFound)
	default:
		return c.SendStatus(fiber.StatusServiceUnavailable)
	}
}
