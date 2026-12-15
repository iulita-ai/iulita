package dashboard

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gofiber/fiber/v2"
	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/mobile/engine"
	"github.com/iulita-ai/iulita/internal/mobile/securetoken"
	"github.com/iulita-ai/iulita/internal/security"
	"github.com/iulita-ai/iulita/internal/workspace"
)

type workspaceAPI struct {
	service *workspace.Service
	server  *Server
}

const workspaceUserKey = "workspace-user"

func (w workspaceAPI) register(api fiber.Router) {
	group := api.Group("/workspace/v1", w.authenticate)
	group.Get("/capabilities", w.capabilities)
	group.Post("/stream-tickets", w.streamTicket)
	group.Post("/logout", w.logout)
	group.Post("/conversations/:id/messages/:message/remember", w.remember)
	group.Get("/conversations/:id/repository", w.codingSelection)
	group.Put("/conversations/:id/repository", w.selectCoding)
	group.Get("/conversations/:id/source", w.source)
	group.Get("/conversations/:id/source/file", w.sourceFile)
	group.Post("/conversations/:id/source/check", w.checkPatch)
	group.Post("/conversations/:id/coding", w.prepareCoding)
	group.Get("/conversations/:id/coding/:revision", w.codingRevision)
	group.Post("/conversations/:id/coding/:revision/test", w.testCoding)
	group.Post("/conversations/:id/coding/:revision/cancel", w.cancelCoding)
	group.Post("/conversations/:id/coding/:revision/decision", w.decideCoding)

	group.Post("/legacy/import", w.importLegacy)
	group.Get("/legacy/main", w.mainChat)
	group.Get("/conversations", w.list)
	group.Post("/conversations", w.create)
	group.Get("/conversations/:id", w.read)
	group.Get("/conversations/:id/private-output", w.privateOutputs)
	group.Post("/conversations/:id/private-output", w.deliverPrivateOutput)
	group.Patch("/conversations/:id", w.update)
	group.Post("/conversations/:id/turns", w.send)
	group.Get("/conversations/:id/turns/by-client/:client", w.findTurn)
	group.Post("/conversations/:id/turns/:turn/cancel", w.cancel)
	group.Post("/conversations/:id/turns/:turn/prompts/:prompt/answer", w.answerPrompt)
	group.Post("/conversations/:id/turns/:turn/prompts/:prompt/decision", w.decidePrompt)
	group.Post("/conversations/:id/turns/:turn/prompts/:prompt/reissue", w.reissuePrompt)
}

// Keep owned conversations readable if the interactive cabinet is disabled.
func (w workspaceAPI) registerReadOnly(api fiber.Router) {
	group := api.Group("/workspace/v1", w.authenticate)
	group.Get("/legacy/main", w.mainChat)
	group.Get("/conversations", w.list)
	group.Get("/conversations/:id", w.readOnly)
}

func (w workspaceAPI) readOnly(c *fiber.Ctx) error {
	before, err := strconv.ParseUint(c.Query("before", "0"), 10, 64)
	if err != nil || before > math.MaxInt64 {
		return w.fail(c, conversations.ErrInvalid)
	}
	chat, messages, _, _, err := w.service.Repo.BrowserState(c.UserContext(), workspaceOwner(c).ID, c.Params("id"), before, 50)
	if err != nil {
		return w.fail(c, err)
	}
	return c.JSON(fiber.Map{"conversation": chat, "messages": messages})
}

func (w workspaceAPI) authenticate(c *fiber.Ctx) error {
	c.Set("Cache-Control", "no-store")
	claims := auth.GetClaims(c)
	if claims == nil || claims.TokenUse != "access" || claims.ExpiresAt == nil || claims.SecurityEpoch == 0 || claims.SessionID == "" {
		return c.Status(401).JSON(fiber.Map{"error": "workspace_login_required"})
	}
	user, err := w.server.store.GetUser(c.UserContext(), claims.UserID)
	if err != nil && !errors.Is(err, auth.ErrUserNotFound) {
		return w.fail(c, err)
	}
	if user == nil || user.Disabled || user.SecurityEpoch != claims.SecurityEpoch {
		return c.Status(401).JSON(fiber.Map{"error": "workspace_login_required"})
	}
	if user.MustChangePass {
		return c.Status(403).JSON(fiber.Map{"error": "password_change_required"})
	}
	revoked, err := w.service.Repo.BrowserSessionRevoked(c.UserContext(), user.ID, claims.SessionID)
	if err != nil {
		return w.fail(c, err)
	}
	if revoked {
		return c.Status(401).JSON(fiber.Map{"error": "workspace_login_required"})
	}
	if err := w.service.Repo.SyncBrowserOwner(c.UserContext(), user.ID, user.SecurityEpoch); err != nil {
		return w.fail(c, err)
	}
	c.Locals(workspaceUserKey, user)
	return c.Next()
}

func workspaceOwner(c *fiber.Ctx) *domain.User {
	return c.Locals(workspaceUserKey).(*domain.User) //nolint:errcheck // All workspace handlers run after authenticate sets this value.
}

func (w workspaceAPI) fail(c *fiber.Ctx, err error) error {
	var selected engine.PreferredSkillError
	if errors.As(err, &selected) {
		return c.Status(409).JSON(fiber.Map{"error": "skill_unavailable", "skill": fiber.Map{"kind": selected.Kind, "id": selected.ID}})
	}
	status, code := 500, "workspace_unavailable"
	switch {
	case errors.Is(err, conversations.ErrNotFound):
		status, code = 404, "conversation_not_found"
	case errors.Is(err, conversations.ErrInvalid):
		status, code = 400, "invalid_workspace_request"
	case errors.Is(err, conversations.ErrArchived):
		status, code = 409, "conversation_archived"
	case errors.Is(err, conversations.ErrDraftExpired):
		status, code = 410, "draft_expired"
	case errors.Is(err, engine.ErrPreferredTool):
		status, code = 409, "skill_unavailable"
	case errors.Is(err, conversations.ErrIdempotency):
		status, code = 409, "idempotency_conflict"
	case errors.Is(err, conversations.ErrBrowserTurnActive):
		status, code = 409, "turn_already_running"
	case errors.Is(err, conversations.ErrApproval), errors.Is(err, conversations.ErrFenced):
		status, code = 409, "workspace_view_required"
	case errors.Is(err, conversations.ErrConflict):
		status, code = 409, "conversation_changed"
	case errors.Is(err, conversations.ErrResync), errors.Is(err, securetoken.ErrCursor):
		status, code = 409, "resync_required"
	case errors.Is(err, conversations.ErrQueueFull):
		status, code = 429, "workspace_capacity"
	}
	return c.Status(status).JSON(fiber.Map{"error": code})
}

func (w workspaceAPI) capabilities(c *fiber.Ctx) error {
	skills, err := w.service.Capabilities(c.UserContext(), workspaceOwner(c).ID)
	if err != nil {
		return w.fail(c, err)
	}
	repositories := w.service.Repositories(workspaceOwner(c).ID)
	return c.JSON(fiber.Map{"skills": skills, "profiles": w.service.Profiles(), "default_profile": w.service.DefaultProfile(), "repositories": repositories, "private_output_available": w.server.remoteAccess != nil})
}

func (w workspaceAPI) list(c *fiber.Ctx) error {
	user := workspaceOwner(c)
	limit, err := strconv.Atoi(c.Query("limit", "50"))
	if err != nil {
		return w.fail(c, conversations.ErrInvalid)
	}
	archived, err := strconv.ParseBool(c.Query("archived", "false"))
	if err != nil {
		return w.fail(c, conversations.ErrInvalid)
	}
	items, next, err := w.service.Repo.BrowserCatalog(c.UserContext(), user.ID, c.Query("q"), archived, limit, c.Query("cursor"))
	if errors.Is(err, securetoken.ErrCursor) {
		return c.Status(409).JSON(fiber.Map{"error": "catalog_changed"})
	}
	if err != nil {
		return w.fail(c, err)
	}
	return c.JSON(fiber.Map{"conversations": items, "next": next})
}

type workspaceCreate struct {
	Title   string `json:"title"`
	Memory  string `json:"memory_mode"`
	Profile string `json:"profile_id"`
}

func (w workspaceAPI) create(c *fiber.Ctx) error {
	user := workspaceOwner(c)
	var in workspaceCreate
	if err := json.Unmarshal(c.Body(), &in); err != nil {
		return w.fail(c, conversations.ErrInvalid)
	}
	in.Title = strings.TrimSpace(security.RedactSensitiveText(in.Title))
	if in.Memory == "" {
		in.Memory = "isolated"
	}
	body, encodeErr := json.Marshal(in)
	if encodeErr != nil {
		return w.fail(c, encodeErr)
	}
	raw, _, err := w.service.Repo.Operation(c.UserContext(), user.ID, "dashboard-web", "CreateConversation", c.Get("Idempotency-Key"), body, func(ctx context.Context) ([]byte, error) {
		profile := in.Profile
		if profile == "" {
			profile = w.service.DefaultProfile()
		}
		if !slices.ContainsFunc(w.service.Profiles(), func(item llm.AvailableProfile) bool { return item.ID == profile }) {
			return nil, errWorkspaceProfile
		}
		chat, e := w.service.Repo.CreateBrowserDraft(ctx, user.ID, in.Title, conversations.Settings{ProfileID: profile, MemoryMode: in.Memory})
		if e != nil {
			return nil, e
		}
		return json.Marshal(chat)
	})
	if errors.Is(err, errWorkspaceProfile) {
		return c.Status(409).JSON(fiber.Map{"error": "model_unavailable"})
	}
	if err != nil {
		return w.fail(c, err)
	}
	c.Set("Content-Type", "application/json")
	return c.Status(201).Send(raw)
}

var errWorkspaceProfile = errors.New("verified model profile unavailable")

func (w workspaceAPI) read(c *fiber.Ctx) error {
	before, err := strconv.ParseUint(c.Query("before", "0"), 10, 64)
	if err != nil || before > math.MaxInt64 {
		return w.fail(c, conversations.ErrInvalid)
	}
	chat, msgs, turns, prompts, err := w.service.Repo.BrowserState(c.UserContext(), workspaceOwner(c).ID, c.Params("id"), before, 50)
	if err != nil {
		return w.fail(c, err)
	}
	var live workspace.LiveProgress
	for i := range turns {
		turn := &turns[i]
		if turn.State == "running" && !turn.CancellationRequested {
			live = w.service.Progress(chat.OwnerID, chat.ID, turn.ID)
			break
		}
	}
	return c.JSON(fiber.Map{"conversation": chat, "messages": msgs, "turns": turns, "live": live, "prompts": w.visibleWorkspacePrompts(c, prompts)})
}

func (w workspaceAPI) update(c *fiber.Ctx) error {
	user := workspaceOwner(c)
	id := c.Params("id")
	var in struct {
		Title        *string `json:"title"`
		PublishDraft bool    `json:"publish_draft"`
		Archived     *bool   `json:"archived"`
		Version      uint64  `json:"version"`
		FullAccess   *bool   `json:"full_access,omitempty"`
	}
	if json.Unmarshal(c.Body(), &in) != nil || (in.PublishDraft && in.Title == nil) {
		return w.fail(c, conversations.ErrInvalid)
	}
	fields := 0
	for _, present := range []bool{in.Title != nil, in.Archived != nil, in.FullAccess != nil} {
		if present {
			fields++
		}
	}
	if fields != 1 {
		return w.fail(c, conversations.ErrInvalid)
	}
	body, encodeErr := json.Marshal(struct {
		ID    string
		Input any
	}{id, in})
	if encodeErr != nil {
		return w.fail(c, encodeErr)
	}
	if in.FullAccess != nil {
		claims := auth.GetClaims(c)
		actor := conversations.ApprovalAuthority(workspace.Authority(user, claims.ExpiresAt.Time, claims.SessionID, ""))
		raw, _, err := w.service.Repo.UpdateBrowserFullAccess(c.UserContext(), actor, id, in.Version, *in.FullAccess, c.Get("Idempotency-Key"), body)
		if err != nil {
			return w.fail(c, err)
		}
		c.Set("Content-Type", "application/json")
		return c.Send(raw)
	}
	raw, _, err := w.service.Repo.Operation(c.UserContext(), user.ID, "dashboard-web", "UpdateConversation", c.Get("Idempotency-Key"), body, func(ctx context.Context) ([]byte, error) {
		var chat conversations.Conversation
		var err error
		if in.Archived != nil {
			chat, err = w.service.Repo.ArchiveBrowser(ctx, user.ID, id, in.Version, *in.Archived)
		} else {
			title := strings.TrimSpace(security.RedactSensitiveText(*in.Title))
			if in.PublishDraft {
				chat, err = w.service.Repo.NameBrowserDraft(ctx, user.ID, id, in.Version, title)
			} else {
				chat, err = w.service.Repo.Update(ctx, user.ID, id, in.Version, &title, nil)
			}
		}
		if err != nil {
			return nil, err
		}
		return json.Marshal(chat)
	}, id)
	if err != nil {
		return w.fail(c, err)
	}
	c.Set("Content-Type", "application/json")
	return c.Send(raw)
}

func (w workspaceAPI) send(c *fiber.Ctx) error {
	user := workspaceOwner(c)
	var in struct {
		ClientID   string `json:"client_message_id"`
		Text       string `json:"text"`
		Generation uint64 `json:"expected_generation"`
		Skills     []struct {
			Kind string `json:"kind"`
			ID   string `json:"id"`
		} `json:"skill_refs"`
	}
	if json.Unmarshal(c.Body(), &in) != nil || !utf8.ValidString(in.Text) || len(in.Text) > 32<<10 || strings.TrimSpace(in.Text) == "" || len(in.Skills) > 8 {
		return w.fail(c, conversations.ErrInvalid)
	}
	var preferred, instructions []string
	for _, ref := range in.Skills {
		if ref.ID == "" || len(ref.ID) > 128 {
			return w.fail(c, conversations.ErrInvalid)
		}
		switch ref.Kind {
		case "tool":
			preferred = append(preferred, ref.ID)
		case "instruction":
			instructions = append(instructions, ref.ID)
		default:
			return w.fail(c, conversations.ErrInvalid)
		}
	}
	sort.Strings(preferred)
	preferred = slices.Compact(preferred)
	sort.Strings(instructions)
	instructions = slices.Compact(instructions)
	claims := auth.GetClaims(c)
	view := c.Get("X-Iulita-View")
	if !w.server.workspaceViews.permits(claims, view, c.Params("id"), in.Generation) {
		view = ""
	}
	turn, _, err := w.service.Admit(c.UserContext(), user, claims.ExpiresAt.Time, claims.SessionID, c.Params("id"), view, conversations.Input{ClientMessageID: in.ClientID, Generation: in.Generation, Text: security.RedactSensitiveText(in.Text), PreferredTools: preferred, PreferredInstructions: instructions})
	if err != nil {
		return w.fail(c, err)
	}
	return c.Status(202).JSON(turn)
}

func (w workspaceAPI) findTurn(c *fiber.Ctx) error {
	turn, err := w.service.Repo.GetTurnByClientID(c.UserContext(), workspaceOwner(c).ID, c.Params("id"), c.Params("client"))
	if err != nil {
		return w.fail(c, err)
	}
	return c.JSON(turn)
}

func (w workspaceAPI) cancel(c *fiber.Ctx) error {
	var in struct {
		Generation uint64 `json:"expected_generation"`
	}
	if json.Unmarshal(c.Body(), &in) != nil {
		return w.fail(c, conversations.ErrInvalid)
	}
	turn, err := w.service.Repo.Cancel(c.UserContext(), workspaceOwner(c).ID, c.Params("id"), c.Params("turn"), in.Generation)
	if err != nil {
		return w.fail(c, err)
	}
	return c.JSON(turn)
}

func (w workspaceAPI) source(c *fiber.Ctx) error {
	coding, err := w.codingAccess(c)
	if err != nil {
		return w.fail(c, err)
	}
	tree, err := coding.Source().Tree(c.UserContext(), workspaceOwner(c).ID)
	if err != nil {
		return w.sourceError(c, err)
	}
	return c.JSON(tree)
}

func (w workspaceAPI) sourceFile(c *fiber.Ctx) error {
	coding, err := w.codingAccess(c)
	if err != nil {
		return w.fail(c, err)
	}
	value, err := coding.Source().File(c.UserContext(), workspaceOwner(c).ID, c.Query("commit"), c.Query("path"))
	if err != nil {
		return w.sourceError(c, err)
	}
	return c.JSON(fiber.Map{"text": value})
}

func (w workspaceAPI) sourceError(c *fiber.Ctx, err error) error {
	if errors.Is(err, workspace.ErrSourceUnsupported) {
		return c.Status(422).JSON(fiber.Map{"error": "source_unsupported"})
	}
	return c.Status(404).JSON(fiber.Map{"error": "source_not_found"})
}

func (w workspaceAPI) logout(c *fiber.Ctx) error {
	user := workspaceOwner(c)
	if err := w.service.Repo.RevokeBrowserSession(c.UserContext(), user.ID, auth.GetClaims(c).SessionID); err != nil {
		return w.fail(c, err)
	}
	return c.SendStatus(204)
}

func (w workspaceAPI) remember(c *fiber.Ctx) error {
	var in struct {
		Confirm bool `json:"confirm_account_export"`
	}
	if json.Unmarshal(c.Body(), &in) != nil || !in.Confirm {
		return w.fail(c, conversations.ErrInvalid)
	}
	user := workspaceOwner(c)
	memory, ok := w.server.store.(interface {
		SaveWorkspaceAnswer(context.Context, string, string, string, string, uint64) (int64, error)
	})
	if !ok {
		return c.SendStatus(503)
	}
	id, message := c.Params("id"), c.Params("message")
	text, err := w.service.Repo.BrowserAnswer(c.UserContext(), user.ID, id, message)
	if err != nil {
		return w.fail(c, err)
	}
	text = security.RedactSensitiveText(text)
	if strings.TrimSpace(text) == "" {
		return w.fail(c, conversations.ErrInvalid)
	}
	fact, err := memory.SaveWorkspaceAnswer(c.UserContext(), user.ID, id, message, text, user.SecurityEpoch)
	if err != nil {
		return w.fail(c, err)
	}
	return c.JSON(fiber.Map{"fact_id": fact})
}

func (w workspaceAPI) checkPatch(c *fiber.Ctx) error {
	var in struct {
		Commit string `json:"commit"`
		Patch  string `json:"patch"`
	}
	if json.Unmarshal(c.Body(), &in) != nil {
		return w.fail(c, conversations.ErrInvalid)
	}
	coding, err := w.codingAccess(c)
	if err != nil {
		return w.fail(c, err)
	}
	result, err := coding.Source().CheckPatch(c.UserContext(), workspaceOwner(c).ID, in.Commit, in.Patch)
	if errors.Is(err, workspace.ErrPatchRejected) {
		return c.Status(422).JSON(fiber.Map{"error": "patch_rejected"})
	}
	if err != nil {
		return w.sourceError(c, err)
	}
	return c.JSON(result)
}
