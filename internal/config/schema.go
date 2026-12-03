package config

// FieldType defines the type of a config field for UI rendering.
type FieldType string

const (
	FieldString FieldType = "string"
	FieldInt    FieldType = "int"
	FieldBool   FieldType = "bool"
	FieldSelect FieldType = "select"
	FieldSecret FieldType = "secret"
	FieldURL    FieldType = "url"
)

// ModelSource indicates where to get the options list for a select field.
type ModelSource string

// Model source identifiers for dynamic option fetching.
const (
	ModelSourceStatic   ModelSource = ""         // use Options as-is
	ModelSourceOpenAI   ModelSource = "openai"   // fetch from OpenAI /v1/models
	ModelSourceOllama   ModelSource = "ollama"   // fetch from Ollama /api/tags
	ModelSourceDeepSeek ModelSource = "deepseek" // fetch from DeepSeek /v1/models (OpenAI-compatible)
)

// ConfigField describes a single configurable key.
type ConfigField struct {
	Key         string      `json:"key"`
	Label       string      `json:"label"`
	Description string      `json:"description"`
	Type        FieldType   `json:"type"`
	Default     string      `json:"default,omitempty"`
	Options     []string    `json:"options,omitempty"`
	Secret      bool        `json:"secret"`
	Required    bool        `json:"required"`
	Section     string      `json:"section"`
	WizardOrder int         `json:"-"`                      // 0 = not shown in wizard
	ModelSource ModelSource `json:"model_source,omitempty"` // dynamic model fetching
	// RestartRequired marks keys that persist to DB but need a process restart to
	// take effect (they cannot be hot-reloaded). The save path stores them via
	// SetForImport; the UI shows a "restart required" badge.
	RestartRequired bool `json:"restart_required,omitempty"`
}

// ConfigSection describes a group of related config fields.
type ConfigSection struct {
	Name        string        `json:"name"`
	Label       string        `json:"label"`
	Description string        `json:"description"`
	Fields      []ConfigField `json:"fields"`
	WizardOrder int           `json:"-"` // 0 = not shown in wizard; lower = earlier
	Optional    bool          `json:"-"` // if true, wizard asks "Configure X? [y/N]" gate
}

// CoreConfigSchema returns the typed schema for all core (non-skill) config sections.
// This is the single source of truth for the init wizard, dashboard UI, and chat config.
func CoreConfigSchema() []ConfigSection {
	return []ConfigSection{
		{
			Name: "diagnostics", Label: "Self-diagnostics", Description: "Private, bounded execution evidence. Changes require restart.",
			Fields: []ConfigField{
				{Key: "diagnostics.observe.enabled", Label: "Observe", Description: "Collect structured execution evidence", Type: FieldBool, Default: "true", Section: "diagnostics", RestartRequired: true},
				{Key: "diagnostics.persist.enabled", Label: "Encrypted journal", Description: "Persist bounded evidence; requires observation and an encryption key", Type: FieldBool, Default: "true", Section: "diagnostics", RestartRequired: true},
				{Key: "diagnostics.explain.enabled", Label: "Explain", Description: "Enable private doctor and diagnostic history", Type: FieldBool, Default: "true", Section: "diagnostics", RestartRequired: true},
				{Key: "diagnostics.active.enabled", Label: "Active checks", Description: "Available with encryption; each plan requires existing authority and exact confirmation", Type: FieldBool, Default: "true", Section: "diagnostics", RestartRequired: true},
				{Key: "diagnostics.recovery.enabled", Label: "Recovery", Description: "Available with encryption and active checks; reviewed repairs retain exact confirmation", Type: FieldBool, Default: "true", Section: "diagnostics", RestartRequired: true},
			},
		},
		{
			Name:        "claude",
			Label:       "Claude (Anthropic)",
			Description: "Primary LLM provider",
			WizardOrder: 1,
			Fields: []ConfigField{
				{Key: "claude.api_key", Label: "API Key", Description: "Anthropic API key", Type: FieldSecret, Secret: true, Section: "claude", WizardOrder: 1},
				{Key: "claude.model", Label: "Model", Description: "Claude model ID", Type: FieldSelect, Default: "claude-sonnet-4-6", Options: []string{"claude-opus-4-6", "claude-sonnet-4-6", "claude-haiku-4-5-20251001", "claude-sonnet-4-5-20250929", "claude-opus-4-5-20251101"}, Section: "claude", WizardOrder: 2},
				{Key: "claude.max_tokens", Label: "Max Tokens", Description: "Maximum output tokens per response", Type: FieldInt, Default: "4096", Section: "claude", WizardOrder: 3},
				{Key: "claude.base_url", Label: "Base URL", Description: "Custom API base URL (for proxies/gateways)", Type: FieldURL, Section: "claude", WizardOrder: 4},
				{Key: "claude.thinking", Label: "Thinking", Description: "Extended thinking budget", Type: FieldSelect, Default: "off", Options: []string{"off", "low", "medium", "high"}, Section: "claude"},
				{Key: "claude.streaming", Label: "Streaming", Description: "Stream responses (Telegram live edits)", Type: FieldBool, Default: "false", Section: "claude"},
				{Key: "claude.request_timeout", Label: "Request Timeout", Description: "Per-request timeout (Go duration)", Type: FieldString, Default: "120s", Section: "claude"},
				{Key: "claude.context_window", Label: "Context Window", Description: "Model context window size", Type: FieldInt, Default: "200000", Section: "claude"},
			},
		},
		{
			Name:        "openai",
			Label:       "OpenAI-Compatible",
			Description: "OpenAI or compatible provider (optional fallback)",
			WizardOrder: 2,
			Optional:    true,
			Fields: []ConfigField{
				{Key: "openai.api_key", Label: "API Key", Description: "OpenAI API key", Type: FieldSecret, Secret: true, Section: "openai", WizardOrder: 1},
				{Key: "openai.model", Label: "Model", Description: "Model name (e.g. gpt-4o, gpt-4o-mini)", Type: FieldString, Section: "openai", WizardOrder: 2, ModelSource: ModelSourceOpenAI},
				{Key: "openai.max_tokens", Label: "Max Tokens", Description: "Maximum output tokens", Type: FieldInt, Default: "4096", Section: "openai"},
				{Key: "openai.base_url", Label: "Base URL", Description: "Custom base URL (for compatible APIs like Azure, Together, etc.)", Type: FieldURL, Section: "openai", WizardOrder: 3},
				{Key: "openai.fallback", Label: "Use as Fallback", Description: "Use as fallback when Claude fails", Type: FieldBool, Default: "false", Section: "openai", WizardOrder: 4},
			},
		},
		{
			Name:        "deepseek",
			Label:       "DeepSeek",
			Description: "DeepSeek (OpenAI-compatible) provider",
			WizardOrder: 3,
			Optional:    true,
			Fields: []ConfigField{
				{Key: "deepseek.api_key", Label: "API Key", Description: "DeepSeek API key", Type: FieldSecret, Secret: true, Section: "deepseek", WizardOrder: 1},
				{Key: "deepseek.model", Label: "Model", Description: "Model name (e.g. deepseek-flash)", Type: FieldString, Default: "deepseek-flash", Section: "deepseek", WizardOrder: 2, ModelSource: ModelSourceDeepSeek},
				{Key: "deepseek.max_tokens", Label: "Max Tokens", Description: "Max output tokens (incl. reasoning; thinking models need headroom)", Type: FieldInt, Default: "8192", Section: "deepseek"},
				{Key: "deepseek.base_url", Label: "Base URL", Description: "Custom base URL (default https://api.deepseek.com/v1)", Type: FieldURL, Section: "deepseek", WizardOrder: 3},
				{Key: "deepseek.fallback", Label: "Use as Fallback", Description: "Use as fallback when primary fails (NOTE: disables streaming for the session)", Type: FieldBool, Default: "false", Section: "deepseek", WizardOrder: 4},
			},
		},
		{
			Name:        "ollama",
			Label:       "Ollama (Local)",
			Description: "Local LLM via Ollama",
			WizardOrder: 4,
			Optional:    true,
			Fields: []ConfigField{
				{Key: "ollama.url", Label: "URL", Description: "Ollama server URL", Type: FieldURL, Default: "http://localhost:11434", Section: "ollama", WizardOrder: 1},
				{Key: "ollama.model", Label: "Model", Description: "Model name (e.g. llama3, mistral, gemma2)", Type: FieldString, Section: "ollama", WizardOrder: 2, ModelSource: ModelSourceOllama},
			},
		},
		{
			Name:        "proxy",
			Label:       "HTTP Proxy",
			Description: "Global HTTP proxy for all providers",
			WizardOrder: 5,
			Optional:    true,
			Fields: []ConfigField{
				{Key: "proxy.url", Label: "Proxy URL", Description: "HTTP/HTTPS/SOCKS5 proxy URL", Type: FieldURL, Section: "proxy", WizardOrder: 1, RestartRequired: true},
			},
		},
		{
			Name:        "embedding",
			Label:       "Embedding",
			Description: "Vector embeddings for hybrid search (ONNX, ~30MB download)",
			WizardOrder: 6,
			Fields: []ConfigField{
				{Key: "embedding.provider", Label: "Provider", Description: "Embedding provider (onnx = local, empty = disabled)", Type: FieldSelect, Default: "onnx", Options: []string{"onnx", ""}, Section: "embedding", WizardOrder: 1},
				{Key: "embedding.model_dir", Label: "Model Directory", Description: "Directory for ONNX model files", Type: FieldString, Section: "embedding"},
			},
		},
		{
			Name:        "telegram",
			Label:       "Telegram",
			Description: "Telegram bot channel",
			WizardOrder: 7,
			Optional:    true,
			Fields: []ConfigField{
				{Key: "telegram.token", Label: "Bot Token", Description: "Telegram bot token from @BotFather", Type: FieldSecret, Secret: true, Section: "telegram", WizardOrder: 1},
				{Key: "telegram.day_widgets", Label: "Day Cards", Description: "Show My Day in Telegram. Enabled by default; restart after changes.", Type: FieldBool, Default: "true", Section: "telegram", RestartRequired: true},
				{Key: "telegram.day_actions", Label: "Day Card Actions", Description: "Allow task and reminder actions with owner checks and confirmation. Enabled by default; restart after changes.", Type: FieldBool, Default: "true", Section: "telegram", RestartRequired: true},
				{Key: "telegram.business_live_writes", Label: "Secretary Account Actions", Description: "Server interlock for Telegram account actions. Off by default. Owner policy and exact approval are also required. Restart after changes.", Type: FieldBool, Default: "false", Section: "telegram", RestartRequired: true},
				{Key: "telegram.business_daily_financial_operations", Label: "Secretary Daily Asset Operations", Description: "Per-connection UTC-day limit including unknown outcomes. Zero disables value-changing operations. Exact owner approval and Telegram rights are also required.", Type: FieldInt, Default: "10", Section: "telegram", RestartRequired: true},
				{Key: "telegram.business_daily_stars", Label: "Secretary Daily Stars", Description: "Maximum Stars reserved per connection per UTC day. Unknown outcomes remain charged to the limit. Zero disables financial operations.", Type: FieldInt, Default: "100", Section: "telegram", RestartRequired: true},
				{Key: "telegram.business_restore_generation", Label: "Secretary Restore Generation", Description: "Change before starting with a restored database. Restored conversation content remains quarantined until explicitly reset.", Type: FieldString, Default: "initial", Section: "telegram", RestartRequired: true},
			},
		},
		{
			Name:        "routing",
			Label:       "Model Routing",
			Description: "Route queries to different providers",
			Fields: []ConfigField{
				{Key: "routing.enabled", Label: "Enabled", Description: "Enable hint-based model routing", Type: FieldBool, Default: "false", Section: "routing"},
				{Key: "routing.default_provider", Label: "Default Provider", Description: "Active LLM for normal queries (e.g. switch claude→deepseek). Requires that provider's API key/model to be set and a 2nd provider configured. Applies live (no restart).", Type: FieldSelect, Default: "claude", Options: []string{"claude", "openai", "deepseek", "ollama"}, Section: "routing"},
				{Key: "routing.classification_enabled", Label: "Auto-Classification", Description: "Automatically classify queries (requires Ollama)", Type: FieldBool, Default: "false", Section: "routing"},
				{Key: "routing.classification_provider", Label: "Classification Provider", Description: "Provider for query classification", Type: FieldSelect, Options: []string{"claude", "ollama"}, Section: "routing"},
				{Key: "routing.max_actions_per_hour", Label: "Max Actions/Hour", Description: "Global action rate limit (0 = unlimited)", Type: FieldInt, Default: "0", Section: "routing"},
				{Key: "routing.light_enabled", Label: "Light-Task Routing", Description: "Route cheap/background tasks (heartbeat, compression, recall, summaries) to a separate provider. When off, they use the default provider.", Type: FieldBool, Default: "true", Section: "routing"},
				{Key: "routing.light_provider", Label: "Light-Task Provider", Description: "Provider for cheap/background tasks. Uses that provider's configured model. Falls back to the default provider if unavailable.", Type: FieldSelect, Default: "claude-haiku", Options: []string{"claude-haiku", "claude", "openai", "deepseek", "ollama"}, Section: "routing"},
			},
		},
		{
			Name:        "cache",
			Label:       "Cache",
			Description: "Response and embedding caching",
			Fields: []ConfigField{
				{Key: "cache.response_enabled", Label: "Response Cache", Description: "Cache LLM responses", Type: FieldBool, Default: "false", Section: "cache"},
				{Key: "cache.response_ttl", Label: "Response TTL", Description: "Cache TTL (Go duration)", Type: FieldString, Default: "60m", Section: "cache"},
				{Key: "cache.response_max_items", Label: "Max Responses", Description: "Maximum cached responses", Type: FieldInt, Default: "1000", Section: "cache"},
				{Key: "cache.embedding_enabled", Label: "Embedding Cache", Description: "Cache embedding computations", Type: FieldBool, Default: "true", Section: "cache"},
				{Key: "cache.embedding_max_items", Label: "Max Embeddings", Description: "Maximum cached embeddings", Type: FieldInt, Default: "10000", Section: "cache"},
			},
		},
		{
			Name:        "app",
			Label:       "Application",
			Description: "General application settings",
			Fields: []ConfigField{
				{Key: "app.system_prompt", Label: "System Prompt", Description: "Base system prompt for the assistant", Type: FieldString, Default: "You are Iulita, a helpful personal AI assistant. Be concise and helpful.", Section: "app"},
				{Key: "app.auto_link_summary", Label: "Auto Link Summary", Description: "Automatically fetch and summarize URLs", Type: FieldBool, Default: "false", Section: "app"},
				{Key: "app.max_links", Label: "Max Links", Description: "Max URLs to fetch per message", Type: FieldInt, Default: "3", Section: "app"},
			},
		},
		{
			Name:        "log",
			Label:       "Logging",
			Description: "Logging configuration",
			Fields: []ConfigField{
				{Key: "log.level", Label: "Level", Description: "Log level", Type: FieldSelect, Default: "info", Options: []string{"debug", "info", "warn", "error"}, Section: "log"},
				{Key: "log.encoding", Label: "Encoding", Description: "Log output format", Type: FieldSelect, Default: "console", Options: []string{"console", "json"}, Section: "log"},
			},
		},
		{
			Name:        "server",
			Label:       "Server",
			Description: "Dashboard web server",
			Fields: []ConfigField{
				{Key: "server.enabled", Label: "Enabled", Description: "Enable web dashboard server", Type: FieldBool, Default: "false", Section: "server"},
				{Key: "server.address", Label: "Address", Description: "Listen address (restart required)", Type: FieldString, Default: ":8080", Section: "server", RestartRequired: true},
			},
		},
		{
			Name:        "mobile",
			Label:       "Mobile Backend",
			Description: "Reserved mobile features; disabled until the independent OAuth backend and acceptance gates are ready",
			Fields: []ConfigField{
				{Key: "mobile.chat_enabled", Label: "Mobile Chat", Type: FieldBool, Default: "false", Section: "mobile", RestartRequired: true},
				{Key: "mobile.device_enabled", Label: "Device Data and Commands", Type: FieldBool, Default: "false", Section: "mobile", RestartRequired: true},
				{Key: "mobile.ui_enabled", Label: "Deterministic UI Control", Type: FieldBool, Default: "false", Section: "mobile", RestartRequired: true},
				{Key: "mobile.vision_enabled", Label: "Experimental Vision", Type: FieldBool, Default: "false", Section: "mobile", RestartRequired: true},
			},
		},
		{
			Name:        "cost",
			Label:       "Cost Tracking",
			Description: "LLM usage cost tracking",
			Fields: []ConfigField{
				{Key: "cost.enabled", Label: "Enabled", Description: "Enable cost tracking", Type: FieldBool, Default: "true", Section: "cost"},
				{Key: "cost.daily_limit_usd", Label: "Daily Limit (USD)", Description: "Max daily spend (0 = unlimited)", Type: FieldString, Default: "0", Section: "cost"},
				{Key: "cost.alert_threshold", Label: "Alert Threshold", Description: "Warning threshold (0-1 fraction of daily limit)", Type: FieldString, Default: "0.8", Section: "cost"},
			},
		},
		{
			Name: "translate", Label: "Z.ai Translation", Description: "Text translation using the existing Z.ai connection",
			Fields: []ConfigField{{Key: "skills.translate.enabled", Label: "Enabled", Description: "Use the existing Z.ai connection for Translation Agent (no additional key)", Type: FieldBool, Default: "false", Section: "translate"}},
		},
		{
			Name:        "selfimprove",
			Label:       "Self-Improvement",
			Description: "Experimental: reflect on complex turns and record reusable lessons (and optional skill drafts)",
			Fields: []ConfigField{
				{Key: "skills.selfimprove.enabled", Label: "Enabled", Description: "Enable the post-turn self-improvement review loop", Type: FieldBool, Default: "false", Section: "selfimprove"},
				{Key: "skills.selfimprove.complexity_threshold", Label: "Complexity Threshold", Description: "Min tool-executing iterations in a turn to trigger a review", Type: FieldInt, Default: "5", Section: "selfimprove"},
				{Key: "skills.selfimprove.propose_skills", Label: "Propose Skills", Description: "Also draft inert, human-approved skill proposals from reviews", Type: FieldBool, Default: "false", Section: "selfimprove"},
			},
		},
		{
			Name:        "http",
			Label:       "HTTP Client",
			Description: "Strict http_request tool: raw HTTP(S) API client through the mandatory [proxy].url",
			Fields: []ConfigField{
				{Key: "skills.http.enabled", Label: "Enabled", Description: "Register the http_request tool (needs [proxy].url; the proxy is mandatory, no direct fallback)", Type: FieldBool, Default: "true", Section: "http"},
				{Key: "skills.http.downloads_enabled", Label: "Downloads", Description: "Streamed downloads into owner-scoped artifacts (effective with dashboard auth)", Type: FieldBool, Default: "true", Section: "http"},
				{Key: "skills.http.raw_artifacts_enabled", Label: "Raw Artifacts", Description: "Allow include_raw_artifact owner-private full-header copies", Type: FieldBool, Default: "true", Section: "http"},
				{Key: "skills.http.consent_threshold_bytes", Label: "Consent Threshold (bytes)", Description: "Downloads beyond this need human confirmation; can only be lowered (ceiling 100000000)", Type: FieldInt, Default: "100000000", Section: "http", RestartRequired: true},
				{Key: "skills.http.max_download_bytes", Label: "Max Download (bytes)", Description: "Download hard cap (ceiling 1000000000)", Type: FieldInt, Default: "1000000000", Section: "http", RestartRequired: true},
				{Key: "skills.http.max_upload_bytes", Label: "Max Upload (bytes)", Description: "Request body cap (ceiling 1073741824)", Type: FieldInt, Default: "16777216", Section: "http", RestartRequired: true},
				{Key: "skills.http.allowed_methods", Label: "Allowed Methods", Description: "Comma-separated method allowlist (empty = all)", Type: FieldString, Default: "", Section: "http", RestartRequired: true},
				{Key: "skills.http.allowed_ports", Label: "Allowed Ports", Description: "Comma-separated port allowlist (empty = 1-65535)", Type: FieldString, Default: "", Section: "http", RestartRequired: true},
			},
		},
	}
}

// SchemaKeys returns all config keys defined in the schema.
func SchemaKeys() []string {
	var keys []string
	for _, s := range CoreConfigSchema() {
		for _, f := range s.Fields {
			keys = append(keys, f.Key)
		}
	}
	return keys
}

// SchemaSecretKeys returns config keys that are marked as secret.
func SchemaSecretKeys() map[string]bool {
	m := make(map[string]bool)
	for _, s := range CoreConfigSchema() {
		for _, f := range s.Fields {
			if f.Secret {
				m[f.Key] = true
			}
		}
	}
	return m
}

// WizardSections returns only sections that should appear in the init wizard,
// sorted by WizardOrder.
func WizardSections() []ConfigSection {
	var sections []ConfigSection
	for _, s := range CoreConfigSchema() {
		if s.WizardOrder > 0 {
			// Filter to wizard-visible fields only.
			var fields []ConfigField
			for _, f := range s.Fields {
				if f.WizardOrder > 0 {
					fields = append(fields, f)
				}
			}
			cs := s
			cs.Fields = fields
			sections = append(sections, cs)
		}
	}
	return sections
}

// GetSection returns a section by name.
func GetSection(name string) (ConfigSection, bool) {
	for _, s := range CoreConfigSchema() {
		if s.Name == name {
			return s, true
		}
	}
	return ConfigSection{}, false
}
