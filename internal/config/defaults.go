package config

import "github.com/iulita-ai/iulita/internal/defaults"

// DefaultConfig returns a Config with sensible defaults for local installation.
// No config file needed — the app works out of the box with just an API key.
func DefaultConfig(paths *Paths) *Config {
	return &Config{
		Diagnostics: DefaultDiagnostics(),
		App: AppConfig{
			SystemPrompt:    "You are Iulita, a helpful personal AI assistant. Be concise and helpful.",
			DefaultTimezone: defaults.Timezone,
			AutoLinkSummary: false,
			MaxLinks:        3,
		},
		Log: LogConfig{
			Level:    "info",
			Encoding: "console",
		},
		Claude: ClaudeConfig{
			Model:          "claude-sonnet-4-6",
			MaxTokens:      4096,
			ContextWindow:  200000,
			RequestTimeout: "120s",
		},
		OpenAI: OpenAIConfig{
			MaxTokens: 4096,
		},
		DeepSeek: DeepSeekConfig{
			Model:     "deepseek-flash", // current image-capable Flash; legacy calls disable thinking explicitly
			MaxTokens: 8192,
		},
		Storage: StorageConfig{
			Path: paths.DatabaseFile(),
		},
		Server: ServerConfig{
			Address:          ":8080",
			WorkspaceEnabled: true,
		},
		Auth: AuthConfig{
			TokenExpiry:   "24h",
			RefreshExpiry: "168h",
		},
		Skills: SkillsConfig{
			MCP: MCPConfig{Enabled: true, AllowedOrigins: []string{"*"}},
			Web: WebConfig{ExaEnabled: true},
			Dir: paths.SkillsDir(),
			Memory: MemoryConfig{
				HalfLifeDays: 30,
				MMRLambda:    0.7,
				VectorWeight: 0.5, // balanced hybrid search (0 = pure FTS, 1 = pure vector)
				Triggers:     []string{"remember", "save this", "note this", "don't forget"},
				SystemPrompt: defaultMemorySystemPrompt,
			},
			Insights: InsightsConfig{
				Enabled:          true,
				Interval:         "24h",
				MinFacts:         20,
				MaxPairs:         6,
				TTL:              "720h",
				QualityThreshold: 3,
			},
			ShellExec: ShellExecConfig{
				Timeout:        "10s",
				ForbiddenPaths: []string{"~/.ssh", "~/.gnupg", "/etc/shadow", "/etc/passwd"},
			},
			HTTP: HTTPSkillConfig{
				// On by default: the tool registers whenever [proxy].url is
				// configured; without a proxy it stays unavailable
				// (proxy_required) and the rest of Iulita runs normally.
				Enabled: true,
				// Delivery requires an authenticated dashboard; the store is
				// only wired when auth is active (main.go gate).
				DownloadsEnabled:      true,
				RawArtifactsEnabled:   true,
				MaxDownloadBytes:      1_000_000_000,
				ConsentThresholdBytes: 100_000_000,
				MaxUploadBytes:        16 << 20,
				InlineMaxBytes:        2 << 20,
				MaxChainSteps:         10,
				MaxRedirects:          5,
				RequestTimeout:        "60s",
				ChainBudget:           "5m",
				WallTimeout:           "35m",
				ArtifactDir:           paths.HTTPArtifactDir(),
				ArtifactTTL:           "24h",
				QuotaGlobalBytes:      5_000_000_000,
				QuotaUserBytes:        1_000_000_000,
			},
			Google: GoogleConfig{
				RedirectURL: "http://localhost:8080/api/google/callback",
			},
			SlackOAuth: SlackOAuthConfig{
				RedirectURL: "http://localhost:8080/api/slack/callback",
			},
			SelfImprove: SelfImproveConfig{
				Enabled:             false,
				ComplexityThreshold: 5,
				ProposeSkills:       false,
			},
			External: ExternalSkillsConfig{
				Enabled:      true,
				Dir:          paths.ExternalSkillsDir(),
				MaxInstalled: 50,
				AllowShell:   false,
				AllowDocker:  false,
				AllowWASM:    true,
				Docker: DockerConfig{
					Image:       "python:3.12-slim",
					MemoryLimit: "256m",
					CPULimit:    "0.5",
					Timeout:     "30s",
				},
			},
		},
		Scheduler: SchedulerConfig{
			Enabled:      true,
			PollInterval: "30s",
			Concurrency:  2,
		},
		TechFacts: TechFactsConfig{
			Enabled:  true,
			Interval: "6h",
		},
		Heartbeat: HeartbeatConfig{
			Interval: "6h",
		},
		Embedding: EmbeddingConfig{
			Provider: "onnx",
			ModelDir: paths.ModelsDir(),
		},
		Telegram: TelegramConfig{
			BusinessDailyFinancialOperations: 10,
			BusinessDailyStars:               100,
			BusinessRestoreGeneration:        "initial",

			DayWidgets:     true,
			DayActions:     true,
			DebounceWindow: "1.5s",
			RateWindow:     "1m",
		},
		Cost: CostConfig{
			Enabled:        true,
			AlertThreshold: 0.8,
			Prices:         DefaultModelPrices(),
		},
		Routing: RoutingConfig{
			DefaultProvider: "claude",
			LightProvider:   "claude-haiku",
			LightEnabled:    true,
		},
		Cache: CacheConfig{
			ResponseTTL:       "60m",
			ResponseMaxItems:  1000,
			EmbeddingEnabled:  true,
			EmbeddingMaxItems: 10000,
		},
	}
}

const defaultMemorySystemPrompt = `MEMORY RULES:
- When the user asks you to remember, save, or note something, you MUST call the ` + "`remember`" + ` tool. Never just reply conversationally — always call the tool first, then confirm.
- If the user says "remember this" referring to a previous message, extract the relevant content from conversation history and save it via the ` + "`remember`" + ` tool.
- When recalling information, use the ` + "`recall`" + ` tool to search memory before answering from general knowledge.`

// DefaultModelPrices returns the compiled-in per-model price table. Exported so
// the cost tracker can fall back to it when no prices are configured (the price
// map cannot be expressed in the flat structToMap koanf layer).
func DefaultModelPrices() map[string]ModelPrice {
	return map[string]ModelPrice{
		// Current generation
		"claude-opus-4-6":           {InputPerMillion: 5.0, OutputPerMillion: 25.0},
		"claude-sonnet-4-6":         {InputPerMillion: 3.0, OutputPerMillion: 15.0},
		"claude-haiku-4-5-20251001": {InputPerMillion: 1.0, OutputPerMillion: 5.0},
		"claude-haiku-4-5":          {InputPerMillion: 1.0, OutputPerMillion: 5.0},
		// Legacy
		"claude-sonnet-4-5-20250929": {InputPerMillion: 3.0, OutputPerMillion: 15.0},
		"claude-sonnet-4-5":          {InputPerMillion: 3.0, OutputPerMillion: 15.0},
		"claude-opus-4-5-20251101":   {InputPerMillion: 5.0, OutputPerMillion: 25.0},
		"claude-opus-4-5":            {InputPerMillion: 5.0, OutputPerMillion: 25.0},
		"claude-opus-4-1-20250805":   {InputPerMillion: 15.0, OutputPerMillion: 75.0},
		"claude-opus-4-1":            {InputPerMillion: 15.0, OutputPerMillion: 75.0},
		"claude-sonnet-4-20250514":   {InputPerMillion: 3.0, OutputPerMillion: 15.0},
		"claude-sonnet-4-0":          {InputPerMillion: 3.0, OutputPerMillion: 15.0},
		"claude-opus-4-20250514":     {InputPerMillion: 15.0, OutputPerMillion: 75.0},
		"claude-opus-4-0":            {InputPerMillion: 15.0, OutputPerMillion: 75.0},
		"claude-3-haiku-20240307":    {InputPerMillion: 0.25, OutputPerMillion: 1.25},

		// Documentation snapshot 2026-10-05. DeepSeek peak rates are conservative
		// estimates at every hour; off-peak and China holidays are not invoices.
		// Deprecated Flash aliases currently map to the new Flash endpoint.
		"deepseek-flash":               {InputPerMillion: 0.30, OutputPerMillion: 1.20, CacheHitPerMillion: 0.006},
		"deepseek-v4-flash":            {InputPerMillion: 0.30, OutputPerMillion: 1.20, CacheHitPerMillion: 0.006},
		"deepseek-v4-flash-vision-exp": {InputPerMillion: 0.30, OutputPerMillion: 1.20, CacheHitPerMillion: 0.006},
		"deepseek-v4-pro":              {InputPerMillion: 1.32, OutputPerMillion: 3.96, CacheHitPerMillion: 0.044},
		// Older historical aliases retain their historical estimate only.
		"deepseek-chat":     {InputPerMillion: 0.14, OutputPerMillion: 0.28, CacheHitPerMillion: 0.0028},
		"deepseek-reasoner": {InputPerMillion: 0.14, OutputPerMillion: 0.28, CacheHitPerMillion: 0.0028},
		"glm-5.3-flash":     {InputPerMillion: 0.15, OutputPerMillion: 0.50, CacheHitPerMillion: 0.03},
		"glm-5.3":           {InputPerMillion: 1.40, OutputPerMillion: 4.40, CacheHitPerMillion: 0.26},
		// GLM 5.4 pricing verified against Z.ai documentation on 2026-12-03.
		"glm-5.4": {InputPerMillion: 1.40, OutputPerMillion: 4.40, CacheHitPerMillion: 0.26},
	}
}
