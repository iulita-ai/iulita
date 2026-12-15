package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/knadh/koanf/parsers/toml"
	"github.com/knadh/koanf/providers/confmap"
	"github.com/knadh/koanf/providers/env"
	"github.com/knadh/koanf/providers/file"
	"github.com/knadh/koanf/v2"
)

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// WriteSentinelFile creates a sentinel file at the given path.
// When present, config.Load() skips TOML file loading (DB-managed mode).
func WriteSentinelFile(path string) error {
	return os.WriteFile(path, []byte("db-managed\n"), 0644)
}

type Config struct {
	App           AppConfig           `koanf:"app"`
	Log           LogConfig           `koanf:"log"`
	Proxy         ProxyConfig         `koanf:"proxy"`
	Telegram      TelegramConfig      `koanf:"telegram"`
	Claude        ClaudeConfig        `koanf:"claude"`
	OpenAI        OpenAIConfig        `koanf:"openai"`
	DeepSeek      DeepSeekConfig      `koanf:"deepseek"`
	ZAI           DeepSeekConfig      `koanf:"zai"` // standard metered connection; model roles live in Models settings
	Ollama        OllamaConfig        `koanf:"ollama"`
	Storage       StorageConfig       `koanf:"storage"`
	Server        ServerConfig        `koanf:"server"`
	Auth          AuthConfig          `koanf:"auth"`
	Mobile        MobileConfig        `koanf:"mobile"`
	Skills        SkillsConfig        `koanf:"skills"`
	TechFacts     TechFactsConfig     `koanf:"techfacts"`
	Scheduler     SchedulerConfig     `koanf:"scheduler"`
	Heartbeat     HeartbeatConfig     `koanf:"heartbeat"`
	Embedding     EmbeddingConfig     `koanf:"embedding"`
	Security      SecurityConfig      `koanf:"security"`
	Cost          CostConfig          `koanf:"cost"`
	Routing       RoutingConfig       `koanf:"routing"`
	Cache         CacheConfig         `koanf:"cache"`
	Notify        NotifyConfig        `koanf:"notify"`
	Metrics       MetricsConfig       `koanf:"metrics"`
	Transcription TranscriptionConfig `koanf:"transcription"`
	Diagnostics   DiagnosticsConfig   `koanf:"diagnostics"`
}

// CostConfig controls LLM cost tracking and limits.
type CostConfig struct {
	Enabled        bool                  `koanf:"enabled"`
	DailyLimitUSD  float64               `koanf:"daily_limit_usd"` // max daily spend in USD (0 = unlimited)
	AlertThreshold float64               `koanf:"alert_threshold"` // fraction (0-1) at which to warn (default: 0.8)
	Prices         map[string]ModelPrice `koanf:"prices"`          // per-model pricing
}

// ModelPrice defines cost per million tokens for a model.
type ModelPrice struct {
	InputPerMillion  float64 `koanf:"input"`  // $ per 1M input tokens (cache miss)
	OutputPerMillion float64 `koanf:"output"` // $ per 1M output tokens
	// CacheHitPerMillion is the discounted rate for cached input tokens (e.g.
	// DeepSeek context cache). Zero means "bill cache hits at InputPerMillion",
	// which preserves existing behavior for providers without a cache discount.
	CacheHitPerMillion float64 `koanf:"cache_hit"`
}

// RoutingConfig controls model routing and query classification.
type RoutingConfig struct {
	Enabled                bool          `koanf:"enabled"`
	DefaultProvider        string        `koanf:"default_provider"` // "claude", "ollama", "openai"
	Routes                 []RouteConfig `koanf:"routes"`           // hint-based routing rules
	ClassificationEnabled  bool          `koanf:"classification_enabled"`
	ClassificationProvider string        `koanf:"classification_provider"` // provider for query classification (e.g. "ollama")
	MaxActionsPerHour      int           `koanf:"max_actions_per_hour"`    // global action rate limit (0 = unlimited)
	// LightProvider is the provider name for cheap/background tasks (heartbeat,
	// context compression, recall/summarizer synthesis). Default "claude-haiku".
	// If the named provider isn't registered, light tasks fall through to the default.
	LightProvider string `koanf:"light_provider"`
	// LightEnabled toggles light-task routing. When false, all tasks use the
	// default provider. Default true (preserves prior behavior).
	LightEnabled bool `koanf:"light_enabled"`
}

// RouteConfig maps a hint to a specific provider.
type RouteConfig struct {
	Hint        string  `koanf:"hint"`        // e.g. "simple", "complex", "creative"
	Provider    string  `koanf:"provider"`    // "claude", "ollama", "openai"
	Temperature float64 `koanf:"temperature"` // optional temperature override
}

// CacheConfig controls response and embedding caching.
type CacheConfig struct {
	ResponseEnabled   bool   `koanf:"response_enabled"`    // enable LLM response cache
	ResponseTTL       string `koanf:"response_ttl"`        // Go duration, default "60m"
	ResponseMaxItems  int    `koanf:"response_max_items"`  // max cached responses (default: 1000)
	EmbeddingEnabled  bool   `koanf:"embedding_enabled"`   // enable embedding cache
	EmbeddingMaxItems int    `koanf:"embedding_max_items"` // max cached embeddings (default: 10000)
}

// NotifyConfig controls push notifications (Pushover/Ntfy).
type NotifyConfig struct {
	Provider string `koanf:"provider"` // "pushover", "ntfy", or empty (disabled)
	// Pushover
	PushoverToken   string `koanf:"pushover_token"`
	PushoverUserKey string `koanf:"pushover_user_key"`
	// Ntfy
	NtfyURL   string `koanf:"ntfy_url"`   // e.g. "https://ntfy.sh/my-topic"
	NtfyToken string `koanf:"ntfy_token"` // optional auth token
}

// MetricsConfig controls Prometheus metrics export.
type MetricsConfig struct {
	Enabled bool `koanf:"enabled"` // expose /metrics endpoint
}

// DiscordConfig holds Discord bot settings.
type DiscordConfig struct {
	Token             string   `koanf:"token"`
	AllowedChannelIDs []string `koanf:"allowed_channel_ids"` // empty = all channels
}

// TranscriptionConfig controls voice message transcription.
type TranscriptionConfig struct {
	Provider string `koanf:"provider"` // "openai" or empty (disabled)
	APIKey   string `koanf:"api_key"`  // API key for the provider
	Model    string `koanf:"model"`    // model name (default: "whisper-1")
	BaseURL  string `koanf:"base_url"` // Whisper-compatible endpoint override (groq, self-hosted); empty = OpenAI
}

// AuthConfig controls user authentication and multi-user mode.
type AuthConfig struct {
	JWTSecret     string `koanf:"jwt_secret"`     // auto-generated if empty
	TokenExpiry   string `koanf:"token_expiry"`   // Go duration, default "24h"
	RefreshExpiry string `koanf:"refresh_expiry"` // Go duration, default "168h" (7 days)
	AllowRegister bool   `koanf:"allow_register"` // allow self-registration via Telegram
	MultiUser     bool   `koanf:"multi_user"`     // enable multi-user mode (admin can create users)
}

type SecurityConfig struct {
	ConfigKeyEnv string `koanf:"config_key_env"` // env var name holding the encryption key (default: IULITA_CONFIG_KEY)
}

type ShellExecConfig struct {
	Enabled        bool     `koanf:"enabled"`
	AllowedBins    []string `koanf:"allowed_bins"`    // e.g. ["date", "uptime", "df"]
	Timeout        string   `koanf:"timeout"`         // Go duration, default: "10s"
	ForbiddenPaths []string `koanf:"forbidden_paths"` // paths blocked from arguments, e.g. ["~/.ssh", "/etc"]
	WorkspaceDir   string   `koanf:"workspace_dir"`   // if set, commands execute in this directory
	SystemPrompt   string   `koanf:"system_prompt"`   // appended to main system prompt for shell execution instructions
}

type HeartbeatConfig struct {
	Enabled  bool     `koanf:"enabled"`
	Interval string   `koanf:"interval"` // Go duration, e.g. "6h"
	ChatIDs  []string `koanf:"chat_ids"` // chats to send heartbeats to
}

type SchedulerConfig struct {
	Enabled      bool   `koanf:"enabled"`
	PollInterval string `koanf:"poll_interval"` // Go duration
	WorkerToken  string `koanf:"worker_token"`  // auth token for remote workers
	Concurrency  int    `koanf:"concurrency"`   // local worker concurrency
}

type TechFactsConfig struct {
	Enabled  bool   `koanf:"enabled"`
	Interval string `koanf:"interval"` // Go duration for deep analysis scheduler
	Delivery bool   `koanf:"delivery"` // send results to Telegram when done
	Model    string `koanf:"model"`    // override model for this job (e.g. "ollama" to use Ollama)
}

type InsightsConfig struct {
	Enabled          bool    `koanf:"enabled"`
	Interval         string  `koanf:"interval"`
	MinFacts         int     `koanf:"min_facts"`
	MaxPairs         int     `koanf:"max_pairs"`
	TTL              string  `koanf:"ttl"`
	QualityThreshold int     `koanf:"quality_threshold"`
	HalfLifeDays     float64 `koanf:"half_life_days"`
	Delivery         bool    `koanf:"delivery"`      // send results to Telegram when done
	Model            string  `koanf:"model"`         // override model for this job (e.g. "ollama" to use Ollama)
	SystemPrompt     string  `koanf:"system_prompt"` // appended to main system prompt for insight instructions
}

type MemoryConfig struct {
	HalfLifeDays float64  `koanf:"half_life_days"`
	MMRLambda    float64  `koanf:"mmr_lambda"`    // 0 = disabled, 0.7 recommended
	VectorWeight float64  `koanf:"vector_weight"` // 0 = pure FTS, 0.5 = balanced, 1 = pure vector
	Triggers     []string `koanf:"triggers"`      // keywords that force the remember tool
	SystemPrompt string   `koanf:"system_prompt"` // appended to main system prompt for memory instructions
}

type EmbeddingConfig struct {
	Provider string `koanf:"provider"`  // "onnx", "openai", or empty (disabled)
	Model    string `koanf:"model"`     // HuggingFace model ID for onnx, or OpenAI model name
	ModelDir string `koanf:"model_dir"` // directory for ONNX model files (default: "data/models")
	APIKey   string `koanf:"api_key"`   // API key for OpenAI embeddings
}

type AppConfig struct {
	SystemPrompt    string `koanf:"system_prompt"`
	DefaultTimezone string `koanf:"default_timezone"` // IANA timezone, e.g. "Europe/Helsinki"
	AutoLinkSummary bool   `koanf:"auto_link_summary"`
	MaxLinks        int    `koanf:"max_links"` // max URLs to fetch per message (default: 3)
}

type LogConfig struct {
	Level    string `koanf:"level"`
	Encoding string `koanf:"encoding"`
}

type ProxyConfig struct {
	URL string `koanf:"url"`
}

type TelegramConfig struct {
	BusinessLiveWrites               bool   `koanf:"business_live_writes"` // default off; explicit server interlock for account actions
	BusinessDailyFinancialOperations int    `koanf:"business_daily_financial_operations"`
	BusinessDailyStars               int64  `koanf:"business_daily_stars"`
	BusinessRestoreGeneration        string `koanf:"business_restore_generation"` // rotate before activating a restored database

	Aliases               []string `koanf:"aliases"`
	PreferredUsername     string   `koanf:"preferred_username"`
	BrandedAvatarUsername string   `koanf:"branded_avatar_username"`
	ProxyURL              string   `koanf:"proxy_url"`        // optional deployment-owned transport override
	TestEnvironment       bool     `koanf:"test_environment"` // isolated Telegram test server; requires dedicated test credentials
	DayWidgets            bool     `koanf:"day_widgets"`      // default on; explicit false disables cards
	DayActions            bool     `koanf:"day_actions"`      // default on; writes still require owner checks and confirmation

	Token          string  `koanf:"token"`
	AllowedIDs     []int64 `koanf:"allowed_ids"`
	DebounceWindow string  `koanf:"debounce_window"` // Go duration, e.g. "1.5s". 0 = disabled.
	RateLimit      int     `koanf:"rate_limit"`      // Max messages per rate_window (0 = unlimited)
	RateWindow     string  `koanf:"rate_window"`     // Go duration, default "1m"
	DraftStreaming bool    `koanf:"draft_streaming"` // experimental: stream replies via sendMessageDraft (Bot API 9.3+); off = placeholder edits
}

type ClaudeConfig struct {
	APIKey         string `koanf:"api_key"`
	Model          string `koanf:"model"`
	MaxTokens      int    `koanf:"max_tokens"`
	ContextWindow  int    `koanf:"context_window"`
	BaseURL        string `koanf:"base_url"`        // custom API base URL (for proxies/gateways)
	Thinking       string `koanf:"thinking"`        // off/low/medium/high — extended thinking budget
	Streaming      bool   `koanf:"streaming"`       // stream responses with Telegram message editing
	RequestTimeout string `koanf:"request_timeout"` // per-message timeout (Go duration, default: "120s")
}

type OllamaConfig struct {
	URL   string `koanf:"url"`   // e.g. "http://localhost:11434"
	Model string `koanf:"model"` // e.g. "llama3"
}

type OpenAIConfig struct {
	APIKey    string `koanf:"api_key"`
	Model     string `koanf:"model"`
	MaxTokens int    `koanf:"max_tokens"`
	BaseURL   string `koanf:"base_url"` // custom base URL for compatible APIs
	Fallback  bool   `koanf:"fallback"` // use as fallback for Claude
}

// DeepSeekConfig configures the DeepSeek (OpenAI-compatible) provider.
type DeepSeekConfig struct {
	APIKey    string `koanf:"api_key"`
	Model     string `koanf:"model"`
	MaxTokens int    `koanf:"max_tokens"`
	BaseURL   string `koanf:"base_url"` // default https://api.deepseek.com/v1
	Fallback  bool   `koanf:"fallback"` // use as fallback (disables session streaming)
}

type StorageConfig struct {
	Path string `koanf:"path"`
}

// WorkspaceRepositoryConfig assigns an operator-configured Git worktree to one dashboard account.
type WorkspaceRepositoryConfig struct {
	ID    string   `koanf:"id"`
	Label string   `koanf:"label"`
	Root  string   `koanf:"root"`
	Owner string   `koanf:"owner"`
	Test  []string `koanf:"test"`
}

type ServerConfig struct {
	WorkspaceRepositories []WorkspaceRepositoryConfig `koanf:"workspace_repositories"`
	WorkspaceProjectRoot  string                      `koanf:"workspace_project_root"`
	WorkspaceProjectOwner string                      `koanf:"workspace_project_owner"`
	WorkspaceCodingSocket string                      `koanf:"workspace_coding_socket"`
	WorkspaceCodingImage  string                      `koanf:"workspace_coding_image"`
	WorkspaceCodingTest   []string                    `koanf:"workspace_coding_test"`
	WorkspaceEnabled      bool                        `koanf:"workspace_enabled"`
	Enabled               bool                        `koanf:"enabled"`
	Address               string                      `koanf:"address"`
}

// TranslationConfig controls the opt-in service using the shared Z.ai connection.
type TranslationConfig struct {
	Enabled bool `koanf:"enabled"`
}

// RemoteAccessConfig configures the isolated native SSH worker and access catalog.
type RemoteAccessConfig struct {
	WorkerURL     string `koanf:"worker_url"`
	WorkerKeyFile string `koanf:"worker_key_file"`
}

// MCPConfig controls owner-managed MCP connections. The deployment default
// ["*"] permits public HTTPS. An explicit empty list denies all origins.
type MCPConfig struct {
	Enabled        bool     `koanf:"enabled"`
	AllowedOrigins []string `koanf:"allowed_origins"`
	OAuthRedirect  string   `koanf:"oauth_redirect"`
}

type SkillsConfig struct {
	MCP          MCPConfig            `koanf:"mcp"`
	RemoteAccess RemoteAccessConfig   `koanf:"remote_access"`
	Translate    TranslationConfig    `koanf:"translate"`
	Dir          string               `koanf:"dir"`
	Memory       MemoryConfig         `koanf:"memory"`
	Insights     InsightsConfig       `koanf:"insights"`
	Web          WebConfig            `koanf:"web"`
	HTTP         HTTPSkillConfig      `koanf:"http"`
	ShellExec    ShellExecConfig      `koanf:"shell_exec"`
	Craft        CraftConfig          `koanf:"craft"`
	Google       GoogleConfig         `koanf:"google"`
	SlackOAuth   SlackOAuthConfig     `koanf:"slack_oauth"`
	Todoist      TodoistConfig        `koanf:"todoist"`
	External     ExternalSkillsConfig `koanf:"external"`
	SelfImprove  SelfImproveConfig    `koanf:"selfimprove"`
}

// HTTPSkillConfig controls the strict http_request tool ([skills.http]).
// The feature ships disabled; the proxy always comes from [proxy].url and is
// mandatory for the tool. Most transport/storage limits are startup-only.
type HTTPSkillConfig struct {
	Enabled             bool     `koanf:"enabled"`
	DownloadsEnabled    bool     `koanf:"downloads_enabled"`
	RawArtifactsEnabled bool     `koanf:"raw_artifacts_enabled"` // include_raw_artifact storage (needs downloads/auth wiring)
	AllowedMethods      []string `koanf:"allowed_methods"`       // empty = all
	AllowedPorts        []int    `koanf:"allowed_ports"`         // empty = 1-65535

	MaxDownloadBytes      int64 `koanf:"max_download_bytes"`      // hard cap (≤1e9)
	ConsentThresholdBytes int64 `koanf:"consent_threshold_bytes"` // ≤1e8, operator may lower only
	MaxUploadBytes        int64 `koanf:"max_upload_bytes"`
	InlineMaxBytes        int64 `koanf:"inline_max_bytes"`
	MaxChainSteps         int   `koanf:"max_chain_steps"`
	MaxRedirects          int   `koanf:"max_redirects"`

	RequestTimeout string `koanf:"request_timeout"` // per non-download step
	ChainBudget    string `koanf:"chain_budget"`    // summed non-download steps
	WallTimeout    string `koanf:"wall_timeout"`    // whole operation incl. consent waits

	ArtifactDir      string `koanf:"artifact_dir"`       // default DataDir/http-artifacts
	ArtifactTTL      string `koanf:"artifact_ttl"`       // default 24h
	QuotaGlobalBytes int64  `koanf:"quota_global_bytes"` // decimal
	QuotaUserBytes   int64  `koanf:"quota_user_bytes"`
}

// SelfImproveConfig controls the self-improvement loop: after a "hard" turn
// (many tool-executing iterations), a background task reflects on the transcript
// and records a reusable lesson as an insight. Disabled by default.
type SelfImproveConfig struct {
	Enabled             bool `koanf:"enabled"`
	ComplexityThreshold int  `koanf:"complexity_threshold"` // min tool-executing iterations in a turn to trigger a review
	ProposeSkills       bool `koanf:"propose_skills"`       // also draft skill proposals (inert, human-approved) from reviews
}

// ExternalSkillsConfig controls external skill downloading, installation, and isolation.
type ExternalSkillsConfig struct {
	Enabled      bool         `koanf:"enabled"`       // master switch for external skills
	Dir          string       `koanf:"dir"`           // install directory (default: DataDir/external-skills)
	MaxInstalled int          `koanf:"max_installed"` // max number of installed skills (0 = unlimited)
	AllowShell   bool         `koanf:"allow_shell"`   // allow shell-isolation skills
	AllowDocker  bool         `koanf:"allow_docker"`  // allow Docker-isolated skills
	AllowWASM    bool         `koanf:"allow_wasm"`    // allow WASM-sandboxed skills
	Docker       DockerConfig `koanf:"docker"`
}

// DockerConfig controls Docker-based skill isolation.
type DockerConfig struct {
	Image          string `koanf:"image"`           // base Docker image (default: "python:3.12-slim")
	MemoryLimit    string `koanf:"memory_limit"`    // container memory limit (default: "256m")
	CPULimit       string `koanf:"cpu_limit"`       // container CPU limit (default: "0.5")
	Timeout        string `koanf:"timeout"`         // execution timeout (default: "30s")
	NetworkEnabled bool   `koanf:"network_enabled"` // allow network access in container
}

// GoogleConfig holds Google Workspace OAuth2 app-level credentials.
type GoogleConfig struct {
	ClientID        string `koanf:"client_id"`        // OAuth2 client ID from Google Cloud Console
	ClientSecret    string `koanf:"client_secret"`    // OAuth2 client secret
	RedirectURL     string `koanf:"redirect_url"`     // OAuth2 callback URL (e.g. https://iulita.example.com/api/google/callback)
	CredentialsFile string `koanf:"credentials_file"` // Path to service_account or authorized_user JSON for headless auth
	Scopes          string `koanf:"scopes"`           // Scope preset (readonly/readwrite/full) or JSON array of scope URLs
}

// SlackOAuthConfig holds Slack app OAuth2 credentials for the OWNER's personal
// user-token (xoxp-) connection used to read/search Slack. This is distinct from
// the per-channel-instance bot_token/app_token used by internal/channel/slack.
type SlackOAuthConfig struct {
	NativeOwnerID string `koanf:"native_owner_id"` // Explicit owner of native bot posting.
	ClientID      string `koanf:"client_id"`       // Slack app Client ID
	ClientSecret  string `koanf:"client_secret"`   // Slack app Client Secret
	RedirectURL   string `koanf:"redirect_url"`    // OAuth2 callback URL (e.g. https://iulita.example.com/api/slack/callback)
}

type CraftConfig struct {
	NativeOwnerID string `koanf:"native_owner_id"` // Explicit account ID for native use of a global service connection.
	APIURL        string `koanf:"api_url"`         // Full Craft API base URL (e.g. https://connect.craft.do/links/XXX/api/v1)
	APIKey        string `koanf:"api_key"`         // Bearer token for Craft API authentication
	SystemPrompt  string `koanf:"system_prompt"`   // overrides embedded SKILL.md if set
}

type TodoistConfig struct {
	NativeOwnerID string `koanf:"native_owner_id"` // Explicit account ID for native use of a global service connection.
	APIToken      string `koanf:"api_token"`       // Personal API token from Todoist Settings > Integrations > Developer
	SystemPrompt  string `koanf:"system_prompt"`   // overrides embedded SKILL.md if set
}

type WebConfig struct {
	Provider     string `koanf:"provider"`
	APIKey       string `koanf:"api_key"`
	KagiAPIKey   string `koanf:"kagi_api_key"`
	ExaEnabled   bool   `koanf:"exa_enabled"`
	SystemPrompt string `koanf:"system_prompt"` // overrides embedded SKILL.md if set
}

// ValidateMode specifies which validation rules to apply.
type ValidateMode int

const (
	// ValidateConsole applies minimal validation (console TUI mode).
	ValidateConsole ValidateMode = iota
	// ValidateServer applies full validation (headless server mode).
	ValidateServer
	// ValidateSetup allows starting with no LLM configured (web wizard will configure).
	ValidateSetup
)

// HasAnyLLMProvider returns true if at least one LLM provider is configured.
func (c *Config) HasAnyLLMProvider() bool {
	if c.Claude.APIKey != "" {
		return true
	}
	if c.OpenAI.APIKey != "" && c.OpenAI.Model != "" {
		return true
	}
	if c.DeepSeek.APIKey != "" && c.DeepSeek.Model != "" {
		return true
	}
	if c.Ollama.URL != "" && c.Ollama.Model != "" {
		return true
	}
	return false
}

// Validate checks for required fields and invalid values.
// mode determines which fields are required:
// - ValidateConsole: at least one LLM provider is required
// - ValidateServer: at least one LLM provider + at least one channel
// - ValidateSetup: no provider/channel requirements (web wizard will configure)
// Mobile feature dependencies are validated in every mode.
func (c *Config) Validate(mode ValidateMode) error {
	return c.ValidateWithModels(mode, false)
}

// ValidateWithModels accepts a separately validated, encrypted model policy
// without requiring a duplicate legacy vendor key in the flat configuration.
func (c *Config) ValidateWithModels(mode ValidateMode, modelsConfigured bool) error {
	if err := c.Diagnostics.Validate(); err != nil {
		return err
	}
	if err := c.Mobile.Validate(); err != nil {
		return err
	}
	if mode == ValidateSetup {
		return nil
	}
	if !c.HasAnyLLMProvider() && !modelsConfigured {
		return fmt.Errorf("at least one LLM provider is required (Claude, OpenAI, DeepSeek, or Ollama). Run 'iulita init' to configure")
	}
	if mode == ValidateServer && c.Telegram.Token == "" && !c.Server.Enabled {
		return fmt.Errorf("server mode requires at least one channel: set telegram.token or enable server with web chat")
	}
	if c.App.DefaultTimezone != "" {
		if _, err := time.LoadLocation(c.App.DefaultTimezone); err != nil {
			return fmt.Errorf("invalid app.default_timezone %q: %w", c.App.DefaultTimezone, err)
		}
	}
	return nil
}

// Load reads configuration using a layered approach:
// 1. Compiled-in defaults (from DefaultConfig)
// 2. TOML config file (optional — skipped if file doesn't exist)
// 3. Environment variables (IULITA_ prefix)
// 4. Secrets from keyring (Claude API key, Telegram token)
//
// Returns the parsed Config, the koanf instance, and whether a config file was loaded.
func Load(path string, paths *Paths) (*Config, *koanf.Koanf, bool, error) {
	k := koanf.New(".")
	diagnosticExplicit := make(map[string]bool)

	// Layer 1: compiled defaults
	defaults := DefaultConfig(paths)
	defaultMap := structToMap(defaults)
	if err := k.Load(confmap.Provider(defaultMap, "."), nil); err != nil {
		return nil, nil, false, fmt.Errorf("loading defaults: %w", err)
	}

	// Layer 2: config file (optional — skipped if db_managed sentinel exists)
	configLoaded := false
	dbManaged := false
	if sentinel := filepath.Join(paths.ConfigDir, "db_managed"); fileExists(sentinel) {
		dbManaged = true
	}
	if path != "" && !dbManaged {
		if _, err := os.Stat(path); err == nil {
			layer := koanf.New(".")
			if err := layer.Load(file.Provider(path), toml.Parser()); err != nil {
				return nil, nil, false, fmt.Errorf("loading config file %s: %w", path, err)
			}
			if err := k.Merge(layer); err != nil {
				return nil, nil, false, fmt.Errorf("merging config file: %w", err)
			}
			for _, key := range diagnosticKeys {
				if layer.Exists(key) {
					diagnosticExplicit[key] = true
				}
			}
			configLoaded = true
		}
	}

	// Layer 3: environment variables
	if err := k.Load(env.Provider("IULITA_", ".", func(s string) string {
		// Preserve Telegram feature leaf names for explicit environment opt-outs.
		switch s {
		case "IULITA_SKILLS_WEB_API_KEY":
			return "skills.web.api_key"
		case "IULITA_SKILLS_WEB_KAGI_API_KEY":
			return "skills.web.kagi_api_key"
		case "IULITA_SKILLS_WEB_EXA_ENABLED":
			return "skills.web.exa_enabled"
		case "IULITA_TELEGRAM_PREFERRED_USERNAME":
			return "telegram.preferred_username"
		case "IULITA_TELEGRAM_PROXY_URL":
			return "telegram.proxy_url"
		case "IULITA_TELEGRAM_BRANDED_AVATAR_USERNAME":
			return "telegram.branded_avatar_username"
		case "IULITA_TELEGRAM_TEST_ENVIRONMENT":
			return "telegram.test_environment"
		case "IULITA_TELEGRAM_DAY_WIDGETS":
			return "telegram.day_widgets"
		case "IULITA_TELEGRAM_DAY_ACTIONS":
			return "telegram.day_actions"
		case "IULITA_TELEGRAM_BUSINESS_LIVE_WRITES":
			return "telegram.business_live_writes"
		case "IULITA_TELEGRAM_BUSINESS_DAILY_FINANCIAL_OPERATIONS":
			return "telegram.business_daily_financial_operations"
		case "IULITA_TELEGRAM_BUSINESS_DAILY_STARS":
			return "telegram.business_daily_stars"
		case "IULITA_TELEGRAM_BUSINESS_RESTORE_GENERATION":
			return "telegram.business_restore_generation"
		}
		// Native backend and infrastructure leaves contain underscores. Preserve their complete koanf key;
		// the legacy underscore-to-dot mapping otherwise produces chat.enabled.
		if key, ok := mobileEnvironmentKey(s); ok {
			return key
		}
		return strings.ReplaceAll(
			strings.ToLower(strings.TrimPrefix(s, "IULITA_")),
			"_", ".")
	}), nil); err != nil {
		return nil, nil, false, fmt.Errorf("loading env vars: %w", err)
	}

	// MCP infrastructure is deployment-owned. Decode its slice explicitly rather
	// than flattening underscore leaves or treating JSON as a single origin.
	if raw, ok := os.LookupEnv("IULITA_SKILLS_MCP_ALLOWED_ORIGINS"); ok {
		var origins []string
		if len(raw) > 16384 || json.Unmarshal([]byte(raw), &origins) != nil || origins == nil || len(origins) > 32 {
			return nil, nil, false, fmt.Errorf("IULITA_SKILLS_MCP_ALLOWED_ORIGINS must be a JSON array of up to 32 HTTPS origins or [\"*\"]")
		}
		if err := k.Load(confmap.Provider(map[string]interface{}{"skills.mcp.allowed_origins": origins}, "."), nil); err != nil {
			return nil, nil, false, fmt.Errorf("loading MCP origin configuration: %w", err)
		}
	}

	// Layer 4: keyring secrets
	ks := NewKeyStore(paths)
	if apiKey := ks.GetSecret("IULITA_CLAUDE_API_KEY", keyringAccountAPI); apiKey != "" {
		_ = k.Load(confmap.Provider(map[string]interface{}{
			"claude.api_key": apiKey,
		}, "."), nil)
	}
	if tgToken := ks.GetSecret("IULITA_TELEGRAM_TOKEN", keyringAccountTG); tgToken != "" {
		_ = k.Load(confmap.Provider(map[string]interface{}{
			"telegram.token": tgToken,
		}, "."), nil)
	}
	// DeepSeek api_key saved to keyring by the console wizard (account name is the
	// single source of truth via keyringAccountForKey, so save/read can't drift).
	if apiKey := ks.GetSecret("IULITA_DEEPSEEK_API_KEY", keyringAccountForKey("deepseek.api_key")); apiKey != "" {
		if err := k.Load(confmap.Provider(map[string]interface{}{
			"deepseek.api_key": apiKey,
		}, "."), nil); err != nil {
			return nil, nil, false, fmt.Errorf("loading deepseek keyring secret: %w", err)
		}
	}

	// Layer 5: JWT secret — ensure it's stable across restarts.
	if jwtSecret, err := ks.EnsureJWTSecret(); err == nil && jwtSecret != "" {
		_ = k.Load(confmap.Provider(map[string]interface{}{
			"auth.jwt_secret": jwtSecret,
		}, "."), nil)
	}

	var cfg Config
	if err := k.Unmarshal("", &cfg); err != nil {
		return nil, nil, false, fmt.Errorf("unmarshaling config: %w", err)
	}
	for _, key := range diagnosticKeys {
		if _, exists := os.LookupEnv("IULITA_" + strings.ToUpper(strings.ReplaceAll(key, ".", "_"))); exists {
			diagnosticExplicit[key] = true
		}
	}
	cfg.Diagnostics.explicit = make(map[string]bool, len(diagnosticExplicit))
	for key := range diagnosticExplicit {
		cfg.Diagnostics.explicit[key] = *cfg.Diagnostics.feature(key)
	}
	// Resolve dependency opt-outs before general validation; actual encryption
	// availability and persisted overrides are applied later during bootstrap.
	diagnosticDefaults, err := cfg.Diagnostics.resolve(true, nil, false)
	if err != nil {
		return nil, nil, false, fmt.Errorf("diagnostics configuration: %w", err)
	}
	cfg.Diagnostics = diagnosticDefaults

	return &cfg, k, configLoaded, nil
}

// structToMap converts the defaults struct to a flat dotted-key map for koanf.
func structToMap(cfg *Config) map[string]interface{} {
	m := make(map[string]interface{})
	m["diagnostics.observe.enabled"] = cfg.Diagnostics.Observe.Enabled
	m["diagnostics.persist.enabled"] = cfg.Diagnostics.Persist.Enabled
	m["diagnostics.explain.enabled"] = cfg.Diagnostics.Explain.Enabled
	m["diagnostics.active.enabled"] = cfg.Diagnostics.Active.Enabled
	m["diagnostics.recovery.enabled"] = cfg.Diagnostics.Recovery.Enabled

	// App
	m["app.system_prompt"] = cfg.App.SystemPrompt
	m["app.default_timezone"] = cfg.App.DefaultTimezone
	m["app.auto_link_summary"] = cfg.App.AutoLinkSummary
	m["app.max_links"] = cfg.App.MaxLinks

	// Log
	m["log.level"] = cfg.Log.Level
	m["log.encoding"] = cfg.Log.Encoding

	// Claude
	m["claude.model"] = cfg.Claude.Model
	m["claude.max_tokens"] = cfg.Claude.MaxTokens
	m["claude.context_window"] = cfg.Claude.ContextWindow
	m["claude.request_timeout"] = cfg.Claude.RequestTimeout

	// OpenAI
	m["openai.max_tokens"] = cfg.OpenAI.MaxTokens

	// DeepSeek (mirror OpenAI: only the non-secret numeric default goes through
	// structToMap; model default is injected via DefaultConfig so empty strings
	// don't shadow keyring/env layers during koanf merge).
	m["deepseek.max_tokens"] = cfg.DeepSeek.MaxTokens

	// Storage
	m["storage.path"] = cfg.Storage.Path

	// Server
	m["server.address"] = cfg.Server.Address
	m["server.workspace_enabled"] = cfg.Server.WorkspaceEnabled
	m["server.workspace_project_root"] = cfg.Server.WorkspaceProjectRoot
	m["server.workspace_project_owner"] = cfg.Server.WorkspaceProjectOwner
	m["server.workspace_coding_socket"] = cfg.Server.WorkspaceCodingSocket
	m["server.workspace_coding_image"] = cfg.Server.WorkspaceCodingImage
	m["server.workspace_coding_test"] = cfg.Server.WorkspaceCodingTest

	// Auth
	m["auth.jwt_secret"] = cfg.Auth.JWTSecret
	m["auth.token_expiry"] = cfg.Auth.TokenExpiry
	m["auth.refresh_expiry"] = cfg.Auth.RefreshExpiry
	m["mobile.chat_enabled"] = cfg.Mobile.ChatEnabled
	m["mobile.device_enabled"] = cfg.Mobile.DeviceEnabled
	m["mobile.ui_enabled"] = cfg.Mobile.UIEnabled
	m["mobile.vision_enabled"] = cfg.Mobile.VisionEnabled
	m["mobile.runtime_file"] = cfg.Mobile.RuntimeFile

	// Skills
	m["skills.mcp.enabled"] = cfg.Skills.MCP.Enabled
	m["skills.mcp.allowed_origins"] = cfg.Skills.MCP.AllowedOrigins
	m["skills.web.exa_enabled"] = cfg.Skills.Web.ExaEnabled
	m["skills.translate.enabled"] = cfg.Skills.Translate.Enabled
	m["skills.craft.native_owner_id"] = cfg.Skills.Craft.NativeOwnerID
	m["skills.todoist.native_owner_id"] = cfg.Skills.Todoist.NativeOwnerID
	m["skills.slack_oauth.native_owner_id"] = cfg.Skills.SlackOAuth.NativeOwnerID
	m["skills.dir"] = cfg.Skills.Dir
	m["skills.memory.half_life_days"] = cfg.Skills.Memory.HalfLifeDays
	m["skills.memory.mmr_lambda"] = cfg.Skills.Memory.MMRLambda
	m["skills.memory.system_prompt"] = cfg.Skills.Memory.SystemPrompt
	m["skills.memory.triggers"] = cfg.Skills.Memory.Triggers
	m["skills.memory.vector_weight"] = cfg.Skills.Memory.VectorWeight
	m["skills.http.enabled"] = cfg.Skills.HTTP.Enabled
	m["skills.http.downloads_enabled"] = cfg.Skills.HTTP.DownloadsEnabled
	m["skills.http.raw_artifacts_enabled"] = cfg.Skills.HTTP.RawArtifactsEnabled
	m["skills.http.max_download_bytes"] = cfg.Skills.HTTP.MaxDownloadBytes
	m["skills.http.consent_threshold_bytes"] = cfg.Skills.HTTP.ConsentThresholdBytes
	m["skills.http.max_upload_bytes"] = cfg.Skills.HTTP.MaxUploadBytes
	m["skills.http.inline_max_bytes"] = cfg.Skills.HTTP.InlineMaxBytes
	m["skills.http.max_chain_steps"] = cfg.Skills.HTTP.MaxChainSteps
	m["skills.http.max_redirects"] = cfg.Skills.HTTP.MaxRedirects
	m["skills.http.request_timeout"] = cfg.Skills.HTTP.RequestTimeout
	m["skills.http.chain_budget"] = cfg.Skills.HTTP.ChainBudget
	m["skills.http.wall_timeout"] = cfg.Skills.HTTP.WallTimeout
	m["skills.http.artifact_dir"] = cfg.Skills.HTTP.ArtifactDir
	m["skills.http.artifact_ttl"] = cfg.Skills.HTTP.ArtifactTTL
	m["skills.http.quota_global_bytes"] = cfg.Skills.HTTP.QuotaGlobalBytes
	m["skills.http.quota_user_bytes"] = cfg.Skills.HTTP.QuotaUserBytes
	m["skills.insights.enabled"] = cfg.Skills.Insights.Enabled
	m["skills.insights.interval"] = cfg.Skills.Insights.Interval
	m["skills.insights.min_facts"] = cfg.Skills.Insights.MinFacts
	m["skills.insights.max_pairs"] = cfg.Skills.Insights.MaxPairs
	m["skills.insights.ttl"] = cfg.Skills.Insights.TTL
	m["skills.insights.quality_threshold"] = cfg.Skills.Insights.QualityThreshold
	m["skills.shell_exec.timeout"] = cfg.Skills.ShellExec.Timeout
	m["skills.shell_exec.forbidden_paths"] = cfg.Skills.ShellExec.ForbiddenPaths
	m["skills.google.redirect_url"] = cfg.Skills.Google.RedirectURL
	m["skills.slack_oauth.redirect_url"] = cfg.Skills.SlackOAuth.RedirectURL
	m["skills.selfimprove.complexity_threshold"] = cfg.Skills.SelfImprove.ComplexityThreshold

	// Scheduler
	m["scheduler.enabled"] = cfg.Scheduler.Enabled
	m["scheduler.poll_interval"] = cfg.Scheduler.PollInterval
	m["scheduler.concurrency"] = cfg.Scheduler.Concurrency

	// TechFacts
	m["techfacts.enabled"] = cfg.TechFacts.Enabled
	m["techfacts.interval"] = cfg.TechFacts.Interval

	// Heartbeat
	m["heartbeat.interval"] = cfg.Heartbeat.Interval

	// Embedding
	m["embedding.provider"] = cfg.Embedding.Provider
	m["embedding.model_dir"] = cfg.Embedding.ModelDir

	// Telegram
	if len(cfg.Telegram.Aliases) > 0 {
		m["telegram.aliases"] = cfg.Telegram.Aliases
	}
	if cfg.Telegram.PreferredUsername != "" {
		m["telegram.preferred_username"] = cfg.Telegram.PreferredUsername
	}
	m["telegram.proxy_url"] = cfg.Telegram.ProxyURL
	m["telegram.test_environment"] = cfg.Telegram.TestEnvironment
	m["telegram.day_widgets"] = cfg.Telegram.DayWidgets
	m["telegram.day_actions"] = cfg.Telegram.DayActions
	m["telegram.business_live_writes"] = cfg.Telegram.BusinessLiveWrites
	m["telegram.business_daily_financial_operations"] = cfg.Telegram.BusinessDailyFinancialOperations
	m["telegram.business_daily_stars"] = cfg.Telegram.BusinessDailyStars
	m["telegram.business_restore_generation"] = cfg.Telegram.BusinessRestoreGeneration
	m["telegram.debounce_window"] = cfg.Telegram.DebounceWindow
	m["telegram.rate_window"] = cfg.Telegram.RateWindow

	// Cost (cost.prices is a map — seeded via cost.New() fallback, not here)
	m["cost.enabled"] = cfg.Cost.Enabled
	m["cost.alert_threshold"] = cfg.Cost.AlertThreshold

	// Routing
	m["routing.default_provider"] = cfg.Routing.DefaultProvider
	m["routing.light_provider"] = cfg.Routing.LightProvider
	m["routing.light_enabled"] = cfg.Routing.LightEnabled

	// External skills
	m["skills.external.enabled"] = cfg.Skills.External.Enabled
	m["skills.external.dir"] = cfg.Skills.External.Dir
	m["skills.external.max_installed"] = cfg.Skills.External.MaxInstalled
	m["skills.external.allow_shell"] = cfg.Skills.External.AllowShell
	m["skills.external.allow_docker"] = cfg.Skills.External.AllowDocker
	m["skills.external.allow_wasm"] = cfg.Skills.External.AllowWASM
	m["skills.external.docker.image"] = cfg.Skills.External.Docker.Image
	m["skills.external.docker.memory_limit"] = cfg.Skills.External.Docker.MemoryLimit
	m["skills.external.docker.cpu_limit"] = cfg.Skills.External.Docker.CPULimit
	m["skills.external.docker.timeout"] = cfg.Skills.External.Docker.Timeout

	// Cache
	m["cache.response_ttl"] = cfg.Cache.ResponseTTL
	m["cache.response_max_items"] = cfg.Cache.ResponseMaxItems
	m["cache.embedding_enabled"] = cfg.Cache.EmbeddingEnabled
	m["cache.embedding_max_items"] = cfg.Cache.EmbeddingMaxItems

	return m
}
