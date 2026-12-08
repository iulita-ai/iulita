package telegram

import (
	"context"
	"time"

	"github.com/iulita-ai/iulita/internal/storage"
)

func (c *Channel) handleCompact(root context.Context, tgChatID int64, chatID string) {
	target, err := c.resolveTarget(root, chatID)
	if err != nil || !target.Private || target.ThreadID == 0 {
		c.sendSingleMessage(tgChatID, "Откройте тему и отправьте /compact / Open a topic and send /compact", 0)
		return
	}
	if c.compactFn == nil {
		c.sendSingleMessage(tgChatID, "Сжатие контекста недоступно / Context compression unavailable", 0, target.ThreadID)
		return
	}
	if c.store == nil || target.ChatID != tgChatID {
		return
	}
	allowed, err := storage.PersonalMemoryOwner(root, c.store, target.OwnerID)
	if err != nil || !allowed {
		return
	}
	root = storage.WithModelHistory(root, target.OwnerID)
	ctx, cancel := context.WithTimeout(root, 2*time.Minute)
	defer cancel()
	text, err := c.compactFn(ctx, chatID)
	if err != nil {
		text = "Не удалось сжать контекст. История сохранена / Could not compact context; history preserved"
	}
	if _, err = c.resolveTarget(root, chatID); err == nil {
		c.sendSingleMessage(tgChatID, text, 0, target.ThreadID)
	}
}
