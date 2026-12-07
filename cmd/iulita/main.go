package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"

	"github.com/iulita-ai/iulita/internal/assistant"
	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/bookmark"
	"github.com/iulita-ai/iulita/internal/channel"
	consolech "github.com/iulita-ai/iulita/internal/channel/console"
	"github.com/iulita-ai/iulita/internal/channel/telegram"
	"github.com/iulita-ai/iulita/internal/channelmgr"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/cost"
	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/dashboard"
	"github.com/iulita-ai/iulita/internal/dayview"
	"github.com/iulita-ai/iulita/internal/diagnosticruntime"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/doctor"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/eventbus"
	"github.com/iulita-ai/iulita/internal/httpartifact"
	"github.com/iulita-ai/iulita/internal/httpfetch"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/llm/claude"
	deepseekllm "github.com/iulita-ai/iulita/internal/llm/deepseek"
	"github.com/iulita-ai/iulita/internal/llm/ollama"
	"github.com/iulita-ai/iulita/internal/llm/onnx"
	openaillm "github.com/iulita-ai/iulita/internal/llm/openai"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/metrics"
	"github.com/iulita-ai/iulita/internal/mobile"
	"github.com/iulita-ai/iulita/internal/mobile/assistanttools"
	"github.com/iulita-ai/iulita/internal/mobile/browseroauth"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	mobileexternal "github.com/iulita-ai/iulita/internal/mobile/external"
	mobileruntime "github.com/iulita-ai/iulita/internal/mobile/runtime"
	"github.com/iulita-ai/iulita/internal/modelruntime"
	"github.com/iulita-ai/iulita/internal/notify"
	"github.com/iulita-ai/iulita/internal/ratelimit"
	"github.com/iulita-ai/iulita/internal/remoteaccess"
	"github.com/iulita-ai/iulita/internal/scheduler"
	"github.com/iulita-ai/iulita/internal/scheduler/handlers"
	"github.com/iulita-ai/iulita/internal/security"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/askuser"
	"github.com/iulita-ai/iulita/internal/skill/craft"
	"github.com/iulita-ai/iulita/internal/skill/datetime"
	"github.com/iulita-ai/iulita/internal/skill/delegate"
	diagnoseskill "github.com/iulita-ai/iulita/internal/skill/diagnose"
	"github.com/iulita-ai/iulita/internal/skill/diagnosticplan"
	"github.com/iulita-ai/iulita/internal/skill/directives"
	"github.com/iulita-ai/iulita/internal/skill/exchange"
	"github.com/iulita-ai/iulita/internal/skill/filesummary"
	"github.com/iulita-ai/iulita/internal/skill/geolocation"
	googleskill "github.com/iulita-ai/iulita/internal/skill/google"
	httpfetchskill "github.com/iulita-ai/iulita/internal/skill/httpfetch"
	insightskill "github.com/iulita-ai/iulita/internal/skill/insights"
	localeskill "github.com/iulita-ai/iulita/internal/skill/locale"
	mcpskill "github.com/iulita-ai/iulita/internal/skill/mcp"
	"github.com/iulita-ai/iulita/internal/skill/memory"
	"github.com/iulita-ai/iulita/internal/skill/orchestrate"
	"github.com/iulita-ai/iulita/internal/skill/pdfreader"
	"github.com/iulita-ai/iulita/internal/skill/reminders"
	remoteaccessskill "github.com/iulita-ai/iulita/internal/skill/remoteaccess"
	scheduleskill "github.com/iulita-ai/iulita/internal/skill/schedule"
	"github.com/iulita-ai/iulita/internal/skill/sessionsearch"
	"github.com/iulita-ai/iulita/internal/skill/sharelocation"
	"github.com/iulita-ai/iulita/internal/skill/shellexec"
	"github.com/iulita-ai/iulita/internal/skill/skillinfo"
	slackskill "github.com/iulita-ai/iulita/internal/skill/slack"
	"github.com/iulita-ai/iulita/internal/skill/slackpost"
	tasksskill "github.com/iulita-ai/iulita/internal/skill/tasks"
	"github.com/iulita-ai/iulita/internal/skill/todoist"
	"github.com/iulita-ai/iulita/internal/skill/tokenusage"
	translateskill "github.com/iulita-ai/iulita/internal/skill/translate"
	"github.com/iulita-ai/iulita/internal/skill/weather"
	"github.com/iulita-ai/iulita/internal/skill/webfetch"
	"github.com/iulita-ai/iulita/internal/skill/websearch"
	"github.com/iulita-ai/iulita/internal/skillmgr"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
	"github.com/iulita-ai/iulita/internal/telegrambusiness"
	"github.com/iulita-ai/iulita/internal/transcription"
	"github.com/iulita-ai/iulita/internal/translation"
	"github.com/iulita-ai/iulita/internal/version"
	"github.com/iulita-ai/iulita/internal/web"
	"github.com/iulita-ai/iulita/internal/workspace"
	"github.com/iulita-ai/iulita/ui"
)

// registrySkillChecker adapts skill.Registry to dashboard.SkillEnabledChecker.
type registrySkillChecker struct {
	r *skill.Registry
}

func (c registrySkillChecker) IsEnabled(name string) bool {
	return !c.r.IsDisabled(name)
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "mobile-client" {
		if err := runMobileClientCommand(os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	if len(os.Args) > 1 && (os.Args[1] == "mobile-init" || os.Args[1] == "mobile-rotate") {
		if err := runMobileCommand(os.Args[1], os.Args[2:]); err != nil {
			log.Fatal(err)
		}
		return
	}
	// Handle --version / -v flag.
	if len(os.Args) > 1 && (os.Args[1] == "--version" || os.Args[1] == "-v") {
		fmt.Println("iulita " + version.String())
		return
	}

	// Handle --doctor subcommand.
	if len(os.Args) > 1 && os.Args[1] == "--doctor" {
		runDoctor()
		return
	}

	// Handle 'download-model [dir] [model]' subcommand — pre-warms the ONNX
	// embedding model into a directory. Used at image-build time to bake the
	// model into the container so the first runtime start needs no network.
	if len(os.Args) > 1 && os.Args[1] == "download-model" {
		runDownloadModel(os.Args[2:])
		return
	}

	// Default mode is console TUI. Use --server (-d) for headless server mode.
	serverMode := false
	initMode := false
	printDefaults := false
	var filteredArgs []string
	for _, arg := range os.Args[1:] {
		switch arg {
		case "--server", "-d":
			serverMode = true
		case "init":
			initMode = true
		case "--print-defaults":
			printDefaults = true
		default:
			filteredArgs = append(filteredArgs, arg)
		}
	}
	consoleMode := !serverMode

	// Resolve XDG-compliant paths.
	paths := config.ResolvePaths()
	if err := paths.EnsureDirs(); err != nil {
		log.Fatalf("failed to create data directories: %v", err)
	}

	// Handle 'iulita init' subcommand.
	if initMode {
		if printDefaults {
			content, err := config.GenerateDefaultConfig(paths)
			if err != nil {
				log.Fatalf("failed to generate config: %v", err)
			}
			fmt.Print(content)
			return
		}
		result, err := config.RunSetupWizard(paths)
		if err != nil {
			log.Fatalf("setup failed: %v", err)
		}
		fmt.Printf("\nSetup complete! Secrets saved to %s.\n", result.SavedTo)
		fmt.Println("Run 'iulita' to start the assistant.")
		return
	}

	// Config file resolution: explicit arg > env > XDG path > cwd fallback
	configPath := ""
	if v := os.Getenv("IULITA_CONFIG"); v != "" {
		configPath = v
	}
	if len(filteredArgs) > 0 {
		configPath = filteredArgs[0]
	}
	if configPath == "" {
		// Try XDG config path first, fall back to cwd config.toml
		xdgConfig := paths.ConfigFile()
		if _, err := os.Stat(xdgConfig); err == nil {
			configPath = xdgConfig
		} else if _, err := os.Stat("config.toml"); err == nil {
			configPath = "config.toml"
		}
		// configPath may remain empty — that's OK, defaults will be used
	}

	cfg, koanfInstance, configLoaded, err := config.Load(configPath, paths)
	if err != nil {
		log.Fatalf("failed to load config: %v", err)
	}

	_ = configLoaded // used for logging below

	logger, err := buildLogger(cfg.Log, consoleMode, paths.LogFile())
	if err != nil {
		log.Fatalf("failed to build logger: %v", err)
	}
	defer logger.Sync()

	// Attach version to every log message.
	logger = logger.With(zap.String("version", version.Short()))

	if configLoaded {
		logger.Info("config loaded from file", zap.String("path", configPath))
	} else {
		logger.Info("no config file found, using defaults + env vars",
			zap.String("config_dir", paths.ConfigDir),
			zap.String("data_dir", paths.DataDir),
		)
	}

	if cfg.Telegram.Token != "" && len(cfg.Telegram.AllowedIDs) == 0 {
		logger.Warn("telegram.allowed_ids is empty — bot is accessible to everyone")
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	// WaitGroup for miscellaneous background goroutines (backfill, etc.).
	var wgBackground sync.WaitGroup

	// Storage — ensure parent directory exists (for XDG or custom paths).
	if dir := filepath.Dir(cfg.Storage.Path); dir != "." {
		if err := os.MkdirAll(dir, 0700); err != nil {
			logger.Fatal("failed to create storage directory", zap.String("dir", dir), zap.Error(err))
		}
	}
	store, err := sqlite.New(cfg.Storage.Path)
	if err != nil {
		logger.Fatal("failed to open storage", zap.Error(err))
	}

	if err := store.RunMigrations(ctx); err != nil {
		logger.Fatal("failed to run migrations", zap.Error(err))
	}

	// Initialize i18n catalog.
	if err := i18n.Init(); err != nil {
		logger.Fatal("failed to initialize i18n", zap.Error(err))
	}

	// Bootstrap default admin user on first run + bind existing Telegram IDs.
	// Must run BEFORE backfill so channel bindings exist for user_id resolution.
	var authService *auth.Service
	if err := bootstrapAdminUser(ctx, store, cfg.Telegram.AllowedIDs, logger); err != nil {
		logger.Fatal("failed to bootstrap admin user", zap.Error(err))
	}

	// Backfill user_id on facts/insights/tech_facts/messages from channel bindings.
	if n, err := store.BackfillUserIDs(ctx); err != nil {
		logger.Warn("user_id backfill failed", zap.Error(err))
	} else {
		logger.Info("user_id backfill completed", zap.Int64("updated", n))
	}

	// Runtime config store (DB overrides on top of TOML+env).
	keyStore := config.NewKeyStore(paths)
	var encryptor *config.Encryptor
	if encKey, err := keyStore.EnsureEncryptionKey(); err != nil {
		logger.Warn("failed to ensure encryption key, trying env fallback", zap.Error(err))
		encryptor, err = config.NewEncryptorFromEnv(cfg.Security.ConfigKeyEnv)
		if err != nil {
			logger.Fatal("failed to create config encryptor", zap.Error(err))
		}
	} else if encKey != nil {
		encryptor, err = config.NewEncryptor(encKey)
		if err != nil {
			logger.Fatal("failed to create config encryptor from keystore", zap.Error(err))
		}
	}
	if encryptor != nil {
		logger.Info("config encryption enabled")
	}
	cfgStore := config.NewStore(cfg, koanfInstance, store, encryptor, logger)
	if err := cfgStore.LoadOverrides(ctx); err != nil {
		logger.Fatal("failed to load config overrides", zap.Error(err))
	}

	// Credential store: unified secret management.
	credRepo := credential.NewStorageAdapter(store)
	var credCrypto credential.CryptoProvider
	if encryptor != nil {
		credCrypto = encryptor
	}
	credStore := credential.NewStore(credRepo, credCrypto, logger)
	if loadErr := credStore.LoadAll(ctx); loadErr != nil {
		logger.Fatal("failed to load credentials", zap.Error(loadErr))
	}
	// Register env → credential name mappings for priority chain resolution.
	credStore.RegisterEnvMapping("claude.api_key", "ANTHROPIC_API_KEY")
	credStore.RegisterEnvMapping("openai.api_key", "OPENAI_API_KEY")
	credStore.RegisterEnvMapping("deepseek.api_key", "DEEPSEEK_API_KEY")
	credStore.RegisterEnvMapping("telegram.token", "TELEGRAM_TOKEN")
	credStore.RegisterEnvMapping("skills.todoist.api_token", "TODOIST_API_TOKEN")
	credStore.RegisterEnvMapping("skills.web.api_key", "BRAVE_API_KEY")
	credStore.RegisterEnvMapping("skills.websearch.brave_api_key", "BRAVE_API_KEY") // legacy credential name
	credStore.RegisterEnvMapping("skills.web.kagi_api_key", "KAGI_API_KEY")
	// Wire credential store ↔ config store delegation.
	cfgStore.SetCredentialProvider(credStore)
	credStore.SetConfigFallback(cfgStore)

	// Check wizard completion state and determine validation mode.
	// DB overrides may contain LLM keys from a previous wizard run.
	setupMode := false
	wizardCompleted := false
	if val, ok := cfgStore.Get("_system.wizard_completed"); ok && val == "true" {
		wizardCompleted = true
	}

	// Early SetSecretKeys with core schema secrets so GetEffective() can resolve
	// credentials stored in the credential store (not just config_overrides).
	// Full SetSecretKeys (including skill secrets) happens later after skills register.
	cfgStore.SetSecretKeys(config.SchemaSecretKeys())

	// Inject DB-stored values into cfg struct so Validate() and provider creation see them.
	// Without config.toml, cfg fields are empty defaults. DB overrides / credential store
	// may have the real values from a previous wizard run or dashboard configuration.
	overrideKeys := []struct {
		key string
		dst *string
	}{
		{"claude.api_key", &cfg.Claude.APIKey},
		{"claude.model", &cfg.Claude.Model},
		{"openai.api_key", &cfg.OpenAI.APIKey},
		{"openai.model", &cfg.OpenAI.Model},
		{"deepseek.api_key", &cfg.DeepSeek.APIKey},
		{"deepseek.model", &cfg.DeepSeek.Model},
		{"ollama.url", &cfg.Ollama.URL},
		{"ollama.model", &cfg.Ollama.Model},
		{"telegram.token", &cfg.Telegram.Token},
	}
	for _, o := range overrideKeys {
		if *o.dst == "" {
			if v, ok := cfgStore.GetEffective(o.key); ok && v != "" {
				*o.dst = v
			}
		}
	}

	// Re-apply DB overrides for non-hot-reloaded, app-level keys so dashboard-saved
	// values take effect on this start. NOTE: deployment-owned infrastructure keys
	// (server.address, proxy.url) are deliberately NOT re-applied from the DB — in a
	// container the listen address/port and proxy belong to the deployment
	// (containerPort, probes, env). A stale dashboard override must never move the
	// server off the port the readiness/liveness probes expect.
	if v, ok := cfgStore.GetEffective("skills.selfimprove.enabled"); ok {
		cfg.Skills.SelfImprove.Enabled = strings.EqualFold(v, "true")
	}
	if v, ok := cfgStore.GetEffective("skills.selfimprove.complexity_threshold"); ok {
		if n, convErr := strconv.Atoi(v); convErr == nil {
			cfg.Skills.SelfImprove.ComplexityThreshold = n
		}
	}
	if v, ok := cfgStore.GetEffective("skills.selfimprove.propose_skills"); ok {
		cfg.Skills.SelfImprove.ProposeSkills = strings.EqualFold(v, "true")
	}
	// cost.enabled is read once at startup (cost tracker is created below), so a
	// dashboard override must be re-applied here to take effect on restart.
	if v, ok := cfgStore.GetEffective("cost.enabled"); ok {
		cfg.Cost.Enabled = strings.EqualFold(v, "true")
	}
	// Embedding/hybrid-search config is read once at startup (provider + vector
	// weight); re-apply dashboard overrides so toggling them takes effect on restart.
	if v, ok := cfgStore.GetEffective("embedding.provider"); ok {
		cfg.Embedding.Provider = v
	}
	if v, ok := cfgStore.GetEffective("skills.memory.vector_weight"); ok {
		if f, convErr := strconv.ParseFloat(v, 64); convErr == nil {
			cfg.Skills.Memory.VectorWeight = f
		}
	}

	if telegramErr := config.ApplyTelegramDayOverrides(&cfg.Telegram, cfgStore.GetEffective); telegramErr != nil {
		logger.Fatal("invalid Telegram feature configuration", zap.Error(telegramErr))
	}

	// Mobile flags are restart-only and never reuse dashboard auth readiness.
	// A build gate stays closed until its server acceptance record is complete.
	if stepErr1 := mobile.ApplyOverrides(&cfg.Mobile, cfgStore.GetEffective); stepErr1 != nil {
		logger.Fatal("invalid mobile configuration", zap.Error(stepErr1))
	}
	if stepErr2 := mobile.ValidateStartup(cfg.Mobile, mobile.BuildReadiness()); stepErr2 != nil {
		logger.Fatal("mobile backend is not ready", zap.Error(stepErr2))
	}

	// HTTP clients (proxy support).
	transport := buildTransport(cfg.Proxy.URL, logger)
	httpClient := &http.Client{Transport: transport, Timeout: 30 * time.Second}
	// LLM HTTP client has no timeout — cancellation is managed by context deadlines
	// in HandleMessage. This avoids premature kills during extended thinking or
	// large context requests.
	llmHTTPClient := &http.Client{Transport: transport}
	tgHTTPClient := &http.Client{Transport: transport} // no timeout for long polling

	// Shared attempt accounting also covers manual checks during setup.
	bus := eventbus.New(logger)
	costEstimator := cost.New(cfg.Cost)
	eventbus.RegisterUsageSubscriber(bus, store, costEstimator, logger)
	observeModelAttempt := modelAttemptObserver(bus, costEstimator)
	var routingProvider *llm.RoutingProvider
	var modelCipher modelruntime.Cipher
	if encryptor != nil {
		modelCipher = encryptor
	}
	modelManager, modelErr := modelruntime.New(store, modelCipher, modelClientFactory(llmHTTPClient, logger, observeModelAttempt), modelAuthorization(store))
	if modelErr != nil {
		logger.Fatal("model configuration could not be loaded", zap.Error(modelErr))
	}
	applyModelEnvironmentKeys(cfg)
	legacySettings := legacyModelSettings(cfg)
	legacyClassifierActive := cfg.Routing.ClassificationEnabled && cfg.Ollama.URL != "" && cfg.Ollama.Model != ""
	if encryptor != nil {
		owners := map[string]bool{}
		for _, provider := range []string{"claude", "openai", "deepseek", "zai"} {
			owners[provider] = modelEnvironmentKey(provider) != ""
		}
		if ownershipErr := modelManager.SyncEnvironmentOwnership(ctx, owners); ownershipErr != nil {
			logger.Fatal("model environment ownership could not be synchronized", zap.Error(ownershipErr))
		}
		seeds := legacyModelConnections(cfg)
		view := modelManager.Snapshot()
		if view.Settings.Policy.Everyday != "" || view.Stage != nil {
			filtered := seeds[:0]
			for _, seed := range seeds {
				keep := true
				for _, existing := range view.Connections {
					if existing.Provider == seed.Provider && seed.Source != "environment" {
						keep = false
					}
				}
				if keep {
					filtered = append(filtered, seed)
				}
			}
			seeds = filtered
		}
		if seedErr := modelManager.SeedConnections(ctx, seeds); seedErr != nil {
			logger.Fatal("model connections could not be initialized", zap.Error(seedErr))
		}
	}
	if encryptor != nil {
		view := modelManager.Snapshot()
		if legacySettings != nil && view.Settings.Policy.Everyday == "" && view.Stage == nil {
			mode, _ := cfgStore.GetEffective("claude.thinking")
			changedLegacy := changedLegacyModelProviders(cfg, mode)
			if seedErr := modelManager.SeedLegacyProfiles(ctx, *legacySettings, changedLegacy...); seedErr != nil {
				logger.Warn("legacy routing migration draft is unavailable", zap.Error(seedErr))
			}
		}
		if frozen, ok := modelManager.LegacySettings(); ok {
			legacySettings = &frozen
		}
		if view.Stage != nil && view.Settings.Policy.Everyday == "" {
			for provider, target := range map[string]*config.DeepSeekConfig{"deepseek": &cfg.DeepSeek, "zai": &cfg.ZAI} {
				if connection, connectionErr := modelManager.LegacyConnection(provider); connectionErr == nil {
					target.APIKey = connection.APIKey
					target.BaseURL = connection.Endpoint
				}
			}
			if connection, connectionErr := modelManager.LegacyConnection("claude"); connectionErr == nil {
				cfg.Claude.APIKey = connection.APIKey
				cfg.Claude.BaseURL = connection.Endpoint
			}
			if connection, connectionErr := modelManager.LegacyConnection("openai"); connectionErr == nil {
				cfg.OpenAI.APIKey = connection.APIKey
				cfg.OpenAI.BaseURL = connection.Endpoint
			}
			if connection, connectionErr := modelManager.LegacyConnection("ollama"); connectionErr == nil {
				cfg.Ollama.URL = connection.Endpoint
			}
			if legacySettings != nil {
				for _, profile := range legacySettings.Profiles {
					switch profile.ID {
					case "legacy-claude":
						cfg.Claude.Model = profile.Model
						cfg.Claude.MaxTokens = profile.MaxOutputTokens
					case "legacy-openai":
						cfg.OpenAI.Model = profile.Model
						cfg.OpenAI.MaxTokens = profile.MaxOutputTokens
					case "legacy-deepseek":
						cfg.DeepSeek.Model = profile.Model
						cfg.DeepSeek.MaxTokens = profile.MaxOutputTokens
					case "legacy-ollama":
						cfg.Ollama.Model = profile.Model
					}
				}
			}
		}
	}
	defer closeModelRuntime(modelManager, logger)
	modelPolicyReady := modelManager.Snapshot().Settings.Policy.Everyday != ""
	if modelPolicyReady || modelManager.Snapshot().Stage != nil {
		cfgStore.SetModelPolicyManaged()
	}

	validateMode := config.ValidateConsole
	if serverMode {
		cfg.Server.Enabled = true
		validateMode = config.ValidateServer
	}

	// In server mode, allow setup mode if wizard not completed and no LLM configured.
	if serverMode && !wizardCompleted && !cfg.HasAnyLLMProvider() && !modelPolicyReady {
		validateMode = config.ValidateSetup
		setupMode = true
		logger.Info("starting in setup mode — web wizard required")
	}

	diagnosticService, diagnosticErr := bootstrapDiagnostics(ctx, cfg, cfgStore, store, encryptor)
	if diagnosticErr != nil {
		logger.Fatal("diagnostics configuration rejected", zap.Error(diagnosticErr))
	}
	defer closeDiagnostics(diagnosticService, logger)

	if validationErr := cfg.ValidateWithModels(validateMode, modelPolicyReady); validationErr != nil {
		if !cfg.HasAnyLLMProvider() && consoleMode {
			fmt.Println("No LLM provider configured. Run 'iulita init' to set up.")
			os.Exit(1)
		}
		log.Fatalf("invalid config: %v", validationErr)
	}

	// Auth service — always created so dashboard login works (including setup mode).
	{
		tokenExpiry := 24 * time.Hour
		refreshExpiry := 7 * 24 * time.Hour
		if cfg.Auth.TokenExpiry != "" {
			if d, err := time.ParseDuration(cfg.Auth.TokenExpiry); err == nil {
				tokenExpiry = d
			}
		}
		if cfg.Auth.RefreshExpiry != "" {
			if d, err := time.ParseDuration(cfg.Auth.RefreshExpiry); err == nil {
				refreshExpiry = d
			}
		}
		authService = auth.NewService(store, cfg.Auth.JWTSecret, tokenExpiry, refreshExpiry)
		logger.Info("auth service ready")
	}

	// Setup mode: start only the dashboard server for the web wizard.
	// No LLM providers, channels, skills, or scheduler — just auth + config + dashboard.
	if setupMode {
		staticFS, err := ui.DistFS()
		if err != nil {
			logger.Fatal("failed to load dashboard UI", zap.Error(err))
		}

		address := cfg.Server.Address
		if address == "" {
			address = ":8080"
		}

		dashSrv := dashboard.New(dashboard.Config{
			Diagnostics:       diagnosticService,
			DiagnosticMetrics: diagnosticMetrics(cfg, diagnosticService),
			Address:           address,
			Store:             store,
			StaticFS:          staticFS,
			Logger:            logger,
			ConfigStore:       cfgStore,
			AuthService:       authService,
			SetupMode:         true,
			ModelManager:      modelManager, ModelHTTPClient: llmHTTPClient, LegacyModelSettings: legacySettings, LegacyClassifierActive: legacyClassifierActive,
		})

		logger.Info("starting in setup mode — complete the wizard at the dashboard",
			zap.String("address", address),
		)
		go func() {
			if err := dashSrv.Start(ctx); err != nil && ctx.Err() == nil {
				logger.Error("dashboard server error", zap.Error(err))
			}
		}()

		<-ctx.Done()
		logger.Info("shutdown signal received")
		closeModelRuntime(modelManager, logger)
		bus.Shutdown()
		closeDiagnostics(diagnosticService, logger)
		if err := store.Close(); err != nil {
			logger.Error("failed to close storage", zap.Error(err))
		}
		logger.Info("iulita stopped (setup mode)")
		return
	}

	// Bootstrap config-sourced Telegram channel instance from config.toml.
	if cfg.Telegram.Token != "" {
		if err := bootstrapConfigChannelInstance(ctx, store, "tg-config", domain.ChannelTypeTelegram, "Telegram (config.toml)", true, logger); err != nil {
			logger.Error("failed to bootstrap config channel instance", zap.Error(err))
		}
	}

	// Bootstrap Web Chat stub (always present, disabled by default).
	if err := bootstrapConfigChannelInstance(ctx, store, "webchat", domain.ChannelTypeWeb, "Web Chat", false, logger); err != nil {
		logger.Error("failed to bootstrap web chat channel instance", zap.Error(err))
	}

	// Bootstrap Console channel in console mode (default).
	// In server mode, explicitly disable it so a leftover DB entry doesn't start the TUI.
	if consoleMode {
		if err := bootstrapConfigChannelInstance(ctx, store, "console", domain.ChannelTypeConsole, "Console", true, logger); err != nil {
			logger.Error("failed to bootstrap console channel instance", zap.Error(err))
		}
	} else {
		disableChannelInstance(ctx, store, "console", logger)
	}

	// User resolver for mapping channel identities to iulita users.
	userResolver := channel.NewDBUserResolver(store, cfg.Auth.AllowRegister, logger)

	// Embedding provider for hybrid search.
	var embedder llm.EmbeddingProvider
	if cfg.Embedding.Provider != "" {
		if err := store.CreateVectorTables(ctx); err != nil {
			logger.Error("failed to create vector tables", zap.Error(err))
		}

		switch strings.ToLower(cfg.Embedding.Provider) {
		case "onnx":
			modelDir := cfg.Embedding.ModelDir
			if modelDir == "" {
				modelDir = "data/models"
			}
			onnxProvider, err := onnx.New(modelDir, cfg.Embedding.Model, logger)
			if err != nil {
				logger.Error("failed to create ONNX embedding provider", zap.Error(err))
			} else {
				embedder = onnxProvider
				logger.Info("ONNX embedding provider ready",
					zap.String("model_dir", modelDir),
					zap.Int("dimensions", onnxProvider.Dimensions()),
				)
			}
		default:
			logger.Warn("unknown embedding provider", zap.String("provider", cfg.Embedding.Provider))
		}

		// Wrap embedder with caching layer if enabled.
		if embedder != nil && cfg.Cache.EmbeddingEnabled {
			embeddingCache := llm.NewStorageEmbeddingCacheAdapter(store)
			maxItems := cfg.Cache.EmbeddingMaxItems
			if maxItems <= 0 {
				maxItems = 10000
			}
			embedder = llm.NewCachedEmbeddingProvider(embedder, embeddingCache, maxItems)
			logger.Info("embedding cache enabled", zap.Int("max_items", maxItems))
		}
	}

	if cfg.Skills.Memory.HalfLifeDays > 0 {
		store.SetHalfLifeDays(cfg.Skills.Memory.HalfLifeDays)
	}
	if cfg.Skills.Memory.MMRLambda > 0 {
		store.SetMMRLambda(cfg.Skills.Memory.MMRLambda)
	}
	logger.Info("storage ready", zap.String("path", cfg.Storage.Path))

	bindLegacy := func(provider, model string, inner llm.Provider) llm.Provider {
		observed := llm.NewObservingProvider(inner, llm.AttemptMetadata{Provider: provider, RequestedModel: model}, observeModelAttempt)
		if encryptor == nil {
			return observed
		}
		guarded, bindingErr := modelManager.BindLegacy(provider, observed)
		if bindingErr != nil {
			logger.Fatal("legacy model admission unavailable", zap.Error(bindingErr))
		}
		return guarded
	}

	// LLM provider chain — build from configured providers.
	var rawProvider *claude.Provider // may be nil if Claude not configured
	var llmProvider llm.Provider
	// Track the actual primary provider/model for usage-tracking fallback labeling.
	var primaryModel, primaryProvider string

	if cfg.Claude.APIKey != "" && !modelPolicyReady {
		rawProvider = claude.New(cfg.Claude.APIKey, cfg.Claude.Model, cfg.Claude.MaxTokens, cfg.Claude.BaseURL, llmHTTPClient)
		llmProvider = llm.NewRetryProvider(bindLegacy("claude", cfg.Claude.Model, rawProvider), llm.DefaultRetryConfig())
		primaryModel, primaryProvider = cfg.Claude.Model, "claude"
		logger.Info("claude provider ready", zap.String("model", cfg.Claude.Model))
	}

	var openaiProvider llm.Provider
	if cfg.OpenAI.APIKey != "" && cfg.OpenAI.Model != "" && !modelPolicyReady {
		openaiMaxTokens := cfg.OpenAI.MaxTokens
		if openaiMaxTokens <= 0 {
			openaiMaxTokens = 4096
		}
		openaiProvider = bindLegacy("openai", cfg.OpenAI.Model, openaillm.New(cfg.OpenAI.APIKey, cfg.OpenAI.Model, openaiMaxTokens, cfg.OpenAI.BaseURL, httpClient))
		if llmProvider == nil {
			// OpenAI is primary provider.
			llmProvider = llm.NewRetryProvider(openaiProvider, llm.DefaultRetryConfig())
			primaryModel, primaryProvider = cfg.OpenAI.Model, "openai"
			logger.Info("openai primary provider configured", zap.String("model", cfg.OpenAI.Model))
		} else if cfg.OpenAI.Fallback {
			llmProvider = llm.NewFallbackProvider(llmProvider, openaiProvider)
			logger.Info("openai fallback provider configured", zap.String("model", cfg.OpenAI.Model))
		} else {
			logger.Info("openai provider available", zap.String("model", cfg.OpenAI.Model))
		}
	}

	// DeepSeek (OpenAI-compatible) provider. Built before the response-cache wrap
	// so a DeepSeek primary is cache-wrapped consistently. deepseekIsPrimary is
	// captured here (pre-cache-wrap) because after wrapping, identity comparison
	// against the cache provider would no longer hold.
	var deepseekProvider llm.Provider
	var rawDeepSeek *deepseekllm.Provider // concrete type for hot-reload; nil if not configured
	deepseekIsPrimary := false
	if cfg.DeepSeek.APIKey != "" && cfg.DeepSeek.Model != "" && !modelPolicyReady {
		dsMaxTokens := cfg.DeepSeek.MaxTokens
		if dsMaxTokens <= 0 {
			dsMaxTokens = 8192
		}
		// Use llmHTTPClient (no client-level timeout) so long streaming/reasoning
		// responses aren't cut off; cancellation is context-driven.
		rawDeepSeek = deepseekllm.New(cfg.DeepSeek.APIKey, cfg.DeepSeek.Model, dsMaxTokens, cfg.DeepSeek.BaseURL, llmHTTPClient, logger)
		deepseekProvider = llm.NewRetryProvider(bindLegacy("deepseek", cfg.DeepSeek.Model, rawDeepSeek), llm.DefaultRetryConfig())
		switch {
		case llmProvider == nil:
			llmProvider = deepseekProvider
			deepseekIsPrimary = true
			primaryModel, primaryProvider = cfg.DeepSeek.Model, "deepseek"
			logger.Info("deepseek primary provider configured", zap.String("model", cfg.DeepSeek.Model))
		case cfg.DeepSeek.Fallback:
			// FallbackProvider implements only Complete, so wiring DeepSeek as a
			// fallback disables streaming for the whole session (documented tradeoff).
			llmProvider = llm.NewFallbackProvider(llmProvider, deepseekProvider)
			logger.Warn("deepseek fallback configured — streaming degraded for ALL responses this session (FallbackProvider has no CompleteStream)", zap.String("model", cfg.DeepSeek.Model))
		default:
			logger.Info("deepseek provider available", zap.String("model", cfg.DeepSeek.Model))
		}
	}

	// Wrap with response caching if enabled.
	if cfg.Cache.ResponseEnabled && llmProvider != nil {
		responseCache := llm.NewStorageResponseCacheAdapter(store)
		ttl := 60 * time.Minute
		if cfg.Cache.ResponseTTL != "" {
			if d, err := time.ParseDuration(cfg.Cache.ResponseTTL); err == nil {
				ttl = d
			}
		}
		maxItems := cfg.Cache.ResponseMaxItems
		if maxItems <= 0 {
			maxItems = 1000
		}
		llmProvider = llm.NewCachingProvider(llmProvider, responseCache, ttl, maxItems)
		logger.Info("LLM response cache enabled", zap.Duration("ttl", ttl), zap.Int("max_items", maxItems))
	}

	// Build Ollama provider (used for routing, delegation, classification, or as primary).
	var ollamaProvider llm.Provider
	if cfg.Ollama.URL != "" && cfg.Ollama.Model != "" && !modelPolicyReady {
		raw := ollama.New(cfg.Ollama.URL, cfg.Ollama.Model, httpClient)
		ollamaProvider = bindLegacy("ollama", cfg.Ollama.Model, llm.NewXMLToolProvider(raw)) // enable tool calling via XML injection
		if llmProvider == nil {
			// Ollama is primary provider.
			llmProvider = ollamaProvider
			primaryModel, primaryProvider = cfg.Ollama.Model, "ollama"
			logger.Info("ollama primary provider configured (XML tool enabled)", zap.String("model", cfg.Ollama.Model))
		} else {
			logger.Info("ollama provider ready (XML tool enabled)", zap.String("model", cfg.Ollama.Model))
		}
	}

	// Auto-register Claude Haiku as a cheap/fast routing target when Claude is configured.
	var claudeHaikuProvider llm.Provider
	if rawProvider != nil {
		haikuModel := "claude-haiku-4-5-20251001"
		// Don't create a haiku instance if the primary model is already haiku.
		if cfg.Claude.Model != haikuModel && cfg.Claude.Model != "claude-haiku-4-5" {
			haikuRaw := claude.New(cfg.Claude.APIKey, haikuModel, cfg.Claude.MaxTokens, cfg.Claude.BaseURL, llmHTTPClient)
			claudeHaikuProvider = llm.NewRetryProvider(bindLegacy("claude", haikuModel, haikuRaw), llm.DefaultRetryConfig())
			logger.Info("claude-haiku provider ready (auto-registered)", zap.String("model", haikuModel))
		}
	}

	// Model routing with hint-based provider selection.
	// Enable routing automatically when claude-haiku or other secondary providers are available,
	// even without explicit routing.enabled in config.
	// Activate routing when there are genuinely distinct providers to route between.
	hasSecondaryProviders := claudeHaikuProvider != nil ||
		(openaiProvider != nil && llmProvider != openaiProvider) ||
		(deepseekProvider != nil && !deepseekIsPrimary) ||
		(ollamaProvider != nil && llmProvider != ollamaProvider)
	// Hoisted so the runtime config-reload handler can hot-swap the default
	// provider (routing.default_provider) without a restart.
	var providerMap map[string]llm.Provider
	if cfg.Routing.DefaultProvider != "" && !cfg.Routing.Enabled && !hasSecondaryProviders {
		logger.Warn("routing.default_provider is set but routing is inactive (only one provider); setting has no effect until a second provider is configured",
			zap.String("requested", cfg.Routing.DefaultProvider))
	}
	if cfg.Routing.Enabled || hasSecondaryProviders || modelPolicyReady {
		routes := make(map[string]llm.Provider)
		providerMap = make(map[string]llm.Provider)
		// Only label "claude" when Claude is actually the configured provider —
		// llmProvider may be a different build-order primary.
		if cfg.Claude.APIKey != "" {
			providerMap["claude"] = llmProvider
		}
		if claudeHaikuProvider != nil {
			// Selectable as a light-task provider; the "light" route is wired
			// below from cfg.Routing.LightProvider, not hardcoded here.
			providerMap["claude-haiku"] = claudeHaikuProvider
		}
		if openaiProvider != nil {
			providerMap["openai"] = openaiProvider
			routes["openai"] = openaiProvider
		}
		if deepseekProvider != nil {
			providerMap["deepseek"] = deepseekProvider
			routes["deepseek"] = deepseekProvider
		}
		if deepseekIsPrimary {
			// Alias hint:deepseek to the actual (possibly cache-wrapped) primary.
			providerMap["deepseek"] = llmProvider
			routes["deepseek"] = llmProvider
		}
		if ollamaProvider != nil {
			providerMap["ollama"] = ollamaProvider
			routes["ollama"] = ollamaProvider
		}
		for _, route := range cfg.Routing.Routes {
			if p, ok := providerMap[route.Provider]; ok {
				routes[route.Hint] = p
			}
		}
		// Wire the semantic "light" route (RouteHintCheap) to the configured
		// light-task provider. Defaults to "claude-haiku" to preserve prior
		// behavior; when disabled or the provider is missing, light tasks fall
		// through to the default provider.
		name, lightProv, set := resolveLightRoute(cfg.Routing.LightEnabled, cfg.Routing.LightProvider, providerMap)
		switch {
		case !cfg.Routing.LightEnabled:
			logger.Info("light-task routing disabled; cheap tasks use the default provider")
		case set:
			routes[llm.RouteHintCheap] = lightProv
			logger.Info("light-task provider configured", zap.String("provider", name))
		default:
			logger.Warn("routing.light_provider not available; light tasks use the default provider",
				zap.String("requested", name))
		}
		// Route image-bearing turns to a vision-capable provider so attachments
		// aren't dropped when the default provider (e.g. DeepSeek) lacks vision.
		if vname, vprov := pickVisionProvider(providerMap); vprov != nil {
			routes[llm.RouteHintVision] = vprov
			logger.Info("vision provider configured", zap.String("provider", vname))
		} else {
			logger.Warn("no vision-capable provider registered; image messages will be dropped by the default provider")
		}
		// Honor routing.default_provider so the dashboard/config can switch the
		// default LLM (e.g. claude -> deepseek) without removing the other's key.
		// Falls back to the build-order primary when unset/unknown.
		routingDefault := llmProvider
		if cfg.Routing.DefaultProvider != "" {
			if p, ok := providerMap[cfg.Routing.DefaultProvider]; ok {
				routingDefault = p
				logger.Info("routing default provider selected", zap.String("provider", cfg.Routing.DefaultProvider))
			} else {
				logger.Warn("routing.default_provider not available; using build-order primary",
					zap.String("requested", cfg.Routing.DefaultProvider))
			}
		}
		routingProvider = llm.NewRoutingProvider(routingDefault, routes)

		// Optionally wrap with query classification. The classifier holds the
		// *RoutingProvider pointer, so SetDefault hot-swaps propagate through it.
		if cfg.Routing.ClassificationEnabled && ollamaProvider != nil {
			classifier := ollamaProvider
			if p, ok := providerMap[cfg.Routing.ClassificationProvider]; ok {
				classifier = p
			}
			llmProvider = llm.NewClassifyingProvider(classifier, routingProvider)
			logger.Info("query classification enabled", zap.String("classifier", cfg.Routing.ClassificationProvider))
		} else {
			llmProvider = routingProvider
		}
		logger.Info("model routing enabled", zap.Int("routes", len(routes)))
	}

	// The same router receives immutable model-policy revisions from the dashboard.
	if routingProvider == nil {
		routingProvider = llm.NewRoutingProvider(llmProvider, nil)
		llmProvider = routingProvider
	}
	if publicationErr := modelManager.SetPublisher(func(snapshot *llm.ProfileSnapshot) error {
		if snapshotErr := routingProvider.SetProfileSnapshot(snapshot); snapshotErr != nil {
			return snapshotErr
		}
		cfgStore.SetModelPolicyManaged()
		return nil
	}); publicationErr != nil {
		logger.Error("model policy unavailable; use Models settings to restore routing", zap.Error(publicationErr))
	}

	if _, ok := llmProvider.(*llm.ClassifyingProvider); !ok {
		llmProvider = llm.NewClassifyingProvider(nil, routingProvider)
	}

	// Cost tracker.
	var costTracker *cost.Tracker
	if cfg.Cost.Enabled {
		costTracker = costEstimator
		logger.Info("cost tracking enabled", zap.Float64("daily_limit_usd", cfg.Cost.DailyLimitUSD))
		// Surface silent $0 billing when a configured DeepSeek model has no price
		// entry. Check both the configured map AND the compiled-in defaults that
		// cost.New() merges in (cfg.Cost.Prices is nil on db-managed installs).
		if cfg.DeepSeek.Model != "" {
			_, inCustom := cfg.Cost.Prices[cfg.DeepSeek.Model]
			_, inDefault := config.DefaultModelPrices()[cfg.DeepSeek.Model]
			if !inCustom && !inDefault {
				logger.Warn("deepseek model has no cost price entry — its usage will be tracked as $0",
					zap.String("model", cfg.DeepSeek.Model))
			}
		}
	}

	// Global action rate limiter.
	var actionLimiter *ratelimit.ActionLimiter
	if cfg.Routing.MaxActionsPerHour > 0 {
		actionLimiter = ratelimit.NewActionLimiter(cfg.Routing.MaxActionsPerHour, time.Hour)
		logger.Info("action rate limiter enabled", zap.Int("max_per_hour", cfg.Routing.MaxActionsPerHour))
	}

	// Skills
	registry := skill.NewRegistry()
	diagnoseTool := diagnoseskill.New(diagnosticService)
	registry.Register(diagnoseTool)
	registry.Register(askuser.New())

	caps := []string{"memory", "web"}
	registry.SetCapabilities(caps)
	registry.Register(datetime.New())

	// Exchange rate skill (no auth needed, free API).
	exchangeManifest, err := exchange.LoadManifest()
	if err != nil {
		logger.Warn("failed to load exchange manifest", zap.Error(err))
	}
	registry.RegisterWithManifest(exchange.New(httpClient), exchangeManifest)

	// Geolocation skill (no auth needed for primary path, free APIs). The safe
	// (SSRF-guarded) client also covers the Nominatim forward-geocode action.
	geoManifest, err := geolocation.LoadManifest()
	if err != nil {
		logger.Warn("failed to load geolocation manifest", zap.Error(err))
	}
	geoSkill := geolocation.New(web.NewSafeHTTPClient(30*time.Second, httpClient))
	geoSkill.SetReloader(cfgStore)
	geoSkill.SetLogger(logger)
	registry.RegisterWithManifest(geoSkill, geoManifest)

	// Weather skill (uses geolocation via registry for auto-detect, free APIs).
	weatherManifest, err := weather.LoadManifest()
	if err != nil {
		logger.Warn("failed to load weather manifest", zap.Error(err))
	}
	weatherSkill := weather.New(store, registry, httpClient)
	registry.RegisterWithManifest(weatherSkill, weatherManifest)

	registry.Register(reminders.New(store))
	registry.Register(directives.New(store))

	// Self-scheduling: users create their own recurring agent jobs from chat.
	if scheduleManifest, smErr := scheduleskill.LoadManifest(); smErr != nil {
		logger.Warn("failed to load schedule manifest", zap.Error(smErr))
		registry.Register(scheduleskill.New(store))
	} else {
		registry.RegisterWithManifest(scheduleskill.New(store), scheduleManifest)
	}

	// Locale switching skill (with force triggers for reliable tool invocation).
	localeManifest, err := localeskill.LoadManifest()
	if err != nil {
		logger.Warn("failed to load locale manifest", zap.Error(err))
	}
	registry.RegisterWithManifest(localeskill.New(store), localeManifest)

	// Memory skills — register with manifest for system prompt.
	memManifest, err := memory.LoadManifest()
	if err != nil {
		logger.Warn("failed to load memory manifest", zap.Error(err))
	}
	// Override system prompt from config if provided.
	if cfg.Skills.Memory.SystemPrompt != "" && memManifest != nil {
		memManifest.SystemPrompt = cfg.Skills.Memory.SystemPrompt
	}
	registry.RegisterWithManifest(memory.NewRemember(store), memManifest)
	registry.RegisterInGroup(memory.NewRecall(store), "memory")
	registry.RegisterInGroup(memory.NewForget(store), "memory")
	registry.RegisterInGroup(sessionsearch.New(store), "memory")

	// Insight skills — register with manifest.
	insightManifest, err := insightskill.LoadManifest()
	if err != nil {
		logger.Warn("failed to load insights manifest", zap.Error(err))
	}
	if cfg.Skills.Insights.SystemPrompt != "" && insightManifest != nil {
		insightManifest.SystemPrompt = cfg.Skills.Insights.SystemPrompt
	}
	registry.RegisterWithManifest(insightskill.NewList(store), insightManifest)
	registry.RegisterInGroup(insightskill.NewDismiss(store), "insights")
	registry.RegisterInGroup(insightskill.NewPromote(store), "insights")

	// Web skills — always register (capability-gated).
	webManifest, err := websearch.LoadManifest()
	if err != nil {
		logger.Warn("failed to load websearch manifest", zap.Error(err))
	}
	if cfg.Skills.Web.SystemPrompt != "" && webManifest != nil {
		webManifest.SystemPrompt = cfg.Skills.Web.SystemPrompt
	}
	braveClient := web.NewBraveClient(cfg.Skills.Web.APIKey, httpClient)
	ddgClient := web.NewDDGClient(httpClient)
	kagiClient := web.NewKagiClient(cfg.Skills.Web.KagiAPIKey, httpClient)
	exaClient := web.NewExaClient(httpClient)
	searcher := web.NewFallbackSearcher(braveClient, ddgClient, kagiClient, exaClient).WithLogger(logger)
	webSearchSkill := websearch.New(searcher, braveClient)
	registry.RegisterWithManifest(webSearchSkill, webManifest)
	registry.RegisterInGroup(webfetch.New(web.NewSafeHTTPClient(15*time.Second, httpClient)), "websearch")

	// Prometheus metrics are created once here when enabled: the HTTP engine
	// takes an early bounded-hooks adapter, the event-bus subscribers attach
	// later on the same instance.
	var promMetrics *metrics.Metrics
	if cfg.Metrics.Enabled {
		promMetrics = metrics.New()
	}

	// http_request: strict HTTP engine. Proxy-only — the same deployment-owned
	// [proxy].url the main transport uses; no env/direct fallback ever. When
	// the proxy is missing/invalid the tool stays unregistered (the rest of
	// Iulita keeps running), and when the feature flag is off it is disabled.
	var httpArtifactStore *httpartifact.Store
	var httpEngineRef *httpfetch.Engine
	httpToolRegistered := false
	{
		hcfg := cfg.Skills.HTTP
		limits := httpfetch.DefaultLimits()
		if hcfg.MaxDownloadBytes > 0 {
			limits.MaxDownloadBytes = clampInt64Http(hcfg.MaxDownloadBytes, limits.MaxDownloadBytes)
		}
		if hcfg.ConsentThresholdBytes > 0 {
			// Operator may lower the consent threshold, never raise it.
			limits.ConsentThresholdBytes = clampInt64Http(hcfg.ConsentThresholdBytes, limits.ConsentThresholdCeiling)
		}
		if hcfg.MaxUploadBytes > 0 {
			limits.MaxUploadBytes = clampInt64Http(hcfg.MaxUploadBytes, 1<<30)
		}
		if hcfg.InlineMaxBytes > 0 {
			limits.InlineMaxBytes = clampInt64Http(hcfg.InlineMaxBytes, limits.ConsentThresholdBytes)
		}
		if hcfg.MaxChainSteps > 0 {
			limits.MaxChainSteps = min(hcfg.MaxChainSteps, 10)
		}
		if hcfg.MaxRedirects > 0 {
			limits.MaxRedirects = min(hcfg.MaxRedirects, 5)
		}
		if d, perr := time.ParseDuration(hcfg.RequestTimeout); perr == nil && d > 0 {
			limits.RequestTimeout = d
		}
		if d, perr := time.ParseDuration(hcfg.ChainBudget); perr == nil && d > 0 {
			limits.ChainBudget = d
		}
		if d, perr := time.ParseDuration(hcfg.WallTimeout); perr == nil && d > 0 {
			limits.WallTimeout = d
		}
		// Artifact store for downloads: constructed when downloads are
		// enabled AND dashboard authentication or native chat delivery exists (delivery is
		// owner-scoped by definition). Without it the engine refuses
		// download mode before the network — no unverifiable "downloaded"
		// claims.
		var httpArtifacts httpfetch.ArtifactStore
		if hcfg.Enabled && hcfg.DownloadsEnabled && (authService != nil || cfg.Mobile.ChatEnabled) {
			ttl := 24 * time.Hour
			if d, perr := time.ParseDuration(hcfg.ArtifactTTL); perr == nil && d > 0 {
				ttl = d
			}
			artStore, aerr := httpartifact.NewStore(hcfg.ArtifactDir, store, httpartifact.Limits{
				TTL:         ttl,
				QuotaGlobal: hcfg.QuotaGlobalBytes,
				QuotaUser:   hcfg.QuotaUserBytes,
				DiskReserve: 1_000_000_000,
			}, logger)
			if aerr != nil {
				logger.Warn("http artifact store unavailable; downloads disabled", zap.Error(aerr))
			} else {
				artStore.StartSweeper(ctx, 15*time.Minute)
				httpArtifacts = artStore
				httpArtifactStore = artStore
			}
		}
		httpEngine, perr := httpfetch.NewEngine(httpfetch.EngineConfig{
			ProxyURL: cfg.Proxy.URL,
			Limits:   limits,
			Policy: httpfetch.Policy{
				Enabled:        hcfg.Enabled,
				AllowedMethods: methodSet(hcfg.AllowedMethods),
				AllowedPorts:   portSet(hcfg.AllowedPorts),
			},
			Credentials:  credential.NewHTTPResolver(credStore),
			Artifacts:    httpArtifacts,
			Standing:     NewStandingGrantAdapter(store),
			RawArtifacts: hcfg.RawArtifactsEnabled && httpArtifacts != nil,
			Metrics:      httpMetricsAdapter{m: promMetrics},
			Logger:       logger,
		})
		if perr != nil {
			logger.Warn("http_request tool unavailable: proxy required for strict HTTP engine",
				zap.String("code", perr.Code), zap.String("reason", perr.Message))
		} else {
			httpManifest, lmerr := httpfetchskill.LoadManifest()
			if lmerr != nil {
				logger.Warn("failed to load http skill manifest", zap.Error(lmerr))
			}
			httpFactory := httpfetch.NewFactory(httpEngine)
			registry.RegisterWithManifest(httpfetchskill.New(httpFactory), httpManifest)
			registry.RegisterWithManifest(httpfetchskill.NewAttachment(httpFactory), httpManifest)
			httpEngineRef = httpEngine
			httpToolRegistered = true
			logger.Info("http_request tool registered",
				zap.Bool("enabled", hcfg.Enabled),
				zap.Bool("downloads", httpArtifactStore != nil),
				zap.String("proxy_scheme", func() string {
					u, uerr := url.Parse(cfg.Proxy.URL)
					if uerr != nil {
						return ""
					}
					return u.Scheme
				}()))
		}
	}

	// MCP metadata management remains available while execution is disabled.
	var mcpService *mcpclient.Service
	if credStore.EncryptionEnabled() {
		mcpProtocol, mcpErr := mcpclient.NewSDKProtocol(cfg.Proxy.URL)
		if mcpErr != nil {
			mcpProtocol = &mcpclient.SDKProtocol{}
		}

		mcpService, mcpErr = mcpclient.New(mcpclient.Options{Repository: store, Vault: credStore, Protocol: mcpProtocol, Root: ctx, LockPath: filepath.Join(paths.DataDir, "mcp.lock"), Enabled: cfg.Skills.MCP.Enabled, AllowedOrigins: cfg.Skills.MCP.AllowedOrigins, PrincipalChecker: func(checkctx context.Context, owner string) bool {
			u, e := store.GetUser(checkctx, owner)
			return e == nil && u != nil && !u.Disabled && !u.MustChangePass
		}})
		if mcpErr != nil {
			logger.Fatal("cannot initialize MCP service")
		}
		defer func() {
			if closeErr := mcpService.Close(); closeErr != nil {
				logger.Warn("MCP shutdown incomplete")
			}
		}()
		for index, action := range mcpskill.Actions {
			if index == 0 {
				registry.RegisterWithManifest(mcpskill.New(mcpService, action), mcpskill.Manifest())
			} else {
				registry.RegisterInGroup(mcpskill.New(mcpService, action), "mcp")
			}
		}
	}

	// Native SSH is registered only with an explicitly configured isolated worker.
	var remoteAccessService *remoteaccess.Service
	if cfg.Skills.RemoteAccess.WorkerURL != "" {
		keyInfo, keyErr := os.Stat(cfg.Skills.RemoteAccess.WorkerKeyFile)
		if keyErr != nil || keyInfo.Mode().Perm()&0o077 != 0 {
			logger.Fatal("SSH worker key file must be private (0600)")
		}
		workerKey, keyErr := os.ReadFile(cfg.Skills.RemoteAccess.WorkerKeyFile)
		if keyErr != nil {
			logger.Fatal("cannot read SSH worker key")
		}
		transport, remoteErr := remoteaccess.NewRPCTransport(cfg.Skills.RemoteAccess.WorkerURL, workerKey)
		if remoteErr != nil {
			logger.Fatal("invalid SSH worker configuration", zap.Error(remoteErr))
		}
		remoteAccessService, remoteErr = remoteaccess.NewService(filepath.Join(paths.DataDir, "ssh-access", "catalog.json"), credStore, transport)
		if remoteErr != nil {
			logger.Fatal("cannot initialize remote access", zap.Error(remoteErr))
		}
		defer func() {
			if closeErr := remoteAccessService.Close(); closeErr != nil {
				logger.Error("remote access shutdown failed", zap.Error(closeErr))
			}
		}()
		remoteAccessService.SetPrincipalChecker(func(checkctx context.Context, owner string) bool {
			user, lookupErr := store.GetUser(checkctx, owner)
			return lookupErr == nil && user != nil && !user.Disabled && !user.MustChangePass
		})
		registry.RegisterWithManifest(remoteaccessskill.New(remoteAccessService, "exec"), remoteaccessskill.Manifest())
		for _, action := range []string{"chain", "status", "cancel", "runbook", "files", "background"} {
			registry.RegisterInGroup(remoteaccessskill.New(remoteAccessService, action), "remote_access")
		}
		if remoteAccessService.Snapshot(remoteaccess.Scope{OwnerID: "startup", CallerID: "startup"}).Enabled {
			registry.EnableGroup("remote_access")
		}
	}

	// Shell exec — register with manifest.
	if cfg.Skills.ShellExec.Enabled && len(cfg.Skills.ShellExec.AllowedBins) > 0 {
		timeout := 10 * time.Second
		if cfg.Skills.ShellExec.Timeout != "" {
			if d, err := time.ParseDuration(cfg.Skills.ShellExec.Timeout); err == nil {
				timeout = d
			}
		}
		shellManifest, err := shellexec.LoadManifest()
		if err != nil {
			logger.Warn("failed to load shellexec manifest", zap.Error(err))
		}
		if cfg.Skills.ShellExec.SystemPrompt != "" && shellManifest != nil {
			shellManifest.SystemPrompt = cfg.Skills.ShellExec.SystemPrompt
		}
		registry.RegisterWithManifest(shellexec.New(shellexec.Config{
			AllowedBins:    cfg.Skills.ShellExec.AllowedBins,
			Timeout:        timeout,
			ForbiddenPaths: cfg.Skills.ShellExec.ForbiddenPaths,
			WorkspaceDir:   cfg.Skills.ShellExec.WorkspaceDir,
		}), shellManifest)
		logger.Info("shell exec skill registered", zap.Strings("allowed_bins", cfg.Skills.ShellExec.AllowedBins))
	}

	// Craft skills — always register (capability-gated).
	craftManifest, err := craft.LoadManifest()
	if err != nil {
		logger.Warn("failed to load craft manifest", zap.Error(err))
	}
	if cfg.Skills.Craft.SystemPrompt != "" && craftManifest != nil {
		craftManifest.SystemPrompt = cfg.Skills.Craft.SystemPrompt
	}
	craftClient := craft.NewClient(cfg.Skills.Craft.APIURL, cfg.Skills.Craft.APIKey, httpClient)
	craftClient.SetNativeOwner(cfg.Skills.Craft.NativeOwnerID)
	craftSearch := craft.NewSearch(craftClient)
	craftSearch.SetReloader(registry, cfgStore)
	registry.RegisterWithManifest(craftSearch, craftManifest)
	registry.RegisterInGroup(craft.NewRead(craftClient), "craft")
	registry.RegisterInGroup(craft.NewWrite(craftClient), "craft")
	registry.RegisterInGroup(craft.NewTasks(craftClient), "craft")
	if cfg.Skills.Craft.APIURL != "" && cfg.Skills.Craft.APIKey != "" {
		caps = append(caps, "craft")
		registry.SetCapabilities(caps)
		logger.Info("craft skills registered (active)")
	} else {
		logger.Info("craft skills registered (inactive, no credentials)")
	}

	// Google Workspace skills — always register (capability-gated).
	var googleCrypto googleskill.CryptoProvider
	if encryptor != nil {
		googleCrypto = encryptor
	}
	googleClient := googleskill.NewClientWithOptions(googleskill.ClientOptions{
		ClientID:        cfg.Skills.Google.ClientID,
		ClientSecret:    cfg.Skills.Google.ClientSecret,
		RedirectURL:     cfg.Skills.Google.RedirectURL,
		Store:           store,
		Crypto:          googleCrypto,
		Logger:          logger,
		CredentialsFile: cfg.Skills.Google.CredentialsFile,
		Scopes:          googleskill.ParseScopesConfig(cfg.Skills.Google.Scopes),
	})
	googleManifest, err := googleskill.LoadManifest()
	if err != nil {
		logger.Warn("failed to load google manifest", zap.Error(err))
	}
	googleMailSkill := googleskill.NewMail(googleClient)
	googleMailSkill.SetReloader(registry, cfgStore)
	registry.RegisterWithManifest(googleMailSkill, googleManifest)
	registry.RegisterInGroup(googleskill.NewCalendar(googleClient, store), "google_workspace")
	registry.RegisterInGroup(googleskill.NewContacts(googleClient), "google_workspace")
	registry.RegisterInGroup(googleskill.NewTasks(googleClient), "google_workspace")
	googleAuthSkill := googleskill.NewAuthSkill(googleClient, cfgStore)
	googleAuthSkill.SetDataDir(paths.DataDir)
	registry.RegisterInGroup(googleAuthSkill, "google_workspace")
	googleActive := (cfg.Skills.Google.ClientID != "" && cfg.Skills.Google.ClientSecret != "") ||
		cfg.Skills.Google.CredentialsFile != "" ||
		os.Getenv("IULITA_GOOGLE_TOKEN") != "" ||
		os.Getenv("IULITA_GOOGLE_CREDENTIALS_FILE") != ""
	if googleActive {
		caps = append(caps, "google")
		registry.SetCapabilities(caps)
		logger.Info("google workspace skills registered (active)")
	} else {
		logger.Info("google workspace skills registered (inactive, no credentials)")
	}
	// Google client is always created (even with empty credentials) so it's safe to assign.
	// Skills are capability-gated; dashboard OAuth endpoints check credentials at call time.
	var dashboardGoogleClient dashboard.GoogleOAuthClient = googleClient

	// Slack personal user-token OAuth (owner-only). Phase 1 wires only the OAuth
	// infrastructure — no search skill is registered yet. The client is always
	// created; dashboard endpoints guard on configuration/encryption at call time.
	var slackCrypto slackskill.CryptoProvider
	if encryptor != nil {
		slackCrypto = encryptor
	}
	slackOAuthClient := slackskill.NewClient(slackskill.ClientOptions{
		ClientID:     cfg.Skills.SlackOAuth.ClientID,
		ClientSecret: cfg.Skills.SlackOAuth.ClientSecret,
		RedirectURL:  cfg.Skills.SlackOAuth.RedirectURL,
		Store:        store,
		Crypto:       slackCrypto,
		HTTPClient:   httpClient,
		Logger:       logger,
	})
	var dashboardSlackClient dashboard.SlackOAuthClient = slackOAuthClient
	if slackOAuthClient.Configured() {
		// Log the redirect URL so an operator can confirm it matches the Slack
		// app's registered callback (the top first-time-setup failure).
		logger.Info("slack personal oauth client configured",
			zap.String("redirect_url", cfg.Skills.SlackOAuth.RedirectURL))
	} else {
		logger.Info("slack personal oauth client created (inactive, no credentials)")
	}

	// slack_search skill — on-demand read/search of the owner's Slack. Registered
	// unconditionally; the "slack_user" capability (which gates it) is enabled only
	// when an account is connected — at startup here, and at runtime by the OAuth
	// connect/disconnect handlers (no restart needed).
	slackManifest, err := slackskill.LoadManifest()
	if err != nil {
		logger.Warn("failed to load slack manifest", zap.Error(err))
	}
	slackSearchSkill := slackskill.NewSearchSkill(slackOAuthClient, store, logger)
	registry.RegisterWithManifest(slackSearchSkill, slackManifest)
	if acct, acctErr := store.GetAnySlackAccount(ctx); acctErr != nil {
		logger.Warn("checking slack account at startup", zap.Error(acctErr))
	} else if acct != nil {
		caps = append(caps, "slack_user")
		registry.SetCapabilities(caps)
		logger.Info("slack search skill active (account connected)")
	} else {
		logger.Info("slack search skill registered (inactive, no account connected)")
	}

	// slack_post skill — bot draft-posting. Registered unconditionally; the
	// slack_write capability is toggled by the manager once a write-enabled Slack
	// bot instance is running (SetSlackWriteCapability, wired after mgr is built).
	slackPostManifest, err := slackpost.LoadManifest()
	if err != nil {
		logger.Warn("failed to load slack_post manifest", zap.Error(err))
	}
	slackPostSkill := slackpost.NewPostSkill(store, logger)
	slackPostSkill.SetNativeOwner(cfg.Skills.SlackOAuth.NativeOwnerID)
	registry.RegisterWithManifest(slackPostSkill, slackPostManifest)

	// share_location skill — native Telegram map pins/venue cards. Registered
	// unconditionally (hot-reload rule); self-falls-back to a map link on channels
	// without native support, so there is no capability gate.
	shareLocManifest, err := sharelocation.LoadManifest()
	if err != nil {
		logger.Warn("failed to load share_location manifest", zap.Error(err))
	}
	shareLocSkill := sharelocation.New(logger)
	registry.RegisterWithManifest(shareLocSkill, shareLocManifest)

	// Todoist skill — API token-based task management.
	todoistClient := todoist.NewClient(cfg.Skills.Todoist.APIToken, httpClient, logger)
	todoistManifest, err := todoist.LoadManifest()
	if err != nil {
		logger.Warn("failed to load todoist manifest", zap.Error(err))
	}
	if cfg.Skills.Todoist.SystemPrompt != "" && todoistManifest != nil {
		todoistManifest.SystemPrompt = cfg.Skills.Todoist.SystemPrompt
	}
	todoistClient.SetNativeOwner(cfg.Skills.Todoist.NativeOwnerID)
	todoistSkill := todoist.NewSkill(todoistClient, logger)
	todoistSkill.SetReloader(registry, cfgStore)
	registry.RegisterWithManifest(todoistSkill, todoistManifest)
	todoistActive := cfg.Skills.Todoist.APIToken != "" || os.Getenv("IULITA_TODOIST_TOKEN") != ""
	if todoistActive {
		if envToken := os.Getenv("IULITA_TODOIST_TOKEN"); envToken != "" && cfg.Skills.Todoist.APIToken == "" {
			todoistClient.UpdateToken(envToken)
		}
		caps = append(caps, "todoist")
		registry.SetCapabilities(caps)
		logger.Info("todoist skill registered (active)")
	} else {
		logger.Info("todoist skill registered (inactive, no API token)")
	}

	// Unified tasks meta-skill — aggregates Todoist, Google Tasks, Craft Tasks.
	tasksManifest, err := tasksskill.LoadManifest()
	if err != nil {
		logger.Warn("failed to load tasks manifest", zap.Error(err))
	}
	unifiedTasks := tasksskill.NewSkill(registry, logger)
	unifiedTasks.RegisterProvider("todoist", "todoist", todoistSkill)
	unifiedTasks.RegisterProvider("google_tasks", "google", googleskill.NewTasks(googleClient))
	unifiedTasks.RegisterProvider("craft_tasks", "craft", craft.NewTasks(craftClient))
	registry.RegisterWithManifest(unifiedTasks, tasksManifest)
	logger.Info("unified tasks meta-skill registered")

	translationManifest, err := translateskill.LoadManifest()
	if err != nil {
		logger.Fatal("translation manifest could not be loaded", zap.Error(err))
	}
	var diagnosticRuntime *diagnosticruntime.Runtime
	if cfg.Diagnostics.Explain.Enabled && encryptor != nil {
		diagnosticRuntime, err = bootstrapDiagnosticRuntime(cfg, store, encryptor, mcpService, remoteAccessService, modelManager, googleClient, slackOAuthClient, registry, diagnosticService)
		if err != nil {
			logger.Fatal("cannot initialize diagnostics runtime", zap.Error(err))
		}
		defer diagnosticRuntime.Close()
	}
	diagnoseTool.Configure(registry, diagnosticRuntime)
	var diagnosticPlanner diagnosticplan.Planner
	if diagnosticRuntime != nil {
		diagnosticPlanner = diagnosticRuntime
	}
	registry.Register(diagnosticplan.New(diagnosticService, diagnosticPlanner))

	translationService := translation.New(modelManager, llmHTTPClient, observeModelAttempt)
	registry.RegisterWithManifest(translateskill.New(translationService), translationManifest)
	if enabled, found := cfgStore.GetEffective("skills.translate.enabled"); found {
		registry.DispatchConfigChanged("skills.translate.enabled", enabled, false)
	}

	delegateManifest, err := delegate.LoadManifest()
	if err != nil {
		logger.Warn("failed to load delegate manifest", zap.Error(err))
	}
	registry.RegisterWithManifest(delegate.NewRouted(llmProvider), delegateManifest)

	// Orchestrate skill — multi-agent parallel task execution.
	orchestrateManifest, err := orchestrate.LoadManifest()
	if err != nil {
		logger.Warn("failed to load orchestrate manifest", zap.Error(err))
	}
	orchestrateSkill := orchestrate.New(llmProvider, registry, nil, logger)
	registry.RegisterWithManifest(orchestrateSkill, orchestrateManifest)
	logger.Info("orchestrate skill registered")

	// PDF reader skill.
	pdfManifest, err := pdfreader.LoadManifest()
	if err != nil {
		logger.Warn("failed to load pdfreader manifest", zap.Error(err))
	}
	registry.RegisterWithManifest(pdfreader.New(), pdfManifest)
	summaryManifest, err := filesummary.LoadManifest()
	if err != nil {
		logger.Warn("failed to load file summary manifest", zap.Error(err))
	}
	registry.RegisterWithManifest(filesummary.New(llmProvider, store), summaryManifest)

	// Token usage statistics skill.
	tokenUsageManifest, err := tokenusage.LoadManifest()
	if err != nil {
		logger.Warn("failed to load token_usage manifest", zap.Error(err))
	}
	registry.RegisterWithManifest(tokenusage.New(store), tokenUsageManifest)

	logger.Info("skills registry ready", zap.Int("registered", len(registry.EnabledSkills())))

	// External text skills (from skills/ directory).
	if cfg.Skills.Dir != "" {
		extManifests, err := skill.LoadExternalManifests(cfg.Skills.Dir)
		if err != nil {
			logger.Fatal("failed to load text skills", zap.Error(err))
		}
		for _, m := range extManifests {
			registry.AddManifest(m)
		}
		if len(extManifests) > 0 {
			names := make([]string, len(extManifests))
			for i, m := range extManifests {
				names[i] = m.Name
			}
			logger.Info("loaded text skills", zap.Strings("skills", names))
		}
	}

	// External skills from marketplace (ClawhHub, URL, local).
	var extMgr *skillmgr.Manager
	if cfg.Skills.External.Enabled {
		if err := os.MkdirAll(cfg.Skills.External.Dir, 0755); err != nil {
			logger.Warn("failed to create external skills dir", zap.Error(err))
		}
		extCaps := skillmgr.RuntimeCaps{
			ShellExecEnabled:  cfg.Skills.ShellExec.Enabled && len(cfg.Skills.ShellExec.AllowedBins) > 0,
			WebfetchAvailable: true,                                              // webfetch is always registered unconditionally
			HTTPClient:        web.NewSafeHTTPClient(15*time.Second, httpClient), // SSRF-safe client for proxy skills
			HTTPToolAvailable: httpToolRegistered && cfg.Skills.HTTP.Enabled,     // strict http_request tool usable by text-only skills
		}
		if httpToolRegistered {
			// Legacy proxy GETs ride the strict engine when it exists; without
			// it the legacy client path stays (independent lifecycles, §10.3).
			extCaps.HTTPFetcher = &httpPlanFetcherAdapter{factory: httpfetch.NewFactory(httpEngineRef)}
		}
		extMgr = skillmgr.NewManager(store, registry, cfg.Skills.External, extCaps, logger)
		extMgr.RegisterSource(skillmgr.NewClawhHubSource("", web.NewSafeHTTPClient(30*time.Second, httpClient), logger))
		extMgr.RegisterSource(skillmgr.NewURLSource(web.NewSafeHTTPClient(60*time.Second, httpClient)))
		extMgr.RegisterSource(skillmgr.NewLocalSource())
		if cfg.Skills.External.AllowDocker {
			extMgr.RegisterExecutor(skillmgr.NewDockerExecutor(cfg.Skills.External.Docker))
		}
		if cfg.Skills.External.AllowWASM {
			wasmExec := skillmgr.NewWASMExecutor(ctx)
			extMgr.RegisterExecutor(wasmExec)
			defer wasmExec.Close(ctx)
		}
		if err := extMgr.LoadAll(ctx); err != nil {
			logger.Warn("failed to load external skills", zap.Error(err))
		}
	}

	if extMgr != nil {
		registry.Register(skillinfo.NewWithExternalManager(registry, cfgStore, extMgr))
	} else {
		registry.Register(skillinfo.New(registry, cfgStore))
	}

	// Register skill config keys dynamically (skills declare their own keys in SKILL.md).
	skillKeys := registry.ConfigKeys()
	cfgStore.RegisterKeys(skillKeys)
	if len(skillKeys) > 0 {
		logger.Info("registered skill config keys", zap.Int("count", len(skillKeys)))
	}
	// Register secret keys so Store auto-encrypts, rejects placeholders,
	// and delegates to credential provider for resolution.
	// Merge core schema secrets (claude.api_key, telegram.token, etc.)
	// with skill manifest secrets (skills.todoist.api_token, etc.).
	allSecretKeys := config.SchemaSecretKeys()
	for k, v := range registry.SecretKeys() {
		allSecretKeys[k] = v
	}
	cfgStore.SetSecretKeys(allSecretKeys)
	webSearchSkill.SetReloader(cfgStore, kagiClient, exaClient)

	// Auto-migrate secrets from config_overrides → credentials table.
	if migrated, migrErr := credStore.MigrateFromConfigOverrides(ctx, cfgStore); migrErr != nil {
		logger.Warn("credential migration from config_overrides failed", zap.Error(migrErr))
	} else if migrated > 0 {
		logger.Info("migrated credentials from config_overrides", zap.Int("count", migrated))
	}

	// Assistant
	asst := assistant.New(llmProvider, store, registry, cfg.App.SystemPrompt, cfg.App.DefaultTimezone, cfg.Claude.ContextWindow, logger)
	if coverageErr := registry.ValidateDiagnosticCoverage(); coverageErr != nil {
		logger.Fatal("diagnostic coverage incomplete", zap.Error(coverageErr))
	}

	asst.SetDiagnostics(diagnosticService)
	asst.SetModelInfo(primaryModel, primaryProvider)
	// Extended skill deadlines (HTTP consent waits, downloads) stay cancellable
	// by application shutdown instead of detaching from everything.
	asst.SetLifecycleRoot(ctx)

	// Self-improvement review handler — created here (before config-reload wiring)
	// so its runtime-toggle flags can be hot-reloaded; registered on the worker below.
	selfImproveProvider := resolveJobProvider("", llmProvider, cfg.Ollama, httpClient, logger, "skill-review")
	skillReviewHandler := handlers.NewSkillReviewHandler(store, selfImproveProvider, cfg.Skills.SelfImprove, logger)

	// Event bus for decoupled event handling.
	asst.SetEventBus(bus)

	// Deferred bus wiring for Slack components constructed before the bus existed.
	slackOAuthClient.SetBus(bus)
	slackSearchSkill.SetBus(bus)
	slackPostSkill.SetBus(bus)

	// Wire config store to event bus for hot-reload.
	cfgStore.SetPublisher(&eventbus.ConfigChangeAdapter{Bus: bus})
	registerConfigReload(bus, cfgStore, asst, skillReviewHandler, store, registry, rawProvider, rawDeepSeek, routingProvider, providerMap, extMgr, logger)

	// Wire credential store to event bus.
	credStore.SetPublisher(&eventbus.CredentialChangeAdapter{Bus: bus})

	// Replay DB-stored config overrides so skills pick up tokens saved via dashboard.
	cfgStore.ReplayOverrides(ctx)
	credStore.ReplayCredentials(ctx)

	// Diagnostic: log capabilities and enabled skills after replay.
	{
		caps := registry.Capabilities()
		var skillNames []string
		for _, s := range registry.EnabledSkills() {
			skillNames = append(skillNames, s.Name())
		}
		logger.Info("post-replay state",
			zap.Strings("capabilities", caps),
			zap.Strings("enabled_skills", skillNames),
			zap.Int("skill_count", len(skillNames)),
		)
	}

	// Wire embedding provider to assistant for hybrid search.
	if embedder != nil && cfg.Skills.Memory.VectorWeight > 0 {
		asst.SetEmbedding(embedder, cfg.Skills.Memory.VectorWeight)
		logger.Info("hybrid search enabled", zap.Float64("vector_weight", cfg.Skills.Memory.VectorWeight))
	}

	// Wire auto-embedding into store (facts/insights auto-embed on save).
	if embedder != nil {
		store.SetEmbedFunc(embedder.Embed)

		// Backfill embeddings for existing facts/insights without vectors (tracked for shutdown).
		wgBackground.Add(1)
		go func() {
			defer wgBackground.Done()
			backfillEmbeddings(context.WithoutCancel(ctx), store, embedder, logger)
		}()
	}

	// Configure link enrichment if enabled.
	if cfg.App.AutoLinkSummary {
		maxLinks := cfg.App.MaxLinks
		if maxLinks <= 0 {
			maxLinks = 3
		}
		asst.SetLinkEnrichment(maxLinks)
		logger.Info("auto link summary enabled", zap.Int("max_links", maxLinks))
	}

	// Configure memory trigger keywords for forcing the remember tool.
	if len(cfg.Skills.Memory.Triggers) > 0 {
		asst.SetMemoryTriggers(cfg.Skills.Memory.Triggers)
		logger.Info("memory triggers configured", zap.Strings("triggers", cfg.Skills.Memory.Triggers))
	}

	// Configure the self-improvement complexity gate.
	asst.SetSelfImprove(cfg.Skills.SelfImprove.Enabled, cfg.Skills.SelfImprove.ComplexityThreshold)
	if cfg.Skills.SelfImprove.Enabled {
		logger.Info("self-improvement enabled",
			zap.Int("complexity_threshold", cfg.Skills.SelfImprove.ComplexityThreshold))
	}

	// Configure request timeout.
	if cfg.Claude.RequestTimeout != "" {
		if d, err := time.ParseDuration(cfg.Claude.RequestTimeout); err == nil {
			asst.SetRequestTimeout(d)
			logger.Info("custom request timeout", zap.Duration("timeout", d))
		}
	}

	// Configure extended thinking if set.
	switch strings.ToLower(cfg.Claude.Thinking) {
	case "low":
		asst.SetThinkingBudget(1024)
	case "medium":
		asst.SetThinkingBudget(4096)
	case "high":
		asst.SetThinkingBudget(16000)
	}

	// Channel manager — manages lifecycle of all communication channel instances.
	var debounceWindow time.Duration
	if cfg.Telegram.DebounceWindow != "" {
		if d, err := time.ParseDuration(cfg.Telegram.DebounceWindow); err == nil {
			debounceWindow = d
		}
	}
	var configRateLimit int
	var configRateWindow time.Duration
	if cfg.Telegram.RateLimit > 0 {
		configRateLimit = cfg.Telegram.RateLimit
		configRateWindow = time.Minute
		if cfg.Telegram.RateWindow != "" {
			if d, err := time.ParseDuration(cfg.Telegram.RateWindow); err == nil {
				configRateWindow = d
			}
		}
		logger.Info("rate limiting enabled",
			zap.Int("rate", configRateLimit), zap.Duration("window", configRateWindow))
	}

	// zaiConnectionKey/Base resolve the z.ai connection for GLM-ASR
	// transcription: model settings first (where production keeps it), then
	// the config.toml [zai] fallback.
	zaiConnectionKey := func() string {
		if modelManager != nil {
			if c, err := modelManager.LegacyConnection("zai"); err == nil && c.APIKey != "" {
				return c.APIKey
			}
		}
		return strings.TrimSpace(cfg.ZAI.APIKey)
	}
	zaiConnectionBase := func() string {
		if modelManager != nil {
			if c, err := modelManager.LegacyConnection("zai"); err == nil && c.Endpoint != "" {
				return c.Endpoint
			}
		}
		return strings.TrimSpace(cfg.ZAI.BaseURL)
	}

	// Voice message transcription (any Whisper-compatible endpoint).
	// Every setting resolves from the credential store first (dashboard-managed,
	// no sealed-secret re-rolls) with the config values as fallback.
	// Zero-config default: GLM-ASR transcription on the existing z.ai
	// credential (same base URL as the LLM API) — voice works out of the box
	// on zai deployments. Note: glm-asr-2512 caps clips at 30 seconds.
	buildTranscriber := func() telegram.TranscriptionProvider {
		key := cfg.Transcription.APIKey
		provider := cfg.Transcription.Provider
		model := cfg.Transcription.Model
		baseURL := cfg.Transcription.BaseURL
		for k, dst := range map[string]*string{
			"transcription.api_key":  &key,
			"transcription.provider": &provider,
			"transcription.model":    &model,
			"transcription.base_url": &baseURL,
		} {
			if v, ok := cfgStore.GetEffective(k); ok && v != "" {
				*dst = v
			}
		}
		if provider == "" && key == "" {
			if zk := zaiConnectionKey(); zk != "" {
				provider, key = "zai", zk
			}
		}
		if provider == "zai" {
			if key == "" {
				key = zaiConnectionKey()
			}
			if key == "" {
				return nil
			}
			if baseURL == "" {
				// The z.ai LLM connection base (model settings or config)
				// also serves /audio/transcriptions.
				baseURL = zaiConnectionBase()
				if baseURL == "" {
					baseURL = "https://api.z.ai/api/paas/v4"
				}
			}
			if model == "" {
				model = "glm-asr-2512"
			}
		}
		if key == "" || (provider != "openai" && provider != "zai") {
			return nil
		}
		logger.Info("voice transcription enabled",
			zap.String("provider", provider),
			zap.String("model", model),
			zap.String("base_url", baseURL))
		return transcription.NewOpenAI(key, model, baseURL, httpClient)
	}
	transcriber := buildTranscriber()
	// Strict endpoints (GLM-ASR) only accept wav/mp3: transcode Telegram's
	// OGG/Opus voice notes when ffmpeg is present in the image.
	if transcriber != nil {
		if ff := transcription.FindFFmpeg(); ff != "" {
			transcriber = transcription.NewTranscoding(transcriber, ff)
			logger.Info("voice transcription transcoding enabled", zap.String("ffmpeg", ff))
		}
	}

	var wg sync.WaitGroup
	mgr := channelmgr.New(channelmgr.Config{
		Store:                 store,
		CfgStore:              cfgStore,
		CredentialResolver:    credStore,
		HTTPClient:            tgHTTPClient,
		TelegramProxyURL:      cfg.Telegram.ProxyURL,
		UserResolver:          userResolver,
		ClearFn:               asst.ClearConversation,
		ConfigToken:           effectiveTelegramToken(cfgStore, cfg.Telegram.Token),
		ConfigAllowedIDs:      cfg.Telegram.AllowedIDs,
		ConfigDebounce:        debounceWindow,
		ConfigRateLimit:       configRateLimit,
		ConfigRateWindow:      configRateWindow,
		ConfigTestEnvironment: cfg.Telegram.TestEnvironment,
		ConfigDraftStreaming:  cfg.Telegram.DraftStreaming,
		BrandedAvatarUsername: cfg.Telegram.BrandedAvatarUsername,
		LoadBrandedAvatar:     ui.BotAvatar,
		Transcriber:           transcriber,
		Bus:                   bus,
		Logger:                logger,
	})

	// Connected accounts use isolated encrypted storage and a tool-free pinned
	// provider. Discovery is available after upgrades; no grant enables actions.
	if schemaErr := store.EnsureTelegramBusiness(ctx); schemaErr != nil {
		logger.Fatal("failed to initialize Telegram account storage", zap.Error(schemaErr))
	}
	businessRepo := sqlite.NewTelegramBusinessRepository(store, cfgStore)
	var businessMedia *telegrambusiness.MediaVault
	if cfgStore.EncryptionEnabled() {
		businessMedia, err = telegrambusiness.NewMediaVault(filepath.Join(filepath.Dir(cfg.Storage.Path), "telegram-business-media"), cfgStore)
		if err != nil {
			logger.Warn("Telegram account media unavailable")
		}
	}
	if businessMedia != nil {
		defer func() {
			if closeErr := businessMedia.Close(); closeErr != nil {
				logger.Warn("Telegram account media shutdown failed")
			}
		}()
	}
	businessGenerator := telegrambusiness.NewProfileGenerator(businessRepo, routingProvider.AcquireProfileSnapshot, mgr)
	restoreGeneration := cfg.Telegram.BusinessRestoreGeneration
	if restoreGeneration == "" {
		restoreGeneration = "initial"
	}
	var businessObserver telegrambusiness.Observer
	if promMetrics != nil {
		businessObserver = metrics.NewTelegramBusinessObserver(nil)
	}
	businessService := telegrambusiness.New(businessRepo, mgr, businessGenerator, telegrambusiness.Options{
		LiveWrites: cfg.Telegram.BusinessLiveWrites, RestoreGeneration: restoreGeneration, Budget: businessRepo,
		Media:           businessMedia,
		Observer:        businessObserver,
		FinancialLimits: telegrambusiness.FinancialLimits{DailyOperations: cfg.Telegram.BusinessDailyFinancialOperations, DailyStars: cfg.Telegram.BusinessDailyStars},
	})
	mgr.SetDiagnostics(diagnosticService)
	businessService.SetDiagnostics(diagnosticService)

	var businessPoll telegrambusiness.PollRepository
	if cfgStore.EncryptionEnabled() {
		businessPoll = businessRepo
	}
	mgr.SetTelegramBusiness(businessService, businessPoll)
	wg.Add(1)
	go func() {
		defer wg.Done()
		tick := time.NewTicker(time.Hour)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-tick.C:
				started := time.Now()
				outcome := "ok"
				if err := businessRepo.PurgeTelegramBusiness(ctx, time.Now().UTC()); err != nil {
					outcome = "unavailable"
					logger.Warn("Telegram account retention sweep failed")
				}
				if businessObserver != nil {
					businessObserver.ObserveBusiness(telegrambusiness.Observation{Operation: "retention", Kind: "database", Outcome: outcome, Duration: time.Since(started)})
				}
				if businessMedia != nil {
					started = time.Now()
					outcome = "ok"
					if err := businessMedia.PurgeExpired(ctx); err != nil {
						outcome = "unavailable"
						logger.Warn("Telegram account media retention sweep failed")
					}
					if businessObserver != nil {
						businessObserver.ObserveBusiness(telegrambusiness.Observation{Operation: "retention", Kind: "upload", Outcome: outcome, Duration: time.Since(started)})
					}
				}
			}
		}
	}()

	// Subscribe channelmgr to credential changes for hot-reload.
	if remoteAccessService != nil {
		bus.SubscribeAsync(eventbus.CredentialChanged, func(_ context.Context, evt eventbus.Event) error {
			if p, ok := evt.Payload.(eventbus.CredentialChangedPayload); ok {
				return remoteAccessService.CredentialChanged(p.Name)
			}
			return nil
		})
	}
	bus.SubscribeAsync(eventbus.CredentialChanged, func(_ context.Context, _ eventbus.Event) error {
		mgr.HandleCredentialChanged()
		return nil
	})

	// Register event bus subscribers (after tg is available).
	eventbus.RegisterAuditSubscriber(bus, store, logger)
	eventbus.RegisterSkillTelemetrySubscriber(bus, store, logger)
	eventbus.RegisterConfigAuditSubscriber(bus, store, logger)
	eventbus.RegisterFailureAlertSubscriber(bus, mgr, 3, logger)

	// Transcription hot-reload — voice turns on/off the moment the dashboard
	// credential changes, no pod restart needed.
	bus.Subscribe(eventbus.ConfigChanged, func(_ context.Context, evt eventbus.Event) error {
		p, ok := evt.Payload.(eventbus.ConfigChangedPayload)
		if !ok || !strings.HasPrefix(p.Key, "transcription.") {
			return nil
		}
		mgr.UpdateTranscriber(buildTranscriber())
		return nil
	})

	// Telegram token hot-reload subscriber — restarts config-sourced Telegram on token change.
	bus.Subscribe(eventbus.ConfigChanged, func(_ context.Context, evt eventbus.Event) error {
		p, ok := evt.Payload.(eventbus.ConfigChangedPayload)
		if !ok || p.Key != "telegram.token" {
			return nil
		}
		token, _ := cfgStore.GetEffective("telegram.token")
		mgr.UpdateConfigToken(token)
		if token != "" {
			logger.Info("hot-reloaded telegram.token, restarting config-sourced channel")
		} else {
			logger.Info("telegram.token cleared, stopping config-sourced channel")
		}
		return nil
	})

	// Prometheus metrics subscriber.
	if cfg.Metrics.Enabled {
		promMetrics.RegisterSubscribers(bus)
		logger.Info("prometheus metrics enabled")
	}

	// Cost limit check subscriber — warn when daily limit exceeded (in-memory tracker).
	if costTracker != nil {
		bus.Subscribe(eventbus.LLMUsage, func(_ context.Context, evt eventbus.Event) error {
			p, ok := evt.Payload.(eventbus.LLMUsagePayload)
			if !ok {
				return nil
			}
			var exceeded bool
			var current float64
			if p.CostEstimate != nil {
				exceeded, current = costTracker.TrackEstimate(*p.CostEstimate)
			} else {
				exceeded, current = costTracker.Track(p.Model, llm.Usage{InputTokens: p.InputTokens, OutputTokens: p.OutputTokens, CacheReadInputTokens: p.CacheReadInputTokens, CacheCreationInputTokens: p.CacheCreationInputTokens})
			}

			if exceeded {
				logger.Warn("daily cost limit exceeded", zap.Float64("cost_usd", current), zap.Float64("limit", cfg.Cost.DailyLimitUSD))
			}
			return nil
		})
	}

	// Push notification subscriber — send alerts on task failures.
	var notifier notify.Notifier
	switch strings.ToLower(cfg.Notify.Provider) {
	case "pushover":
		if cfg.Notify.PushoverToken != "" && cfg.Notify.PushoverUserKey != "" {
			notifier = notify.NewPushover(cfg.Notify.PushoverToken, cfg.Notify.PushoverUserKey)
			logger.Info("pushover notifications enabled")
		}
	case "ntfy":
		if cfg.Notify.NtfyURL != "" {
			notifier = notify.NewNtfy(cfg.Notify.NtfyURL, cfg.Notify.NtfyToken)
			logger.Info("ntfy notifications enabled")
		}
	}
	if notifier != nil {
		bus.SubscribeAsync(eventbus.TaskFailed, func(ctx context.Context, evt eventbus.Event) error {
			p, ok := evt.Payload.(eventbus.TaskFailedPayload)
			if !ok {
				return nil
			}
			return notifier.Send(ctx, "iulita: Task Failed", fmt.Sprintf("Task %s failed: %s", p.TaskType, p.Error))
		})
	}

	// Action rate limiter is available for use by the assistant/skills.
	_ = actionLimiter // available for future use in middleware

	// Configure streaming.
	if cfg.Claude.Streaming {
		asst.SetStreaming(mgr)
		logger.Info("streaming responses enabled")
	}

	// Configure real-time status notifications for web/console chat.
	asst.SetStatusNotifier(mgr)

	// Wire deferred dependencies for orchestrate skill.
	orchestrateSkill.SetNotifier(mgr)

	// Wire the bot-posting seam + capability toggle (mgr exists now).
	slackPostSkill.SetChannelPoster(mgr)

	// Wire the native location-send seam + observability (mgr exists now).
	shareLocSkill.SetLocationSender(mgr)
	todoistSkill.SetChecklistSender(mgr)
	shareLocSkill.SetBus(bus)
	geoSkill.SetBus(bus)
	mgr.SetSlackWriteCapability(func(enabled bool) {
		if enabled {
			registry.AddCapability("slack_write")
		} else {
			registry.RemoveCapability("slack_write")
		}
	})
	orchestrateSkill.SetEventBus(bus)

	// Attach sender for approval confirmation prompts.
	asst.SetMessageSender(mgr)

	// Attach interactive prompt support for skills (weather, etc.).
	asst.SetPrompterFactory(mgr)

	// Set console user ID and dependencies for /status and /compact.
	if consoleMode {
		if users, err := store.ListUsers(ctx); err == nil {
			for _, u := range users {
				if u.Role == domain.RoleAdmin {
					mgr.SetConsoleUserID(u.ID)
					break
				}
			}
		}

		mgr.SetConsoleStatusProvider(&consolech.StatusProvider{
			EnabledSkills: func() int { return len(registry.EnabledSkills()) },
			TotalSkills:   func() int { return len(registry.AllSkills()) },
			DailyCost: func() float64 {
				if costTracker != nil {
					return costTracker.DailyCost()
				}
				return 0
			},
			SessionStats: asst.SessionStats,
		})
		mgr.SetConsoleCompactFunc(func(ctx context.Context, chatID string) (int, error) {
			return asst.CompressNow(ctx, chatID)
		})
		// When TUI exits, trigger application shutdown (avoids double Ctrl+C).
		mgr.SetConsoleOnExit(cancel)
	}

	// Register chat commands on each channel instance as it starts.
	if err := store.EnsureDaySchema(ctx); err != nil {
		logger.Fatal("Telegram day schema initialization failed", zap.Error(err))
	}
	dayEnabled := func(name string) func() bool { return func() bool { _, ok := registry.Get(name); return ok } }
	mgr.SetCommandRegistrar(func(tg *telegram.Channel) {
		tg.SetWeatherController(&telegram.WeatherController{Fetch: weatherSkill.ForecastCard, ResolveLocation: weatherSkill.ResolveCommandLocation, Enabled: dayEnabled("weather"), Widgets: cfg.Telegram.DayWidgets})
		tg.SetCompactFunc(asst.CompactContext)
		tg.SetTopicDeletionFunc(asst.CancelConversation)
		tg.SetInlineWidgetTestMode(tg.IsTestEnvironment())
		if cfg.Telegram.DayWidgets {
			tg.SetDayController(&telegram.DayController{Store: store, Actions: cfg.Telegram.DayActions, Service: func(conversation string) *dayview.Service {
				return &dayview.Service{Sources: []dayview.Source{
					todoist.DaySource{Skill: todoistSkill, Enabled: dayEnabled("todoist")},
					googleskill.DayTasks{Client: googleClient, Enabled: dayEnabled("google_tasks")},
					craft.DaySource{Client: craftClient, Enabled: dayEnabled("craft_tasks")},
					googleskill.DayCalendar{Client: googleClient, Enabled: dayEnabled("google_calendar")},
					sqlite.ReminderDaySource{Store: store, Chat: conversation},
					sqlite.DayJobs{Store: store, Chat: conversation},
					sqlite.DayOperations{Store: store, Chat: conversation},
				}}
			}})
		}

		tg.RegisterCommand("/usage", "Show token usage for this session", func(ctx context.Context, chatID string) string {
			in, out, reqs := asst.SessionStats()
			return fmt.Sprintf("Session usage:\nRequests: %d\nInput tokens: %d\nOutput tokens: %d\nTotal tokens: %d",
				reqs, in, out, in+out)
		})
		tg.RegisterStatusCommand()
		tg.RegisterDoctorCommand(diagnosticService)
		tg.RegisterCommand("/help", "Show available commands", func(_ context.Context, _ string) string {
			var names []string
			for _, s := range registry.EnabledSkills() {
				names = append(names, s.Name())
			}
			return "Available commands:\n/day — My day (use /day text for text mode)\n/topic — List topics; a root message starts a new topic\n/clear — Clear the current topic context\n/compact — Compact the current topic context and show its size\n/usage — Show token usage\n/status — Show memory stats\n/version — Show bot version\n/help — Show this message\n\nSkills: " + strings.Join(names, ", ")
		})
		tg.RegisterCommand("/version", "Show bot version", func(_ context.Context, _ string) string {
			return "iulita " + version.String()
		})
	})

	// --- Bookmark service for "remember" button ---
	bookmarkSvc := bookmark.New(store, logger)
	mgr.SetBookmarkService(bookmarkSvc)

	// Background services tracked by WaitGroup for graceful shutdown.
	wg.Add(1)
	go func() { defer wg.Done(); store.RunDayMaintenance(ctx) }()

	var mobileService *mobileruntime.Runtime
	if cfg.Mobile.ChatEnabled || cfg.Mobile.DeviceEnabled {
		settings, err := mobileruntime.ReadSettings(cfg.Mobile.RuntimeFile)
		if err != nil {
			logger.Fatal("mobile runtime settings unavailable")
		}
		accountPath, err := filepath.Abs(cfg.Storage.Path)
		if err != nil || accountPath != settings.AccountDB {
			logger.Fatal("mobile account database mismatch")
		}
		service, err := mobileruntime.NewWithCatalog(ctx, settings, cfg.Mobile, browseroauth.PasswordAccounts{Users: store}, routingProvider, cfg.App.SystemPrompt, version.String(), assistanttools.CatalogWithDiagnostics(registry, diagnosticService, cfg.Skills.Memory.Triggers...), mobileexternal.Adapter{Store: store, Sender: mgr})
		if err != nil {
			logger.Fatal("mobile runtime initialization failed")
		}
		service.SetHTTPArtifacts(httpArtifactStore)
		mobileService = service
		defer service.Close()
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := service.Run(ctx); err != nil && ctx.Err() == nil {
				logger.Error("mobile service stopped; shutting down")
				cancel()
			}
		}()
	}

	// --- Unified Task Scheduler ---
	var taskScheduler *scheduler.Scheduler

	pollInterval := 30 * time.Second
	if cfg.Scheduler.PollInterval != "" {
		if d, err := time.ParseDuration(cfg.Scheduler.PollInterval); err == nil {
			pollInterval = d
		}
	}

	taskScheduler = scheduler.NewScheduler(store, scheduler.SchedulerConfig{
		PollInterval: pollInterval,
	}, logger)

	// Register job definitions.
	// Todo sync — hourly background sync from external task providers.
	todoProviders := []dashboard.TodoProvider{
		dashboard.NewTodoistProvider(todoistClient, todoistClient, logger),
	}
	todoSyncHandler := dashboard.NewTodoSyncHandler(store, todoProviders, registrySkillChecker{registry}, logger)
	taskScheduler.RegisterJob(scheduler.JobDefinition{
		Name:     "todo_sync",
		CronExpr: "0 * * * *", // every hour
		Enabled:  true,
		CreateTasks: func(ctx context.Context) []domain.Task {
			return []domain.Task{{
				Type:           "todo.sync",
				Payload:        "{}",
				Capabilities:   "storage",
				MaxAttempts:    2,
				ScheduledAt:    time.Now(),
				DeleteAfterRun: false,
			}}
		},
	})

	taskScheduler.RegisterJob(handlers.ReminderJob(store, logger))
	taskScheduler.RegisterJob(handlers.InsightJob(store, cfg.Skills.Insights, logger))
	taskScheduler.RegisterJob(handlers.InsightCleanupJob(cfg.Skills.Insights))
	taskScheduler.RegisterJob(handlers.TechFactJob(store, cfg.TechFacts, logger))
	taskScheduler.RegisterJob(handlers.HeartbeatJob(cfg.Heartbeat))
	taskScheduler.RegisterJob(handlers.AgentJobsJob(store, logger))

	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := taskScheduler.Start(ctx); err != nil && ctx.Err() == nil {
			logger.Error("task scheduler error", zap.Error(err))
		}
	}()

	// --- Local Worker ---
	workerCaps := []string{"storage", "llm", "telegram"}
	concurrency := cfg.Scheduler.Concurrency
	if concurrency <= 0 {
		concurrency = 2
	}

	var workspaceRuntime atomic.Pointer[workspace.Service]
	mgr.SetWorkspaceBookmark(func(ctx context.Context, owner, message string) (int64, bool, error) {
		if current := workspaceRuntime.Load(); current != nil {
			return current.RememberLegacyAnswer(ctx, store, owner, message)
		}
		return 0, false, nil
	})
	mgr.SetWorkspaceDelivery(func(ctx context.Context, owner, text string) (diagnostics.Result, error) {
		current := workspaceRuntime.Load()
		if current == nil {
			checkErr := sqlite.ErrWorkspaceSwitching
			return diagnostics.DefaultResult(checkErr), checkErr
		}
		if scope, ok := diagnostics.ScopeFrom(ctx); ok && scope.OwnerID != "" && scope.OwnerID != owner {
			checkErr := conversations.ErrNotFound
			return diagnostics.DefaultResult(checkErr), checkErr
		}
		key := "delivery-" + uuid.NewString()
		if task := scheduler.TaskIDFrom(ctx); task > 0 {
			key = fmt.Sprintf("scheduler-%d", task)
		}
		appended, checkErr := current.StoreLegacyDelivery(ctx, store, owner, key, text)
		if checkErr != nil {
			return diagnostics.DefaultResult(checkErr), checkErr
		}
		if appended {
			if old := mgr.GetWebChat(); old != nil {
				_ = old.SendMessage(ctx, "web:"+owner, security.RedactSensitiveText(text)) //nolint:errcheck // The durable delivery has committed; the old live socket is optional.
			}
		}
		return diagnostics.Success(diagnostics.VerifyResourceReadback, "workspace-transcript-v1", time.Now()), nil
	})
	store.SetWorkspaceHistoryReader(func(ctx context.Context, owner string, before int64, limit int) ([]domain.ChatMessage, error) {
		current := workspaceRuntime.Load()
		if current == nil {
			return nil, sqlite.ErrWorkspaceSwitching
		}
		return current.LegacyPage(ctx, owner, before, limit)
	})

	worker := scheduler.NewWorker(store, scheduler.WorkerConfig{
		Capabilities: workerCaps,
		Concurrency:  concurrency,
		PollInterval: 5 * time.Second,
	}, logger)
	worker.SetEventBus(bus)
	worker.SetDiagnostics(diagnosticService)

	// Register task handlers.
	worker.Register(handlers.NewReminderFireHandler(store, mgr))

	insightProvider := resolveJobProvider(cfg.Skills.Insights.Model, llmProvider, cfg.Ollama, httpClient, logger, "insight")
	insightHandler := handlers.NewInsightGenerateHandler(store, insightProvider, cfg.Skills.Insights, logger)
	if cfg.Skills.Insights.Delivery {
		insightHandler.SetSender(mgr)
	}
	worker.Register(insightHandler)

	worker.Register(handlers.NewInsightCleanupHandler(store))

	// Self-improvement: review hard turns and record reusable lessons.
	// (Handler constructed earlier so config hot-reload can toggle it.)
	worker.Register(skillReviewHandler)

	techfactProvider := resolveJobProvider(cfg.TechFacts.Model, llmProvider, cfg.Ollama, httpClient, logger, "techfact")
	techFactHandler := handlers.NewTechFactAnalyzeHandler(store, techfactProvider, logger)
	if cfg.TechFacts.Delivery {
		techFactHandler.SetSender(mgr)
	}
	worker.Register(techFactHandler)

	// Agent job handler — user-defined scheduled LLM tasks. Runs on a SEPARATE
	// worker (capability "agent_job") so a long agentic job can't starve the
	// lightweight scheduled tasks (reminders, heartbeat) on the main worker pool.
	// Uses the routing provider directly so per-job RouteHints (model / cheap
	// wake-gate) resolve.
	agentJobWorker := scheduler.NewWorker(store, scheduler.WorkerConfig{
		Capabilities: []string{"agent_job"},
		Concurrency:  2,
		PollInterval: 5 * time.Second,
	}, logger)
	agentJobWorker.SetEventBus(bus)
	agentJobWorker.SetDiagnostics(diagnosticService)
	sshJobHandler := handlers.NewAgentJobHandler(store, llmProvider, registry, bus, mgr, logger)
	sshJobHandler.SetDiagnostics(diagnosticService)
	sshJobHandler.SetRemoteAccess(remoteAccessService)
	agentJobWorker.Register(sshJobHandler)

	// Claude export import — runs on its own worker (capability "import",
	// concurrency 1) so a long import cannot starve other background tasks and two
	// imports never run at once. Triggered admin-only from the dashboard, never a
	// channel. embedder may be nil (FTS-only archive).
	if err := os.MkdirAll(paths.ImportsDir(), 0o700); err != nil {
		logger.Warn("failed to create imports dir", zap.String("dir", paths.ImportsDir()), zap.Error(err))
	}
	// Reap staged export zips orphaned by a terminal-failed or crashed import, before
	// the worker claims anything (so it never races a live task).
	if _, err := handlers.SweepStagedImports(ctx, store, paths.ImportsDir(), logger); err != nil {
		logger.Warn("failed to sweep staged imports", zap.Error(err))
	}
	importWorker := scheduler.NewWorker(store, scheduler.WorkerConfig{
		Capabilities: []string{"import"},
		Concurrency:  1,
		PollInterval: 5 * time.Second,
	}, logger)
	importWorker.SetEventBus(bus)
	importWorker.SetDiagnostics(diagnosticService)
	importWorker.Register(handlers.NewImportClaudeExportHandler(store, embedder, bus, logger))
	importWorker.Register(handlers.NewImportReindexHandler(store, embedder, bus, logger))
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := importWorker.Start(ctx); err != nil && ctx.Err() == nil {
			logger.Error("import worker error", zap.Error(err))
		}
	}()

	if cfg.Heartbeat.Enabled {
		heartbeatProvider := resolveJobProvider("", llmProvider, cfg.Ollama, httpClient, logger, "heartbeat")
		worker.Register(handlers.NewHeartbeatHandler(store, heartbeatProvider, mgr, logger))
	}

	// Bookmark refinement handler — LLM summarization of bookmarked facts.
	{
		refineProvider := resolveJobProvider("", llmProvider, cfg.Ollama, httpClient, logger, "bookmark_refine")
		worker.Register(handlers.NewRefineBookmarkHandler(store, refineProvider, logger))
	}

	// Register todo sync task handler.
	worker.Register(todoSyncHandler)

	// Assistant priority message queue loop (processes steer/followUp injections).
	wg.Add(1)
	go func() {
		defer wg.Done()
		asst.Run(ctx)
	}()

	// WebSocket hub for real-time dashboard updates.
	wsHub := dashboard.NewWSHub(logger)
	wsHub.RegisterEventSubscribers(bus)

	var webWorkspace *workspace.Service
	compatibilityRequired, fenceErr := store.WorkspaceHistoryRequiresAdapter(ctx)
	if fenceErr != nil {
		logger.Error("reading web history writer state", zap.Error(fenceErr))
	}
	if (cfg.Server.Enabled && cfg.Server.WorkspaceEnabled || compatibilityRequired) && authService != nil {
		if cfg.Storage.Path == "" || cfg.Storage.Path == ":memory:" {
			logger.Warn("web workspace requires persistent storage")
		} else {
			webWorkspace, err = workspace.Open(ctx, cfg.Storage.Path+".workspace.sqlite", store, routingProvider, registry, cfg.App.SystemPrompt)
			if err != nil {
				logger.Error("web workspace initialization failed", zap.Error(err))
			}
		}
	}
	if webWorkspace != nil {
		workspaceRuntime.Store(webWorkspace)
		if cfg.Server.Enabled && cfg.Server.WorkspaceEnabled {
			repositories := make([]workspace.RegisteredRepositoryConfig, 0, len(cfg.Server.WorkspaceRepositories)+1)
			for _, item := range cfg.Server.WorkspaceRepositories {
				test := item.Test
				if len(test) == 0 {
					test = cfg.Server.WorkspaceCodingTest
				}
				repositories = append(repositories, workspace.RegisteredRepositoryConfig{ID: item.ID, Label: item.Label, Owner: item.Owner, Root: item.Root, Test: test})
			}
			if cfg.Server.WorkspaceProjectRoot != "" || cfg.Server.WorkspaceProjectOwner != "" {
				repositories = append(repositories, workspace.RegisteredRepositoryConfig{ID: "default", Owner: cfg.Server.WorkspaceProjectOwner, Root: cfg.Server.WorkspaceProjectRoot, Test: cfg.Server.WorkspaceCodingTest})
			}
			if err := webWorkspace.OpenRepositories(ctx, cfg.Storage.Path, cfg.Server.WorkspaceCodingSocket, cfg.Server.WorkspaceCodingImage, repositories); err != nil {
				logger.Error("web workspace repository setup failed", zap.Error(err))
			}
		}
		defer func() {
			if err := webWorkspace.Close(); err != nil {
				logger.Warn("workspace close failed", zap.Error(err))
			}
		}()
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := webWorkspace.Run(ctx); err != nil && ctx.Err() == nil {
				logger.Error("workspace runtime failed", zap.Error(err))
			}
		}()
	}

	// Dashboard server (optional)
	if cfg.Server.Enabled {
		staticFS, err := ui.DistFS()
		if err != nil {
			logger.Fatal("failed to load dashboard UI", zap.Error(err))
		}
		var dashSkillMgr dashboard.ExternalSkillManager
		if extMgr != nil {
			dashSkillMgr = &extSkillMgrAdapter{mgr: extMgr}
		}

		dashSrv := dashboard.New(dashboard.Config{
			Workspace:                  webWorkspace,
			WorkspaceCompatibilityOnly: !cfg.Server.WorkspaceEnabled,
			Diagnostics:                diagnosticService,
			DiagnosticRuntime:          diagnosticRuntime,
			DiagnosticMetrics:          diagnosticMetrics(cfg, diagnosticService),
			Address:                    cfg.Server.Address,
			Store:                      store,
			Registry:                   registry,
			StaticFS:                   staticFS,
			Logger:                     logger,
			TaskScheduler:              taskScheduler,
			WorkerToken:                cfg.Scheduler.WorkerToken,
			ConfigStore:                cfgStore,
			AuthService:                authService,
			ChannelManager:             mgr,
			WSHub:                      wsHub,
			WebChat:                    mgr,
			GoogleClient:               dashboardGoogleClient,
			SlackClient:                dashboardSlackClient,
			SkillManager:               dashSkillMgr,
			TodoProviders:              todoProviders,
			CredentialManager:          credStore,
			RemoteAccess:               remoteAccessService,
			MCP:                        mcpService, MCPOAuthRedirect: cfg.Skills.MCP.OAuthRedirect,
			Embedder:       embedder,
			HTTPArtifacts:  httpArtifactStore, // nil unless downloads enabled + auth wired
			StandingGrants: store,

			TelegramBusiness:          businessService,
			BusinessProfile:           businessGenerator.Descriptor,
			BusinessMedia:             businessMedia,
			BusinessSources:           mgr,
			BusinessEncryptionEnabled: cfgStore.EncryptionEnabled(),
			ModelManager:              modelManager, ModelHTTPClient: llmHTTPClient, LegacyModelSettings: legacySettings, LegacyClassifierActive: legacyClassifierActive,
		})
		wg.Add(1)
		go func() {
			defer wg.Done()
			logger.Info("dashboard server starting", zap.String("address", cfg.Server.Address))
			if err := dashSrv.Start(ctx); err != nil && ctx.Err() == nil {
				logger.Error("dashboard server error", zap.Error(err))
			}
		}()
	}

	logger.Info("starting iulita", zap.String("version", version.String()))
	if err := mgr.StartAll(ctx, func(ctx context.Context, msg channel.IncomingMessage) (string, error) {
		if _, web := domain.WebConversationOwner(msg.ChatID); web {
			return workspace.RouteLegacyWeb(ctx, store, workspaceRuntime.Load(), cfg.Server.WorkspaceEnabled, msg, asst.HandleMessage)
		}
		if mobileService != nil {
			response, handled, err := mobileService.HandleExternal(ctx, msg)
			if handled {
				return response, err
			}
		}
		return asst.HandleMessage(ctx, msg)
	}); err != nil {
		logger.Fatal("failed to start channel manager", zap.Error(err))
	}
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := agentJobWorker.Start(ctx); err != nil && ctx.Err() == nil {
			logger.Error("agent job worker error", zap.Error(err))
		}
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := worker.Start(ctx); err != nil && ctx.Err() == nil {
			logger.Error("worker error", zap.Error(err))
		}
	}()

	<-ctx.Done()
	logger.Info("shutdown signal received, stopping services...")

	// Phase 1: Stop accepting new messages and fence diagnostic dispatch.
	if diagnosticRuntime != nil {
		diagnosticRuntime.Close()
	}
	logger.Info("shutdown: stopping channel instances")
	mgr.StopAll()

	// Phase 2: Wait for assistant background goroutines (tech analysis, insight reinforcement).
	logger.Info("shutdown: waiting for assistant background tasks")
	asst.Shutdown()

	// Phase 3: Wait for miscellaneous background goroutines (embedding backfill, etc.).
	logger.Info("shutdown: waiting for background goroutines")
	wgBackground.Wait()

	// Phase 4: Close embedding provider.
	if closer, ok := embedder.(interface{ Close() }); ok {
		closer.Close()
	}

	closeModelRuntime(modelManager, logger)

	// Phase 5: Wait for async event handlers to finish.
	logger.Info("shutdown: waiting for event bus")
	bus.Shutdown()

	// Phase 6: Wait for scheduler, worker, and dashboard with timeout.
	logger.Info("shutdown: waiting for scheduler, worker, dashboard")
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		logger.Info("all background services stopped")
	case <-time.After(10 * time.Second):
		logger.Warn("shutdown timeout exceeded, forcing exit")
	}

	// Phase 7: Close storage last (after all components have stopped).
	closeDiagnostics(diagnosticService, logger)
	if err := store.Close(); err != nil {
		logger.Error("failed to close storage", zap.Error(err))
	}

	logger.Info("iulita stopped")
}

// extSkillMgrAdapter adapts skillmgr.Manager to dashboard.ExternalSkillManager.
type extSkillMgrAdapter struct {
	mgr *skillmgr.Manager
}

func (a *extSkillMgrAdapter) ListInstalled(ctx context.Context) ([]domain.InstalledSkill, error) {
	return a.mgr.ListInstalled(ctx)
}
func (a *extSkillMgrAdapter) GetInstalled(ctx context.Context, slug string) (*domain.InstalledSkill, error) {
	return a.mgr.GetInstalled(ctx, slug)
}
func (a *extSkillMgrAdapter) Install(ctx context.Context, source, ref string) (*domain.InstalledSkill, []string, error) {
	return a.mgr.Install(ctx, source, ref)
}
func (a *extSkillMgrAdapter) InstallAuthored(ctx context.Context, slug, name, description, body string, triggers []string) (*domain.InstalledSkill, []string, error) {
	return a.mgr.InstallAuthored(ctx, slug, name, description, body, triggers)
}
func (a *extSkillMgrAdapter) Uninstall(ctx context.Context, slug string) error {
	return a.mgr.Uninstall(ctx, slug)
}
func (a *extSkillMgrAdapter) Enable(ctx context.Context, slug string) error {
	return a.mgr.Enable(ctx, slug)
}
func (a *extSkillMgrAdapter) Disable(ctx context.Context, slug string) error {
	return a.mgr.Disable(ctx, slug)
}
func (a *extSkillMgrAdapter) ResolveMarketplace(ctx context.Context, source, ref string) (*dashboard.ExternalSkillDetail, error) {
	r, err := a.mgr.ResolveMarketplace(ctx, source, ref)
	if err != nil {
		return nil, err
	}
	return &dashboard.ExternalSkillDetail{
		Slug:             r.Slug,
		Name:             r.Name,
		Version:          r.Version,
		Description:      r.Description,
		Author:           r.Author,
		OwnerDisplayName: r.OwnerDisplayName,
		Tags:             r.Tags,
		Source:           r.Source,
		SourceRef:        r.SourceRef,
		Downloads:        r.Downloads,
		Stars:            r.Stars,
		UpdatedAt:        r.UpdatedAt,
	}, nil
}

func (a *extSkillMgrAdapter) Search(ctx context.Context, source, query string, limit int) ([]dashboard.ExternalSkillResult, error) {
	refs, err := a.mgr.Search(ctx, source, query, limit)
	if err != nil {
		return nil, err
	}
	results := make([]dashboard.ExternalSkillResult, len(refs))
	for i, r := range refs {
		results[i] = dashboard.ExternalSkillResult{
			Slug:        r.Slug,
			Name:        r.Name,
			Version:     r.Version,
			Description: r.Description,
			Author:      r.Author,
			Tags:        r.Tags,
			Source:      r.Source,
			SourceRef:   r.SourceRef,
			Downloads:   r.Downloads,
			Stars:       r.Stars,
			UpdatedAt:   r.UpdatedAt,
		}
	}
	return results, nil
}

func buildLogger(cfg config.LogConfig, consoleMode bool, logFile string) (*zap.Logger, error) {
	level, err := zapcore.ParseLevel(cfg.Level)
	if err != nil {
		level = zapcore.InfoLevel
	}

	encoding := cfg.Encoding
	if encoding == "" {
		encoding = "console"
	}

	outputPaths := []string{"stdout"}
	errorPaths := []string{"stderr"}
	if consoleMode {
		// In console mode, redirect logs to file to avoid interfering with TUI.
		outputPaths = []string{logFile}
		errorPaths = []string{logFile}
	}

	zapCfg := zap.Config{
		Level:            zap.NewAtomicLevelAt(level),
		Encoding:         encoding,
		OutputPaths:      outputPaths,
		ErrorOutputPaths: errorPaths,
		EncoderConfig:    zap.NewProductionEncoderConfig(),
	}

	if encoding == "console" {
		zapCfg.EncoderConfig = zap.NewDevelopmentEncoderConfig()
	}

	logger, err := zapCfg.Build()
	if err != nil {
		return nil, err
	}

	if consoleMode {
		// Redirect stderr and standard log to file so nothing leaks into
		// the TUI. This catches telegram-bot-api (log.Println), net/http,
		// panics, and runtime errors. We do NOT touch stdout/fd1 because
		// bubbletea needs it for rendering.
		if f, fErr := os.OpenFile(logFile, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0644); fErr == nil {
			log.SetOutput(f)
			os.Stderr = f
			// Redirect fd 2 at OS level so Go runtime panics and C libs
			// also write to the log file instead of the terminal.
			dupFd(int(f.Fd()), 2) //nolint:errcheck
		}
	}

	return logger, nil
}

// resolveJobProvider picks a provider for a background job based on the "model" config field.
// "ollama" → uses Ollama if configured, otherwise falls back to the default provider.
func resolveJobProvider(model string, defaultProvider llm.Provider, ollamaCfg config.OllamaConfig, httpClient *http.Client, logger *zap.Logger, jobName string) llm.Provider {
	return llm.NewTaskProvider(defaultProvider, model, jobName)
}

// backfillEmbeddings generates embeddings for facts/insights that don't have them yet.
func backfillEmbeddings(ctx context.Context, store *sqlite.Store, embedder llm.EmbeddingProvider, logger *zap.Logger) {
	const batchSize = 32

	// Backfill facts.
	for {
		facts, err := store.FactsWithoutEmbeddings(ctx, batchSize)
		if err != nil || len(facts) == 0 {
			break
		}
		texts := make([]string, len(facts))
		for i, f := range facts {
			texts[i] = f.Content
		}
		vecs, err := embedder.Embed(ctx, texts)
		if err != nil {
			logger.Error("backfill: failed to embed facts", zap.Error(err))
			break
		}
		for i, f := range facts {
			if i < len(vecs) {
				if err := store.SaveFactVector(ctx, f.ID, vecs[i]); err != nil {
					logger.Debug("backfill: failed to save fact vector", zap.Int64("id", f.ID), zap.Error(err))
				}
			}
		}
		logger.Info("backfilled fact embeddings", zap.Int("count", len(facts)))
		if len(facts) < batchSize {
			break
		}
	}

	// Backfill insights.
	for {
		insights, err := store.InsightsWithoutEmbeddings(ctx, batchSize)
		if err != nil || len(insights) == 0 {
			break
		}
		texts := make([]string, len(insights))
		for i, ins := range insights {
			texts[i] = ins.Content
		}
		vecs, err := embedder.Embed(ctx, texts)
		if err != nil {
			logger.Error("backfill: failed to embed insights", zap.Error(err))
			break
		}
		for i, ins := range insights {
			if i < len(vecs) {
				if err := store.SaveInsightVector(ctx, ins.ID, vecs[i]); err != nil {
					logger.Debug("backfill: failed to save insight vector", zap.Int64("id", ins.ID), zap.Error(err))
				}
			}
		}
		logger.Info("backfilled insight embeddings", zap.Int("count", len(insights)))
		if len(insights) < batchSize {
			break
		}
	}
}

// registerConfigReload subscribes to config.changed events and applies runtime updates.
// Core keys have explicit handlers; skill keys are dispatched to the registry.
// resolveLightRoute decides the provider for the "light" (cheap-task) route.
// Shared by the startup wiring and the hot-reload handler so the decision lives
// in one tested place. Returns the resolved provider name (for logging), the
// provider, and set=true only when the route should be installed; set=false
// means "no light route" (disabled or provider not registered) so light tasks
// fall through to the default provider. An empty name defaults to "claude-haiku".
func resolveLightRoute(enabled bool, providerName string, providerMap map[string]llm.Provider) (name string, provider llm.Provider, set bool) {
	name = providerName
	if name == "" {
		name = "claude-haiku"
	}
	if !enabled {
		return name, nil, false
	}
	if p := providerMap[name]; p != nil {
		return name, p, true
	}
	return name, nil, false
}

// visionProviderPreference lists registered provider names that can accept image
// attachments, best first. Claude (full + haiku) sends image blocks; DeepSeek,
// OpenAI (lightweight provider) and Ollama here do not.
var visionProviderPreference = []string{"claude", "claude-haiku"}

// pickVisionProvider returns the best available vision-capable provider for the
// "vision" route, or ("", nil) if none is registered.
func pickVisionProvider(providerMap map[string]llm.Provider) (string, llm.Provider) {
	for _, name := range visionProviderPreference {
		if p := providerMap[name]; p != nil {
			return name, p
		}
	}
	return "", nil
}

func registerConfigReload(bus *eventbus.Bus, cfgStore *config.Store, asst *assistant.Assistant, skillReviewHandler *handlers.SkillReviewHandler, store *sqlite.Store, registry *skill.Registry, claudeProvider *claude.Provider, deepseekProvider *deepseekllm.Provider, routingProvider *llm.RoutingProvider, providerMap map[string]llm.Provider, extMgr *skillmgr.Manager, logger *zap.Logger) {
	// Bridge credential changes to skills. Credential-backed skill secrets (e.g.
	// skills.todoist.api_token) live only in the credentials table, so the
	// config-overrides replay never reaches them. ReplayCredentials fires
	// CredentialChanged for each at startup; without this bridge the owning skill
	// never picks up its token and stays inactive until the next runtime change.
	bus.Subscribe(eventbus.CredentialChanged, func(_ context.Context, evt eventbus.Event) error {
		p, ok := evt.Payload.(eventbus.CredentialChangedPayload)
		if !ok || !strings.HasPrefix(p.Name, "skills.") {
			return nil
		}
		val, found := cfgStore.GetEffective(p.Name)
		registry.DispatchConfigChanged(p.Name, val, !found || val == "")
		logger.Info("dispatched credential to skill", zap.String("key", p.Name), zap.Bool("present", found && val != ""))
		return nil
	})

	bus.Subscribe(eventbus.ConfigChanged, func(_ context.Context, evt eventbus.Event) error {
		p, ok := evt.Payload.(eventbus.ConfigChangedPayload)
		if !ok {
			return nil
		}

		if cfgStore.ModelWriteProtected(p.Key) {
			return nil
		}
		switch p.Key {
		case "claude.thinking":
			if val, ok := cfgStore.Get("claude.thinking"); ok {
				switch strings.ToLower(val) {
				case "low":
					asst.SetThinkingBudget(1024)
				case "medium":
					asst.SetThinkingBudget(4096)
				case "high":
					asst.SetThinkingBudget(16000)
				default:
					asst.SetThinkingBudget(0)
				}
				logger.Info("hot-reloaded claude.thinking", zap.String("value", val))
			} else {
				base := cfgStore.Base()
				switch strings.ToLower(base.Claude.Thinking) {
				case "low":
					asst.SetThinkingBudget(1024)
				case "medium":
					asst.SetThinkingBudget(4096)
				case "high":
					asst.SetThinkingBudget(16000)
				default:
					asst.SetThinkingBudget(0)
				}
			}

		case "claude.model":
			if claudeProvider != nil {
				if val, ok := cfgStore.Get("claude.model"); ok && val != "" {
					claudeProvider.UpdateModel(val)
					logger.Info("hot-reloaded claude.model", zap.String("value", val))
				} else {
					claudeProvider.UpdateModel(cfgStore.Base().Claude.Model)
					logger.Info("claude.model reverted to default")
				}
			}

		case "claude.max_tokens":
			if claudeProvider != nil {
				if val, ok := cfgStore.Get("claude.max_tokens"); ok {
					if n, err := strconv.Atoi(val); err == nil && n > 0 {
						claudeProvider.UpdateMaxTokens(n)
						logger.Info("hot-reloaded claude.max_tokens", zap.Int("value", n))
					}
				} else {
					claudeProvider.UpdateMaxTokens(cfgStore.Base().Claude.MaxTokens)
					logger.Info("claude.max_tokens reverted to default")
				}
			}

		case "deepseek.model":
			if deepseekProvider != nil {
				if val, ok := cfgStore.Get("deepseek.model"); ok && val != "" {
					deepseekProvider.UpdateModel(val)
					logger.Info("hot-reloaded deepseek.model", zap.String("value", val))
				} else {
					deepseekProvider.UpdateModel(cfgStore.Base().DeepSeek.Model)
					logger.Info("deepseek.model reverted to default")
				}
			}

		case "deepseek.max_tokens":
			if deepseekProvider != nil {
				if val, ok := cfgStore.Get("deepseek.max_tokens"); ok {
					if n, err := strconv.Atoi(val); err == nil && n > 0 {
						deepseekProvider.UpdateMaxTokens(n)
						logger.Info("hot-reloaded deepseek.max_tokens", zap.Int("value", n))
					}
				} else {
					deepseekProvider.UpdateMaxTokens(cfgStore.Base().DeepSeek.MaxTokens)
					logger.Info("deepseek.max_tokens reverted to default")
				}
			}

		case "routing.default_provider":
			// Live-switch the active LLM (e.g. claude -> deepseek) from the
			// dashboard. Requires routing to be active (>=2 providers) so a
			// *RoutingProvider exists.
			if routingProvider == nil {
				logger.Warn("routing.default_provider changed but routing is inactive (only one provider); restart after configuring a second provider")
				break
			}
			name, ok := cfgStore.Get("routing.default_provider")
			if !ok || name == "" {
				name = cfgStore.Base().Routing.DefaultProvider
			}
			if p, ok := providerMap[name]; ok {
				routingProvider.SetDefault(p)
				logger.Info("hot-reloaded routing.default_provider", zap.String("provider", name))
			} else {
				logger.Warn("routing.default_provider not available; unchanged",
					zap.String("requested", name))
			}

		case "routing.light_provider", "routing.light_enabled":
			// Live-update which provider handles light/cheap tasks (or disable it).
			if routingProvider == nil {
				logger.Warn("routing.light_* changed but routing is inactive (single provider); restart after configuring a second provider")
				break
			}
			base := cfgStore.Base().Routing
			lightEnabled := base.LightEnabled
			if v, ok := cfgStore.Get("routing.light_enabled"); ok {
				lightEnabled = strings.EqualFold(v, "true")
			}
			lightName := base.LightProvider
			if v, ok := cfgStore.Get("routing.light_provider"); ok && v != "" {
				lightName = v
			}
			name, lightProv, set := resolveLightRoute(lightEnabled, lightName, providerMap)
			switch {
			case !lightEnabled:
				routingProvider.SetRoute(llm.RouteHintCheap, nil)
				logger.Info("light-task routing disabled; cheap tasks use the default provider")
			case set:
				routingProvider.SetRoute(llm.RouteHintCheap, lightProv)
				logger.Info("hot-reloaded light-task provider", zap.String("provider", name))
			default:
				routingProvider.SetRoute(llm.RouteHintCheap, nil)
				logger.Warn("routing.light_provider not available; light tasks use the default provider",
					zap.String("requested", name))
			}

		case "skills.memory.half_life_days":
			if val, ok := cfgStore.Get("skills.memory.half_life_days"); ok {
				if days, err := parseFloat(val); err == nil && days > 0 {
					store.SetHalfLifeDays(days)
					logger.Info("hot-reloaded memory.half_life_days", zap.Float64("value", days))
				}
			} else {
				store.SetHalfLifeDays(cfgStore.Base().Skills.Memory.HalfLifeDays)
			}

		case "skills.memory.mmr_lambda":
			if val, ok := cfgStore.Get("skills.memory.mmr_lambda"); ok {
				if lambda, err := parseFloat(val); err == nil {
					store.SetMMRLambda(lambda)
					logger.Info("hot-reloaded memory.mmr_lambda", zap.Float64("value", lambda))
				}
			} else {
				store.SetMMRLambda(cfgStore.Base().Skills.Memory.MMRLambda)
			}

		case "skills.external.allow_shell":
			if extMgr != nil {
				val, _ := cfgStore.Get(p.Key)
				v := strings.EqualFold(val, "true")
				extMgr.SetAllowShell(v)
				logger.Info("hot-reloaded skills.external.allow_shell", zap.Bool("value", v))
			}
		case "skills.external.allow_docker":
			if extMgr != nil {
				val, _ := cfgStore.Get(p.Key)
				v := strings.EqualFold(val, "true")
				extMgr.SetAllowDocker(v)
				logger.Info("hot-reloaded skills.external.allow_docker", zap.Bool("value", v))
			}
		case "skills.external.allow_wasm":
			if extMgr != nil {
				val, _ := cfgStore.Get(p.Key)
				v := strings.EqualFold(val, "true")
				extMgr.SetAllowWASM(v)
				logger.Info("hot-reloaded skills.external.allow_wasm", zap.Bool("value", v))
			}

		case "skills.selfimprove.enabled", "skills.selfimprove.complexity_threshold":
			base := cfgStore.Base().Skills.SelfImprove
			enabled := base.Enabled
			if v, ok := cfgStore.Get("skills.selfimprove.enabled"); ok {
				enabled = strings.EqualFold(v, "true")
			}
			threshold := base.ComplexityThreshold
			if v, ok := cfgStore.Get("skills.selfimprove.complexity_threshold"); ok {
				if n, err := strconv.Atoi(v); err == nil {
					threshold = n
				}
			}
			asst.SetSelfImprove(enabled, threshold) // enqueue-side gate
			if skillReviewHandler != nil {
				skillReviewHandler.SetEnabled(enabled) // consume-side gate (else toggling on no-ops)
			}
			logger.Info("hot-reloaded selfimprove gate", zap.Bool("enabled", enabled), zap.Int("threshold", threshold))

		case "skills.selfimprove.propose_skills":
			propose := cfgStore.Base().Skills.SelfImprove.ProposeSkills
			if v, ok := cfgStore.Get("skills.selfimprove.propose_skills"); ok {
				propose = strings.EqualFold(v, "true")
			}
			if skillReviewHandler != nil {
				skillReviewHandler.SetProposeSkills(propose)
			}
			logger.Info("hot-reloaded selfimprove.propose_skills", zap.Bool("enabled", propose))

		default:
			// Dispatch skill config changes to the registry.
			if strings.HasPrefix(p.Key, "skills.") {
				val, found := cfgStore.Get(p.Key)
				if p.Key == "skills.translate.enabled" {
					val, found = cfgStore.GetEffective(p.Key)
				}
				registry.DispatchConfigChanged(p.Key, val, !found)
				if found {
					logger.Info("hot-reloaded skill config", zap.String("key", p.Key))
				} else {
					logger.Info("skill config reverted to default", zap.String("key", p.Key))
				}
			} else {
				logger.Debug("config changed (no hot-reload handler)", zap.String("key", p.Key))
			}
		}

		return nil
	})
	logger.Info("config hot-reload subscriber registered")
}

// effectiveTelegramToken returns the DB-stored token if available, else the base config value.
// This ensures that tokens set via dashboard (stored encrypted in DB) are used at startup
// even when config.toml doesn't have the token (zero-config / Docker flow).
func effectiveTelegramToken(cfgStore *config.Store, baseToken string) string {
	if val, ok := cfgStore.GetEffective("telegram.token"); ok && val != "" {
		return val
	}
	return baseToken
}

func parseFloat(s string) (float64, error) {
	var f float64
	_, err := fmt.Sscanf(s, "%f", &f)
	return f, err
}

// runDownloadModel pre-fetches the ONNX embedding model into a target directory.
// Usage: iulita download-model [dir] [model]. dir defaults to the resolved
// ModelsDir; model defaults to the compiled-in default embedding model.
func runDownloadModel(args []string) {
	paths := config.ResolvePaths()
	modelDir := paths.ModelsDir()
	model := ""
	if len(args) > 0 && args[0] != "" {
		modelDir = args[0]
	}
	if len(args) > 1 {
		model = args[1]
	}

	logger, err := zap.NewDevelopment()
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to init logger: %v\n", err)
		os.Exit(1)
	}

	_, dlErr := onnx.Download(modelDir, model, logger)
	logger.Sync() //nolint:errcheck,gosec // stderr/stdout sync error is not actionable here
	if dlErr != nil {
		fmt.Fprintf(os.Stderr, "failed to download model: %v\n", dlErr)
		os.Exit(1)
	}
}

func runDoctor() {
	paths := config.ResolvePaths()
	configPath := ""
	if v := os.Getenv("IULITA_CONFIG"); v != "" {
		configPath = v
	}
	if configPath == "" {
		xdgConfig := paths.ConfigFile()
		if _, err := os.Stat(xdgConfig); err == nil {
			configPath = xdgConfig
		} else if _, err := os.Stat("config.toml"); err == nil {
			configPath = "config.toml"
		}
	}
	cfg, _, _, err := config.Load(configPath, paths)
	if err != nil {
		fmt.Fprintf(os.Stderr, "failed to load config: %v\n", err)
		os.Exit(1)
	}

	doc := doctor.New()
	doc.AddCheck(doctor.CheckSQLite(cfg.Storage.Path))
	telegramBase := &http.Client{Transport: buildTransport(cfg.Proxy.URL, zap.NewNop())}
	doc.AddCheck(doctor.CheckTelegramRoute(cfg.Telegram.Token, cfg.Telegram.TestEnvironment, telegramBase, cfg.Telegram.ProxyURL))
	doc.AddCheck(doctor.CheckClaude(cfg.Claude.APIKey, cfg.Claude.Model))
	doc.AddCheck(doctor.CheckOllama(cfg.Ollama.URL))
	if cfg.Server.Enabled {
		doc.AddCheck(doctor.CheckDashboard(cfg.Server.Address))
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	results := doc.RunAll(ctx)
	doc.PrintResults(os.Stdout, results)

	for _, r := range results {
		if r.Status == "FAIL" {
			os.Exit(1)
		}
	}
}

// bootstrapAdminUser creates the default admin user if no users exist yet,
// and ensures the configured Telegram allowed_ids are bound to the admin user.
func bootstrapAdminUser(ctx context.Context, store *sqlite.Store, telegramIDs []int64, logger *zap.Logger) error {
	users, err := store.ListUsers(ctx)
	if err != nil {
		return fmt.Errorf("listing users: %w", err)
	}

	var adminID string

	if len(users) == 0 {
		// First run — create admin user.
		hash, err := auth.HashPassword("admin")
		if err != nil {
			return fmt.Errorf("hashing default password: %w", err)
		}

		admin := &domain.User{
			ID:             uuid.Must(uuid.NewV7()).String(),
			Username:       "admin",
			PasswordHash:   hash,
			Role:           domain.RoleAdmin,
			DisplayName:    "Admin",
			Timezone:       "UTC",
			MustChangePass: true,
			CreatedAt:      time.Now(),
			UpdatedAt:      time.Now(),
		}

		if err := store.CreateUser(ctx, admin); err != nil {
			return fmt.Errorf("creating admin user: %w", err)
		}
		adminID = admin.ID
		logger.Info("bootstrapped default admin user (username: admin, password: admin — change on first login)")
	} else {
		// Find first admin user for binding.
		for _, u := range users {
			if u.Role == domain.RoleAdmin {
				adminID = u.ID
				break
			}
		}
	}

	if adminID == "" || len(telegramIDs) == 0 {
		return nil
	}

	// Ensure each allowed Telegram ID is bound to admin.
	for _, tgID := range telegramIDs {
		tgUserID := strconv.FormatInt(tgID, 10)
		existing, err := store.GetUserByChannel(ctx, "telegram", tgUserID)
		if err != nil {
			logger.Error("failed to check channel binding", zap.Int64("telegram_id", tgID), zap.Error(err))
			continue
		}
		if existing != nil {
			continue // already bound
		}
		ch := &domain.UserChannel{
			UserID:        adminID,
			ChannelType:   "telegram",
			ChannelUserID: tgUserID,
			Enabled:       true,
		}
		if err := store.BindChannel(ctx, ch); err != nil {
			logger.Error("failed to bind telegram ID to admin", zap.Int64("telegram_id", tgID), zap.Error(err))
		} else {
			logger.Info("bound telegram ID to admin user", zap.Int64("telegram_id", tgID))
		}
	}

	return nil
}

// bootstrapConfigChannelInstance ensures a config-sourced channel instance exists in the DB.
// If already present, it's a no-op. Config is empty (token stays in config.toml only).
func bootstrapConfigChannelInstance(ctx context.Context, store *sqlite.Store, id, channelType, name string, enabled bool, logger *zap.Logger) error {
	existing, err := store.GetChannelInstance(ctx, id)
	if err != nil {
		return fmt.Errorf("checking channel instance %s: %w", id, err)
	}
	if existing != nil {
		// Re-enable if explicitly requested (e.g. console mode) but previously disabled.
		if enabled && !existing.Enabled {
			existing.Enabled = true
			if err := store.UpdateChannelInstance(ctx, existing); err != nil {
				logger.Warn("failed to re-enable channel instance", zap.String("id", id), zap.Error(err))
			} else {
				logger.Info("re-enabled channel instance", zap.String("id", id))
			}
		}
		return nil
	}

	ci := &domain.ChannelInstance{
		ID:      id,
		Type:    channelType,
		Name:    name,
		Config:  "{}", // token is in config.toml, not stored here
		Source:  domain.ChannelSourceConfig,
		Enabled: enabled,
	}
	if err := store.CreateChannelInstance(ctx, ci); err != nil {
		return fmt.Errorf("creating channel instance %s: %w", id, err)
	}
	logger.Info("bootstrapped config channel instance", zap.String("id", id), zap.String("type", channelType))
	return nil
}

// disableChannelInstance disables a channel instance in the DB if it exists and is enabled.
// Used to prevent leftover console instances from starting in server mode.
func disableChannelInstance(ctx context.Context, store *sqlite.Store, id string, logger *zap.Logger) {
	existing, err := store.GetChannelInstance(ctx, id)
	if err != nil || existing == nil {
		return
	}
	if existing.Enabled {
		existing.Enabled = false
		if err := store.UpdateChannelInstance(ctx, existing); err != nil {
			logger.Warn("failed to disable channel instance", zap.String("id", id), zap.Error(err))
		} else {
			logger.Info("disabled channel instance for server mode", zap.String("id", id))
		}
	}
}

func buildTransport(proxyURL string, logger *zap.Logger) *http.Transport {
	transport := http.DefaultTransport.(*http.Transport).Clone()

	if proxyURL != "" {
		u, err := url.Parse(proxyURL)
		if err != nil {
			logger.Fatal("invalid proxy URL", zap.String("url", proxyURL), zap.Error(err))
		}
		transport.Proxy = http.ProxyURL(u)
		logger.Info("using proxy from config", zap.String("proxy", proxyURL))
	} else {
		logger.Info("proxy: using standard env vars (HTTP_PROXY/HTTPS_PROXY/NO_PROXY)")
	}

	return transport
}

// httpMetricsAdapter bridges the engine's bounded hooks onto Prometheus
// metrics; a nil Metrics instance makes every observation a no-op.
type httpMetricsAdapter struct {
	m *metrics.Metrics
}

func (a httpMetricsAdapter) StepDone(method, statusClass, outcome string, seconds float64, bytesRead int64, download bool) {
	if a.m == nil {
		return
	}
	a.m.HTTPRequests.WithLabelValues(method, statusClass, outcome).Inc()
	a.m.HTTPDuration.WithLabelValues(method).Observe(seconds)
	dir := "inline"
	if download {
		dir = "download"
	}
	a.m.HTTPBytesRead.WithLabelValues(dir).Add(float64(bytesRead))
}

func (a httpMetricsAdapter) TransferAcquired() {
	if a.m != nil {
		a.m.HTTPInflight.Inc()
	}
}
func (a httpMetricsAdapter) TransferReleased() {
	if a.m != nil {
		a.m.HTTPInflight.Dec()
	}
}
func (a httpMetricsAdapter) PendingHeld() {
	if a.m != nil {
		a.m.HTTPPendingConsent.Inc()
	}
}
func (a httpMetricsAdapter) PendingReleased() {
	if a.m != nil {
		a.m.HTTPPendingConsent.Dec()
	}
}
func (a httpMetricsAdapter) ConsentAsked(reason, outcome string) {
	if a.m != nil {
		a.m.HTTPConsentAsks.WithLabelValues(reason, outcome).Inc()
	}
}
func (a httpMetricsAdapter) ArtifactBytes(op string, bytes int64) {
	if a.m != nil {
		a.m.HTTPArtifactBytes.WithLabelValues(op).Add(float64(bytes))
	}
}

// clampInt64Http bounds a configured limit to [0, max].
func clampInt64Http(v, ceiling int64) int64 {
	if v < 0 {
		return 0
	}
	if v > ceiling {
		return ceiling
	}
	return v
}

// methodSet upper-cases configured method names; empty means all allowed.
func methodSet(methods []string) map[string]bool {
	if len(methods) == 0 {
		return nil
	}
	out := make(map[string]bool, len(methods))
	for _, m := range methods {
		out[strings.ToUpper(strings.TrimSpace(m))] = true
	}
	return out
}

// portSet converts configured ports to a set; empty means all 1-65535.
func portSet(ports []int) map[int]bool {
	if len(ports) == 0 {
		return nil
	}
	out := make(map[int]bool, len(ports))
	for _, p := range ports {
		out[p] = true
	}
	return out
}
