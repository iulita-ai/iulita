package telegram

import (
	"context"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"go.uber.org/zap"

	"github.com/iulita-ai/iulita/internal/bookmark"
	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/ratelimit"
	"github.com/iulita-ai/iulita/internal/security"
	"github.com/iulita-ai/iulita/internal/storage"
	"github.com/iulita-ai/iulita/internal/telegrambusiness"
	"github.com/iulita-ai/iulita/internal/transcription"
)

// ClearFunc is called to clear conversation history for a chat.
type ClearFunc func(ctx context.Context, chatID string) error

// CommandFunc handles a chat command, returning the response text.
type CommandFunc func(ctx context.Context, chatID string) string

// TranscriptionProvider transcribes audio data to text.
type TranscriptionProvider interface {
	Transcribe(ctx context.Context, audio []byte, format string) (string, error)
}

// Channel implements channel.InputChannel for Telegram.
type Channel struct {
	diagnostics        *diagnostics.Service
	bot                *bot.Bot
	http               *http.Client // shared client for file downloads
	botID              int64
	preferredUsername  string
	verifiedAliases    []string
	username           string
	day                *DayController
	fullAccess         *telegramFullAccess
	mcpOAuthRedirect   string
	weather            *WeatherController
	inlineTest         bool
	testEnvironment    bool
	topicsEnabled      bool
	instanceID         string // channel instance slug (e.g., "tg-config")
	allowedIDs         map[int64]struct{}
	clearFn            ClearFunc
	compactFn          func(context.Context, string) (string, error)
	commands           map[string]CommandFunc
	commandOrder       []models.BotCommand
	debounceWindow     time.Duration
	rateLimiter        *ratelimit.Limiter    // nil = no rate limiting
	userResolver       channel.UserResolver  // nil = no user resolution (backward compat)
	store              storage.Repository    // nil = no locale lookup
	transcriber        TranscriptionProvider // nil = voice messages ignored
	transcriberMu      sync.RWMutex
	prompts            *promptState       // interactive skill prompts
	rememberSvc        bookmark.Service   // nil = no bookmark feature
	remembers          *rememberState     // pending bookmark buttons
	statusMsgs         *statusState       // live status messages per chat
	sentMsgs           *sentTracker       // recent sent texts (🔖 reactions, /clear deletes)
	draftStreaming     bool               // experimental sendMessageDraft streaming
	locLimiter         *ratelimit.Limiter // outbound location sends: 10/hour/chat (set in New)
	confirms           *confirmState      // identity-bound security confirmations
	confirmSendersMu   sync.Mutex
	confirmSenders     map[string]int64 // chatID → Telegram user who started the turn
	logger             *zap.Logger
	topicMutationMu    sync.Mutex
	topicDeletionFn    func(context.Context, string) error
	topicSyncMu        sync.Mutex
	topicSyncCursor    string
	topicProbeDisabled atomic.Bool
	business           *telegrambusiness.Service
	businessGeneration string
	businessPoll       telegrambusiness.PollRepository
	businessWork       *businessWorkQueue
	businessRuntime    func(telegrambusiness.Scope) string
	fullInfo           BotFullInfo
	wg                 sync.WaitGroup // tracks in-flight message processing
}

// SetRateLimiter attaches a per-chat rate limiter. Nil disables limiting.
func (c *Channel) SetRateLimiter(rl *ratelimit.Limiter) {
	c.rateLimiter = rl
}

// SetUserResolver attaches a user resolver for mapping Telegram users to iulita users.
func (c *Channel) SetUserResolver(ur channel.UserResolver) {
	c.userResolver = ur
}

// SetStore attaches a storage repository for locale lookups.
func (c *Channel) SetStore(s storage.Repository) {
	c.store = s
}

// SetDiagnostics installs the private request and final-delivery observer.
func (c *Channel) SetDiagnostics(service *diagnostics.Service) { c.diagnostics = service }

// SetCompactFunc installs the current-conversation compaction handler.
func (c *Channel) SetCompactFunc(fn func(context.Context, string) (string, error)) { c.compactFn = fn }

// SetTranscriber attaches a voice message transcription provider.
func (c *Channel) SetTranscriber(t TranscriptionProvider) {
	c.transcriberMu.Lock()
	defer c.transcriberMu.Unlock()
	c.transcriber = t
}

func (c *Channel) transcriberSnapshot() TranscriptionProvider {
	c.transcriberMu.RLock()
	defer c.transcriberMu.RUnlock()
	return c.transcriber
}

// SetInstanceID sets the channel instance ID for this Telegram bot.
func (c *Channel) SetInstanceID(id string) {
	c.instanceID = id
}

// SetDraftStreaming toggles experimental sendMessageDraft reply streaming
// (Bot API 9.3+): partial replies render client-side as a live draft; the
// final message replaces it. Off (default) = placeholder-message edits.
func (c *Channel) SetDraftStreaming(on bool) { c.draftStreaming = on }

// RegisterCommand adds a slash command handler with a description for the Telegram menu.
func (c *Channel) RegisterCommand(name, description string, fn CommandFunc) {
	c.commands[name] = fn
	c.commandOrder = append(c.commandOrder, models.BotCommand{
		Command:     strings.TrimPrefix(name, "/"),
		Description: description,
	})
}

// New creates a new Telegram channel.
func New(token string, allowedIDs []int64, clearFn ClearFunc, debounceWindow time.Duration, httpClient *http.Client, logger *zap.Logger) (*Channel, error) {
	return NewWithContext(context.Background(), token, allowedIDs, clearFn, debounceWindow, httpClient, logger, false)
}

// NewTest uses Telegram's isolated test transport. Never reuse production bot credentials.
func NewTest(token string, allowedIDs []int64, clearFn ClearFunc, debounceWindow time.Duration, httpClient *http.Client, logger *zap.Logger) (*Channel, error) {
	return NewWithContext(context.Background(), token, allowedIDs, clearFn, debounceWindow, httpClient, logger, true)
}

// NewWithContext lets the channel manager cancel an in-flight identity check.
func NewWithContext(ctx context.Context, token string, allowedIDs []int64, clearFn ClearFunc, debounceWindow time.Duration, httpClient *http.Client, logger *zap.Logger, test bool) (*Channel, error) {
	client := httpClient
	if client == nil {
		client = &http.Client{Timeout: 100 * time.Second}
	}
	opts := []bot.Option{
		// Read the full identity once below, through the same verified transport.
		bot.WithSkipGetMe(),
		// Long-poll window for getUpdates; the client must outlive it.
		bot.WithHTTPClient(60*time.Second, channel.DiagnosticHTTPClient(client)),
		bot.WithAllowedUpdates(telegramAllowedUpdates()),
		// Sequential dispatch: preserves the per-update ordering semantics
		// the debounce/prompt state machines rely on.
		bot.WithNotAsyncHandlers(),
		bot.WithWorkers(1),
	}
	if test {
		opts = append(opts, bot.UseTestEnvironment())
	}
	b, err := bot.New(token, opts...)
	if err != nil {
		return nil, fmt.Errorf("creating telegram bot: invalid bot configuration")
	}

	allowed := make(map[int64]struct{}, len(allowedIDs))
	for _, id := range allowedIDs {
		allowed[id] = struct{}{}
	}

	result := &Channel{
		bot:             b,
		testEnvironment: test,
		http:            client,
		allowedIDs:      allowed,
		clearFn:         clearFn,
		commands:        make(map[string]CommandFunc),
		debounceWindow:  debounceWindow,
		prompts:         newPromptState(),
		remembers:       newRememberState(),
		statusMsgs:      newStatusState(),
		confirms:        newConfirmState(),
		confirmSenders:  make(map[string]int64),
		sentMsgs:        newSentTracker(),
		locLimiter:      ratelimit.New(MaxLocationSendsPerHour, time.Hour),
		logger:          logger,
	}
	identity, err := ReadBotIdentity(ctx, client, token, test)
	if err != nil {
		return nil, fmt.Errorf("telegram getMe: %w", err)
	}
	result.botID = identity.ID
	result.username = identity.Username
	result.topicsEnabled = identity.HasTopicsEnabled
	result.fullInfo = identity
	logger.Info("telegram bot authorized", zap.String("username", identity.Username))
	return result, nil
}

func (c *Channel) Start(ctx context.Context, handler channel.MessageHandler) error {
	if err := c.reconcileBusinessRuntime(ctx); err != nil {
		c.logger.Warn("Telegram account runtime reconciliation unavailable")
	}
	// Register commands in Telegram's menu (the "/" button).
	{
		allCmds := append([]models.BotCommand{
			{Command: "topic", Description: "List topics / Список тем"},
			{Command: "clear", Description: i18n.Tl(i18n.ResolveLocale("", "en"), "TelegramClearCommand")},
			{Command: "compact", Description: "Compact topic context / Сжать контекст темы"},
		}, c.commandOrder...)
		if c.fullAccess != nil {
			allCmds = append(allCmds, models.BotCommand{Command: "fullaccess", Description: "Full access in Telegram / Полный доступ в Telegram"})
		}
		if c.day != nil {
			allCmds = append(allCmds, models.BotCommand{Command: "day", Description: "My day / Мой день"})
		}
		if c.weather != nil {
			allCmds = append(allCmds, models.BotCommand{Command: "weather", Description: "Weather / Погода"})
		}
		if _, err := c.bot.SetMyCommands(ctx, &bot.SetMyCommandsParams{Commands: allCmds}); err != nil {
			c.logger.Error("failed to set bot commands menu", zap.Error(err))
		} else {
			c.logger.Info("registered bot commands in Telegram menu", zap.Int("count", len(allCmds)))
		}
	}

	// processMsg handles a (possibly debounced/merged) message.
	processMsg := func(msg channel.IncomingMessage) {
		target, routeErr := c.resolveTarget(ctx, msg.ChatID)
		if routeErr != nil {
			c.finishTopicSeed(ctx, msg, "discarded")
			channel.FinishSourceDiagnostics(msg, routeErr)
			c.logger.Warn("Telegram route unavailable")
			return
		}
		tgChatID := target.ChatID
		defer c.finishTopicSeed(ctx, msg, "processed")

		// Pre-register replyTo for status message threading.
		c.statusMsgs.setReplyTo(msg.ChatID, msg.MessageID)

		// 👀 ack: the user sees processing started; cleared once the reply lands.
		c.setReaction(tgChatID, msg.MessageID, "👀")

		requestCtx, requestDiagnostic := channel.BeginDiagnosticRequest(context.WithoutCancel(ctx), c.diagnostics, msg)
		handlerCtx, presentation := channel.WithResponsePresentation(requestCtx)
		handlerCtx, setup := c.withMCPSetup(handlerCtx, msg, target)
		typingCtx, stopTyping := context.WithCancel(handlerCtx)
		go c.keepTyping(typingCtx, tgChatID)

		c.wg.Add(1)
		response, err := handler(handlerCtx, msg)
		defer func() { requestDiagnostic.Finish(err); channel.FinishSourceDiagnostics(msg, err) }()
		stopTyping()
		c.wg.Done()
		c.setReaction(tgChatID, msg.MessageID, "")

		// A local pause/delete may have happened while the model or tool was
		// running. Revalidate immediately before publishing the final answer.
		target, routeErr = c.resolveTarget(ctx, msg.ChatID)
		if routeErr != nil || channel.GuardDiagnosticDelivery(handlerCtx) != nil {
			c.deleteStatusMessage(msg.ChatID, tgChatID)
			return
		}
		// Check if remember skill was used (skip bookmark button if so).
		skipBookmark := false
		if entry, ok := c.statusMsgs.get(msg.ChatID); ok {
			entry.mu.Lock()
			skipBookmark = entry.skipBookmark
			entry.mu.Unlock()
		}

		c.deleteStatusMessage(msg.ChatID, tgChatID)
		if err != nil {
			c.logger.Error("handler error", zap.Error(err), zap.String("chat_id", msg.ChatID))
			localeCtx := i18n.WithLocale(handlerCtx, i18n.ResolveLocale(msg.Locale, msg.LanguageCode))
			response = i18n.T(localeCtx, "TelegramErrorResponse")
		}

		// Secret-looking replies (keys, tokens, passwords) go out as ephemeral
		// messages: visible to the recipient only, no bookmark/copy buttons,
		// not left lingering in the chat (Bot API 10.2).
		if matched, pattern := responseSensitivity(response); matched && err == nil {
			c.logger.Info("reply contains suspected secret, sending ephemeral",
				zap.String("chat_id", msg.ChatID), zap.String("pattern", pattern))
			uid, parseErr := strconv.ParseInt(msg.UserID, 10, 64)
			if parseErr != nil || uid <= 0 {
				c.logger.Warn("sensitive reply has no verified recipient")
				return
			}
			if presentation.Verbatim() {
				if sendErr := c.sendVerbatimResponse(handlerCtx, tgChatID, response, msg.MessageID, uid, target.ThreadID); sendErr != nil {
					localeCtx := i18n.WithLocale(handlerCtx, i18n.ResolveLocale(msg.Locale, msg.LanguageCode))
					c.sendSingleMessage(tgChatID, i18n.T(localeCtx, "TelegramErrorResponse"), msg.MessageID, target.ThreadID)
				}
			} else {
				if sendErr := c.sendEphemeralHTMLContext(handlerCtx, tgChatID, uid, toTelegramHTML(response), msg.MessageID, target.ThreadID); sendErr != nil {
					localeCtx := i18n.WithLocale(handlerCtx, i18n.ResolveLocale(msg.Locale, msg.LanguageCode))
					c.sendSingleMessage(tgChatID, i18n.T(localeCtx, "TelegramErrorResponse"), msg.MessageID, target.ThreadID)
				}
			}
			return
		}

		if presentation.Verbatim() && err == nil {
			if setup != nil && setup.link.Load() != nil {
				c.noteFailure("Telegram MCP button delivery failed", c.sendMCPSetup(ctx, handlerCtx, setup, response, msg.MessageID))
				return
			}
			c.noteFailure("Telegram verbatim delivery failed", c.sendVerbatimResponse(handlerCtx, tgChatID, response, msg.MessageID, 0, target.ThreadID))
			return
		}
		if presentation.ImmutableFormatted() && err == nil {
			c.sendResponseContext(handlerCtx, tgChatID, response, msg.MessageID, target.ThreadID)
			return
		}
		if err == nil {
			if weather := presentation.WeatherCard(); weather != nil && c.sendWeather(handlerCtx, msg.ChatID, msg.ResolvedUserID, i18n.ResolveLocale(msg.Locale, msg.LanguageCode).String(), weather, response) {
				return
			}
		}

		if err == nil && c.sendRichQuoteReply(handlerCtx, target, response, msg.Quote, msg.ChatID, msg.ResolvedUserID, msg.Locale, !skipBookmark, msg.MessageID) {
			return
		}

		if c.rememberSvc != nil && response != "" && !skipBookmark && err == nil {
			c.sendResponseWithBookmarkContext(handlerCtx, tgChatID, response, msg.MessageID, msg.ChatID, msg.ResolvedUserID, msg.Locale)
		} else {
			c.sendResponseContext(handlerCtx, tgChatID, response, msg.MessageID, target.ThreadID)
		}
	}

	debounce := newDebouncer(c.debounceWindow, processMsg)
	debounce.onDiscard = func(msg channel.IncomingMessage) {
		c.finishTopicSeed(ctx, msg, "cleared")
		channel.FinishSourceDiagnostics(msg, diagnostics.ErrUnavailable)
	}
	if c.debounceWindow > 0 {
		c.logger.Info("message debouncing enabled", zap.Duration("window", c.debounceWindow))
	}

	// Health monitor: periodic identity check.
	go c.healthMonitor(ctx)
	go c.runDayDelivery(ctx)
	syncCtx, stopTopicSync := context.WithCancel(ctx)
	topicSyncDone := make(chan struct{})
	go func() { defer close(topicSyncDone); c.runTopicDeletionSync(syncCtx) }()

	// Cleanup stale remember entries.
	go c.remembers.startCleanup(ctx)

	// dispatch processes one update. Reaction updates are handled inline; the
	// library's long-poll loop owns fetching and offset management.
	dispatch := func(update models.Update) {
		ctx := ctx
		if handled, businessErr := c.handleBusinessUpdate(ctx, &update); handled {
			if businessErr != nil && c.logger != nil {
				c.logger.Warn("Telegram account ingress rejected")
			}
			return
		}
		if update.Message != nil && c.handleBusinessManage(ctx, update.Message) {
			return
		}
		if c.handleUnavailableWidgetSurface(ctx, &update) {
			return
		}
		if update.WidgetQuery != nil {
			c.handleDayWidgetQuery(ctx, update.WidgetQuery)
			return
		}
		// Handle inline keyboard callback queries (bookmark + interactive prompts).
		if update.CallbackQuery != nil {
			if c.isAllowed(update.CallbackQuery.From.ID) {
				// Security confirmations take priority: one-shot, identity-bound.
				if c.HandleConfirmCallback(update.CallbackQuery) || c.handleFullAccessCallback(ctx, update.CallbackQuery) {
					return
				}
				// Bookmark button takes priority.
				if c.rememberSvc != nil && c.HandleRememberCallback(update.CallbackQuery) {
					return
				}
				if c.handleDayCallback(ctx, update.CallbackQuery) {
					return
				}
				if c.prompts.HandleCallback(c.bot, update.CallbackQuery) {
					return
				}
			}
			return
		}

		// 🔖 reaction on a bot message saves it as a fact.
		if update.MessageReaction != nil {
			c.handleReactionUpdate(ctx, update.MessageReaction)
			return
		}

		if update.Message == nil {
			// Live-location position updates arrive as edited_message and are
			// deliberately ignored in v1 (initial pin only). One Debug line keeps
			// "ignored by design" distinguishable from "dropped by bug".
			if update.EditedMessage != nil && update.EditedMessage.Location != nil {
				c.logger.Debug("live location update ignored (v1: initial pin only)",
					zap.String("chat_id", strconv.FormatInt(update.EditedMessage.Chat.ID, 10)),
					zap.Int("message_id", update.EditedMessage.ID))
			}
			return
		}

		hasText := update.Message.Text != "" || update.Message.RichMessage != nil
		hasPhoto := len(update.Message.Photo) > 0
		hasDocument := update.Message.Document != nil
		hasVoice := update.Message.Voice != nil
		hasAudio := update.Message.Audio != nil
		hasLocation := update.Message.Location != nil || update.Message.Venue != nil
		hasTopicMetadata := update.Message.ForumTopicCreated != nil || update.Message.ForumTopicEdited != nil
		if !hasUpdateContent(update.Message) && update.Message.RichMessage == nil && !hasTopicMetadata {
			return
		}

		if update.Message.From == nil {
			return
		}
		userID := update.Message.From.ID
		if !c.isAllowed(userID) {
			c.logger.Warn("unauthorized user", zap.Int64("user_id", userID))
			return
		}

		chatID, routeErr := c.conversationFor(ctx, update.Message)
		if routeErr != nil {
			c.logger.Warn("Telegram route lookup failed")
			return
		}
		// Bind later security confirmations in this chat to this sender.
		c.RecordTurnSender(chatID, userID)

		// Check if this text should be routed to a pending interactive prompt.
		fullAccessCommand := isFullAccessCommand(update.Message.Text)
		if hasText && !fullAccessCommand && c.prompts.HandleTextBound(update.Message.Chat.ID, update.Message.MessageThreadID, userID, update.Message.Text) {
			return
		}

		// Extract text: Text for text messages, Caption for photo/document messages.
		text, quote := normalizedTelegramContent(update.Message)
		if quote != nil {
			quote.Text = security.RedactPaymentData(quote.Text)
		}

		msg := channel.IncomingMessage{
			ChatID:             chatID,
			ChannelType:        "telegram",
			ProvenPrivateRoute: update.Message.Chat.Type == models.ChatTypePrivate && userID == update.Message.Chat.ID,
			ProfileTextEligible: update.Message.Text != "" && update.Message.RichMessage == nil &&
				update.Message.ForwardOrigin == nil && !update.Message.IsAutomaticForward &&
				update.Message.Quote == nil && update.Message.ReplyToMessage == nil,
			Quote:             quote,
			UserID:            strconv.FormatInt(userID, 10),
			ChannelInstanceID: c.instanceID,
			UserName:          update.Message.From.Username,
			Text:              text,
			LanguageCode:      update.Message.From.LanguageCode,
			MessageID:         update.Message.ID,
			Caps:              channel.CapStreaming | channel.CapMarkdown | channel.CapTyping | channel.CapButtons | channel.CapLocations | channel.CapVerbatim,
		}

		// Resolve iulita user from channel binding.
		if c.userResolver != nil {
			resolvedID, err := c.userResolver.ResolveUser(ctx, "telegram", msg.UserID, msg.UserName, chatID)
			if err != nil {
				c.logger.Warn("user resolution failed", zap.Error(err), zap.String("user_id", msg.UserID))
				localeCtx := i18n.WithLocale(ctx, i18n.ResolveLocale("", msg.LanguageCode))
				c.sendSingleMessage(update.Message.Chat.ID, i18n.T(localeCtx, "TelegramRegistrationNotAllowed"), 0, update.Message.MessageThreadID)
				return
			}
			msg.ResolvedUserID = resolvedID

			// Look up channel locale from DB.
			if c.store != nil {
				if locale, err := c.store.GetChannelLocale(ctx, "telegram", msg.UserID); err == nil {
					msg.Locale = locale
				}
			}
		}

		if err := c.persistRoute(ctx, chatID, update.Message, func() string {
			if msg.ResolvedUserID != "" {
				return msg.ResolvedUserID
			}
			return msg.UserID
		}()); err != nil {
			c.logger.Warn("Telegram route persistence failed")
			return
		}
		if hasTopicMetadata {
			c.recordTopicMetadata(ctx, update.Message, chatID, msg.ResolvedUserID)
			return
		}
		if c.handleTopicLifecycle(ctx, update.Message, chatID, msg.ResolvedUserID) {
			return
		}
		target, routeErr := c.resolveTarget(ctx, chatID)
		if routeErr != nil {
			// Lifecycle commands above remain usable even while the ordinary route is paused.
			notice := fmt.Sprintf("Iulita приостановлена в этой теме или тема недоступна. Возобновить из основного чата: /topic resume %d / Iulita is paused or this topic is unavailable; use resume from the root chat.", update.Message.MessageThreadID)
			c.sendSingleMessage(update.Message.Chat.ID, notice, update.Message.ID, update.Message.MessageThreadID)
			return
		}
		if fullAccessCommand {
			c.handleFullAccessCommand(ctx, update.Message, msg, target)
			return
		}
		// Retain the native principal and original epoch across media and debounce.
		ctx, msg.Diagnostics = channel.BeginDiagnosticRequest(ctx, c.diagnostics, msg)
		queued := false
		defer func() {
			if !queued {
				channel.FinishSourceDiagnostics(msg, nil)
			}
		}()
		if c.handleDayCommand(ctx, update.Message) {
			return
		}
		if c.queueWeatherCommand(ctx, update.Message, chatID, debounce) {
			queued = true
			return
		}
		// Handle /clear command.
		if cmd, ok := c.commandName(update.Message.Text); ok && cmd == "/clear" {
			private := update.Message.Chat.Type == models.ChatTypePrivate && update.Message.From.ID == update.Message.Chat.ID
			if !private {
				return
			}
			commandCtx := i18n.WithLocale(ctx, i18n.ResolveLocale(msg.Locale, msg.LanguageCode))
			work := func() {
				debounce.control(chatID, true, func() { c.handleClear(commandCtx, update.Message.Chat.ID, chatID) })
			}
			if c.topicsEnabled {
				debounce.control("topic-prepare:"+strconv.FormatInt(update.Message.Chat.ID, 10), false, work)
			} else {
				work()
			}
			return
		}
		if cmd, ok := c.commandName(update.Message.Text); ok && cmd == "/compact" {
			if update.Message.Chat.Type != models.ChatTypePrivate || update.Message.From.ID != update.Message.Chat.ID {
				return
			}
			commandCtx := i18n.WithLocale(ctx, i18n.ResolveLocale(msg.Locale, msg.LanguageCode))
			work := func() {
				debounce.control(chatID, false, func() { c.handleCompact(commandCtx, update.Message.Chat.ID, chatID) })
			}
			if c.topicsEnabled {
				debounce.control("topic-prepare:"+strconv.FormatInt(update.Message.Chat.ID, 10), false, work)
			} else {
				work()
			}
			return
		}

		if c.handleRegisteredCommand(ctx, update.Message, msg) {
			return
		}

		msg.TelegramDirect = c.directOwnerMessage(update.Message, msg, target)
		msg.TelegramFullAccessRevision = c.fullAccessRevision(ctx, update.Message, msg, target)

		// Shared location or venue: structured attachment + localized text line
		// (TelegramVoicePrefix precedent) so the LLM sees it and history keeps it.
		// Telegram location shares carry no caption — the append branch is future-proofing.
		if hasLocation {
			if loc := locationFromMessage(update.Message); loc != nil {
				msg.Locations = []channel.LocationAttachment{*loc}
				line := formatLocationText(i18n.ResolveLocale(msg.Locale, msg.LanguageCode), loc)
				if msg.Text != "" {
					msg.Text = msg.Text + "\n" + line
				} else {
					msg.Text = line
				}
				c.logger.Debug("location received",
					zap.String("chat_id", chatID),
					zap.Bool("live", loc.Live),
					zap.Bool("venue", loc.Title != ""))
			}
		}

		// Download photo if present.
		if hasPhoto {
			photo := update.Message.Photo[len(update.Message.Photo)-1] // largest size
			data, err := c.downloadFile(ctx, photo.FileID)
			if err != nil {
				c.logger.Error("failed to download photo", zap.Error(err), zap.String("chat_id", chatID))
			} else {
				msg.Images = []channel.ImageAttachment{
					{Data: data, MediaType: "image/jpeg"},
				}
			}
		}

		// Validate metadata before downloading; enforce the same bound on bytes below.
		if hasDocument {
			doc := update.Message.Document
			localeCtx := i18n.WithLocale(ctx, i18n.ResolveLocale(msg.Locale, msg.LanguageCode))
			mimeType := documentMIME(doc.MimeType, doc.FileName)
			if !c.isSupportedDocument(mimeType) {
				c.sendSingleMessage(update.Message.Chat.ID, i18n.T(localeCtx, "TelegramDocumentUnsupported"), 0, update.Message.MessageThreadID)
				return
			}
			if doc.FileSize > maxTelegramFileBytes {
				c.sendSingleMessage(update.Message.Chat.ID, i18n.T(localeCtx, "TelegramDocumentTooLarge"), 0, update.Message.MessageThreadID)
				return
			}
			data, err := c.downloadFile(ctx, doc.FileID)
			if err != nil {
				c.logger.Warn("document download failed", zap.Error(err), zap.String("chat_id", chatID))
				c.sendSingleMessage(update.Message.Chat.ID, i18n.T(localeCtx, "TelegramDocumentDownloadFailed"), 0, update.Message.MessageThreadID)
				return
			}
			msg.Documents = []channel.DocumentAttachment{{Data: data, MimeType: mimeType, Filename: doc.FileName}}
		}

		// Download and transcribe voice/audio if present.
		if hasVoice || hasAudio {
			transcriber := c.transcriberSnapshot()
			var fileID string
			var duration int
			var fileSize int64
			mime := "audio/ogg"
			if hasVoice {
				fileID = update.Message.Voice.FileID
				duration = update.Message.Voice.Duration
				fileSize = update.Message.Voice.FileSize
			} else {
				fileID = update.Message.Audio.FileID
				duration = update.Message.Audio.Duration
				fileSize = update.Message.Audio.FileSize
				if update.Message.Audio.MimeType != "" {
					mime = update.Message.Audio.MimeType
				}
			}

			switch {
			case transcriber != nil && fileSize > transcription.MaxAudioBytes:
				c.logger.Warn("voice/audio too large for transcription, skipping",
					zap.Int64("size", fileSize),
					zap.String("chat_id", chatID))
			case transcriber != nil:
				data, err := c.downloadFile(ctx, fileID)
				if err != nil {
					c.logger.Error("failed to download voice message", zap.Error(err), zap.String("chat_id", chatID))
				} else {
					callCtx, observation := diagnostics.Begin(ctx, diagnostics.FamilyMedia, "transcribe")
					transcribed, terr := transcriber.Transcribe(callCtx, data, audioFormat(mime))
					diagnostics.End(callCtx, observation, transcription.DiagnosticResult(terr))
					if terr != nil {
						c.logger.Error("failed to transcribe voice message", zap.Error(terr), zap.String("chat_id", chatID))
					} else if transcribed != "" {
						localeCtx := i18n.WithLocale(ctx, i18n.ResolveLocale(msg.Locale, msg.LanguageCode))
						prefix := i18n.T(localeCtx, "TelegramVoicePrefix")
						if msg.Text != "" {
							msg.Text = msg.Text + "\n" + prefix + transcribed
						} else {
							msg.Text = prefix + transcribed
						}
					}
				}
				msg.Audio = []channel.AudioAttachment{
					{Format: "ogg", Duration: duration},
				}
			default:
				c.logger.Debug("voice message received but no transcriber configured",
					zap.String("chat_id", chatID), zap.Int("duration", duration))
			}
		}

		// A voice/audio note whose transcription failed or came back empty
		// must not produce an empty LLM turn (providers reject empty user
		// messages). Inject a localized fallback line so the model can tell
		// the user it could not hear the note.
		if (hasVoice || hasAudio) && msg.Text == "" {
			localeCtx := i18n.WithLocale(ctx, i18n.ResolveLocale(msg.Locale, msg.LanguageCode))
			msg.Text = i18n.T(localeCtx, "TelegramVoicePrefix") + i18n.T(localeCtx, "TelegramVoiceUnavailable")
		}

		// Skip messages with no usable content (e.g. unsupported GIF/animation).
		if msg.Text == "" && len(msg.Images) == 0 && len(msg.Documents) == 0 &&
			len(msg.Audio) == 0 && len(msg.Locations) == 0 {
			c.logger.Debug("skipping message with no content",
				zap.String("chat_id", chatID), zap.Int64("user_id", userID))
			return
		}

		// Rate limit check.
		if c.rateLimiter != nil && !c.rateLimiter.Allow(chatID) {
			c.logger.Warn("rate limit exceeded", zap.String("chat_id", chatID), zap.Int64("user_id", userID))
			localeCtx := i18n.WithLocale(ctx, i18n.ResolveLocale(msg.Locale, msg.LanguageCode))
			c.sendSingleMessage(update.Message.Chat.ID, i18n.T(localeCtx, "TelegramRateLimited"), 0, update.Message.MessageThreadID)
			return
		}

		queued = true
		msg.Text = security.RedactPaymentData(msg.Text)
		if c.topicsEnabled && update.Message.MessageThreadID == 0 && update.Message.Chat.Type == models.ChatTypePrivate && !strings.HasPrefix(strings.TrimSpace(msg.Text), "/") {
			source := *update.Message
			actor := *update.Message.From
			source.From = &actor
			// Keep non-idempotent setup ordered without holding the polling
			// dispatcher: approval/cancel callbacks must remain responsive.
			debounce.control("topic-prepare:"+strconv.FormatInt(update.Message.Chat.ID, 10), false, func() {
				if c.prepareTopicTurn(ctx, &source, &msg) {
					debounce.add(msg)
				} else {
					channel.FinishSourceDiagnostics(msg, diagnostics.ErrUnavailable)
				}
			})
			return
		}
		if c.topicsEnabled && update.Message.Chat.Type == models.ChatTypePrivate {
			// Follow-ups join the same ingress lane so the initial copied seed
			// reaches its topic queue before a fast reply, clear, or compact.
			debounce.control("topic-prepare:"+strconv.FormatInt(update.Message.Chat.ID, 10), false, func() { debounce.add(msg) })
		} else {
			debounce.add(msg)
		}
	}

	c.bot.RegisterHandlerMatchFunc(func(*models.Update) bool { return true },
		func(_ context.Context, _ *bot.Bot, update *models.Update) { dispatch(*update) })

	// Long-polling loop owned by the library (Bot API 10.3 models decode all
	// update types natively, including message_reaction).
	var pollingErr error
	if c.business != nil && c.businessPoll != nil && !c.testEnvironment {
		pollingErr = c.pollBusinessUpdates(ctx, dispatch)
		if pollingErr != nil && ctx.Err() == nil {
			c.logger.Error("Telegram durable ingestion stopped")
		}
	} else {
		c.bot.Start(ctx)
	}
	stopTopicSync()
	<-topicSyncDone

	c.logger.Info("shutdown: flushing pending debounced messages")
	debounce.flushAll()
	c.logger.Info("shutdown: waiting for in-flight message processing to finish")
	c.wg.Wait()
	c.logger.Info("shutdown: all message processing complete")
	if pollingErr != nil {
		return pollingErr
	}
	return ctx.Err()
}

func (c *Channel) handleClear(ctx context.Context, tgChatID int64, chatID string) {
	target, routeErr := c.resolveTarget(ctx, chatID)
	if routeErr != nil {
		return
	}
	if c.topicsEnabled && target.ThreadID == 0 {
		c.sendSingleMessage(tgChatID, "Откройте тему и отправьте /clear. Контекст других тем не изменится / Open a topic and send /clear; other topics stay unchanged", 0)
		return
	}
	// Use default locale context (will be resolved from DB if needed).
	localeCtx := ctx
	if c.store != nil {
		if locale, err := c.store.GetChannelLocaleByChatID(localeCtx, chatID); err == nil {
			localeCtx = i18n.WithLocale(ctx, i18n.ResolveLocale(locale, ""))
		}
	}
	if err := c.clearFn(ctx, chatID); err != nil {
		c.logger.Error("failed to clear history", zap.Error(err), zap.String("chat_id", chatID))
		_, _ = c.bot.SendMessage(ctx, &bot.SendMessageParams{ //nolint:errcheck // best-effort notify
			ChatID:          tgChatID,
			MessageThreadID: target.ThreadID,
			Text:            i18n.T(localeCtx, "TelegramHistoryClearFailed"),
		})
		return
	}
	// Natively delete the bot's own messages from the last 48 hours.
	if currentTarget, err := c.resolveTarget(ctx, chatID); err == nil && currentTarget.ThreadID == 0 {
		c.deleteBotMessages(tgChatID)
	}
	_, _ = c.bot.SendMessage(ctx, &bot.SendMessageParams{ //nolint:errcheck // best-effort notify
		ChatID:          tgChatID,
		MessageThreadID: target.ThreadID,
		Text:            i18n.T(localeCtx, "TelegramHistoryCleared"),
	})
}

// SendMessage sends a proactive message to a chat (reminders, agent job
// results). These are rare, attention-worthy pings, so they carry the 🎉
// effect. Implements channel.MessageSender.
func (c *Channel) SendMessage(ctx context.Context, chatID, text string) error {
	target, err := c.resolveTarget(ctx, chatID)
	tgChatID := target.ChatID
	if err != nil {
		return fmt.Errorf("invalid chat ID: %w", err)
	}
	for i, chunk := range telegramHTMLChunks(text) {
		rt := 0
		if i == 0 {
			// replyTo stays 0 for proactive messages
			rt = 0
		}
		if _, err := c.sendHTML(tgChatID, chunk, rt, nil, effectParty, target.ThreadID); err != nil {
			return err
		}
	}
	return nil
}

// sendResponse splits long messages into chunks and sends each as HTML.
// replyTo is the message ID to reply to (0 = no reply).

func (c *Channel) sendResponseContext(ctx context.Context, chatID int64, text string, replyTo int, threadID ...int) {
	for i, chunk := range telegramHTMLChunks(text) {
		// Only reply-to the first chunk.
		rt := 0
		if i == 0 {
			rt = replyTo
		}
		if _, err := c.sendHTMLContext(ctx, chatID, chunk, rt, nil, "", threadID...); err != nil {
			return
		}
	}
}

// sendSingleMessage sends a plain (non-markdown) message, HTML-escaped.
// replyTo is the message ID to reply to (0 = no reply).
func (c *Channel) sendSingleMessage(chatID int64, text string, replyTo int, threadID ...int) {
	_, _ = c.sendHTML(chatID, escapeHTML(text), replyTo, nil, "", threadID...) //nolint:errcheck // sendHTML logs failures
}

// StartStream sends an initial message and returns edit/done functions for streaming.
// Implements channel.StreamingSender.
func (c *Channel) StartStream(ctx context.Context, chatID string, replyTo int) (editFn, doneFn func(string), err error) {
	return c.bufferedStream(ctx, chatID, replyTo, "")
}

// NotifyStatus sends a live status message to the chat, or updates it in-place.
// Implements channel.StatusNotifier.
func (c *Channel) NotifyStatus(ctx context.Context, chatID string, event channel.StatusEvent) error {
	target, parseErr := c.resolveTarget(ctx, chatID)
	tgChatID := target.ChatID
	if parseErr != nil {
		return nil //nolint:nilerr // non-numeric chatIDs are silently ignored (not a Telegram chat)
	}

	// Handle special event types before formatting.
	if event.Type == "context_compressed" {
		_, err := c.bot.SendMessage(ctx, &bot.SendMessageParams{ChatID: tgChatID, MessageThreadID: target.ThreadID, Text: event.Data["text"]})
		return err
	}

	// stream_start: atomically mark the status message as consumed (streaming will take over).
	if event.Type == "stream_start" {
		// Buffered provider streaming publishes only through processMsg finalization.
		return nil
	}

	// skip_bookmark: signal that remember was used, no bookmark button needed.
	if event.Type == "skip_bookmark" {
		if entry, ok := c.statusMsgs.get(chatID); ok {
			entry.mu.Lock()
			entry.skipBookmark = true
			entry.mu.Unlock()
		}
		return nil
	}

	line, replaces := formatStatusLine(event)
	if line == "" {
		return nil // unknown event type
	}

	// Get or create status entry.
	entry, exists := c.statusMsgs.get(chatID)
	if !exists || entry.msgID == 0 {
		// Send initial status message (entry may be a pre-created placeholder with replyTo).
		p := &bot.SendMessageParams{ChatID: tgChatID, MessageThreadID: target.ThreadID, Text: line}
		// Preserve reply threading from the pre-registered replyTo.
		if entry != nil && entry.replyTo > 0 {
			p.ReplyParameters = &models.ReplyParameters{MessageID: entry.replyTo}
		}
		sent, sendErr := c.bot.SendMessage(context.Background(), p)
		if sendErr != nil {
			c.logger.Debug("failed to send status message", zap.Error(sendErr))
			return nil
		}
		entry = c.statusMsgs.create(chatID, tgChatID, sent.ID)
		entry.addLine(line)
		return nil
	}

	// Update existing status message.
	if replaces {
		entry.updateLastLine(line)
	} else {
		entry.addLine(line)
	}

	// Rate-limited edit.
	if entry.canEdit() {
		_, editErr := c.bot.EditMessageText(context.Background(), &bot.EditMessageTextParams{
			ChatID:    tgChatID,
			MessageID: entry.msgID,
			Text:      entry.renderText(),
		})
		if editErr != nil {
			c.logger.Debug("status edit failed", zap.Error(editErr))
		}
		entry.markEdited()
	}

	return nil
}

// deleteStatusMessage removes the live status message for a chat.
// If the message was consumed by streaming, this is a no-op.
// Runs the actual delete in a goroutine to avoid blocking the response.
func (c *Channel) deleteStatusMessage(chatID string, tgChatID int64) {
	entry, ok := c.statusMsgs.get(chatID)
	if !ok {
		return
	}
	c.statusMsgs.remove(chatID)

	if entry.isConsumed() {
		return // streaming took ownership
	}

	msgID := entry.getMsgID()
	sentAt := entry.sentAt

	// Delete in background to avoid blocking the actual response.
	go func() {
		// Ensure the message was visible for at least minStatusDisplay.
		if elapsed := time.Since(sentAt); elapsed < minStatusDisplay {
			time.Sleep(minStatusDisplay - elapsed)
		}
		if _, err := c.bot.DeleteMessage(context.Background(), &bot.DeleteMessageParams{
			ChatID:    tgChatID,
			MessageID: msgID,
		}); err != nil {
			c.logger.Debug("failed to delete status message", zap.Error(err))
		}
	}()
}

// finalizeStatusMessage updates the status message with total elapsed time
// and removes it from tracking. Used for long tasks where the status message
// is kept as a separate log alongside the response.
func (c *Channel) finalizeStatusMessage(chatID string, entry *statusEntry) {
	elapsed := time.Since(entry.sentAt)
	entry.addLine(fmt.Sprintf("\n✅ Done in %s", elapsed.Round(time.Second)))

	if _, err := c.bot.EditMessageText(context.Background(), &bot.EditMessageTextParams{
		ChatID:    entry.tgChatID,
		MessageID: entry.getMsgID(),
		Text:      entry.renderText(),
	}); err != nil {
		c.logger.Debug("failed to finalize status message", zap.Error(err))
	}
	c.statusMsgs.remove(chatID)
}

// isSupportedDocument returns true if the MIME type is accepted for document forwarding.
func (c *Channel) isSupportedDocument(mimeType string) bool {
	switch mimeType {
	case "application/pdf", "application/x-bittorrent", "text/plain", "text/csv", "text/markdown", "text/html", "application/json":
		return true
	}
	return false
}

// downloadFile fetches file bytes from Telegram servers.
func (c *Channel) downloadFile(ctx context.Context, fileID string) (downloaded []byte, resultErr error) {
	ctx, observation := diagnostics.Begin(ctx, diagnostics.FamilyMedia, "telegram_download")
	defer func() { diagnostics.End(ctx, observation, diagnostics.DefaultResult(resultErr)) }()
	f, err := c.bot.GetFile(ctx, &bot.GetFileParams{FileID: fileID})
	if err != nil {
		return nil, fmt.Errorf("getting file: %w", sanitizeTGError(err))
	}
	url := c.bot.FileDownloadLink(f)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return nil, fmt.Errorf("creating request: %w", err)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("downloading file: %w", sanitizeTGError(err))
	}
	defer resp.Body.Close() //nolint:errcheck

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("unexpected status %d", resp.StatusCode)
	}

	data, err := readTelegramFile(resp.Body, resp.ContentLength)
	if err != nil {
		return nil, fmt.Errorf("reading file body: %w", err)
	}
	return data, nil
}

// keepTyping sends the "typing..." action every 4 seconds until ctx is canceled.
func (c *Channel) keepTyping(ctx context.Context, chatID int64) {
	typing := func() {
		_, _ = c.bot.SendChatAction(ctx, &bot.SendChatActionParams{ //nolint:errcheck // best-effort indicator
			ChatID: chatID,
			Action: models.ChatActionTyping,
		})
	}
	typing()

	ticker := time.NewTicker(4 * time.Second)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			typing()
		}
	}
}

// healthMonitor periodically verifies Telegram API connectivity.
func (c *Channel) healthMonitor(ctx context.Context) {
	ticker := time.NewTicker(60 * time.Second)
	defer ticker.Stop()

	consecutiveFailures := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := ReadBotIdentity(ctx, c.http, c.bot.Token(), c.testEnvironment); err != nil {
				consecutiveFailures++
				c.logger.Error("telegram health check failed",
					zap.Error(err),
					zap.Int("consecutive_failures", consecutiveFailures))
			} else if consecutiveFailures > 0 {
				c.logger.Info("telegram health check recovered",
					zap.Int("after_failures", consecutiveFailures))
				consecutiveFailures = 0
			}
		}
	}
}

func (c *Channel) isAllowed(userID int64) bool {
	if len(c.allowedIDs) == 0 {
		return true
	}
	_, ok := c.allowedIDs[userID]
	return ok
}

// SetDayController attaches owner-scoped day sources and action settings.
func (c *Channel) SetDayController(day *DayController) { c.day = day }
