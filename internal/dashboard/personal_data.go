package dashboard

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"slices"

	"github.com/gofiber/fiber/v2"

	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/profile"
	"github.com/iulita-ai/iulita/internal/storage"
)

func (s *Server) readOwnedFacts(c *fiber.Ctx, owner, chat, query string, limit int) error {
	allowed, checkErr := storage.PersonalMemoryOwner(c.UserContext(), s.store, owner)
	if checkErr != nil {
		return s.errorResponse(c, checkErr)
	}
	if !allowed {
		return fiber.ErrNotFound
	}
	var facts []domain.Fact
	var err error
	limit = max(1, min(limit, 250))
	if query != "" {
		facts, err = s.store.SearchFactsByUser(c.UserContext(), owner, query, limit)
	} else {
		facts, err = s.store.GetAllFactsByUser(c.UserContext(), owner)
	}
	if err != nil {
		return s.errorResponse(c, err)
	}
	if chat != "" {
		facts = slices.DeleteFunc(facts, func(f domain.Fact) bool { return f.ChatID != chat })
	}
	if len(facts) > limit {
		facts = facts[len(facts)-limit:]
	}
	return c.JSON(facts)
}

func (s *Server) countLegacyMessages(ctx context.Context, chatID string) (int, error) {
	if owner, web := domain.WebConversationOwner(chatID); web && s.workspaceService != nil {
		main, err := s.workspaceService.Repo.BrowserMain(ctx, owner)
		if !errors.Is(err, conversations.ErrNotFound) {
			if main.MessageSeq > uint64(math.MaxInt) {
				return 0, conversations.ErrInvalid
			}
			return int(main.MessageSeq), err
		}
	}
	return s.store.CountMessages(ctx, chatID)
}

func (s *Server) handleOwnedStats(c *fiber.Ctx, owner, chat string) error {
	ctx := c.UserContext()
	if chat == "" {
		chat = "web:" + owner
	}
	if !canReadLegacyWebChat(c, chat) || domain.IsMobileChatID(chat) {
		return c.SendStatus(404)
	}
	var messages int
	if chat == "web:"+owner {
		var err error
		messages, err = s.countLegacyMessages(ctx, chat)
		if err != nil {
			return s.errorResponse(c, err)
		}
	}
	facts, err := s.store.CountFactsByUser(ctx, owner)
	if err != nil {
		return s.errorResponse(c, err)
	}
	reminders, err := s.store.ListAllReminders(ctx, "")
	if err != nil {
		return s.errorResponse(c, err)
	}
	reminders = slices.DeleteFunc(reminders, func(r domain.Reminder) bool { return r.UserID != owner })
	insights := 0
	if reader, ok := s.store.(profile.Repository); ok {
		entries, err := reader.ProfileEntries(ctx, owner)
		if err == nil {
			for _, entry := range entries {
				if entry.Kind == "observation" {
					insights++
				}
			}
		}
	}
	return c.JSON(fiber.Map{"messages": messages, "facts": facts, "insights": insights, "tech_facts": 0, "reminders": len(reminders)})
}

func (s *Server) mutateOwnedFact(c *fiber.Ctx, owner string, id int64, text *string) error {
	allowed, checkErr := storage.PersonalMemoryOwner(c.UserContext(), s.store, owner)
	if checkErr != nil {
		return s.errorResponse(c, checkErr)
	}
	if !allowed {
		return fiber.ErrNotFound
	}
	store, ok := s.store.(interface {
		MutateOwnedFact(context.Context, string, int64, *string) error
	})
	if !ok {
		return fiber.ErrServiceUnavailable
	}
	err := store.MutateOwnedFact(c.UserContext(), owner, id, text)
	if errors.Is(err, sql.ErrNoRows) {
		return fiber.ErrNotFound
	}
	return err
}
