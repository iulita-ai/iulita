package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/profile"
	"github.com/iulita-ai/iulita/internal/storage"
	"github.com/uptrace/bun"
	"github.com/uptrace/bun/dialect/sqlitedialect"
	"github.com/uptrace/bun/driver/sqliteshim"
	"golang.org/x/sync/semaphore"
)

// memDBCounter gives each in-memory store a unique shared-cache name.
var memDBCounter atomic.Int64

// EmbedFunc generates embeddings for texts. Used as a callback to avoid import cycles.
type EmbedFunc func(ctx context.Context, texts []string) ([][]float32, error)

// Store implements storage.Repository using SQLite via bun.
type Store struct {
	filePath             string
	profileReaders       sync.Map
	profileBatches       sync.Map
	profileDecisionMu    sync.Mutex
	webHistoryLocks      webHistoryLocks
	webHistoryReader     atomic.Pointer[WorkspaceHistoryReader]
	diagnosticHeadroomMu sync.RWMutex
	diagnosticHeadroom   *diagnosticHeadroomGuard
	diagnosticClosed     bool
	diagnosticMemory     bool
	db                   *bun.DB
	diagnosticDB         *bun.DB
	securityReservations *semaphore.Weighted
	writeReservations    *semaphore.Weighted
	halfLifeDays         float64   // temporal decay half-life for memory ranking
	mmrLambda            float64   // MMR diversity parameter (0 = disabled)
	embedFunc            EmbedFunc // optional: auto-embed on save
}

// SetHalfLifeDays configures the temporal decay half-life for memory ranking.
func (s *Store) SetHalfLifeDays(days float64) {
	s.halfLifeDays = days
}

// SetMMRLambda configures the MMR diversity parameter for memory retrieval.
// 0 = disabled, 0.7 recommended. Higher values favor relevance over diversity.
func (s *Store) SetMMRLambda(lambda float64) {
	s.mmrLambda = lambda
}

// SetEmbedFunc sets a callback for auto-embedding facts and insights on save.
func (s *Store) SetEmbedFunc(fn EmbedFunc) {
	s.embedFunc = fn
}

// New creates a new SQLite store at the given file path.
func New(path string) (*Store, error) {
	// busy_timeout is set via DSN so it applies to every pooled connection (a
	// PRAGMA on a single connection would not). It makes a writer wait up to 5s for
	// the WAL write lock and retry, instead of failing immediately with SQLITE_BUSY,
	// so the live assistant tolerates a long-running import holding the writer.
	dsn := fmt.Sprintf("file:%s?cache=private&mode=rwc&_pragma=busy_timeout(5000)", path)
	if path == ":memory:" {
		// A plain `:memory:` shared cache is PROCESS-WIDE — every store shares one DB,
		// so test stores leak state into each other whenever a connection lingers
		// (async saves, coverage timing) → flaky cross-test pollution. Give each
		// in-memory store a uniquely-named shared-cache DB so it is isolated while
		// still allowing connection-pool sharing within itself. Prod uses a file path.
		dsn = fmt.Sprintf("file:iulita_mem_%d?mode=memory&cache=shared&_pragma=busy_timeout(5000)", memDBCounter.Add(1))
	}
	sqldb, err := sql.Open(sqliteshim.ShimName, dsn)
	if err != nil {
		return nil, fmt.Errorf("opening sqlite: %w", err)
	}

	db := bun.NewDB(sqldb, sqlitedialect.New())

	ctx := context.Background()

	// Enable WAL mode for concurrent read/write support.
	if _, walErr := db.ExecContext(ctx, `PRAGMA journal_mode=WAL`); walErr != nil {
		return nil, fmt.Errorf("enabling WAL mode: %w", walErr)
	}

	// Performance tuning: safe with WAL mode, significant speedup.
	pragmas := []string{
		`PRAGMA synchronous=NORMAL`, // safe with WAL; 2x write speedup vs FULL
		`PRAGMA mmap_size=8388608`,  // 8MB memory-mapped I/O
		`PRAGMA cache_size=-2000`,   // ~2MB page cache in process
		`PRAGMA temp_store=MEMORY`,  // temp tables in RAM (faster FTS5, sorts)
	}
	for _, p := range pragmas {
		if _, pragmaErr := db.ExecContext(ctx, p); pragmaErr != nil {
			return nil, fmt.Errorf("setting pragma %q: %w", p, pragmaErr)
		}
	}

	// This separate, single-connection pool shares the same database but never
	// changes the ordinary pool's five-second busy handler. Diagnostic writes
	// are optional observations and must yield promptly to native authority.
	diagnosticSQL, err := sql.Open(sqliteshim.ShimName, strings.Replace(dsn, "busy_timeout(5000)", "busy_timeout(25)", 1))
	if err != nil {
		return nil, errors.Join(fmt.Errorf("opening diagnostic sqlite pool: %w", err), db.Close())
	}
	diagnosticSQL.SetMaxOpenConns(1)
	diagnosticSQL.SetMaxIdleConns(1)
	return &Store{filePath: path, db: db, diagnosticDB: bun.NewDB(diagnosticSQL, sqlitedialect.New()), securityReservations: semaphore.NewWeighted(1), writeReservations: semaphore.NewWeighted(1), diagnosticMemory: path == ":memory:"}, nil
}

func (s *Store) RunMigrations(ctx context.Context) error {
	// Account-wide preferences have their own owner key, independent of any
	// channel source. Created below, after the normal users table migration.
	models := []struct {
		model any
		name  string
	}{
		{(*domain.User)(nil), "users"},
		{(*domain.UserChannel)(nil), "user_channels"},
		{(*domain.ChannelInstance)(nil), "channel_instances"},
		{(*telegramAvatar)(nil), "telegram_avatars"},
		{(*domain.ChatMessage)(nil), "chat_messages"},
		{(*domain.Reminder)(nil), "reminders"},
		{(*reminderDeliveryClaim)(nil), "reminder_delivery_claims"},
		{(*domain.Directive)(nil), "directives"},
		{(*domain.Fact)(nil), "facts"},
		{(*domain.Insight)(nil), "insights"},
		{(*domain.TechFact)(nil), "tech_facts"},
		{(*domain.Task)(nil), "tasks"},
		{(*domain.SchedulerState)(nil), "scheduler_states"},
		{(*domain.AuditEntry)(nil), "audit_log"},
		{(*domain.SkillExecution)(nil), "skill_executions"},
		{(*domain.SkillProposal)(nil), "skill_proposals"},
		{(*domain.UsageRecord)(nil), "usage_stats"},
		{(*domain.LLMUsageAttempt)(nil), "llm_usage_attempts"},
		{(*domain.ConfigOverride)(nil), "config_overrides"},
		{(*domain.AgentJob)(nil), "agent_jobs"},
		{(*domain.GoogleAccount)(nil), "google_accounts"},
		{(*domain.InstalledSkill)(nil), "installed_skills"},
		{(*domain.TodoItem)(nil), "todo_items"},
		{(*domain.Credential)(nil), "credentials"},
		{(*domain.CredentialBinding)(nil), "credential_bindings"},
		{(*domain.CredentialAudit)(nil), "credential_audit"},
		// Claude export import: isolated read-only archive + dedup ledger + run summary.
		{(*domain.ImportedConversation)(nil), "imported_conversations"},
		{(*domain.ImportedMessage)(nil), "imported_messages"},
		{(*domain.ImportedFactKey)(nil), "imported_fact_keys"},
		{(*domain.ImportRun)(nil), "import_runs"},
		// Slack proactive-delivery routing (survives cache eviction + restarts).
		{(*domain.SlackChatRoute)(nil), "slack_chat_routes"},
		{(*domain.TelegramConversationRoute)(nil), "telegram_conversation_routes"},
		{(*domain.TelegramTopicDeletion)(nil), "telegram_topic_deletions"},
		{(*domain.TelegramTopicState)(nil), "telegram_topic_states"},
		{(*domain.TelegramTopicOperation)(nil), "telegram_topic_operations"},
		// Slack personal user-token OAuth account (owner-only).
		{(*domain.SlackAccount)(nil), "slack_accounts"},
		// HTTP tool: origin-bound credential grants (additive, plan §8.1).
		{(*domain.HTTPCredentialGrant)(nil), "http_credential_grants"},
		// HTTP tool: download artifacts metadata (additive, plan §9.2).
		{(*domain.HTTPArtifact)(nil), "http_artifacts"},
		// HTTP tool: standing mutation approvals ("always allow") (additive).
		{(*domain.HTTPStandingGrant)(nil), "http_standing_grants"},
		{(*domain.MCPRecord)(nil), "mcp_records"},
		{(*domain.MCPRecordEvent)(nil), "mcp_record_events"},
	}

	// Rename legacy "dreams" table to "insights" (preserves existing data).
	s.db.ExecContext(ctx, `ALTER TABLE dreams RENAME TO insights`)

	for _, m := range models {
		_, err := s.db.NewCreateTable().
			Model(m.model).
			IfNotExists().
			Exec(ctx)
		if err != nil {
			return fmt.Errorf("creating %s table: %w", m.name, err)
		}
	}

	if err := s.migrateTelegramBotIdentity(ctx); err != nil {
		return err
	}
	if err := s.migrateMCPIndexes(ctx); err != nil {
		return fmt.Errorf("creating MCP indexes: %w", err)
	}

	if _, err := s.db.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS account_directives(user_id TEXT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,content TEXT NOT NULL,updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP)`); err != nil {
		return fmt.Errorf("creating account directives: %w", err)
	}

	// Add new columns to insights table (tolerates "duplicate column" errors).
	insightColumns := []string{
		`ALTER TABLE insights ADD COLUMN quality INTEGER DEFAULT 0`,
		`ALTER TABLE insights ADD COLUMN access_count INTEGER DEFAULT 0`,
		`ALTER TABLE insights ADD COLUMN last_accessed_at DATETIME`,
		`ALTER TABLE insights ADD COLUMN expires_at DATETIME`,
	}
	for _, stmt := range insightColumns {
		s.db.ExecContext(ctx, stmt) // ignore "duplicate column" errors
	}

	// Unique index for tech_facts upsert support.
	s.db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_techfacts_unique ON tech_facts(chat_id, category, key)`)

	// FTS tables and triggers are created/rebuilt later in the migration (after user_id columns).

	// Add one-shot task columns (tolerates "duplicate column" errors).
	s.db.ExecContext(ctx, `ALTER TABLE tasks ADD COLUMN one_shot BOOLEAN NOT NULL DEFAULT 0`)
	s.db.ExecContext(ctx, `ALTER TABLE tasks ADD COLUMN delete_after_run BOOLEAN NOT NULL DEFAULT 0`)

	// Task queue indexes for efficient claiming and listing.
	taskIndexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_tasks_status_scheduled ON tasks(status, scheduled_at)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_tasks_unique_key ON tasks(unique_key) WHERE unique_key != ''`,
		`CREATE INDEX IF NOT EXISTS idx_tasks_type ON tasks(type)`,
	}
	for _, stmt := range taskIndexes {
		if _, err := s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("creating task index: %w", err)
		}
	}

	// Clear unique_key on completed/failed tasks so jobs can be re-created.
	s.db.ExecContext(ctx, `UPDATE tasks SET unique_key = '' WHERE status IN ('done', 'failed') AND unique_key != ''`)

	// Agent jobs: per-user scoping + optional wake-gate (tolerates "duplicate column").
	agentJobNewCols := []string{
		`ALTER TABLE agent_jobs ADD COLUMN user_id TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE agent_jobs ADD COLUMN wake_gate_prompt TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE agent_jobs ADD COLUMN profile_id TEXT NOT NULL DEFAULT ''`,
	}
	for _, stmt := range agentJobNewCols {
		s.db.ExecContext(ctx, stmt) //nolint:errcheck,gosec // ignore "duplicate column" errors
	}
	s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_agent_jobs_user ON agent_jobs(user_id)`) //nolint:errcheck,gosec // best-effort

	// Usage stats: unique index for hourly upsert.
	s.db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_usage_stats_chat_hour ON usage_stats(chat_id, hour)`)

	// Add cost_usd column to usage_stats (tolerates "duplicate column" error).
	s.db.ExecContext(ctx, `ALTER TABLE usage_stats ADD COLUMN cost_usd REAL NOT NULL DEFAULT 0`)

	// Token usage stats: add model, provider, and cache token columns.
	usageNewCols := []string{
		`ALTER TABLE usage_stats ADD COLUMN model TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE usage_stats ADD COLUMN provider TEXT NOT NULL DEFAULT ''`,
		`ALTER TABLE usage_stats ADD COLUMN cache_read_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE usage_stats ADD COLUMN cache_creation_tokens INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE usage_stats ADD COLUMN cost_known_requests INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE usage_stats ADD COLUMN cost_unknown_requests INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE usage_stats ADD COLUMN usage_unknown_requests INTEGER NOT NULL DEFAULT 0`,
	}
	for _, stmt := range usageNewCols {
		s.db.ExecContext(ctx, stmt) //nolint:errcheck,gosec // ignore "duplicate column" errors
	}
	// Deduplicate existing rows before rebuilding unique index.
	//nolint:errcheck,gosec // dedup migration — best-effort, OK to fail on empty table
	s.db.ExecContext(ctx, `DELETE FROM usage_stats WHERE id NOT IN (
			SELECT MIN(id) FROM usage_stats GROUP BY chat_id, model, provider, hour)`)

	// Rebuild unique index to include model for per-model tracking.
	s.db.ExecContext(ctx, `DROP INDEX IF EXISTS idx_usage_stats_chat_hour`) //nolint:errcheck,gosec
	if _, err := s.db.ExecContext(ctx, `DROP INDEX IF EXISTS idx_usage_stats_chat_model_hour`); err != nil {
		return fmt.Errorf("migrating usage_stats provider identity: %w", err)
	}
	if _, err := s.db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_usage_stats_chat_model_provider_hour ON usage_stats(chat_id, model, provider, hour)`); err != nil {
		return fmt.Errorf("creating usage_stats unique index: %w", err)
	}
	s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_usage_stats_hour ON usage_stats(hour)`)          //nolint:errcheck,gosec
	s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_usage_stats_user ON usage_stats(user_id, hour)`) //nolint:errcheck,gosec

	// Google accounts: unique index for user_id + account_email.
	s.db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_google_accounts_user_email ON google_accounts(user_id, account_email)`)

	// Slack account: single-owner enforcement (defense in depth beyond the bun unique tag).
	s.db.ExecContext(ctx, `CREATE UNIQUE INDEX IF NOT EXISTS idx_slack_accounts_user ON slack_accounts(user_id)`) //nolint:errcheck,gosec

	// Embedding cache table.
	_, err := s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS embedding_cache (
			content_hash TEXT PRIMARY KEY,
			embedding BLOB NOT NULL,
			dimensions INTEGER NOT NULL,
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			accessed_at DATETIME DEFAULT CURRENT_TIMESTAMP
		)
	`)
	if err != nil {
		return fmt.Errorf("creating embedding_cache table: %w", err)
	}

	// Response cache table.
	_, err = s.db.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS response_cache (
			prompt_hash TEXT PRIMARY KEY,
			model TEXT NOT NULL,
			response TEXT NOT NULL,
			usage_json TEXT NOT NULL DEFAULT '{}',
			created_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			accessed_at DATETIME DEFAULT CURRENT_TIMESTAMP,
			hit_count INTEGER NOT NULL DEFAULT 0
		)
	`)
	if err != nil {
		return fmt.Errorf("creating response_cache table: %w", err)
	}

	// Audit log: index for querying by chat.
	s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_audit_log_chat ON audit_log(chat_id, created_at)`)
	s.db.ExecContext(ctx, `CREATE INDEX IF NOT EXISTS idx_audit_log_action ON audit_log(action, created_at)`) //nolint:errcheck,gosec

	// Skill execution telemetry: indexes for per-skill and per-user aggregation.
	for _, stmt := range []string{
		`CREATE INDEX IF NOT EXISTS idx_skill_exec_name ON skill_executions(skill_name, created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_skill_exec_user ON skill_executions(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_skill_proposals_status ON skill_proposals(status, created_at)`,
	} {
		if _, err = s.db.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("creating index (%s): %w", stmt, err)
		}
	}

	// Account availability is rechecked by the mobile browser authorization flow.
	if _, stepErr1 := s.db.ExecContext(ctx, `ALTER TABLE users ADD COLUMN disabled BOOLEAN NOT NULL DEFAULT 0`); stepErr1 != nil {
		if _, checkErr := s.db.ExecContext(ctx, `SELECT disabled FROM users LIMIT 0`); checkErr != nil {
			return fmt.Errorf("adding account disabled state: %w", stepErr1)
		}
	}

	// --- Multi-user migration: add user_id columns to all data tables ---
	if _, stepErr2 := s.db.ExecContext(ctx, `ALTER TABLE users ADD COLUMN security_epoch INTEGER NOT NULL DEFAULT 1`); stepErr2 != nil {
		if _, checkErr := s.db.ExecContext(ctx, `SELECT security_epoch FROM users LIMIT 0`); checkErr != nil {
			return fmt.Errorf("adding account security epoch: %w", stepErr2)
		}
	}
	for _, query := range []string{
		`CREATE TRIGGER IF NOT EXISTS users_security_epoch_monotonic BEFORE UPDATE OF security_epoch ON users WHEN NEW.security_epoch<OLD.security_epoch BEGIN SELECT RAISE(ABORT,'stale account security epoch'); END`,
		`CREATE TRIGGER IF NOT EXISTS users_security_credentials AFTER UPDATE OF password_hash,disabled,must_change_pass ON users WHEN NEW.password_hash<>OLD.password_hash OR NEW.disabled<>OLD.disabled OR NEW.must_change_pass<>OLD.must_change_pass BEGIN UPDATE users SET security_epoch=security_epoch+1 WHERE id=NEW.id; END`,
	} {
		if _, stepErr3 := s.db.ExecContext(ctx, query); stepErr3 != nil {
			return fmt.Errorf("account security triggers: %w", stepErr3)
		}
	}

	// NOTE: SQLite doesn't allow NOT NULL on ALTER TABLE ADD COLUMN unless DEFAULT is provided.
	// Some drivers (modernc) reject NOT NULL entirely on ALTER TABLE — use nullable with default.
	userIDColumns := []string{
		`ALTER TABLE chat_messages ADD COLUMN user_id TEXT DEFAULT ''`,
		`ALTER TABLE facts ADD COLUMN user_id TEXT DEFAULT ''`,
		`ALTER TABLE insights ADD COLUMN user_id TEXT DEFAULT ''`,
		`ALTER TABLE directives ADD COLUMN user_id TEXT DEFAULT ''`,
		`ALTER TABLE tech_facts ADD COLUMN user_id TEXT DEFAULT ''`,
		`ALTER TABLE audit_log ADD COLUMN user_id TEXT DEFAULT ''`,
		`ALTER TABLE usage_stats ADD COLUMN user_id TEXT DEFAULT ''`,
	}
	for _, stmt := range userIDColumns {
		s.db.ExecContext(ctx, stmt) // ignore "duplicate column" errors
	}

	// Add channel_instance_id to user_channels (tolerates "duplicate column" error).
	s.db.ExecContext(ctx, `ALTER TABLE user_channels ADD COLUMN channel_instance_id TEXT NOT NULL DEFAULT ''`)

	// Add locale column for i18n support (tolerates "duplicate column" error).
	s.db.ExecContext(ctx, `ALTER TABLE user_channels ADD COLUMN locale TEXT NOT NULL DEFAULT 'en'`)

	if accessErr := s.migrateTelegramFullAccess(ctx); accessErr != nil {
		return fmt.Errorf("creating Telegram approval preferences: %w", accessErr)
	}

	// Add rich metadata columns to installed_skills (tolerates "duplicate column" errors).
	skillMetaCols := []string{
		`ALTER TABLE installed_skills ADD COLUMN capabilities TEXT DEFAULT ''`,
		`ALTER TABLE installed_skills ADD COLUMN config_keys TEXT DEFAULT ''`,
		`ALTER TABLE installed_skills ADD COLUMN secret_keys TEXT DEFAULT ''`,
		`ALTER TABLE installed_skills ADD COLUMN requires_bins TEXT DEFAULT ''`,
		`ALTER TABLE installed_skills ADD COLUMN requires_env TEXT DEFAULT ''`,
		`ALTER TABLE installed_skills ADD COLUMN allowed_tools TEXT DEFAULT ''`,
		`ALTER TABLE installed_skills ADD COLUMN has_code BOOLEAN DEFAULT 0`,
		`ALTER TABLE installed_skills ADD COLUMN effective_mode TEXT DEFAULT ''`,
		`ALTER TABLE installed_skills ADD COLUMN install_warnings TEXT DEFAULT ''`,
	}
	for _, stmt := range skillMetaCols {
		s.db.ExecContext(ctx, stmt)
	}

	// Rebuild FTS indexes: drop all triggers, drop and recreate FTS tables,
	// repopulate from source, recreate triggers with "UPDATE OF content" fix.
	// This fixes corrupted FTS indexes caused by earlier trigger issues.
	for _, t := range []string{"facts_ai", "facts_ad", "facts_au", "insights_ai", "insights_ad", "insights_au"} {
		s.db.ExecContext(ctx, fmt.Sprintf(`DROP TRIGGER IF EXISTS %s`, t))
	}
	s.db.ExecContext(ctx, `DROP TABLE IF EXISTS facts_fts`)
	s.db.ExecContext(ctx, `DROP TABLE IF EXISTS insights_fts`)

	_, err = s.db.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS facts_fts USING fts5(content, content_rowid=id)`)
	if err != nil {
		return fmt.Errorf("recreating facts_fts: %w", err)
	}
	_, err = s.db.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS insights_fts USING fts5(content, content_rowid=id)`)
	if err != nil {
		return fmt.Errorf("recreating insights_fts: %w", err)
	}

	s.db.ExecContext(ctx, `INSERT INTO facts_fts(rowid, content) SELECT id, content FROM facts`)
	s.db.ExecContext(ctx, `INSERT INTO insights_fts(rowid, content) SELECT id, content FROM insights`)

	// Recreate triggers with "UPDATE OF content" to avoid firing on non-content updates.
	// Use regular DELETE (not the special 'delete' command) — more reliable with standalone FTS tables.
	ftsTriggers := []string{
		`CREATE TRIGGER facts_ai AFTER INSERT ON facts BEGIN
			INSERT INTO facts_fts(rowid, content) VALUES (new.id, new.content);
		END`,
		`CREATE TRIGGER facts_ad AFTER DELETE ON facts BEGIN
			DELETE FROM facts_fts WHERE rowid = old.id;
		END`,
		`CREATE TRIGGER facts_au AFTER UPDATE OF content ON facts BEGIN
			DELETE FROM facts_fts WHERE rowid = old.id;
			INSERT INTO facts_fts(rowid, content) VALUES (new.id, new.content);
		END`,
		`CREATE TRIGGER insights_ai AFTER INSERT ON insights BEGIN
			INSERT INTO insights_fts(rowid, content) VALUES (new.id, new.content);
		END`,
		`CREATE TRIGGER insights_ad AFTER DELETE ON insights BEGIN
			DELETE FROM insights_fts WHERE rowid = old.id;
		END`,
		`CREATE TRIGGER insights_au AFTER UPDATE OF content ON insights BEGIN
			DELETE FROM insights_fts WHERE rowid = old.id;
			INSERT INTO insights_fts(rowid, content) VALUES (new.id, new.content);
		END`,
	}
	for _, t := range ftsTriggers {
		if _, err := s.db.ExecContext(ctx, t); err != nil {
			return fmt.Errorf("creating FTS trigger: %w", err)
		}
	}

	// chat_messages FTS for cross-session message search. Unlike facts/insights,
	// chat_messages can be very large, so we do NOT drop+rebuild on every start
	// (that would block startup). Create once, keep in sync via triggers, and
	// backfill only when the FTS table is empty but messages exist (first run).
	// Message content is immutable, so no AFTER UPDATE trigger is needed.
	// NOTE: the one-time first-upgrade backfill below is synchronous on the
	// startup path; acceptable for realistic table sizes. If chat_messages ever
	// grows to millions of rows, move it to a chunked background job.
	if _, err := s.db.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS messages_fts USING fts5(content, content_rowid=id)`); err != nil {
		return fmt.Errorf("creating messages_fts: %w", err)
	}
	for _, t := range []string{
		`CREATE TRIGGER IF NOT EXISTS messages_ai AFTER INSERT ON chat_messages BEGIN
			INSERT INTO messages_fts(rowid, content) VALUES (new.id, new.content);
		END`,
		`CREATE TRIGGER IF NOT EXISTS messages_ad AFTER DELETE ON chat_messages BEGIN
			DELETE FROM messages_fts WHERE rowid = old.id;
		END`,
	} {
		if _, err := s.db.ExecContext(ctx, t); err != nil {
			return fmt.Errorf("creating messages_fts trigger: %w", err)
		}
	}
	{
		var ftsCount, msgCount int
		ftsErr := s.db.QueryRowContext(ctx, `SELECT count(*) FROM messages_fts`).Scan(&ftsCount)
		msgErr := s.db.QueryRowContext(ctx, `SELECT count(*) FROM chat_messages`).Scan(&msgCount)
		if ftsErr == nil && msgErr == nil && ftsCount == 0 && msgCount > 0 {
			if _, err := s.db.ExecContext(ctx, `INSERT INTO messages_fts(rowid, content) SELECT id, content FROM chat_messages`); err != nil {
				return fmt.Errorf("backfilling messages_fts: %w", err)
			}
		}
	}

	// imported_messages FTS (Claude export archive). Archived content is immutable,
	// so we mirror only INSERT/DELETE — there is deliberately NO AFTER UPDATE trigger
	// (a bare `AFTER UPDATE` would raise SQL logic error (1) on modernc; not needed here).
	if _, err := s.db.ExecContext(ctx, `CREATE VIRTUAL TABLE IF NOT EXISTS imported_messages_fts USING fts5(content, content_rowid=id)`); err != nil {
		return fmt.Errorf("creating imported_messages_fts: %w", err)
	}
	for _, t := range []string{
		`CREATE TRIGGER IF NOT EXISTS imported_messages_ai AFTER INSERT ON imported_messages BEGIN
			INSERT INTO imported_messages_fts(rowid, content) VALUES (new.id, new.content);
		END`,
		`CREATE TRIGGER IF NOT EXISTS imported_messages_ad AFTER DELETE ON imported_messages BEGIN
			DELETE FROM imported_messages_fts WHERE rowid = old.id;
		END`,
	} {
		if _, err := s.db.ExecContext(ctx, t); err != nil {
			return fmt.Errorf("creating imported_messages_fts trigger: %w", err)
		}
	}
	{
		var ftsCount, msgCount int
		ftsErr := s.db.QueryRowContext(ctx, `SELECT count(*) FROM imported_messages_fts`).Scan(&ftsCount)
		msgErr := s.db.QueryRowContext(ctx, `SELECT count(*) FROM imported_messages`).Scan(&msgCount)
		if ftsErr == nil && msgErr == nil && ftsCount == 0 && msgCount > 0 {
			if _, err := s.db.ExecContext(ctx, `INSERT INTO imported_messages_fts(rowid, content) SELECT id, content FROM imported_messages`); err != nil {
				return fmt.Errorf("backfilling imported_messages_fts: %w", err)
			}
		}
	}

	// Indexes for the import archive.
	importIndexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_imported_conv_user ON imported_conversations(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_imported_msgs_user ON imported_messages(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_imported_msgs_conv ON imported_messages(conversation_uuid)`,
		`CREATE INDEX IF NOT EXISTS idx_import_runs_user ON import_runs(user_id)`,
	}
	for _, stmt := range importIndexes {
		s.db.ExecContext(ctx, stmt) //nolint:errcheck,gosec // best-effort index creation (IF NOT EXISTS)
	}

	// Indexes for user-scoped queries.
	userIndexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_facts_user ON facts(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_insights_user ON insights(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_messages_user ON chat_messages(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_techfacts_user ON tech_facts(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_directives_user ON directives(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_audit_user ON audit_log(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_usage_user ON usage_stats(user_id)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_user_channels_binding ON user_channels(channel_type, channel_user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_user_channels_user ON user_channels(user_id)`,
		`CREATE INDEX IF NOT EXISTS idx_channel_instances_type ON channel_instances(type)`,
	}
	for _, stmt := range userIndexes {
		s.db.ExecContext(ctx, stmt)
	}

	// Credential indexes.
	credentialIndexes := []string{
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_credentials_name_owner ON credentials(name, owner_id)`,
		`CREATE INDEX IF NOT EXISTS idx_credentials_scope_owner ON credentials(scope, owner_id)`,
		`CREATE INDEX IF NOT EXISTS idx_credentials_type ON credentials(type)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_credential_bindings_unique ON credential_bindings(credential_id, consumer_type, consumer_id)`,
		`CREATE INDEX IF NOT EXISTS idx_credential_bindings_consumer ON credential_bindings(consumer_type, consumer_id)`,
		`CREATE INDEX IF NOT EXISTS idx_credential_audit_cred_id ON credential_audit(credential_id)`,
		`CREATE INDEX IF NOT EXISTS idx_credential_audit_created ON credential_audit(created_at)`,
		`CREATE INDEX IF NOT EXISTS idx_credential_audit_name ON credential_audit(credential_name)`,
	}
	for _, stmt := range credentialIndexes {
		s.db.ExecContext(ctx, stmt) //nolint:errcheck,gosec // best-effort index creation (IF NOT EXISTS)
	}

	// Todo items indexes.
	todoIndexes := []string{
		`CREATE INDEX IF NOT EXISTS idx_todos_user_due ON todo_items(user_id, due_date)`,
		`CREATE INDEX IF NOT EXISTS idx_todos_user_completed ON todo_items(user_id, completed_at)`,
		`CREATE UNIQUE INDEX IF NOT EXISTS idx_todos_external ON todo_items(user_id, provider, external_id) WHERE external_id != ''`,
		`CREATE INDEX IF NOT EXISTS idx_todos_provider ON todo_items(provider)`,
	}
	for _, stmt := range todoIndexes {
		s.db.ExecContext(ctx, stmt)
	}

	if err := s.migrateWorkspaceHistory(ctx); err != nil {
		return err
	}
	if err := s.migratePersonalMemory(ctx); err != nil {
		return err
	}
	return s.migrateDiagnostics(ctx)
}

func (s *Store) SaveMessage(ctx context.Context, msg *domain.ChatMessage) error {
	if err := domain.CheckLegacyChatID(msg.ChatID); err != nil {
		return err
	}
	return s.withConversationWrite(ctx, msg.ChatID, func(db bun.IDB) error {
		_, err := db.NewInsert().Model(msg).Exec(ctx)
		if err != nil {
			return fmt.Errorf("inserting message: %w", err)
		}
		if profile.PrivateResponse(ctx) {
			_, err := db.ExecContext(ctx, `INSERT INTO profile_only_replies(message_id) VALUES(?)`, msg.ID)
			return err
		}
		if scope, ok := profile.EligibleSource(ctx); ok && msg.ID > 0 && msg.Role == domain.RoleUser && msg.ChatID == scope.Chat && msg.UserID == scope.Owner {
			ref := profile.Source{Owner: scope.Owner, Kind: scope.Kind, Chat: scope.Chat, Instance: scope.Instance, Actor: scope.Actor,
				ID: fmt.Sprint(msg.ID), Sequence: uint64(msg.ID), At: msg.CreatedAt}
			return recordProfileInput(ctx, db, ref, msg.Content)
		}
		return nil
	})
}

func (s *Store) GetHistory(ctx context.Context, chatID string, limit int) ([]domain.ChatMessage, error) {
	if err := domain.CheckLegacyChatID(chatID); err != nil {
		return nil, err
	}
	owner, modelHistory := storage.ModelHistoryOwner(ctx)
	if modelHistory && owner == "" {
		return nil, nil
	}
	if rows, handled, err := s.readWorkspaceHistory(ctx, chatID, 0, limit); handled {
		if modelHistory {
			// Workspace turns have their own authority and history boundary.
			return nil, err
		}
		return rows, err
	}
	var msgs []domain.ChatMessage

	// Get the last N messages ordered by creation time ascending.
	// We use a subquery approach: select last N desc, then re-order asc.
	query := s.db.NewSelect().Model(&msgs).Where("chat_id = ?", chatID)
	if modelHistory {
		query.Where("user_id = ?", owner).Where(afterMemoryBoundary).Where(excludeProfileReplies)
	}
	err := query.Order("id DESC").Limit(limit).Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("querying history: %w", err)
	}

	// Reverse to get chronological order.
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}

	return msgs, nil
}

func (s *Store) GetHistoryBefore(ctx context.Context, chatID string, beforeID int64, limit int) ([]domain.ChatMessage, error) {
	if err := domain.CheckLegacyChatID(chatID); err != nil {
		return nil, err
	}
	if rows, handled, err := s.readWorkspaceHistory(ctx, chatID, beforeID, limit); handled {
		return rows, err
	}
	var msgs []domain.ChatMessage
	err := s.db.NewSelect().
		Model(&msgs).
		Where("chat_id = ?", chatID).
		Where("id < ?", beforeID).
		Order("id DESC").
		Limit(limit).
		Scan(ctx)
	if err != nil {
		return nil, fmt.Errorf("querying history before %d: %w", beforeID, err)
	}
	// Reverse to chronological order.
	for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
		msgs[i], msgs[j] = msgs[j], msgs[i]
	}
	return msgs, nil
}

// ClearHistory erases conversation history and invalidates late diagnostic writes
// in the same canonical lifecycle transaction.
func (s *Store) ClearHistory(ctx context.Context, chatID string) error {
	if err := domain.CheckLegacyChatID(chatID); err != nil {
		return err
	}
	err := s.runWriteTransaction(ctx, func(ctx context.Context, tx bun.IDB) error {
		if e := invalidateDiagnosticConversation(ctx, tx, chatID); e != nil {
			return e
		}
		_, e := tx.NewDelete().Model((*domain.ChatMessage)(nil)).Where("chat_id = ?", chatID).Exec(ctx)
		return e
	})
	if err != nil {
		return fmt.Errorf("clearing history: %w", err)
	}
	return nil
}

func (s *Store) DeleteMessagesBefore(ctx context.Context, chatID string, beforeID int64) error {
	if err := domain.CheckLegacyChatID(chatID); err != nil {
		return err
	}
	_, err := s.db.NewDelete().
		Model((*domain.ChatMessage)(nil)).
		Where("chat_id = ? AND id < ?", chatID, beforeID).
		Exec(ctx)
	if err != nil {
		return fmt.Errorf("deleting messages before %d: %w", beforeID, err)
	}
	return nil
}

// Close stops the diagnostic probe and closes both SQLite connection pools.
func (s *Store) Close() error {
	s.closeDiagnosticHeadroom()
	var diagnosticErr error
	if s.diagnosticDB != nil {
		diagnosticErr = s.diagnosticDB.Close()
	}
	return errors.Join(diagnosticErr, s.db.Close())
}
