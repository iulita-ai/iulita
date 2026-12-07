package dashboard

import (
	"encoding/hex"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/remoteaccess"
)

const workspacePrivateLimit = 64 << 10

type workspacePrivateFrame struct {
	Type         string `json:"type"`
	Proof        string `json:"proof"`
	Conversation string `json:"conversation"`
	Generation   uint64 `json:"generation"`
	Execution    string `json:"execution"`
	Stdout       string `json:"stdout"`
	Stderr       string `json:"stderr"`
	Truncated    bool   `json:"truncated"`
	until        time.Time
}

type workspacePrivateMetadata struct {
	ID         string    `json:"id"`
	State      string    `json:"state"`
	FinishedAt time.Time `json:"finished_at"`
}

func privateResultAvailable(x remoteaccess.Execution) bool {
	return x.ArtifactID != "" && !x.ApprovedAt.IsZero() && !x.FinishedAt.IsZero() &&
		(x.StdoutBytes > 0 || x.StderrBytes > 0)
}

func (w workspaceAPI) privateOutputs(c *fiber.Ctx) error {
	if w.server.remoteAccess == nil {
		return w.fail(c, conversations.ErrNotFound)
	}
	scope, scopeErr := remoteScope(c)
	if scopeErr != nil {
		return scopeErr
	}
	if _, err := w.service.Repo.Get(c.UserContext(), scope.OwnerID, c.Params("id")); err != nil {
		return w.fail(c, err)
	}
	items := make([]workspacePrivateMetadata, 0)
	for _, x := range w.server.remoteAccess.Snapshot(scope).Executions { //nolint:gocritic // The catalog intentionally exposes detached map values.
		if privateResultAvailable(x) {
			items = append(items, workspacePrivateMetadata{x.ID, x.State, x.FinishedAt})
		}
	}
	slices.SortFunc(items, func(a, b workspacePrivateMetadata) int {
		if n := b.FinishedAt.Compare(a.FinishedAt); n != 0 {
			return n
		}
		return strings.Compare(a.ID, b.ID)
	})
	return c.JSON(items[:min(len(items), 20)])
}

func (w workspaceAPI) deliverPrivateOutput(c *fiber.Ctx) error {
	if w.server.remoteAccess == nil {
		return w.fail(c, conversations.ErrNotFound)
	}
	if _, ok := workspaceOrigin(c); !ok {
		return c.Status(403).JSON(fiber.Map{"error": "workspace_origin_required"})
	}
	var input struct {
		Execution string `json:"execution"`
	}
	if len(c.Body()) > 256 || c.BodyParser(&input) != nil {
		return w.fail(c, conversations.ErrInvalid)
	}
	if id, err := hex.DecodeString(input.Execution); err != nil || len(id) != 16 {
		return w.fail(c, conversations.ErrInvalid)
	}
	scope, scopeErr := remoteScope(c)
	if scopeErr != nil {
		return scopeErr
	}
	chat, err := w.service.Repo.Get(c.UserContext(), scope.OwnerID, c.Params("id"))
	if err != nil {
		return w.fail(c, err)
	}
	claims, proof := auth.GetClaims(c), c.Get("X-Iulita-View")
	views := &w.server.workspaceViews
	if chat.Archived || !views.permits(claims, proof, chat.ID, chat.Generation) {
		return c.Status(403).JSON(fiber.Map{"error": "workspace_view_required"})
	}
	execution := w.server.remoteAccess.Snapshot(scope).Executions[input.Execution]
	if !privateResultAvailable(execution) {
		return c.Status(404).JSON(fiber.Map{"error": "private_output_unavailable"})
	}
	artifact, err := w.server.remoteAccess.Artifact(scope, execution.ArtifactID)
	if err != nil {
		return c.Status(404).JSON(fiber.Map{"error": "private_output_unavailable"})
	}
	stdout := privateResultText(artifact.Stdout, workspacePrivateLimit/2)
	stderr := privateResultText(artifact.Stderr, workspacePrivateLimit/2)
	frame := workspacePrivateFrame{
		Execution: execution.ID, Stdout: stdout, Stderr: stderr,
		Truncated: execution.Truncated || len(artifact.Stdout) > workspacePrivateLimit/2 || len(artifact.Stderr) > workspacePrivateLimit/2,
		until:     time.Now().Add(5 * time.Second),
	}
	if !views.deliverPrivate(claims, proof, chat.ID, chat.Generation, frame) {
		return c.Status(409).JSON(fiber.Map{"error": "private_output_unavailable"})
	}
	return c.Status(204).Send(nil)
}

func privateResultText(text string, limit int) string {
	text = strings.ToValidUTF8(text, "\uFFFD")
	if len(text) <= limit {
		return text
	}
	for !utf8.RuneStart(text[limit]) {
		limit--
	}
	return text[:limit]
}
