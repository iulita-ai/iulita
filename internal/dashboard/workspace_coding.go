package dashboard

import (
	"context"
	"encoding/json"
	"errors"

	"github.com/gofiber/fiber/v2"
	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/workspace"
)

func (w workspaceAPI) codingAccess(c *fiber.Ctx) (*workspace.Coding, error) {
	return w.service.SelectedCoding(c.UserContext(), workspaceOwner(c).ID, c.Params("id"), c.Query("repository"))
}

func (w workspaceAPI) codingSelection(c *fiber.Ctx) error {
	id, err := w.service.CodingSelection(c.UserContext(), workspaceOwner(c).ID, c.Params("id"))
	if err != nil {
		return w.fail(c, err)
	}
	return c.JSON(fiber.Map{"repository": id})
}

func (w workspaceAPI) selectCoding(c *fiber.Ctx) error {
	var in struct {
		Repository string `json:"repository"`
	}
	if len(c.Body()) > 256 || json.Unmarshal(c.Body(), &in) != nil {
		return w.fail(c, conversations.ErrInvalid)
	}
	if err := w.service.SelectCoding(c.UserContext(), workspaceOwner(c).ID, c.Params("id"), in.Repository); err != nil {
		return w.fail(c, err)
	}
	return c.JSON(fiber.Map{"repository": in.Repository})
}

func (w workspaceAPI) finishCoding(c *fiber.Ctx, revision workspace.CodingRevision, err error) error {
	switch {
	case err == nil:
		return c.JSON(revision)
	case errors.Is(err, workspace.ErrCodingCapacity):
		return c.Status(429).JSON(fiber.Map{"error": "workspace_capacity"})
	case errors.Is(err, workspace.ErrCodingConflict):
		return c.Status(409).JSON(fiber.Map{"error": "coding_conflict"})
	case errors.Is(err, workspace.ErrCodingUnavailable):
		return c.Status(503).JSON(fiber.Map{"error": "coding_unavailable"})
	case errors.Is(err, workspace.ErrPatchRejected), errors.Is(err, workspace.ErrSourceUnsupported):
		return c.Status(422).JSON(fiber.Map{"error": "patch_rejected"})
	case errors.Is(err, workspace.ErrSourceNotFound):
		return c.Status(404).JSON(fiber.Map{"error": "source_not_found"})
	default:
		return w.fail(c, err)
	}
}

func (w workspaceAPI) prepareCoding(c *fiber.Ctx) error {
	coding, err := w.codingAccess(c)
	if err != nil {
		return w.fail(c, err)
	}
	var in struct {
		Base  string `json:"base"`
		Patch string `json:"patch"`
	}
	if json.Unmarshal(c.Body(), &in) != nil {
		return w.fail(c, conversations.ErrInvalid)
	}
	revision, err := coding.Prepare(c.UserContext(), workspaceOwner(c).ID, c.Params("id"), c.Get("Idempotency-Key"), in.Base, in.Patch)
	return w.finishCoding(c, revision, err)
}

func (w workspaceAPI) codingRevision(c *fiber.Ctx) error {
	coding, err := w.codingAccess(c)
	if err != nil {
		return w.fail(c, err)
	}
	revision, err := coding.Revision(c.UserContext(), c.Params("id"), c.Params("revision"))
	return w.finishCoding(c, revision, err)
}

func (w workspaceAPI) testCoding(c *fiber.Ctx) error {
	coding, err := w.codingAccess(c)
	if err != nil {
		return w.fail(c, err)
	}
	claims := auth.GetClaims(c)
	identity := workspaceTicket{owner: claims.UserID, session: claims.SessionID, epoch: claims.SecurityEpoch, until: claims.ExpiresAt.Time}
	var in struct {
		Digest string `json:"digest"`
	}
	if json.Unmarshal(c.Body(), &in) != nil {
		return w.fail(c, conversations.ErrInvalid)
	}
	revision, err := coding.StartTest(c.UserContext(), c.Params("id"), c.Params("revision"), in.Digest, c.Get("Idempotency-Key"), func(ctx context.Context) bool {
		return w.streamAuthorized(ctx, identity)
	})
	return w.finishCoding(c, revision, err)
}

func (w workspaceAPI) cancelCoding(c *fiber.Ctx) error {
	coding, err := w.codingAccess(c)
	if err != nil {
		return w.fail(c, err)
	}
	revision, err := coding.CancelTest(c.Params("id"), c.Params("revision"))
	return w.finishCoding(c, revision, err)
}

func (w workspaceAPI) decideCoding(c *fiber.Ctx) error {
	coding, err := w.codingAccess(c)
	if err != nil {
		return w.fail(c, err)
	}
	if _, ok := workspaceOrigin(c); !ok {
		return c.Status(403).JSON(fiber.Map{"error": "workspace_origin_required"})
	}
	var in struct {
		Digest   string `json:"digest"`
		Decision string `json:"decision"`
		View     string `json:"view"`
	}
	if json.Unmarshal(c.Body(), &in) != nil {
		return w.fail(c, conversations.ErrInvalid)
	}
	if in.Decision == "accepted" {
		owner := workspaceOwner(c).ID
		chat, operationErr := w.service.Repo.Get(c.UserContext(), owner, c.Params("id"))
		if operationErr != nil {
			return w.fail(c, operationErr)
		}
		if !w.server.workspaceViews.permits(auth.GetClaims(c), in.View, chat.ID, chat.Generation) {
			return c.Status(403).JSON(fiber.Map{"error": "workspace_view_required"})
		}
	}
	revision, err := coding.Decide(c.UserContext(), c.Params("id"), c.Params("revision"), in.Digest, in.Decision)
	return w.finishCoding(c, revision, err)
}
