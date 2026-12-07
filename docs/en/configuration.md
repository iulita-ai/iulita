# Configuration

Iulita uses a layered configuration system that supports zero-config local installation while allowing full customization for advanced deployments.

## Configuration Layers

Configuration is loaded in order, with later layers overriding earlier ones:

```
1. Compiled defaults (always present)
2. TOML file (~/.config/iulita/config.toml, optional)
3. Environment variables (IULITA_* prefix)
4. Keyring secrets (macOS Keychain, Linux SecretService)
5. DB overrides (config_overrides table, runtime-editable)
```

### Layer 1: Compiled Defaults

`DefaultConfig()` provides a working configuration with no external files. All model IDs, timeouts, memory settings, and feature flags have sensible defaults. The system works out of the box with just an API key.

When no city or timezone is known, chat assistants use **Irkutsk, Russia** and **`Asia/Irkutsk` (UTC+08:00)** as application fallbacks. Weather without a location, `datetime` without a timezone, and reminders without a timezone use these defaults. Explicit locations, timezones (including `UTC`) and RFC3339 date offsets take precedence. This does not change account profiles or detect the user's physical location; mobile weather never falls back to server IP geolocation. `app.default_timezone` configures the legacy assistant's fallback clock.

### Layer 2: TOML File

Optional. Located at `~/.config/iulita/config.toml` (or `$IULITA_HOME/config.toml`).

The TOML file is **skipped** if:
- No file exists at the config path
- The `db_managed` sentinel file exists (web wizard mode)

See `config.toml.example` for the full reference.

### Layer 3: Environment Variables

All settings can be overridden via `IULITA_*` environment variables:

```
IULITA_CLAUDE_API_KEY      → claude.api_key
IULITA_TELEGRAM_TOKEN      → telegram.token
IULITA_CLAUDE_MODEL        → claude.model
IULITA_STORAGE_PATH        → storage.path
IULITA_SERVER_ADDRESS      → server.address
IULITA_PROXY_URL           → proxy.url
IULITA_TELEGRAM_PROXY_URL  → telegram.proxy_url
```

**Mapping rule**: strip `IULITA_` prefix, lowercase, replace `_` with `.`.

### Layer 4: Keyring Secrets

Secrets are stored securely in the OS keyring:

| Secret | Env Variable | Keyring Account |
|--------|-------------|-----------------|
| Claude API key | `IULITA_CLAUDE_API_KEY` | `claude-api-key` |
| Telegram token | `IULITA_TELEGRAM_TOKEN` | `telegram-token` |
| JWT secret | `IULITA_JWT_SECRET` | `jwt-secret` |
| Config encryption key | `IULITA_CONFIG_KEY` | `config-encryption-key` |

**Fallback chain** for each secret: env variable → keyring → file (for encryption key only) → auto-generate (for JWT only).

The keyring uses `zalando/go-keyring`:
- **macOS**: Keychain
- **Linux**: SecretService (GNOME Keyring, KDE Wallet)
- **Fallback**: encrypted file at `~/.config/iulita/encryption.key`

### Layer 5: DB Overrides (Config Store)

Runtime-editable configuration stored in the `config_overrides` SQLite table. Managed via:
- Dashboard config editor
- Chat-based `skills` tool (`set_config` action)
- Web setup wizard

**Features:**
- AES-256-GCM encryption for secret values
- Immediate hot-reload via event bus
- Audit logging (who changed what, when)
- Immutable restart-only keys protected

## XDG-Compliant Paths

| Platform | Config | Data | Cache | State |
|----------|--------|------|-------|-------|
| **macOS** | `~/Library/Application Support/iulita/` | `~/Library/Application Support/iulita/` | `~/Library/Caches/iulita/` | `~/Library/Application Support/iulita/` |
| **Linux** | `~/.config/iulita/` | `~/.local/share/iulita/` | `~/.cache/iulita/` | `~/.local/state/iulita/` |

**Override**: set `IULITA_HOME` to use a custom root with `data/`, `cache/`, `state/` subdirs.

### Derived Paths

| Path | Location |
|------|----------|
| Config file | `{ConfigDir}/config.toml` |
| Database | `{DataDir}/iulita.db` |
| ONNX models | `{DataDir}/models/` |
| Skills | `{DataDir}/skills/` |
| External skills | `{DataDir}/external-skills/` |
| Log file | `{StateDir}/iulita.log` |
| Encryption key | `{ConfigDir}/encryption.key` |

## Config Sections

### App

| Key | Default | Description |
|-----|---------|-------------|
| `app.system_prompt` | (built-in) | Base system prompt for the assistant |
| `app.default_timezone` | `Asia/Irkutsk` | Fallback clock timezone when no user timezone is known |
| `claude.context_window` | 200000 | Token budget for context |
| `claude.request_timeout` | 120s | Per-message timeout |

### Claude (Primary LLM)

| Key | Default | Description |
|-----|---------|-------------|
| `claude.api_key` | — | Anthropic API key (required) |
| `claude.model` | `claude-sonnet-4-6` | Model ID |
| `claude.max_tokens` | 4096 | Max output tokens |
| `claude.base_url` | — | Override API base URL |
| `claude.thinking` | `off` | Thinking mode: `off`, `low`, `medium`, `high` |

### Ollama (Local LLM)

| Key | Default | Description |
|-----|---------|-------------|
| `ollama.url` | `http://localhost:11434` | Ollama server URL |
| `ollama.model` | — | Model name |

### OpenAI (Compatibility)

| Key | Default | Description |
|-----|---------|-------------|
| `openai.api_key` | — | API key |
| `openai.model` | — | Model ID |
| `openai.base_url` | `https://api.openai.com/v1` | API base URL |

### Telegram

| Key | Default | Description |
| --- | --- | --- |
| `telegram.token` | `—` | Bot token; secret configuration. |
| `telegram.allowed_ids` | `[]` | Numeric user allowlist; empty permits all. |
| `telegram.day_widgets` | `true` | Enables `/day`, `/day text` and weather widgets; false keeps weather text only. Restart required. |
| `telegram.day_actions` | `true` | Confirmed day-card changes; restart required. |
| `telegram.aliases` | `[]` | Already-active additional usernames, without @. |
| `telegram.preferred_username` | `empty` | Verified name used for generated bot/topic links. |
| `telegram.test_environment` | `false` | Isolated Telegram test server; requires separate credentials. |
| `telegram.debounce_window` | `1.5s` | Coalescing interval, with actor/topic isolation. |
| `telegram.rate_limit` | `0` | Messages per rate window; 0 means unlimited. |
| `telegram.rate_window` | `1m` | Per-chat rate window. |
| `telegram.draft_streaming` | `false` | Compatibility option; final privacy classification still buffers replies. |

Missing day keys default to true after upgrades; explicit false values and persisted dashboard overrides remain effective. Use `IULITA_TELEGRAM_DAY_WIDGETS` and `IULITA_TELEGRAM_DAY_ACTIONS` for environment overrides. These two switches are global across Telegram instances. Usernames are assigned by the owner through BotFather and verified by Iulita, not registered by configuration. See the [Telegram guide](telegram.md#settings-and-upgrades).

### Storage

| Key | Default | Description |
|-----|---------|-------------|
| `storage.path` | `{DataDir}/iulita.db` | SQLite database path (restart-only) |

### Server

| Key | Default | Description |
|-----|---------|-------------|
| `server.address` | `:8080` | Listen address (restart-only) |

### Auth

| Key | Default | Description |
|-----|---------|-------------|
| `auth.jwt_secret` | (auto-generated) | JWT signing key |
| `auth.token_expiry` | 24h | Access token TTL |
| `auth.refresh_expiry` | 168h | Refresh token TTL |

### Proxy

| Key | Default | Description |
|-----|---------|-------------|
| `proxy.url` | — | HTTP/SOCKS5 proxy (restart-only) |
| `telegram.proxy_url` | — | HTTP(S) proxy for Telegram bot API calls and file transfers. Set `IULITA_TELEGRAM_PROXY_URL` in a database-managed deployment. An empty value inherits the application transport. Restart to apply. |

### Memory

| Key | Default | Description |
|-----|---------|-------------|
| `skills.memory.half_life_days` | 30 | Temporal decay half-life |
| `skills.memory.mmr_lambda` | 0 | MMR diversity (0.7 recommended) |
| `skills.memory.vector_weight` | 0 | Hybrid search weight |
| `skills.memory.triggers` | `[]` | Memory trigger keywords |

### Insights

| Key | Default | Description |
|-----|---------|-------------|
| `skills.insights.min_facts` | 20 | Minimum facts for generation |
| `skills.insights.max_pairs` | 6 | Max cluster pairs per run |
| `skills.insights.ttl` | 720h | Insight expiry (30 days) |
| `skills.insights.interval` | 24h | Generation frequency |
| `skills.insights.quality_threshold` | 0 | Min quality score |

### Embedding

| Key | Default | Description |
|-----|---------|-------------|
| `embedding.enabled` | true | Enable ONNX embeddings |
| `embedding.model` | `KnightsAnalytics/all-MiniLM-L6-v2` | Model name |

### Scheduler

| Key | Default | Description |
|-----|---------|-------------|
| `scheduler.enabled` | true | Enable task scheduler |
| `scheduler.worker_token` | — | Bearer token for remote workers |

### Skills: HTTP tool (`[skills.http]`) {#skillshttp}

Strict `http_request` tool settings. The proxy always comes from
`[proxy].url` and is mandatory for this tool. Most limits are startup-only;
`enabled` is hot-reloadable. `consent_threshold_bytes` can only be lowered,
never raised above 100 MB.

| Key | Default | Description |
|-----|---------|-------------|
| `skills.http.enabled` | true | Register the http_request tool (needs `[proxy].url`) |
| `skills.http.downloads_enabled` | true | Enable streamed downloads + Files-view delivery (effective with auth) |
| `skills.http.raw_artifacts_enabled` | true | Allow `include_raw_artifact` owner-private copies |
| `skills.http.allowed_methods` | `[]` | Method allowlist (empty = all) |
| `skills.http.allowed_ports` | `[]` | Port allowlist (empty = 1–65535) |
| `skills.http.max_download_bytes` | 1000000000 | Download hard cap |
| `skills.http.consent_threshold_bytes` | 100000000 | Download consent threshold (lowering only) |
| `skills.http.max_upload_bytes` | 16777216 | Request body cap |
| `skills.http.inline_max_bytes` | 2097152 | Inline response read cap |
| `skills.http.max_chain_steps` | 10 | Steps per chain |
| `skills.http.max_redirects` | 5 | Redirect hops (same_origin mode) |
| `skills.http.request_timeout` | 60s | Per non-download step |
| `skills.http.chain_budget` | 5m | Summed non-download steps per run |
| `skills.http.wall_timeout` | 35m | Whole-operation wall clock (incl. consent waits) |
| `skills.http.artifact_dir` | `<data>/http-artifacts` | Artifact storage root (0700) |
| `skills.http.artifact_ttl` | 24h | Artifact retention |
| `skills.http.quota_global_bytes` | 5000000000 | Global artifact quota |
| `skills.http.quota_user_bytes` | 1000000000 | Per-user artifact quota |

### Cost

| Key | Default | Description |
|-----|---------|-------------|
| `cost.daily_limit_usd` | 0 | Daily cost cap (0 = unlimited) |

### Cache

| Key | Default | Description |
|-----|---------|-------------|
| `cache.enabled` | false | Enable response caching |
| `cache.ttl` | 60m | Cache TTL |
| `cache.max_items` | 1000 | Max cached responses |

### Metrics

| Key | Default | Description |
|-----|---------|-------------|
| `metrics.enabled` | false | Enable Prometheus metrics |
| `metrics.address` | `:9090` | Metrics server address |

## Setup Wizard

### CLI Wizard (`iulita init`)

Interactive setup that guides through:
1. LLM provider selection (Claude/OpenAI/Ollama, multi-select)
2. API key entry (stored in keyring)
3. Optional integrations (Telegram, proxy, embedding)
4. Model selection (dynamic fetch from provider)

Secrets go to keyring; non-secrets go to `config.toml`.

### Web Setup Wizard (Docker)

For Docker deployments without terminal access:

1. Server starts in **setup mode** when no LLM is configured and wizard not completed
2. Dashboard-only mode (no skills, scheduler, or channels)
3. 5-step wizard: Welcome/Import → Provider → Config → Features → Complete
4. TOML import support (paste existing config)
5. Creates `db_managed` sentinel file (disables TOML loading)
6. Sets `_system.wizard_completed` in config_overrides

## Hot-Reload

These settings can change at runtime without restart:

| Setting | Trigger | Mechanism |
|---------|---------|-----------|
| Claude model/tokens/key | Dashboard config editor | `UpdateModel()`/`UpdateMaxTokens()`/`UpdateAPIKey()` |
| Telegram token | Dashboard config editor | `channelmgr.UpdateConfigToken()` → restart instance |
| Skill enable/disable | Dashboard or chat | `registry.EnableSkill()`/`DisableSkill()` |
| Skill config (API keys) | Dashboard config editor | `ConfigReloadable.OnConfigChanged()` |
| System prompt | Dashboard config editor | `asst.SetSystemPrompt()` |
| Thinking budget | Dashboard config editor | `asst.SetThinkingBudget()` |

### Restart-Only Settings

These require a full restart:
- `storage.path`
- `server.address`
- `proxy.url`
- `security.config_key_env`

## AES-256-GCM Encryption

Secret config values in the DB are encrypted:

1. **Key source**: `IULITA_CONFIG_KEY` env → keyring → auto-generated file
2. **Algorithm**: AES-256-GCM (authenticated encryption)
3. **Format**: `base64(12-byte-nonce ‖ ciphertext)`
4. **Auto-encrypt**: keys declared as `secret_keys` in SKILL.md are always encrypted
5. **Never leaked**: dashboard API returns empty values for encrypted keys


## Models, voice and remote clients

Model profiles, encrypted connections, paid verification and task roles are
managed in **Settings → Models**; see [model routing](../model-routing.md).
This policy is separate from legacy provider defaults above.

Voice settings are `transcription.provider`, `.api_key`, `.model`, `.base_url`.
Use provider `openai` for a Whisper-compatible endpoint or `zai` for GLM-ASR.
Dashboard settings override TOML and hot reload. See [voice input](channels.md#voice-input).

Mobile/remote flags are restart-only, all default `false`:
`mobile.chat_enabled`, `mobile.device_enabled`, `mobile.ui_enabled`,
`mobile.vision_enabled`. `mobile.runtime_file` points to explicit runtime JSON.
UI and Vision remain blocked by the build-owned native acceptance gate.
See [the API guide](mobile-api.md) for initialization, TLS, separate OAuth
registrations, Device Flow, service scopes and rotation.
