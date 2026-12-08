package sqlite

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/uptrace/bun"

	"github.com/iulita-ai/iulita/internal/profile"
)

var profileMigrationSchema = []string{
	`CREATE TABLE IF NOT EXISTS workflow_lessons (
		id TEXT PRIMARY KEY, owner_id TEXT NOT NULL, chat TEXT NOT NULL, kind TEXT NOT NULL,
		content TEXT NOT NULL, source_id INTEGER NOT NULL, created_ms INTEGER NOT NULL, expires_ms INTEGER NOT NULL,
		FOREIGN KEY(owner_id) REFERENCES users(id) ON DELETE CASCADE)`,
	`CREATE INDEX IF NOT EXISTS workflow_lessons_expiry ON workflow_lessons(expires_ms)`,
	`CREATE TABLE IF NOT EXISTS profile_legacy_journal (
		source_table TEXT NOT NULL, source_id INTEGER NOT NULL, disposition TEXT NOT NULL,
		target_id TEXT NOT NULL DEFAULT '', PRIMARY KEY(source_table,source_id))`,
	`CREATE TABLE IF NOT EXISTS profile_legacy_checkpoints (
		source_table TEXT PRIMARY KEY, high_water INTEGER NOT NULL, last_id INTEGER NOT NULL DEFAULT 0)`,
	`INSERT OR IGNORE INTO profile_legacy_checkpoints(source_table,high_water) SELECT 'facts',COALESCE(MAX(id),0) FROM facts`,
	`INSERT OR IGNORE INTO profile_legacy_checkpoints(source_table,high_water) SELECT 'insights',COALESCE(MAX(id),0) FROM insights`,
	`INSERT OR IGNORE INTO profile_legacy_checkpoints(source_table,high_water) SELECT 'tech_facts',COALESCE(MAX(id),0) FROM tech_facts`,
}

type legacyMemoryRow struct {
	ID                          int64
	Owner, Chat, Content, Facts string
	Created, Expiry             int64
	Quality                     int
}

var profileLegacyReads = []struct{ table, query string }{
	{"facts", `SELECT id,COALESCE(user_id,''),chat_id,source_type,'',0,0,0 FROM facts WHERE id>? AND id<=? ORDER BY id LIMIT 64`},
	{"tech_facts", `SELECT id,COALESCE(user_id,''),chat_id,'','',0,0,0 FROM tech_facts WHERE id>? AND id<=? ORDER BY id LIMIT 64`},
	{"insights", `SELECT id,COALESCE(user_id,''),chat_id,content,fact_i_ds,COALESCE(unixepoch(created_at),0),COALESCE(unixepoch(expires_at),0),COALESCE(quality,0) FROM insights WHERE id>? AND id<=? ORDER BY id LIMIT 64`},
}

func (s *Store) migrateProfileRecords(ctx context.Context) error {
	return s.runWriteTransaction(ctx, func(ctx context.Context, tx bun.IDB) error {
		for _, migration := range profileLegacyReads {
			var after, high int64
			if err := tx.QueryRowContext(ctx, `SELECT last_id,high_water FROM profile_legacy_checkpoints WHERE source_table=?`, migration.table).Scan(&after, &high); err != nil {
				return err
			}
			if after >= high {
				continue
			}
			records, err := loadLegacyMemoryRows(ctx, tx, migration.query, after, high)
			if err != nil {
				return err
			}
			for _, row := range records {
				disposition, target := "quarantined", ""
				switch migration.table {
				case "facts":
					disposition = "saved_material"
					if row.Owner == "" {
						disposition = "unattributed"
					}
				case "insights":
					var err error
					disposition, target, err = migrateWorkflowLesson(ctx, tx, row)
					if err != nil {
						return err
					}
				}
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO profile_legacy_journal(source_table,source_id,disposition,target_id) VALUES(?,?,?,?)`, migration.table, row.ID, disposition, target); err != nil {
					return err
				}
				after = row.ID
			}
			if len(records) < 64 {
				after = high
			}
			if _, err := tx.ExecContext(ctx, `UPDATE profile_legacy_checkpoints SET last_id=? WHERE source_table=?`, after, migration.table); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `DELETE FROM workflow_lessons WHERE id IN (SELECT id FROM workflow_lessons WHERE expires_ms<=? LIMIT 64)`, time.Now().UnixMilli())
		return err
	})
}

func loadLegacyMemoryRows(ctx context.Context, tx bun.IDB, query string, after, high int64) ([]legacyMemoryRow, error) {
	rows, err := tx.QueryContext(ctx, query, after, high)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err reports scan failures.
	var records []legacyMemoryRow
	for rows.Next() {
		var row legacyMemoryRow
		if scanErr := rows.Scan(&row.ID, &row.Owner, &row.Chat, &row.Content, &row.Facts, &row.Created, &row.Expiry, &row.Quality); scanErr != nil {
			return nil, scanErr
		}
		records = append(records, row)
	}
	return records, rows.Err()
}

func migrateWorkflowLesson(ctx context.Context, tx bun.IDB, row legacyMemoryRow) (disposition, id string, err error) {
	text, prefix := strings.CutPrefix(row.Content, "Workflow lesson: ")
	if !prefix || text == "" || row.Owner == "" || row.Chat == "" || row.Facts != "" || row.Quality != 3 ||
		row.Created <= 0 || row.Expiry-row.Created != 90*24*60*60 || len(text) > 4000 {
		return "quarantined", "", nil
	}
	if row.Expiry <= time.Now().Unix() {
		return "expired_workflow_lesson", "", nil
	}
	target := "legacy:" + strconv.FormatInt(row.ID, 10)
	result, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO workflow_lessons(id,owner_id,chat,kind,content,source_id,created_ms,expires_ms)
		SELECT ?,id,?,'legacy_review',?,?,?,? FROM users WHERE id=? AND disabled=0
		AND id NOT IN (SELECT owner_id FROM personal_memory_blocked_owners)
		AND (
		 EXISTS(SELECT 1 FROM telegram_conversation_routes WHERE conversation_id=? AND owner_id=users.id AND private=1 AND bot_id>0)
		 OR EXISTS(SELECT 1 FROM user_channels WHERE user_id=users.id AND channel_type='telegram' AND channel_user_id=? AND enabled=1)
		 OR ?='web:' || users.id)`, target, row.Chat, text, row.ID, row.Created*1000, row.Expiry*1000, row.Owner, row.Chat, row.Chat, row.Chat)
	if err != nil {
		return "", "", err
	}
	n, err := result.RowsAffected()
	if err != nil {
		return "", "", err
	}
	if n == 0 {
		return "quarantined", "", nil
	}
	return "workflow_lesson", target, nil
}

// ProfileMaintenance advances the migration journal and one owned backlog.
func (s *Store) ProfileMaintenance(ctx context.Context) error {
	var active bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM personal_memory_boundary WHERE id=1 AND version=1)`).Scan(&active); err != nil || !active {
		return err
	}
	if err := s.migrateProfileRecords(ctx); err != nil {
		return err
	}
	return s.processProfileBackfill(ctx)
}

// ProfileMigrationCounts reports classification and coverage without returning
// owners, raw rows or saved personal text.
func (s *Store) ProfileMigrationCounts(ctx context.Context) (map[string]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT source_table||'/'||disposition,COUNT(*) FROM profile_legacy_journal GROUP BY source_table,disposition
		UNION ALL SELECT source_table||'/cursor',last_id FROM profile_legacy_checkpoints
		UNION ALL SELECT source_table||'/high_water',high_water FROM profile_legacy_checkpoints
		UNION ALL SELECT 'queued_historical_scopes',COUNT(*) FROM profile_backfill WHERE generation=0
		UNION ALL SELECT 'active_native_scopes',COUNT(*) FROM profile_backfill WHERE generation<>0
		UNION ALL SELECT 'verified_source_records',COUNT(*) FROM profile_inputs
		UNION ALL SELECT 'active_workflow_lessons',COUNT(*) FROM workflow_lessons WHERE expires_ms>unixepoch()*1000`)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err reports scan failures.
	out := make(map[string]int64)
	for rows.Next() {
		var key string
		var n int64
		if err := rows.Scan(&key, &n); err != nil {
			return nil, err
		}
		out[key] = n
	}
	return out, rows.Err()
}

func (s *Store) processProfileBackfill(ctx context.Context) error {
	const batchSize = 32
	var scope profile.Scope
	var after uint64
	var from int64
	err := s.db.QueryRowContext(ctx, `SELECT sc.owner_id,sc.kind,sc.chat,sc.generation,sc.instance,sc.actor,sc.from_ms,b.after_seq
		FROM profile_backfill b JOIN profile_scopes sc USING(owner_id,kind,chat,generation)
		WHERE sc.enabled=1 ORDER BY b.touched_at,b.owner_id,b.chat LIMIT 1`).Scan(&scope.Owner, &scope.Kind, &scope.Chat, &scope.Generation, &scope.Instance, &scope.Actor, &from, &after)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	allowed, err := s.CanUsePersonalMemory(ctx, scope.Owner)
	if err != nil {
		return err
	}
	var records []profile.HistoricalInput
	if allowed {
		if scope.Generation == 0 && s.validLegacyProfileScope(ctx, scope) {
			records, err = s.legacyProfileHistory(ctx, scope, after, from, batchSize)
		} else if registered, ok := s.profileBatches.Load(scope.Kind); ok {
			read, valid := registered.(profile.BatchReader)
			if !valid {
				return profile.ErrUnavailable
			}
			records, err = read(ctx, scope, after, time.UnixMilli(from), batchSize)
		} else if scope.Generation != 0 {
			// A native store can be unavailable during startup. Preserve work.
			return nil
		}
	}
	if err != nil {
		return err
	}
	current := after
	for i := range records {
		row := &records[i]
		if row.Source.Sequence <= current || row.Source.Owner != scope.Owner || row.Source.Chat != scope.Chat {
			return profile.ErrInvalid
		}
		if recordErr := s.RecordProfileInput(ctx, row.Source, row.Text); recordErr != nil {
			return recordErr
		}
		current = row.Source.Sequence
	}
	// The expected cursor/range makes a stale batch unable to overwrite a
	// concurrent owner decision or advance another conversation's checkpoint.
	where := ` WHERE owner_id=? AND kind=? AND chat=? AND generation=? AND after_seq=? AND EXISTS(
		SELECT 1 FROM profile_scopes sc WHERE sc.owner_id=profile_backfill.owner_id AND sc.kind=profile_backfill.kind
		AND sc.chat=profile_backfill.chat AND sc.generation=profile_backfill.generation AND sc.enabled=1 AND sc.from_ms=?)`
	args := []any{scope.Owner, scope.Kind, scope.Chat, scope.Generation, after, from}
	if scope.Generation == 0 && len(records) < batchSize {
		_, err = s.db.ExecContext(ctx, "DELETE FROM profile_backfill"+where, args...)
	} else {
		_, err = s.db.ExecContext(ctx, "UPDATE profile_backfill SET after_seq=?,touched_at=?"+where, append([]any{current, time.Now().UnixMilli()}, args...)...)
	}
	return err
}

func (s *Store) legacyProfileHistory(ctx context.Context, scope profile.Scope, after uint64, from int64, limit int) ([]profile.HistoricalInput, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT m.id,m.content,p.source_digest,p.at_ms FROM profile_legacy_sources p
		JOIN chat_messages m ON m.id=p.message_id AND m.user_id=p.owner_id AND m.chat_id=p.chat AND m.role='user'
		WHERE p.owner_id=? AND p.chat=? AND p.kind=? AND p.instance=? AND p.actor=? AND p.message_id>? AND p.at_ms>=?
		ORDER BY p.message_id LIMIT ?`, scope.Owner, scope.Chat, scope.Kind, scope.Instance, scope.Actor, after, from, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err reports scan failures.
	var out []profile.HistoricalInput
	for rows.Next() {
		ref := profile.Source{Owner: scope.Owner, Chat: scope.Chat, Kind: scope.Kind, Actor: scope.Actor, Instance: scope.Instance}
		var at int64
		var text, digest string
		if err := rows.Scan(&ref.Sequence, &text, &digest, &at); err != nil {
			return nil, err
		}
		ref.ID, ref.At = fmt.Sprint(ref.Sequence), time.UnixMilli(at)
		if profile.Digest(text) != digest {
			text = ""
		}
		out = append(out, profile.HistoricalInput{Source: ref, Text: text})
	}
	return out, rows.Err()
}

// EnterMemoryRecovery records a fail-closed boundary before an older
// restored database is exposed to any personal-memory reader.
func (s *Store) EnterMemoryRecovery(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `UPDATE personal_memory_boundary SET version=0 WHERE id=1`)
	return err
}
