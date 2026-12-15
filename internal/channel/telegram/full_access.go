package telegram

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/google/uuid"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

// FullAccessStore checks the current Telegram binding and owner on every
// operation. A write must atomically match and advance the stored revision.
type FullAccessStore interface {
	TelegramFullAccess(ctx context.Context, owner, externalID string) (enabled bool, revision int64, err error)
	SetTelegramFullAccess(ctx context.Context, owner, externalID string, expectedRevision int64, enabled bool) error
}

// Only the sequential Telegram update dispatcher touches pending. Each owner
// has one short-lived button across all topics, independent of tool prompts.
type telegramFullAccess struct {
	store   FullAccessStore
	pending map[int64]accessButton
}

type accessButton struct {
	actor                      interact.Actor
	conversation, locale, data string
	thread, message            int
	revision                   int64
	enable                     bool
	expires                    time.Time
}

// SetFullAccessStore installs the account-wide Telegram preference before Start.
func (c *Channel) SetFullAccessStore(store FullAccessStore) {
	if store != nil && !c.testEnvironment {
		c.fullAccess = &telegramFullAccess{store: store, pending: make(map[int64]accessButton)}
	}
}

func isFullAccessCommand(text string) bool {
	fields := strings.Fields(text)
	return len(fields) > 0 && strings.SplitN(fields[0], "@", 2)[0] == "/fullaccess"
}

func (c *Channel) ownAccessMessage(m *models.Message, msg channel.IncomingMessage, target channel.TelegramTarget) bool {
	return c.fullAccess != nil && c.directOwnerMessage(m, msg, target)
}

// directOwnerMessage checks native provenance before a message can be moved
// into a new topic, debounced or passed to the assistant.
func (c *Channel) directOwnerMessage(m *models.Message, msg channel.IncomingMessage, target channel.TelegramTarget) bool {
	return c.botID > 0 && c.instanceID != "" && msg.ChannelType == "telegram" &&
		msg.ChannelInstanceID == c.instanceID && msg.ProvenPrivateRoute && msg.ResolvedUserID != "" &&
		m.From != nil && !m.From.IsBot && m.From.ID > 0 && c.isAllowed(m.From.ID) && m.From.ID == m.Chat.ID &&
		m.Chat.Type == models.ChatTypePrivate && msg.UserID == strconv.FormatInt(m.From.ID, 10) &&
		target.Private && target.OwnerID == msg.ResolvedUserID && target.ChatID == m.Chat.ID &&
		target.ThreadID == m.MessageThreadID && target.InstanceID == c.instanceID &&
		m.ForwardOrigin == nil && !m.IsAutomaticForward && m.ViaBot == nil && m.SenderChat == nil &&
		m.SenderBusinessBot == nil && m.BusinessConnectionID == "" && m.GuestBotCallerUser == nil && m.GuestBotCallerChat == nil
}

func (c *Channel) fullAccessRevision(ctx context.Context, m *models.Message, msg channel.IncomingMessage, target channel.TelegramTarget) int64 {
	if c.ownAccessMessage(m, msg, target) {
		on, rev, err := c.fullAccess.store.TelegramFullAccess(ctx, msg.ResolvedUserID, msg.UserID)
		if err == nil && on && rev > 0 && ctx.Err() == nil {
			return rev
		}
	}
	return 0
}

func accessStatus(locale string, enabled bool) string {
	if enabled {
		return dayText(locale, "Full access is on for all your private Telegram chats and topics. Send /fullaccess off to turn it off.",
			"Полный доступ включён во всех ваших личных чатах и темах Telegram. Чтобы отключить его, отправьте /fullaccess off.")
	}
	return dayText(locale, "Full access is off. Iulita will ask for confirmation as usual.",
		"Полный доступ выключен. Иулита будет запрашивать подтверждения как обычно.")
}

func accessUnavailable(locale string) string {
	return dayText(locale, "Could not verify the setting. Check /fullaccess again.",
		"Не удалось проверить настройку. Откройте /fullaccess ещё раз.")
}

const accessPrefix = "fa:"

func (c *Channel) handleFullAccessCommand(ctx context.Context, m *models.Message, msg channel.IncomingMessage, target channel.TelegramTarget) {
	fields := strings.Fields(m.Text)
	if len(fields) == 0 || !c.ownAccessMessage(m, msg, target) || m.RichMessage != nil {
		return
	}
	if name, ok := c.commandName(fields[0]); !ok || name != "/fullaccess" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	locale := i18n.ResolveLocale(msg.Locale, msg.LanguageCode).String()
	send := func(text string, keyboard models.ReplyMarkup) *models.Message {
		sent, err := c.bot.SendMessage(ctx, &bot.SendMessageParams{ChatID: m.Chat.ID, MessageThreadID: m.MessageThreadID, Text: text, ProtectContent: true, ReplyMarkup: keyboard})
		c.noteFailure("Telegram full access status unavailable", err)
		return sent
	}
	for id := range c.fullAccess.pending {
		if id == m.From.ID || !c.fullAccess.pending[id].expires.After(time.Now()) {
			delete(c.fullAccess.pending, id)
		}
	}
	if len(fields) > 2 || len(fields) == 2 && fields[1] != "off" && fields[1] != "on" {
		send(dayText(locale, "Open /fullaccess or disable with /fullaccess off.", "Откройте /fullaccess или отключите доступ командой /fullaccess off."), nil)
		return
	}
	owner, external := msg.ResolvedUserID, msg.UserID
	on, rev, err := c.fullAccess.store.TelegramFullAccess(ctx, owner, external)
	if err != nil {
		send(accessUnavailable(locale), nil)
		return
	}
	if len(fields) == 2 && fields[1] == "off" {
		if setErr := c.fullAccess.store.SetTelegramFullAccess(ctx, owner, external, rev, false); setErr != nil {
			send(accessUnavailable(locale), nil)
			return
		}
		send(accessStatus(locale, false), nil)
		return
	}
	// Create a disabled preference before the first button. This gives
	// unlink and account-reset triggers a revision to invalidate even if
	// this owner has never granted access.
	if rev == 0 {
		if seedErr := c.fullAccess.store.SetTelegramFullAccess(ctx, owner, external, 0, false); seedErr != nil {
			send(accessUnavailable(locale), nil)
			return
		}
		on, rev, err = c.fullAccess.store.TelegramFullAccess(ctx, owner, external)
		if err != nil || rev <= 0 {
			send(accessUnavailable(locale), nil)
			return
		}
	}
	button := accessButton{
		actor:        interact.Actor{UserID: owner, ExternalID: external, Channel: "telegram", ChannelInstance: c.instanceID},
		conversation: msg.ChatID, thread: m.MessageThreadID, locale: locale, data: accessPrefix + uuid.NewString(),
		revision: rev, enable: !on, expires: time.Now().Add(5 * time.Minute),
	}
	text := accessStatus(locale, on)
	label := dayText(locale, "Disable full access", "Выключить полный доступ")
	if !on {
		text += dayText(locale,
			"\n\nIf enabled, Iulita can run SSH commands, call MCP tools, send messages and change or delete data without asking again in any of your private Telegram chats and topics. Filtered SSH output may be sent to the AI model.",
			"\n\nВо всех ваших личных чатах и темах Telegram Иулита сможет без подтверждения выполнять команды SSH, вызывать инструменты MCP, отправлять сообщения, изменять и удалять данные. Отфильтрованный вывод SSH может передаваться модели.")
		label = dayText(locale, "Enable full access", "Включить полный доступ")
	}
	sent := send(text, models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{{{Text: label, CallbackData: button.data}}}})
	if sent != nil && sent.ID > 0 {
		button.message = sent.ID
		c.fullAccess.pending[m.From.ID] = button
	}
}

func (c *Channel) handleFullAccessCallback(ctx context.Context, q *models.CallbackQuery) bool {
	if !strings.HasPrefix(q.Data, accessPrefix) {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ack := func(text string) {
		_, err := c.bot.AnswerCallbackQuery(ctx, &bot.AnswerCallbackQueryParams{CallbackQueryID: q.ID, Text: text})
		c.noteFailure("Telegram full access acknowledgement unavailable", err)
	}
	stale := dayText(q.From.LanguageCode, "Button inactive. Open /fullaccess again.", "Кнопка неактивна. Откройте /fullaccess ещё раз.")
	m := q.Message.Message
	if c.fullAccess == nil || q.From.IsBot || m == nil || m.Chat.ID != q.From.ID || m.Chat.Type != models.ChatTypePrivate ||
		m.From == nil || m.From.ID != c.botID || m.BusinessConnectionID != "" || m.ForwardOrigin != nil {
		ack(stale)
		return true
	}
	p, ok := c.fullAccess.pending[q.From.ID]
	if !ok || p.data != q.Data || p.message != m.ID || p.thread != m.MessageThreadID {
		ack(stale)
		return true
	}
	delete(c.fullAccess.pending, q.From.ID)
	target, sender, valid := c.actorTarget(ctx, p.conversation, p.actor)
	if !valid || sender != q.From.ID || target.ThreadID != p.thread || !time.Now().Before(p.expires) {
		ack(stale)
		return true
	}
	text := accessStatus(p.locale, p.enable)
	if err := c.fullAccess.store.SetTelegramFullAccess(ctx, p.actor.UserID, p.actor.ExternalID, p.revision, p.enable); err != nil {
		text = accessUnavailable(p.locale)
	}
	ack(text)
	_, err := c.bot.EditMessageText(ctx, &bot.EditMessageTextParams{ChatID: m.Chat.ID, MessageID: m.ID, Text: text, ReplyMarkup: models.InlineKeyboardMarkup{InlineKeyboard: [][]models.InlineKeyboardButton{}}})
	c.noteFailure("Telegram full access button cleanup unavailable", err)
	return true
}
