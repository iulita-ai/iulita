package dashboard

import (
	"encoding/json"
	"errors"

	"github.com/gofiber/fiber/v2"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
	"github.com/iulita-ai/iulita/internal/workspace"
)

func (w workspaceAPI) mainChat(c *fiber.Ctx) error {
	chat, err := w.service.Repo.BrowserMain(c.UserContext(), workspaceOwner(c).ID)
	if err != nil {
		return w.fail(c, err)
	}
	return c.JSON(chat)
}

func (w workspaceAPI) importLegacy(c *fiber.Ctx) error {
	var input struct {
		Title string `json:"title"`
	}
	if len(c.Body()) > 1024 || json.Unmarshal(c.Body(), &input) != nil {
		return w.fail(c, conversations.ErrInvalid)
	}
	store, ok := w.server.store.(workspace.LegacyStore)
	if !ok {
		return w.fail(c, conversations.ErrNotFound)
	}
	chat, err := w.service.SwitchLegacy(c.UserContext(), store, workspaceOwner(c), input.Title)
	switch {
	case errors.Is(err, sqlite.ErrLegacyWorkspaceOwnership):
		return c.Status(409).JSON(fiber.Map{"error": "legacy_import_ownership"})
	case errors.Is(err, sqlite.ErrLegacyWorkspaceCapacity):
		return c.Status(413).JSON(fiber.Map{"error": "legacy_import_capacity"})
	case errors.Is(err, workspace.ErrLegacyProfile):
		return c.Status(409).JSON(fiber.Map{"error": "model_unavailable"})
	case errors.Is(err, sqlite.ErrWorkspaceSwitching):
		return c.Status(409).JSON(fiber.Map{"error": "legacy_import_busy"})
	case err != nil:
		return w.fail(c, err)
	default:
		return c.Status(201).JSON(chat)
	}
}
