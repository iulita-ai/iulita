// Package channelmgr manages the lifecycle of communication channel instances (Telegram bots, etc.).
// It supports runtime add/start/stop/restart of channels and multiplexes MessageSender
// and StreamingSender calls to the correct running channel instance.
package channelmgr

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gofiber/fiber/v2"
	"go.uber.org/zap"

	"github.com/iulita-ai/iulita/internal/bookmark"
	"github.com/iulita-ai/iulita/internal/channel"
	consolech "github.com/iulita-ai/iulita/internal/channel/console"
	discordch "github.com/iulita-ai/iulita/internal/channel/discord"
	slackch "github.com/iulita-ai/iulita/internal/channel/slack"
	"github.com/iulita-ai/iulita/internal/channel/telegram"
	"github.com/iulita-ai/iulita/internal/channel/webchat"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/eventbus"
	"github.com/iulita-ai/iulita/internal/ratelimit"
	"github.com/iulita-ai/iulita/internal/skill/interact"
	"github.com/iulita-ai/iulita/internal/storage"
	"github.com/iulita-ai/iulita/internal/telegrambusiness"
)

// DiscordInstanceConfig is the JSON stored in channel_instances.config for Discord channels.
type DiscordInstanceConfig struct {
	Token             string   `json:"token"`
	AllowedChannelIDs []string `json:"allowed_channel_ids"`
	RateLimit         int      `json:"rate_limit"`
	RateWindow        string   `json:"rate_window"`
}

// SlackInstanceConfig is the JSON stored in channel_instances.config for Slack channels.
type SlackInstanceConfig struct {
	BotToken       string   `json:"bot_token"`        // xoxb-...
	AppToken       string   `json:"app_token"`        // xapp-... (Socket Mode)
	AllowedUserIDs []string `json:"allowed_user_ids"` // Slack user IDs (U...)
	DebounceWindow string   `json:"debounce_window"`
	RateLimit      int      `json:"rate_limit"`
	RateWindow     string   `json:"rate_window"`

	// Draft-posting (Phase 3). Fail-closed: absent WriteMode means "off".
	WriteChannels []string        `json:"write_channels"` // channel IDs the bot may post to
	WriteMode     string          `json:"write_mode"`     // "off" | "draft" | "auto" (default off)
	Guardrails    SlackGuardrails `json:"guardrails"`
}

// SlackGuardrails bounds autonomous posting.
type SlackGuardrails struct {
	MaxPostsPerHour int    `json:"max_posts_per_hour"` // 0 = no cap
	QuietHours      [2]int `json:"quiet_hours"`        // [start,end] hours; [0,0] = not configured
}

// TelegramInstanceConfig is the JSON stored in channel_instances.config for Telegram channels
// created via the dashboard. Config-sourced channels use config.toml values directly.
type TelegramInstanceConfig struct {
	TestEnvironment   bool     `json:"test_environment,omitempty"`
	Aliases           []string `json:"aliases,omitempty"`
	PreferredUsername string   `json:"preferred_username,omitempty"`
	Token             string   `json:"token"`
	AllowedIDs        []int64  `json:"allowed_ids"`
	DebounceWindow    string   `json:"debounce_window"`
	RateLimit         int      `json:"rate_limit"`
	RateWindow        string   `json:"rate_window"`
}

// CommandRegistrar is called once for each new Telegram channel instance to register slash commands.
type CommandRegistrar func(tg *telegram.Channel)

// ManagedChannel holds the runtime state for a single running channel instance.
type ManagedChannel struct {
	Instance domain.ChannelInstance
	tg       *telegram.Channel  // non-nil for Telegram instances
	web      *webchat.Channel   // non-nil for Web Chat instances
	discord  *discordch.Channel // non-nil for Discord instances
	console  *consolech.Channel // non-nil for Console instances
	slack    *slackch.Channel   // non-nil for Slack instances
	cancel   context.CancelFunc
	done     chan struct{} // closed when Start() returns

	runtimeContext context.Context
}

// cryptoProvider decrypts dashboard-sourced channel configs.
// Satisfied by *config.Store (which has Decrypt and EncryptionEnabled methods).
type cryptoProvider interface {
	Decrypt(ciphertext string) (string, error)
	EncryptionEnabled() bool
}

// credentialResolver resolves the credential bound to a channel instance consumer.
// Satisfied by *credential.Store.
type credentialResolver interface {
	ResolveForConsumer(ctx context.Context, consumerType, consumerID string) (string, error)
}

// Config holds all dependencies and settings for creating a Manager.
type Config struct {
	Store              storage.Repository
	CfgStore           cryptoProvider     // may be nil; used to decrypt dashboard channel configs
	CredentialResolver credentialResolver // may be nil; credential binding support
	TelegramProxyURL   string             // Telegram-only override for the deployment HTTP transport
	HTTPClient         *http.Client       // may be nil; used for Telegram API calls
	UserResolver       channel.UserResolver

	// ClearFn is called by the /clear command to wipe chat history.
	ClearFn func(ctx context.Context, chatID string) error

	// Config-sourced Telegram settings (from config.toml).
	ConfigAliases           []string
	ConfigPreferredUsername string
	ConfigToken             string
	ConfigAllowedIDs        []int64
	ConfigDebounce          time.Duration
	ConfigRateLimit         int
	ConfigRateWindow        time.Duration

	// DraftStreaming enables experimental sendMessageDraft reply streaming.
	ConfigTestEnvironment bool
	ConfigDraftStreaming  bool
	BrandedAvatarUsername string
	LoadBrandedAvatar     func() ([]byte, error)

	// Transcriber for voice messages (nil = disabled).
	Transcriber telegram.TranscriptionProvider

	// Bus for observability events (nil = metrics disabled).
	Bus *eventbus.Bus

	Logger *zap.Logger
}

// Manager manages the lifecycle of all communication channel instances.
// It implements channel.MessageSender and channel.StreamingSender as a multiplexer,
// routing calls to the correct running channel based on chatID lookup.
type Manager struct {
	workspaceBookmark func(context.Context, string, string) (int64, bool, error)
	diagnostics       *diagnostics.Service
	mu                sync.RWMutex
	running           map[string]*ManagedChannel // instanceID → running channel
	connecting        map[string]*ManagedChannel // Telegram identity checks, never exposed to senders
	stopping          bool

	workspaceDelivery  func(context.Context, string, string) (diagnostics.Result, error)
	store              storage.Repository
	cfgStore           cryptoProvider
	credentialResolver credentialResolver
	httpClient         *http.Client
	httpClientErr      error // invalid Telegram override prevents only Telegram channels from starting
	userResolver       channel.UserResolver
	clearFn            func(ctx context.Context, chatID string) error
	bus                *eventbus.Bus      // observability (nil-safe)
	slackWriteCapFn    func(enabled bool) // toggles the slack_write capability
	slackWriteMu       sync.Mutex         // serializes recomputeSlackWrite (snapshot+notify atomic)

	// Config-sourced Telegram settings.
	configTokenMu           sync.RWMutex // protects configToken independently from mu
	configToken             string
	configAliases           []string
	configPreferredUsername string
	configAllowedIDs        []int64
	configDebounce          time.Duration
	configRateLimit         int
	configRateWindow        time.Duration

	brandedAvatarUsername string
	loadBrandedAvatar     func() ([]byte, error)
	transcriber           telegram.TranscriptionProvider
	testEnvironment       bool
	draftStreaming        bool
	business              *telegrambusiness.Service
	businessPoll          telegrambusiness.PollRepository

	bookmarkSvc       bookmark.Service       // nil = no bookmark feature
	commandRegistrar  CommandRegistrar       // set via SetCommandRegistrar
	handler           channel.MessageHandler // set by StartAll
	startCtx          context.Context        // captured from StartAll for hot-reload restarts
	consoleUserID     string                 // pre-resolved user ID for console channel
	consoleStatusProv *consolech.StatusProvider
	consoleCompactFn  consolech.CompactFunc
	consoleOnExit     func() // called when console TUI exits

	logger *zap.Logger
	wg     sync.WaitGroup // tracks all channel goroutines
}

// New creates a new Manager with the given configuration.
func New(cfg Config) *Manager {
	client, clientErr := telegram.NewHTTPClient(cfg.HTTPClient, cfg.TelegramProxyURL)
	return &Manager{
		running:                 make(map[string]*ManagedChannel),
		connecting:              make(map[string]*ManagedChannel),
		store:                   cfg.Store,
		cfgStore:                cfg.CfgStore,
		credentialResolver:      cfg.CredentialResolver,
		httpClient:              client,
		httpClientErr:           clientErr,
		userResolver:            cfg.UserResolver,
		clearFn:                 cfg.ClearFn,
		configToken:             cfg.ConfigToken,
		configAliases:           cfg.ConfigAliases,
		configPreferredUsername: cfg.ConfigPreferredUsername,
		configAllowedIDs:        cfg.ConfigAllowedIDs,
		configDebounce:          cfg.ConfigDebounce,
		configRateLimit:         cfg.ConfigRateLimit,
		configRateWindow:        cfg.ConfigRateWindow,
		transcriber:             cfg.Transcriber,
		testEnvironment:         cfg.ConfigTestEnvironment,
		draftStreaming:          cfg.ConfigDraftStreaming,
		brandedAvatarUsername:   strings.TrimPrefix(strings.TrimSpace(cfg.BrandedAvatarUsername), "@"),
		loadBrandedAvatar:       cfg.LoadBrandedAvatar,
		bus:                     cfg.Bus,
		logger:                  cfg.Logger,
	}
}

// SetDiagnostics attaches per-request observation before channel instances start.
func (m *Manager) SetDiagnostics(service *diagnostics.Service) { m.diagnostics = service }

// HandleCredentialChanged restarts running or connecting dashboard channels with a credential binding.
// Called as an eventbus handler when a credential is rotated/updated.
func (m *Manager) HandleCredentialChanged() {
	if m.credentialResolver == nil {
		return
	}
	m.mu.RLock()
	var candidates []domain.ChannelInstance
	for _, mc := range m.trackedLocked() {
		if mc.Instance.Source == domain.ChannelSourceDashboard {
			candidates = append(candidates, mc.Instance)
		}
	}
	m.mu.RUnlock()

	// Read startCtx under configTokenMu (consistent with UpdateConfigToken).
	m.configTokenMu.RLock()
	ctx := m.startCtx
	m.configTokenMu.RUnlock()

	if ctx == nil || ctx.Err() != nil {
		return
	}

	for i := range candidates {
		if _, err := m.credentialResolver.ResolveForConsumer(
			context.Background(), domain.CredentialConsumerChannelInstance, candidates[i].ID,
		); err != nil {
			continue // no binding for this instance
		}
		m.logger.Info("restarting channel instance due to credential change",
			zap.String("id", candidates[i].ID))
		if err := m.restartInstance(ctx, candidates[i]); err != nil {
			m.logger.Error("failed to restart instance after credential change",
				zap.String("id", candidates[i].ID), zap.Error(err))
		}
	}
}

// SetCommandRegistrar sets the callback used to register slash commands on each new channel.
// Must be called before StartAll.
func (m *Manager) SetCommandRegistrar(fn CommandRegistrar) {
	m.commandRegistrar = fn
}

// SetConsoleUserID sets the pre-resolved user ID for console channel instances.
func (m *Manager) SetConsoleUserID(userID string) {
	m.consoleUserID = userID
}

// SetConsoleStatusProvider sets the status provider for console /status command.
func (m *Manager) SetConsoleStatusProvider(sp *consolech.StatusProvider) {
	m.consoleStatusProv = sp
}

// SetConsoleCompactFunc sets the compact function for console /compact command.
func (m *Manager) SetConsoleCompactFunc(fn consolech.CompactFunc) {
	m.consoleCompactFn = fn
}

// SetBookmarkService attaches a bookmark service for the "remember" button feature.
// It will be injected into Telegram and WebChat channels on startup.
func (m *Manager) SetBookmarkService(svc bookmark.Service) {
	m.bookmarkSvc = svc
}

// SetConsoleOnExit sets a callback invoked when the console TUI exits.
// Typically used to trigger application shutdown.
func (m *Manager) SetConsoleOnExit(fn func()) {
	m.consoleOnExit = fn
}

// UpdateConfigToken atomically updates the token used for config-sourced Telegram instances
// and restarts running or connecting config-sourced Telegram channels.
// Removing a token also cancels an outstanding identity check.
func (m *Manager) UpdateConfigToken(token string) {
	m.configTokenMu.Lock()
	m.configToken = token
	ctx := m.startCtx
	m.configTokenMu.Unlock()

	if ctx == nil || m.messageHandler() == nil {
		return // not yet started; StartAll will pick up configToken
	}
	if ctx.Err() != nil {
		return // shutting down, don't restart channels
	}

	// Include pending identities so no attempt retains the previous token.
	m.mu.RLock()
	var toRestart []domain.ChannelInstance
	for _, mc := range m.trackedLocked() {
		if mc.Instance.Source == domain.ChannelSourceConfig &&
			mc.Instance.Type == domain.ChannelTypeTelegram {
			toRestart = append(toRestart, mc.Instance)
		}
	}
	m.mu.RUnlock()

	for _, inst := range toRestart {
		if token == "" {
			m.StopInstance(inst.ID)
			m.logger.Info("config-sourced telegram stopped (token removed)",
				zap.String("id", inst.ID))
		} else {
			if err := m.restartInstance(ctx, inst); err != nil {
				m.logger.Error("failed to restart telegram after token change",
					zap.String("id", inst.ID), zap.Error(err))
			} else {
				m.logger.Info("config-sourced telegram restarted with new token",
					zap.String("id", inst.ID))
			}
		}
	}

	// If token is set but no config-sourced instance was running, try to start one from DB.
	if token != "" && len(toRestart) == 0 {
		m.startConfigTelegramFromDB(ctx)
	}
}

// startConfigTelegramFromDB looks up the config-sourced Telegram instance in the DB and starts it.
// Used when a token is set at runtime but no instance was running.
func (m *Manager) startConfigTelegramFromDB(ctx context.Context) {
	instances, err := m.store.ListChannelInstances(ctx)
	if err != nil {
		m.logger.Error("failed to list channel instances for telegram hot-start", zap.Error(err))
		return
	}
	for _, inst := range instances {
		if inst.Source == domain.ChannelSourceConfig &&
			inst.Type == domain.ChannelTypeTelegram &&
			inst.Enabled {
			if err := m.startInstance(ctx, inst); err != nil {
				m.logger.Error("failed to start config telegram on token set",
					zap.String("id", inst.ID), zap.Error(err))
			} else {
				m.logger.Info("config-sourced telegram started via hot-reload",
					zap.String("id", inst.ID))
			}
			return
		}
	}
	m.logger.Debug("no config-sourced telegram instance found in DB to hot-start")
}

// GetConsole returns the console.Channel if a console instance is running.
func (m *Manager) GetConsole() *consolech.Channel {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, mc := range m.running {
		if mc.console != nil {
			return mc.console
		}
	}
	return nil
}

// StartAll loads all enabled channel instances from the DB and starts each in a goroutine.
// Returns immediately; use StopAll to wait for all channels to finish.
func (m *Manager) StartAll(ctx context.Context, handler channel.MessageHandler) error {
	m.configTokenMu.Lock()
	m.handler = handler
	m.startCtx = ctx
	m.configTokenMu.Unlock()

	instances, err := m.store.ListChannelInstances(ctx)
	if err != nil {
		return fmt.Errorf("loading channel instances: %w", err)
	}

	for _, inst := range instances {
		if !inst.Enabled {
			continue
		}
		if !m.isSupportedType(inst.Type) {
			m.logger.Debug("skipping unsupported channel type",
				zap.String("id", inst.ID), zap.String("type", inst.Type))
			continue
		}
		if err := m.startInstance(ctx, inst); err != nil {
			m.logger.Error("failed to start channel instance",
				zap.String("id", inst.ID), zap.Error(err))
			// Continue starting other instances rather than aborting.
		}
	}

	m.mu.RLock()
	started, connecting := len(m.running), len(m.connecting)
	m.mu.RUnlock()
	m.logger.Info("channel manager started", zap.Int("channels", started), zap.Int("connecting", connecting))
	return nil
}

// StopAll stops all running channel instances and waits for them to finish.
func (m *Manager) StopAll() {
	m.mu.Lock()
	m.stopping = true
	all := m.trackedLocked()
	m.mu.Unlock()

	for _, mc := range all {
		m.StopInstance(mc.Instance.ID)
	}
	m.wg.Wait()
}

func (m *Manager) messageHandler() channel.MessageHandler {
	m.configTokenMu.RLock()
	defer m.configTokenMu.RUnlock()
	return m.handler
}

// AddInstance starts a newly created channel instance at runtime.
// Should be called after the instance has been saved to the DB.
func (m *Manager) AddInstance(ctx context.Context, instance domain.ChannelInstance) error {
	if !instance.Enabled {
		return nil
	}
	if !m.isSupportedType(instance.Type) {
		return nil
	}
	if m.messageHandler() == nil {
		return fmt.Errorf("channel manager not started; call StartAll first")
	}
	return m.startInstance(ctx, instance)
}

// UpdateInstance handles a change to an existing channel instance.
// If enabled: restart (applies new config). If disabled: stop.
// If not yet running and now enabled: start.
func (m *Manager) UpdateInstance(ctx context.Context, instance domain.ChannelInstance) error {
	if !m.isSupportedType(instance.Type) {
		return nil
	}

	if !instance.Enabled {
		m.StopInstance(instance.ID)
		return nil
	}

	m.mu.RLock()
	tracked := m.running[instance.ID] != nil || m.connecting[instance.ID] != nil
	m.mu.RUnlock()
	if tracked {
		return m.restartInstance(ctx, instance)
	}
	if m.messageHandler() == nil {
		return nil // manager not yet started; will be picked up on next StartAll
	}
	return m.startInstance(ctx, instance)
}

// StopInstance stops a specific channel instance by ID and waits for it to finish.
// It gives the instance up to 5 seconds to stop gracefully before giving up.
func (m *Manager) StopInstance(instanceID string) {
	m.mu.Lock()
	mc, ok := m.running[instanceID]
	if ok {
		delete(m.running, instanceID)
	} else {
		mc, ok = m.connecting[instanceID]
		delete(m.connecting, instanceID)
	}
	m.mu.Unlock()

	if !ok {
		return
	}
	m.recomputeSlackWrite() // a stopped instance may disable posting

	m.logger.Info("stopping channel instance", zap.String("id", instanceID))
	mc.cancel()

	select {
	case <-mc.done:
		m.logger.Info("channel instance stopped", zap.String("id", instanceID))
	case <-time.After(5 * time.Second):
		m.logger.Warn("channel instance did not stop in time, proceeding",
			zap.String("id", instanceID))
	}
}

// IsRunning returns true if the given channel instance is currently active.
func (m *Manager) IsRunning(instanceID string) bool {
	m.mu.RLock()
	_, ok := m.running[instanceID]
	m.mu.RUnlock()
	return ok
}

// RunningIDs returns the IDs of all currently running channel instances.
func (m *Manager) RunningIDs() []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	ids := make([]string, 0, len(m.running))
	for id := range m.running {
		ids = append(ids, id)
	}
	return ids
}

// SetBotPhoto sets the profile photo for the Telegram channel identified by instanceID.
func (m *Manager) SetBotPhoto(ctx context.Context, instanceID string, data []byte) error {
	m.mu.RLock()
	mc, ok := m.running[instanceID]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("channel instance %q is not running", instanceID)
	}
	if mc.tg == nil {
		return fmt.Errorf("channel instance %q is not a Telegram channel", instanceID)
	}
	if m.managesAvatar(mc.tg) {
		return m.updateBrandedAvatar(ctx, mc.tg, data, true)
	}
	return mc.tg.SetBotPhoto(ctx, data)
}

// --- SendMessage / StartStream (channel.MessageSender + channel.StreamingSender) ---

// SetWorkspaceBookmark configures the resolver used by legacy web instances.
func (m *Manager) SetWorkspaceBookmark(fn func(context.Context, string, string) (int64, bool, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.workspaceBookmark = fn
}

// SetWorkspaceDelivery installs the durable route for switched web accounts.
func (m *Manager) SetWorkspaceDelivery(fn func(context.Context, string, string) (diagnostics.Result, error)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.workspaceDelivery = fn
}

// SendMessage routes the message to the channel instance associated with chatID.
// Falls back to the first running channel if no specific instance is found.
func (m *Manager) SendMessage(ctx context.Context, chatID string, text string) error {
	_, err := m.SendMessageDiagnostic(ctx, chatID, text)
	return err
}

// SendMessageDiagnostic routes one send and preserves the selected transport's native proof.
func (m *Manager) SendMessageDiagnostic(ctx context.Context, chatID, text string) (diagnostics.Result, error) {
	callCtx, observation := diagnostics.Begin(ctx, diagnostics.FamilyDelivery, "send")
	if result, handled, err := m.sendWorkspaceDelivery(callCtx, chatID, text, func() (diagnostics.Result, error) {
		return m.sendToChannel(callCtx, m.senderFor(ctx, chatID), chatID, text)
	}); handled {
		diagnostics.End(callCtx, observation, result)
		return result, err
	}
	result, err := m.sendToChannel(callCtx, m.senderFor(ctx, chatID), chatID, text)
	diagnostics.End(callCtx, observation, result)
	return result, err
}

func (m *Manager) sendWorkspaceDelivery(ctx context.Context, chatID, text string, legacy func() (diagnostics.Result, error)) (diagnostics.Result, bool, error) {
	owner, web := domain.WebConversationOwner(chatID)
	gate, available := m.store.(interface {
		BeginWorkspaceLegacyWrite(context.Context, string, bool) (func(), bool, error)
	})
	if !web || !available {
		return diagnostics.Result{}, false, nil
	}
	release, frozen, err := gate.BeginWorkspaceLegacyWrite(ctx, owner, true)
	if err != nil {
		return diagnostics.DefaultResult(err), true, err
	}
	defer release()
	if !frozen {
		result, checkErr := legacy()
		return result, true, checkErr
	}
	m.mu.RLock()
	deliver := m.workspaceDelivery
	m.mu.RUnlock()
	if deliver == nil {
		checkErr := fmt.Errorf("workspace delivery unavailable")
		return diagnostics.DefaultResult(checkErr), true, checkErr
	}
	result, err := deliver(ctx, owner, text)
	return result, true, err
}

func (m *Manager) sendToChannel(ctx context.Context, sender channel.StreamingSender, chatID, text string) (diagnostics.Result, error) {
	if sender == nil {
		err := fmt.Errorf("no running channel available")
		result := diagnostics.Result{Outcome: diagnostics.OutcomeBlocked, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationNotApplicable, Cause: &diagnostics.Cause{Category: diagnostics.CategoryConfiguration, Code: "delivery_unconfirmed"}}
		return result, err
	}
	return channel.SendMessageDiagnostic(ctx, sender, chatID, text)
}

// StartStream opens a streaming session on the channel instance associated with chatID.
// Falls back to the first running channel if no specific instance is found.
func (m *Manager) StartStream(ctx context.Context, chatID string, replyTo int) (func(string), func(string), error) {
	sender := m.senderFor(ctx, chatID)
	if sender == nil {
		return nil, nil, fmt.Errorf("no running channel available for streaming to chat %s", chatID)
	}
	return sender.StartStream(ctx, chatID, replyTo)
}

// StartStreamWithBookmark opens a streaming session with a bookmark button.
// Falls back to regular StartStream if the channel doesn't support bookmarks.
func (m *Manager) StartStreamWithBookmark(ctx context.Context, chatID string, replyTo int, userID string) (func(string), func(string), error) { //nolint:gocritic // naming return values reduces readability here
	sender := m.senderFor(ctx, chatID)
	if sender == nil {
		return nil, nil, fmt.Errorf("no running channel available for streaming to chat %s", chatID)
	}
	if bss, ok := sender.(channel.BookmarkStreamingSender); ok {
		return bss.StartStreamWithBookmark(ctx, chatID, replyTo, userID)
	}
	return sender.StartStream(ctx, chatID, replyTo)
}

// NotifyStatus delegates status events to the appropriate channel (Telegram, WebChat, or Console).
func (m *Manager) NotifyStatus(ctx context.Context, chatID string, event channel.StatusEvent) error {
	if chatID == "console" {
		if con := m.GetConsole(); con != nil {
			return con.NotifyStatus(ctx, chatID, event)
		}
		return nil
	}

	// Try to find the owning channel instance via DB lookup.
	mc := m.findRunningForChat(ctx, chatID)
	if mc != nil {
		if mc.tg != nil {
			return mc.tg.NotifyStatus(ctx, chatID, event)
		}
		if mc.web != nil {
			return mc.web.NotifyStatus(ctx, chatID, event)
		}
		if mc.slack != nil {
			return mc.slack.NotifyStatus(ctx, chatID, event)
		}
	}

	if strings.HasPrefix(chatID, "tgconv:") {
		return fmt.Errorf("telegram conversation route unavailable")
	}
	// Slack: chatID starts with "slack:" (public channel) or matched via DB lookup above.
	if strings.HasPrefix(chatID, "slack:") {
		var slackNotifier channel.StatusNotifier
		m.mu.RLock()
		for _, rmc := range m.running {
			if rmc.slack != nil {
				slackNotifier = rmc.slack
				break
			}
		}
		m.mu.RUnlock()
		if slackNotifier != nil {
			return slackNotifier.NotifyStatus(ctx, chatID, event)
		}
	}

	// DB lookup may fail (e.g. channel_instance_id not populated in user_channels).
	// For numeric chatIDs (Telegram), try the first running Telegram instance.
	if _, err := strconv.ParseInt(chatID, 10, 64); err == nil {
		m.mu.RLock()
		for _, rmc := range m.running {
			if rmc.tg != nil {
				m.mu.RUnlock()
				return rmc.tg.NotifyStatus(ctx, chatID, event)
			}
		}
		m.mu.RUnlock()
	}

	// Fallback: try webchat (covers web:* chat IDs that may not have a DB record yet).
	if wc := m.GetWebChat(); wc != nil {
		return wc.NotifyStatus(ctx, chatID, event)
	}
	return nil
}

// findRunningForChat returns the ManagedChannel for a chatID.
// Uses a per-request DB lookup via lookupInstanceForChat.
// The DB query is a simple indexed lookup (<1ms in WAL mode) and is cached by
// SQLite's page cache, so repeated calls for the same chatID within a request
// are effectively free after the first one.
func (m *Manager) findRunningForChat(ctx context.Context, chatID string) *ManagedChannel {
	instanceID := m.lookupInstanceForChat(ctx, chatID)
	if instanceID == "" {
		return nil
	}
	m.mu.RLock()
	mc := m.running[instanceID]
	m.mu.RUnlock()
	return mc
}

// PrompterFor returns a PromptAsker for the given chatID by delegating to the
// appropriate running channel. Implements interact.PromptAskerFactory.
func (m *Manager) PrompterFor(chatID string) interact.PromptAsker {
	if strings.HasPrefix(chatID, "tgconv:") {
		mc := m.findRunningForChat(context.Background(), chatID)
		if mc == nil || mc.tg == nil {
			return nil
		}
		return mc.tg.PrompterFor(chatID)
	}
	// Try console first (chatID == "console").
	if con := m.GetConsole(); con != nil {
		if p := con.PrompterFor(chatID); p != nil {
			return p
		}
	}
	// Try webchat (chatID starts with "web:").
	if wc := m.GetWebChat(); wc != nil {
		if p := wc.PrompterFor(chatID); p != nil {
			return p
		}
	}
	// Try Telegram channels (numeric chatID).
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, mc := range m.running {
		if mc.tg != nil {
			if p := mc.tg.PrompterFor(chatID); p != nil {
				return p
			}
		}
		if mc.slack != nil {
			if p := mc.slack.PrompterFor(chatID); p != nil {
				return p
			}
		}
	}
	return nil
}

// ConfirmerFor returns an identity-bound ConfirmationAsker for the chatID by
// delegating to the running channel that owns it. Implements
// interact.ConfirmationAskerFactory — without this, mutating http_request
// calls fail with "no safe confirmation channel" even on channels that do
// support consent (Telegram/Slack/Webchat/Console all implement it).
func (m *Manager) ConfirmerFor(chatID string) interact.ConfirmationAsker {
	if strings.HasPrefix(chatID, "tgconv:") {
		mc := m.findRunningForChat(context.Background(), chatID)
		if mc == nil || mc.tg == nil {
			return nil
		}
		return mc.tg.ConfirmerFor(chatID)
	}
	if con := m.GetConsole(); con != nil {
		if c := con.ConfirmerFor(chatID); c != nil {
			return c
		}
	}
	if wc := m.GetWebChat(); wc != nil {
		if c := wc.ConfirmerFor(chatID); c != nil {
			return c
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, mc := range m.running {
		if mc.tg != nil {
			if c := mc.tg.ConfirmerFor(chatID); c != nil {
				return c
			}
		}
		if mc.slack != nil {
			if c := mc.slack.ConfirmerFor(chatID); c != nil {
				return c
			}
		}
	}
	return nil
}

// GetWebChat returns the webchat.Channel if a web channel instance is running.
func (m *Manager) GetWebChat() *webchat.Channel {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, mc := range m.running {
		if mc.web != nil {
			return mc.web
		}
	}
	return nil
}

// FiberUpgradeCheck returns a Fiber middleware that validates WebSocket upgrades
// by delegating to the running webchat channel instance.
func (m *Manager) FiberUpgradeCheck() fiber.Handler {
	return func(c *fiber.Ctx) error {
		wc := m.GetWebChat()
		if wc == nil {
			return fiber.ErrServiceUnavailable
		}
		return wc.FiberUpgradeCheck()(c)
	}
}

// FiberHandler returns a Fiber WebSocket handler that delegates to the running webchat channel instance.
func (m *Manager) FiberHandler() fiber.Handler {
	return func(c *fiber.Ctx) error {
		wc := m.GetWebChat()
		if wc == nil {
			return fiber.ErrServiceUnavailable
		}
		return wc.FiberHandler()(c)
	}
}

// --- internal helpers ---

func (m *Manager) startInstance(parentCtx context.Context, instance domain.ChannelInstance) error {
	m.mu.RLock()
	alreadyRunning := m.running[instance.ID] != nil || m.connecting[instance.ID] != nil
	m.mu.RUnlock()
	if alreadyRunning {
		return fmt.Errorf("channel instance %s is already running", instance.ID)
	}

	if instance.Type == domain.ChannelTypeTelegram {
		// A dashboard request ends long before its channel should stop.
		m.configTokenMu.RLock()
		if m.startCtx != nil {
			parentCtx = m.startCtx
		}
		m.configTokenMu.RUnlock()
	}
	instanceCtx, cancel := context.WithCancel(parentCtx)
	done := make(chan struct{})
	mc := &ManagedChannel{
		Instance:       instance,
		cancel:         cancel,
		done:           done,
		runtimeContext: instanceCtx,
	}

	var startFn func(context.Context, channel.MessageHandler) error

	switch instance.Type {
	case domain.ChannelTypeTelegram:
		return m.startTelegram(mc)

	case domain.ChannelTypeWeb:
		web := webchat.New(m.logger)
		web.SetInstanceID(instance.ID)
		web.SetDiagnostics(m.diagnostics)
		web.SetWorkspaceBookmark(m.workspaceBookmark)
		if m.bookmarkSvc != nil {
			web.SetBookmarkService(m.bookmarkSvc)
		}
		mc.web = web
		startFn = web.Start

	case domain.ChannelTypeDiscord:
		dc, err := m.createDiscordChannel(instance)
		if err != nil {
			cancel()
			return fmt.Errorf("creating discord channel for %s: %w", instance.ID, err)
		}
		dc.SetInstanceID(instance.ID)
		dc.SetDiagnostics(m.diagnostics)
		dc.SetUserResolver(m.userResolver)
		mc.discord = dc
		startFn = dc.Start

	case domain.ChannelTypeSlack:
		sl, err := m.createSlackChannel(instance)
		if err != nil {
			cancel()
			return fmt.Errorf("creating slack channel for %s: %w", instance.ID, err)
		}
		sl.SetInstanceID(instance.ID)
		sl.SetDiagnostics(m.diagnostics)
		sl.SetUserResolver(m.userResolver)
		sl.SetStore(m.store)
		if m.bookmarkSvc != nil {
			sl.SetBookmarkService(m.bookmarkSvc)
		}
		mc.slack = sl
		startFn = sl.Start

	case domain.ChannelTypeConsole:
		con := consolech.New(m.logger)
		con.SetInstanceID(instance.ID)
		con.SetDiagnostics(m.diagnostics)
		if m.consoleUserID != "" {
			con.SetUserID(m.consoleUserID)
		}
		if m.consoleStatusProv != nil {
			con.SetStatusProvider(m.consoleStatusProv)
		}
		if m.consoleCompactFn != nil {
			con.SetCompactFunc(m.consoleCompactFn)
			con.SetClearFunc(m.clearFn)
		}
		if m.consoleOnExit != nil {
			con.SetOnExit(m.consoleOnExit)
		}
		mc.console = con
		startFn = con.Start

	default:
		cancel()
		return fmt.Errorf("unsupported channel type %q for instance %s", instance.Type, instance.ID)
	}

	return m.activate(mc, startFn)
}

func (m *Manager) activate(mc *ManagedChannel, startFn func(context.Context, channel.MessageHandler) error) error {
	instance, instanceCtx, cancel, done := mc.Instance, mc.runtimeContext, mc.cancel, mc.done
	m.mu.Lock()
	if m.stopping || instanceCtx.Err() != nil || (mc.tg != nil && m.connecting[instance.ID] != mc) {
		m.mu.Unlock()
		cancel()
		return context.Canceled
	}
	if m.running[instance.ID] != nil || (mc.tg == nil && m.connecting[instance.ID] != nil) {
		m.mu.Unlock()
		cancel()
		return fmt.Errorf("channel instance %s is already running", instance.ID)
	}
	if mc.tg != nil && mc.tg.SecretaryPollingEnabled() {
		for _, existing := range m.running {
			if existing.tg != nil && existing.tg.SecretaryPollingEnabled() && existing.tg.BusinessBotID() == mc.tg.BusinessBotID() {
				m.mu.Unlock()
				cancel()
				return fmt.Errorf("telegram bot already has an active update consumer")
			}
		}
	}
	if mc.tg != nil {
		mc.tg.SetTranscriber(m.transcriber)
		delete(m.connecting, instance.ID)
	}
	m.running[instance.ID] = mc
	m.wg.Add(1)
	m.mu.Unlock()
	m.recomputeSlackWrite() // a newly-started Slack instance may enable posting

	if mc.tg != nil && m.managesAvatar(mc.tg) {
		m.wg.Go(func() { m.syncBrandedAvatar(instanceCtx, mc.tg) })
	}
	go func() {
		defer m.wg.Done()
		defer cancel()
		defer close(done)
		m.logger.Info("channel instance starting",
			zap.String("id", instance.ID), zap.String("type", instance.Type))
		if err := startFn(instanceCtx, m.messageHandler()); err != nil && instanceCtx.Err() == nil {
			m.logger.Error("channel instance error",
				zap.String("id", instance.ID), zap.Error(err))
		}
		m.mu.Lock()
		if m.running[instance.ID] == mc {
			delete(m.running, instance.ID)
		}
		m.mu.Unlock()
		m.recomputeSlackWrite() // an exited instance may disable posting
		m.logger.Info("channel instance goroutine exited", zap.String("id", instance.ID))
	}()

	return nil
}

func (m *Manager) isSupportedType(channelType string) bool {
	switch channelType {
	case domain.ChannelTypeTelegram, domain.ChannelTypeWeb, domain.ChannelTypeDiscord,
		domain.ChannelTypeConsole, domain.ChannelTypeSlack:
		return true
	}
	return false
}

func (m *Manager) restartInstance(ctx context.Context, instance domain.ChannelInstance) error {
	m.logger.Info("restarting channel instance", zap.String("id", instance.ID))
	m.StopInstance(instance.ID)
	return m.startInstance(ctx, instance)
}

func (m *Manager) createTelegramChannel(ctx context.Context, instance domain.ChannelInstance) (*telegram.Channel, error) {
	if m.httpClientErr != nil {
		return nil, m.httpClientErr
	}
	var (
		token             string
		testEnvironment   bool
		aliases           []string
		preferredUsername string
		allowedIDs        []int64
		debounce          time.Duration
		rateLimit         int
		rateWindow        time.Duration
	)

	if instance.Source == domain.ChannelSourceConfig {
		// Config-sourced: token and settings come from config.toml or hot-reload.
		m.configTokenMu.RLock()
		token = m.configToken
		m.configTokenMu.RUnlock()
		aliases = m.configAliases
		preferredUsername = m.configPreferredUsername
		testEnvironment = m.testEnvironment
		allowedIDs = m.configAllowedIDs
		debounce = m.configDebounce
		rateLimit = m.configRateLimit
		rateWindow = m.configRateWindow
	} else {
		// Dashboard-sourced: decrypt config JSON and parse.
		configJSON := instance.Config
		if m.cfgStore != nil && m.cfgStore.EncryptionEnabled() {
			var err error
			configJSON, err = m.cfgStore.Decrypt(configJSON)
			if err != nil {
				return nil, fmt.Errorf("decrypting channel config: %w", err)
			}
		}

		var tgCfg TelegramInstanceConfig
		if err := json.Unmarshal([]byte(configJSON), &tgCfg); err != nil {
			return nil, fmt.Errorf("parsing channel config JSON: %w", err)
		}

		testEnvironment = tgCfg.TestEnvironment
		token = tgCfg.Token
		aliases = tgCfg.Aliases
		preferredUsername = tgCfg.PreferredUsername

		// Try credential binding if no embedded token.
		if token == "" && m.credentialResolver != nil {
			if val, err := m.credentialResolver.ResolveForConsumer(
				ctx, domain.CredentialConsumerChannelInstance, instance.ID,
			); err == nil {
				token = val
			}
		}

		allowedIDs = tgCfg.AllowedIDs
		if tgCfg.DebounceWindow != "" {
			if d, err := time.ParseDuration(tgCfg.DebounceWindow); err == nil {
				debounce = d
			}
		}
		if tgCfg.RateWindow != "" {
			if d, err := time.ParseDuration(tgCfg.RateWindow); err == nil {
				rateWindow = d
			}
		}
		rateLimit = tgCfg.RateLimit
	}

	if token == "" {
		return nil, fmt.Errorf("empty token for channel instance %s", instance.ID)
	}

	clearFn := telegram.ClearFunc(m.clearFn)
	tg, err := telegram.NewWithContext(ctx, token, allowedIDs, clearFn, debounce, m.httpClient, m.logger, testEnvironment)
	if err != nil {
		return nil, err
	}

	// BotFather may promote a secondary username to getMe.Username. Always
	// discover the numeric bot's complete active-name set to preserve old links
	// and addressed commands even when no explicit alias config was added.
	if err := tg.ConfigureAliases(ctx, aliases, preferredUsername); err != nil {
		m.logger.Warn("Telegram alias discovery failed; retaining canonical username")
	}

	tg.SetDraftStreaming(m.draftStreaming)

	if rateLimit > 0 {
		if rateWindow == 0 {
			rateWindow = time.Minute
		}
		tg.SetRateLimiter(ratelimit.New(rateLimit, rateWindow))
	}

	return tg, nil
}

func (m *Manager) createDiscordChannel(instance domain.ChannelInstance) (*discordch.Channel, error) {
	configJSON := instance.Config
	if m.cfgStore != nil && m.cfgStore.EncryptionEnabled() {
		var err error
		configJSON, err = m.cfgStore.Decrypt(configJSON)
		if err != nil {
			return nil, fmt.Errorf("decrypting discord config: %w", err)
		}
	}

	var dcCfg DiscordInstanceConfig
	if err := json.Unmarshal([]byte(configJSON), &dcCfg); err != nil {
		return nil, fmt.Errorf("parsing discord config JSON: %w", err)
	}

	token := dcCfg.Token
	// Try credential binding if no embedded token.
	if token == "" && m.credentialResolver != nil {
		if val, err := m.credentialResolver.ResolveForConsumer(
			context.Background(), domain.CredentialConsumerChannelInstance, instance.ID,
		); err == nil {
			token = val
		}
	}
	if token == "" {
		return nil, fmt.Errorf("empty token for discord instance %s", instance.ID)
	}

	clearFn := discordch.ClearFunc(m.clearFn)
	dc, err := discordch.New(token, dcCfg.AllowedChannelIDs, clearFn, m.logger)
	if err != nil {
		return nil, err
	}

	if dcCfg.RateLimit > 0 {
		rateWindow := time.Minute
		if dcCfg.RateWindow != "" {
			if d, err := time.ParseDuration(dcCfg.RateWindow); err == nil {
				rateWindow = d
			}
		}
		dc.SetRateLimiter(ratelimit.New(dcCfg.RateLimit, rateWindow))
	}

	return dc, nil
}

func (m *Manager) createSlackChannel(instance domain.ChannelInstance) (*slackch.Channel, error) {
	configJSON := instance.Config
	if m.cfgStore != nil && m.cfgStore.EncryptionEnabled() {
		var err error
		configJSON, err = m.cfgStore.Decrypt(configJSON)
		if err != nil {
			return nil, fmt.Errorf("decrypting slack config: %w", err)
		}
	}

	var slCfg SlackInstanceConfig
	if err := json.Unmarshal([]byte(configJSON), &slCfg); err != nil {
		return nil, fmt.Errorf("parsing slack config JSON: %w", err)
	}

	botToken := slCfg.BotToken
	// Try credential binding if no embedded bot token.
	if botToken == "" && m.credentialResolver != nil {
		if val, err := m.credentialResolver.ResolveForConsumer(
			context.Background(), domain.CredentialConsumerChannelInstance, instance.ID,
		); err == nil {
			botToken = val
		}
	}
	if botToken == "" {
		return nil, fmt.Errorf("empty bot_token for slack instance %s", instance.ID)
	}
	if slCfg.AppToken == "" {
		return nil, fmt.Errorf("empty app_token for slack instance %s (required for Socket Mode)", instance.ID)
	}

	var debounceWindow time.Duration
	if slCfg.DebounceWindow != "" {
		if d, err := time.ParseDuration(slCfg.DebounceWindow); err == nil {
			debounceWindow = d
		}
	}

	clearFn := slackch.ClearFunc(m.clearFn)
	sl, err := slackch.New(botToken, slCfg.AppToken, slCfg.AllowedUserIDs, debounceWindow, clearFn, m.logger)
	if err != nil {
		return nil, err
	}

	if slCfg.RateLimit > 0 {
		rateWindow := time.Minute
		if slCfg.RateWindow != "" {
			if d, err := time.ParseDuration(slCfg.RateWindow); err == nil {
				rateWindow = d
			}
		}
		sl.SetRateLimiter(ratelimit.New(slCfg.RateLimit, rateWindow))
	}

	// Draft-posting policy (fail-closed inside the channel if mode is unset/off).
	sl.SetWriteConfig(slCfg.WriteChannels, slCfg.WriteMode, slCfg.Guardrails.MaxPostsPerHour, slCfg.Guardrails.QuietHours)
	sl.SetBus(m.bus)

	return sl, nil
}

// lookupInstanceForChat finds the channel_instance_id stored in user_channels for this chatID.
func (m *Manager) lookupInstanceForChat(ctx context.Context, chatID string) string {
	if strings.HasPrefix(chatID, "tgconv:") || isNumericTelegramChat(chatID) {
		if routes, ok := m.store.(interface {
			GetTelegramRoute(context.Context, string) (*domain.TelegramConversationRoute, error)
		}); ok {
			r, err := routes.GetTelegramRoute(ctx, chatID)
			if err == nil && r != nil {
				return r.InstanceID
			}
		}
		if strings.HasPrefix(chatID, "tgconv:") {
			return ""
		}
	}
	id, err := m.store.GetChannelInstanceIDByChat(ctx, chatID)
	if err != nil {
		m.logger.Debug("failed to look up channel instance for chat",
			zap.String("chat_id", chatID), zap.Error(err))
	}
	return id
}

// channelSender returns the StreamingSender for a ManagedChannel.
func channelSender(mc *ManagedChannel) channel.StreamingSender {
	if mc.tg != nil {
		return mc.tg
	}
	if mc.web != nil {
		return mc.web
	}
	if mc.discord != nil {
		return mc.discord
	}
	if mc.console != nil {
		return mc.console
	}
	if mc.slack != nil {
		return mc.slack
	}
	return nil
}

// firstRunning returns the StreamingSender of the first running instance (for fallback).
func (m *Manager) firstRunning() channel.StreamingSender {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, mc := range m.running {
		return channelSender(mc)
	}
	return nil
}

// senderFor returns the StreamingSender for a chatID, with fallback to any running channel.
func (m *Manager) senderFor(ctx context.Context, chatID string) channel.StreamingSender {
	if _, web := domain.WebConversationOwner(chatID); web {
		if sender := m.GetWebChat(); sender != nil {
			return sender
		}
		return nil
	}
	instanceID := m.lookupInstanceForChat(ctx, chatID)
	if instanceID != "" {
		m.mu.RLock()
		mc, ok := m.running[instanceID]
		m.mu.RUnlock()
		if ok {
			return channelSender(mc)
		}
		return nil
	}
	if strings.HasPrefix(chatID, "tgconv:") {
		return nil
	}
	return m.firstRunning()
}

// UpdateTranscriber swaps the voice transcription provider at runtime and
// propagates it to every running Telegram channel (dashboard credential
// hot-reload; nil disables voice transcription).
func (m *Manager) UpdateTranscriber(t telegram.TranscriptionProvider) {
	m.mu.Lock()
	m.transcriber = t
	var tgs []*telegram.Channel
	for _, mc := range m.running {
		if mc.tg != nil {
			tgs = append(tgs, mc.tg)
		}
	}
	m.mu.Unlock()

	for _, tg := range tgs {
		tg.SetTranscriber(t)
	}
}

// SendToInstance delivers only through the named live instance, without fallback.
func (m *Manager) SendToInstance(ctx context.Context, instance, chat, text string) error {
	m.mu.RLock()
	managed := m.running[instance]
	var sender channel.StreamingSender
	if managed != nil {
		sender = channelSender(managed)
	}
	m.mu.RUnlock()
	if sender == nil {
		return fmt.Errorf("channel instance unavailable")
	}
	if managed.web != nil {
		if _, handled, err := m.sendWorkspaceDelivery(ctx, chat, text, func() (diagnostics.Result, error) {
			return m.sendToChannel(ctx, sender, chat, text)
		}); handled {
			return err
		}
	}
	return sender.SendMessage(ctx, chat, text)
}

func isNumericTelegramChat(id string) bool {
	n, err := strconv.ParseInt(id, 10, 64)
	return err == nil && n != 0
}

// TelegramTopicLink returns an owner-checked link via the route's exact bot.
func (m *Manager) TelegramTopicLink(ctx context.Context, conversation, owner string) (string, error) {
	mc := m.findRunningForChat(ctx, conversation)
	if mc == nil || mc.tg == nil {
		return "", fmt.Errorf("telegram topic unavailable")
	}
	return mc.tg.TopicLink(ctx, conversation, owner)
}
