package workspace

import (
	"context"
	"crypto/sha256"
	"errors"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/mobile/engine"
	"github.com/iulita-ai/iulita/internal/security"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

// LegacyStore provides the account and transcript operations needed for the history cutover.
type LegacyStore interface {
	WorkspaceHistory(context.Context, string) ([]domain.ChatMessage, error)
	WorkspaceHistoryHighWater(context.Context) (int64, error)
	WithWorkspaceHistoryFrozen(context.Context, string, func(context.Context) error) error
	UnfreezeWorkspaceHistory(context.Context, string) error
	GetUser(context.Context, string) (*domain.User, error)
}

// SwitchLegacy drains the old writer and publishes the common history for an authenticated owner.
func (s *Service) SwitchLegacy(ctx context.Context, store LegacyStore, user *domain.User, title string) (conversations.Conversation, error) {
	return s.switchLegacy(ctx, store, user, title, false)
}

// SwitchEmptyLegacy creates the common history for an account whose prior transcript is empty.
func (s *Service) SwitchEmptyLegacy(ctx context.Context, store LegacyStore, user *domain.User, title string) (conversations.Conversation, error) {
	return s.switchLegacy(ctx, store, user, title, true)
}

func (s *Service) switchLegacy(ctx context.Context, store LegacyStore, user *domain.User, title string, onlyEmpty bool) (conversations.Conversation, error) {
	if chat, err := s.Repo.BrowserMain(ctx, user.ID); !errors.Is(err, conversations.ErrNotFound) {
		return chat, err
	}
	profile := s.DefaultProfile()
	if profile == "" {
		return conversations.Conversation{}, ErrLegacyProfile
	}
	title = strings.TrimSpace(security.RedactSensitiveText(title))
	if title == "" || len([]rune(title)) > 200 {
		return conversations.Conversation{}, conversations.ErrInvalid
	}
	var switched conversations.Conversation
	err := store.WithWorkspaceHistoryFrozen(ctx, user.ID, func(ctx context.Context) error {
		chat, err := s.Repo.BrowserMain(ctx, user.ID)
		if !errors.Is(err, conversations.ErrNotFound) {
			switched = chat
			return err
		}
		rows, err := store.WorkspaceHistory(ctx, user.ID)
		if errors.Is(err, sqlite.ErrLegacyWorkspaceOwnership) || errors.Is(err, sqlite.ErrLegacyWorkspaceCapacity) {
			if _, activeErr := s.Repo.BrowserMain(ctx, user.ID); errors.Is(activeErr, conversations.ErrNotFound) {
				err = errors.Join(err, store.UnfreezeWorkspaceHistory(ctx, user.ID))
			}
			return err
		}
		if err != nil {
			return err
		}
		if onlyEmpty && len(rows) > 0 {
			return errors.Join(ErrLegacyNonEmpty, store.UnfreezeWorkspaceHistory(ctx, user.ID))
		}
		high, err := store.WorkspaceHistoryHighWater(ctx)
		if err != nil {
			return err
		}
		active, err := store.GetUser(ctx, user.ID)
		if err != nil {
			return err
		}
		if active == nil || active.Disabled || active.MustChangePass || active.SecurityEpoch != user.SecurityEpoch {
			return conversations.ErrNotFound
		}
		if checkErr := s.Repo.SyncBrowserOwner(ctx, user.ID, user.SecurityEpoch); checkErr != nil {
			return checkErr
		}
		switched, err = s.Repo.ImportBrowserHistory(ctx, user.ID, title, profile, rows, high)
		if errors.Is(err, conversations.ErrBrowserTurnActive) || errors.Is(err, conversations.ErrConflict) {
			// These are pre-publication errors. Keep the legacy writer available
			// until the Main conversation has drained and the user retries.
			if _, activeErr := s.Repo.BrowserMain(ctx, user.ID); errors.Is(activeErr, conversations.ErrNotFound) {
				err = errors.Join(err, store.UnfreezeWorkspaceHistory(ctx, user.ID))
			}
		}
		return err
	})
	return switched, err
}

// ErrLegacyProfile reports that migration has no available model profile for the main chat.
var ErrLegacyProfile = errors.New("no workspace model profile")

// ErrLegacyNonEmpty requires explicit migration when the old transcript contains messages.
var ErrLegacyNonEmpty = errors.New("old web chat requires an explicit history switch")

// LegacyPage returns a page of canonical messages represented in the old web history format.
func (s *Service) LegacyPage(ctx context.Context, owner string, before int64, limit int) ([]domain.ChatMessage, error) {
	if _, err := s.Repo.BrowserMain(ctx, owner); err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 50000
	}
	remaining := limit
	var pages [][]domain.ChatMessage
	for remaining > 0 {
		n := min(remaining, 100)
		page, err := s.Repo.BrowserLegacyPage(ctx, owner, before, n)
		if err != nil {
			return nil, err
		}
		pages = append(pages, page)
		if len(page) < n {
			break
		}
		before = page[0].ID
		remaining -= len(page)
	}
	out := make([]domain.ChatMessage, 0)
	for i := len(pages) - 1; i >= 0; i-- {
		out = append(out, pages[i]...)
	}
	return out, nil
}

// LegacyTurn adapts an admitted old socket message to the normal workspace
// queue. Closing the socket stops the wait, while an accepted turn can finish.
func (s *Service) LegacyTurn(ctx context.Context, store LegacyStore, msg channel.IncomingMessage) (string, error) {
	owner, ok := domain.WebConversationOwner(msg.ChatID)
	claims := auth.ChannelSession(ctx)
	if !ok || claims == nil || claims.UserID != owner || msg.ResolvedUserID != owner || claims.TokenUse != "access" || claims.ExpiresAt == nil || claims.SessionID == "" {
		return "", conversations.ErrNotFound
	}
	user, err := store.GetUser(ctx, owner)
	if err != nil {
		return "", err
	}
	if user == nil || user.Disabled || user.MustChangePass || user.SecurityEpoch != claims.SecurityEpoch {
		return "", conversations.ErrNotFound
	}
	revoked, err := s.Repo.BrowserSessionRevoked(ctx, owner, claims.SessionID)
	if err != nil {
		return "", err
	}
	if revoked {
		return "", conversations.ErrNotFound
	}
	chat, err := s.Repo.BrowserMain(ctx, owner)
	if err != nil {
		return "", err
	}
	client := msg.ClientMessageID
	if client == "" {
		client = uuid.NewString()
	}
	changes, stop, subscribed := s.Subscribe(owner)
	if subscribed {
		defer stop()
	}
	// Legacy sockets have no per-chat access control. They never inherit the
	// workspace's automatic approvals, even when sharing the main transcript.
	authority := Authority(user, claims.ExpiresAt.Time, claims.SessionID, "")
	turn, _, err := s.engine.Accept(engine.WithAuthority(ctx, authority), user.ID, chat.ID, conversations.Input{ClientMessageID: client, Generation: chat.Generation, Text: security.RedactSensitiveText(msg.Text)})
	if err != nil {
		return "", err
	}
	timer := time.NewTicker(350 * time.Millisecond)
	defer timer.Stop()
	for {
		current, err := s.Repo.GetTurn(ctx, owner, chat.ID, turn.ID)
		if err != nil {
			return "", err
		}
		switch current.State {
		case "completed":
			if current.OutputMessageID == "" {
				return "", nil
			}
			if legacyID, err := s.Repo.BrowserLegacyMessageID(ctx, owner, current.OutputMessageID); err == nil {
				channel.SetReplyIdentity(ctx, legacyID)
			}
			return s.Repo.BrowserAnswer(ctx, owner, chat.ID, current.OutputMessageID)
		case "failed", "cancelled", "unknown_outcome":
			return "", errors.New("workspace request did not complete")
		case "awaiting_prompt":
			return "Откройте основной чат в новом кабинете, чтобы продолжить.", nil
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-changes:
		case <-timer.C:
		}
	}
}

// StoreLegacyDelivery appends a background delivery to the shared history using an idempotency key.
func (s *Service) StoreLegacyDelivery(ctx context.Context, store LegacyStore, owner, operation, text string) (bool, error) {
	user, err := store.GetUser(ctx, owner)
	if err != nil {
		return false, err
	}
	if user == nil || user.Disabled || user.MustChangePass {
		return false, conversations.ErrNotFound
	}
	text = security.RedactSensitiveText(text)
	digest := sha256.Sum256([]byte(text))
	return s.Repo.AppendBrowserDelivery(ctx, owner, operation, text, digest[:])
}

// RememberLegacyAnswer makes old numeric bookmarks share the same receipt
// and fact as the new workspace action.
func (s *Service) RememberLegacyAnswer(ctx context.Context, store workspaceFactWriter, owner, rawID string) (factID int64, handled bool, err error) {
	number, err := strconv.ParseInt(rawID, 10, 64)
	claims := auth.ChannelSession(ctx)
	if err != nil || number <= 0 || claims == nil || claims.UserID != owner || claims.SessionID == "" {
		return 0, false, nil //nolint:nilerr // Old clients also send opaque IDs handled by the legacy cache.
	}
	revoked, err := s.Repo.BrowserSessionRevoked(ctx, owner, claims.SessionID)
	if err != nil || revoked {
		return 0, true, conversations.ErrNotFound
	}
	chat, message, text, err := s.Repo.BrowserLegacyAnswer(ctx, owner, number)
	if errors.Is(err, conversations.ErrNotFound) {
		return 0, false, nil
	}
	if err != nil {
		return 0, true, err
	}
	id, err := store.SaveWorkspaceAnswer(ctx, owner, chat, message, security.RedactSensitiveText(text), claims.SecurityEpoch)
	return id, true, err
}

// LegacyIngressStore adds old-client admission and history reads to the cutover operations.
type LegacyIngressStore interface {
	LegacyStore
	BeginWorkspaceLegacyWrite(context.Context, string, bool) (func(), bool, error)
	GetHistory(context.Context, string, int) ([]domain.ChatMessage, error)
}

// RouteLegacyWeb is the only web entry into the old assistant. It reserves a
// legacy turn before admission and routes switched owners to the durable queue.
func RouteLegacyWeb(ctx context.Context, store LegacyIngressStore, service *Service, startEmpty bool, msg channel.IncomingMessage, fallback channel.MessageHandler) (string, error) {
	owner, web := domain.WebConversationOwner(msg.ChatID)
	if !web {
		return fallback(ctx, msg)
	}
	if msg.ChannelType != "web" || owner != msg.ResolvedUserID {
		return "", conversations.ErrNotFound
	}
	release, frozen, err := store.BeginWorkspaceLegacyWrite(ctx, owner, false)
	if err != nil {
		return "", err
	}
	defer release()
	if frozen {
		if service == nil {
			return "", sqlite.ErrWorkspaceSwitching
		}
		return service.LegacyTurn(ctx, store, msg)
	}
	claims := auth.ChannelSession(ctx)
	if !startEmpty || service == nil || claims == nil || claims.UserID != owner || claims.TokenUse != "access" || claims.SessionID == "" || service.DefaultProfile() == "" {
		return fallback(ctx, msg)
	}
	rows, err := store.GetHistory(ctx, msg.ChatID, 1)
	if err != nil {
		return "", err
	}
	if len(rows) != 0 {
		return fallback(ctx, msg)
	}
	user, err := store.GetUser(ctx, owner)
	if err != nil {
		return "", err
	}
	if user == nil || user.Disabled || user.MustChangePass || user.SecurityEpoch != claims.SecurityEpoch {
		return "", conversations.ErrNotFound
	}
	release()
	if _, err = service.SwitchEmptyLegacy(ctx, store, user, "Main chat"); err == nil {
		return service.LegacyTurn(ctx, store, msg)
	}
	if !errors.Is(err, ErrLegacyNonEmpty) {
		return "", err
	}
	again, switched, err := store.BeginWorkspaceLegacyWrite(ctx, owner, false)
	if err != nil {
		return "", err
	}
	defer again()
	if switched {
		return service.LegacyTurn(ctx, store, msg)
	}
	return fallback(ctx, msg)
}
