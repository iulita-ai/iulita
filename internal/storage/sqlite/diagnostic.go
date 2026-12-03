package sqlite

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"database/sql/driver"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/uptrace/bun"
)

const diagnosticRowOverhead = 512

func diagnosticReservedBytes(record diagnostics.StoredRecord) int64 {
	// Account for every variable-length identity as well as ciphertext. The
	// producer's ReservedBytes is advisory and cannot understate quota usage.
	return int64(len(record.Ciphertext) + len(record.AttemptID) + len(record.RootID) + len(record.OperationID) + len(record.ParentAttemptID) + len(record.Scope.OwnerID) + len(record.Scope.CallerID) + len(record.Scope.ConversationID) + len(record.Scope.ResourceID) + diagnosticRowOverhead)
}

type diagnosticRepository struct{ store *Store }

// DiagnosticRepository returns the ciphertext-only projection repository. The
// core encrypts and validates safe payloads before enqueueing; this adapter
// knows no vault key and cannot recover private payloads or native authority.
func (s *Store) DiagnosticRepository() diagnostics.Repository { return &diagnosticRepository{store: s} }

func diagnosticScopeKey(scope diagnostics.Scope) string {
	scope.Generation = 0
	raw, err := json.Marshal(scope)
	if err != nil {
		// Scope has only strings, bool and integers. A future incompatible
		// contract must fail closed instead of collapsing distinct scope keys.
		panic("diagnostic scope metadata cannot be encoded")
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

func diagnosticUUID(id string) bool {
	v, err := uuid.Parse(id)
	return err == nil && v != uuid.Nil && v.String() == id
}

func diagnosticValidScope(scope diagnostics.Scope) bool {
	return diagnosticUUID(scope.OwnerID) && scope.CallerID == scope.OwnerID &&
		scope.ConversationID != "" && len(scope.ConversationID) <= 512 &&
		utf8.ValidString(scope.ConversationID) && !strings.ContainsAny(scope.ConversationID, "\x00\r\n") &&
		len(scope.ResourceID) <= 256 && (scope.Domain == diagnostics.DomainPersonal || scope.Domain == diagnostics.DomainMobile || scope.Domain == diagnostics.DomainSecretary)
}

// diagnosticEpoch reads actual authority, not a supplied user ID or a cached
// queue-time check. SaveBatch invokes it AFTER BEGIN IMMEDIATE on that same
// connection, serializing it with canonical clear/delete transactions.
func diagnosticEpoch(ctx context.Context, db bun.IDB, scope diagnostics.Scope) (uint64, error) {
	if !diagnosticValidScope(scope) {
		return 0, diagnostics.ErrStaleScope
	}
	var n int
	if err := db.NewRaw(`SELECT COUNT(*) FROM users WHERE id=? AND disabled=FALSE AND NOT EXISTS(SELECT 1 FROM diagnostic_owner_tombstones WHERE owner_id=?)`, scope.OwnerID, scope.OwnerID).Scan(ctx, &n); err != nil {
		return 0, diagnosticStorageError(ctx, err)
	}
	if n != 1 {
		return 0, diagnostics.ErrStaleScope
	}
	if scope.Domain == diagnostics.DomainSecretary {
		return diagnosticSecretaryEpoch(ctx, db, scope)
	}
	if scope.Domain == diagnostics.DomainMobile {
		if !diagnosticUUID(scope.ConversationID) || !scope.Private {
			return 0, diagnostics.ErrStaleScope
		}
		exists, err := tableExists(ctx, db, "mobile_conversations")
		if err != nil {
			return 0, diagnosticStorageError(ctx, err)
		}
		if !exists {
			return 0, diagnostics.ErrStaleScope
		}
		var generation uint64
		if err = db.NewRaw(`SELECT generation FROM mobile_conversations WHERE owner_id=? AND id=? AND archived=0`, scope.OwnerID, scope.ConversationID).Scan(ctx, &generation); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return 0, diagnostics.ErrStaleScope
			}
			return 0, diagnosticStorageError(ctx, err)
		}
		return generation, nil
	}
	if domain.IsMobileChatID(scope.ConversationID) {
		return 0, diagnostics.ErrStaleScope
	}
	if err := conversationAvailable(ctx, db, scope.ConversationID); err != nil {
		if errors.Is(err, domain.ErrConversationDeleted) {
			return 0, diagnostics.ErrStaleScope
		}
		return 0, diagnosticStorageError(ctx, err)
	}
	owned := false
	if strings.HasPrefix(scope.ConversationID, "web:") {
		owned = scope.ConversationID == "web:"+scope.OwnerID && scope.Private
	} else {
		// A persisted private route is immutable owner authority. Do not let a
		// forged history row override a route belonging to another account.
		var route struct {
			OwnerID string
			Private bool
		}
		err := db.NewRaw(`SELECT owner_id,private FROM telegram_conversation_routes WHERE conversation_id=?`, scope.ConversationID).Scan(ctx, &route)
		switch {
		case err == nil:
			owned = route.OwnerID == scope.OwnerID && route.Private == scope.Private
		case errors.Is(err, sql.ErrNoRows):
			if err = db.NewRaw(`SELECT EXISTS(SELECT 1 FROM user_channels WHERE user_id=? AND channel_id=? AND enabled=TRUE) OR EXISTS(SELECT 1 FROM chat_messages WHERE user_id=? AND chat_id=?)`, scope.OwnerID, scope.ConversationID, scope.OwnerID, scope.ConversationID).Scan(ctx, &n); err != nil {
				return 0, diagnosticStorageError(ctx, err)
			}
			owned = n != 0
		default:
			return 0, diagnosticStorageError(ctx, err)
		}
	}
	if !owned {
		return 0, diagnostics.ErrStaleScope
	}
	var epoch uint64
	err := db.NewRaw(`SELECT epoch FROM diagnostic_scope_epochs WHERE conversation_id=?`, scope.ConversationID).Scan(ctx, &epoch)
	if errors.Is(err, sql.ErrNoRows) {
		return 1, nil
	}
	if err != nil || epoch == 0 {
		return 0, diagnosticStorageError(ctx, err)
	}
	return epoch, nil
}

// Epoch returns the current generation only for an existing owned scope.
func (r *diagnosticRepository) Epoch(ctx context.Context, scope diagnostics.Scope) (uint64, error) {
	return diagnosticEpoch(ctx, r.store.diagnosticDB, scope)
}

// DiagnosticScopeEpoch is a legacy ingress convenience; native mobile callers
// use Repository.Epoch with their actual owned conversation generation.
func (s *Store) DiagnosticScopeEpoch(ctx context.Context, owner, conversation string) (uint64, error) {
	return s.DiagnosticRepository().Epoch(ctx, diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: conversation, Domain: diagnostics.DomainPersonal, Private: true})
}

// diagnosticWrite owns the writer reservation exactly once, without waiting.
// Its separate pool has a 25ms busy handler; the ordinary pool stays at 5s.
// All work has a 50ms budget and cleanup an independent 50ms ceiling. Tests
// exercise the shipping driver with a separate process holding the write lock.
func (s *Store) diagnosticWrite(parent context.Context, fn func(context.Context, bun.IDB) error) (err error) {
	if s.diagnosticDB == nil {
		return diagnostics.ErrUnavailable
	}
	if !s.writeReservations.TryAcquire(1) {
		return diagnostics.NewProjectionWriteError(diagnostics.ProjectionWriterBusy)
	}
	defer s.writeReservations.Release(1)
	ctx, cancel := context.WithTimeout(parent, 50*time.Millisecond)
	defer cancel()
	conn, err := s.diagnosticDB.Conn(ctx)
	if err != nil {
		return diagnosticStorageError(ctx, err)
	}
	attempted, committed := false, false
	defer func() {
		if attempted && !committed {
			cleanupCtx, done := context.WithTimeout(context.WithoutCancel(parent), 50*time.Millisecond)
			_, rollbackErr := conn.ExecContext(cleanupCtx, "ROLLBACK")
			done()
			if rollbackErr != nil {
				discardErr := conn.Raw(func(any) error { return driver.ErrBadConn })
				if discardErr != nil && !errors.Is(discardErr, driver.ErrBadConn) && !errors.Is(discardErr, sql.ErrConnDone) {
					err = errors.Join(err, diagnostics.ErrUnavailable)
				}
			}
		}
		if closeErr := conn.Close(); closeErr != nil && !errors.Is(closeErr, sql.ErrConnDone) {
			err = errors.Join(err, diagnostics.ErrUnavailable)
		}
	}()
	attempted = true
	if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		return diagnosticStorageError(ctx, err)
	}
	if callbackErr := fn(ctx, conn); callbackErr != nil {
		return diagnosticStorageError(ctx, callbackErr)
	}
	if _, err = conn.ExecContext(ctx, "COMMIT"); err != nil {
		return diagnosticStorageError(ctx, err)
	}
	committed = true
	return nil
}

func validateDiagnosticRecord(record diagnostics.StoredRecord, now time.Time) bool {
	decoded, err := base64.StdEncoding.DecodeString(record.Ciphertext)
	return err == nil && len(decoded) >= 28 && len(decoded) <= diagnostics.MaxRecordBytes+28 &&
		diagnosticValidScope(record.Scope) && record.Scope.Generation > 0 && record.Scope.Generation < 1<<62 &&
		diagnosticUUID(record.AttemptID) && diagnosticUUID(record.RootID) && diagnosticUUID(record.OperationID) &&
		(record.ParentAttemptID == "" || diagnosticUUID(record.ParentAttemptID)) &&
		record.Sequence > 0 && record.Sequence < 1<<62 && !record.StartedAt.IsZero() &&
		!record.ObservedAt.Before(record.StartedAt) && !record.StartedAt.After(now.Add(time.Minute)) &&
		record.ExpiresAt.After(now) && !record.ExpiresAt.After(now.Add(14*24*time.Hour+time.Minute))
}

// SaveBatch atomically persists a bounded batch after rechecking live authority.
func (r *diagnosticRepository) SaveBatch(ctx context.Context, records []diagnostics.StoredRecord) error {
	if len(records) > 32 {
		return diagnostics.ErrInvalid
	}
	now := time.Now()
	for index := range records {
		if !validateDiagnosticRecord(records[index], now) {
			return diagnostics.ErrInvalid
		}
	}
	if len(records) == 0 {
		return nil
	}
	if err := r.CheckDiagnosticAdmission(ctx); err != nil {
		return err
	}
	return r.store.diagnosticWrite(ctx, func(ctx context.Context, db bun.IDB) error {
		epochs := make(map[string]uint64, len(records))
		type quotaUsage struct{ RowCount, Bytes int64 }
		usageCache := make(map[string]*quotaUsage, len(records)+1)
		batchIDs := make([]string, len(records))
		for index := range records {
			batchIDs[index] = records[index].AttemptID
		}
		pruneBudget := 100
		for index := range records {
			record := &records[index]
			key := diagnosticScopeKey(record.Scope)
			epoch, known := epochs[key]
			if !known {
				var err error
				epoch, err = diagnosticEpoch(ctx, db, record.Scope)
				if err != nil {
					return err
				}
				epochs[key] = epoch
			}
			if epoch != record.Scope.Generation {
				return diagnostics.ErrStaleScope
			}
			var old struct {
				ScopeKey      string
				Sequence      uint64
				StartedAt     int64
				TerminalAt    int64
				ReservedBytes int64
			}
			err := db.NewRaw(`SELECT scope_key,sequence,started_at,terminal_at,reserved_bytes FROM diagnostic_operations WHERE attempt_id=?`, record.AttemptID).Scan(ctx, &old)
			isNew := errors.Is(err, sql.ErrNoRows)
			if err != nil && !isNew {
				return diagnosticStorageError(ctx, err)
			}
			if !isNew {
				if old.ScopeKey != key || old.StartedAt != record.StartedAt.UnixNano() {
					return diagnostics.ErrInvalid
				}
				if record.Sequence <= old.Sequence || old.TerminalAt > 0 && !record.Terminal {
					continue
				}
			}
			bytes := diagnosticReservedBytes(*record)
			rowsDelta := int64(0)
			if isNew {
				rowsDelta = 1
			}
			for quotaAttempt := 0; ; quotaAttempt++ {
				capacity := false
				var needRows, needBytes int64
				for _, quota := range []struct {
					id          string
					rows, bytes int64
				}{
					{"global", 100000, 128 << 20}, {record.Scope.OwnerID, 10000, 16 << 20},
				} {
					usage := usageCache[quota.id]
					if usage == nil {
						usage = new(quotaUsage)
						err = db.NewRaw(`SELECT row_count,bytes FROM diagnostic_usage WHERE scope_id=?`, quota.id).Scan(ctx, usage)
						if err != nil && !errors.Is(err, sql.ErrNoRows) {
							return diagnosticStorageError(ctx, err)
						}
						usageCache[quota.id] = usage
					}
					if usage.RowCount+rowsDelta > quota.rows || usage.Bytes+bytes-old.ReservedBytes > quota.bytes {
						capacity = true
						needRows = max(needRows, usage.RowCount+rowsDelta-quota.rows)
						needBytes = max(needBytes, usage.Bytes+bytes-old.ReservedBytes-quota.bytes)
					}
				}
				if !capacity {
					break
				}
				if quotaAttempt > 0 || pruneBudget <= 0 {
					return diagnostics.ErrCapacity
				}
				// Every stored row reserves at least the 512-byte fixed overhead.
				// Delete only the small amount needed, within the shared hard cap.
				pruneLimit := min(pruneBudget, int(max(needRows, (needBytes+511)/512, 1)))
				pruned, pruneErr := pruneDiagnosticScope(ctx, db, record.Scope, key, record.StartedAt, batchIDs, pruneLimit)
				if pruneErr != nil {
					return pruneErr
				}
				if pruned == 0 {
					return diagnostics.ErrCapacity
				}
				pruneBudget -= pruned
				delete(usageCache, "global")
				delete(usageCache, record.Scope.OwnerID)
			}
			terminalAt := int64(0)
			if record.Terminal {
				terminalAt = record.ObservedAt.UnixNano()
			}
			_, err = db.ExecContext(ctx, `INSERT INTO diagnostic_operations(attempt_id,owner_id,conversation_id,scope_key,generation,root_id,operation_id,parent_attempt_id,sequence,started_at,observed_at,expires_at,terminal_at,ciphertext,reserved_bytes) VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?) ON CONFLICT(attempt_id) DO UPDATE SET sequence=excluded.sequence,observed_at=excluded.observed_at,terminal_at=excluded.terminal_at,ciphertext=excluded.ciphertext,reserved_bytes=excluded.reserved_bytes`, record.AttemptID, record.Scope.OwnerID, record.Scope.ConversationID, key, record.Scope.Generation, record.RootID, record.OperationID, record.ParentAttemptID, record.Sequence, record.StartedAt.UnixNano(), record.ObservedAt.UnixNano(), record.ExpiresAt.UnixNano(), terminalAt, record.Ciphertext, bytes)
			if err != nil {
				return diagnosticStorageError(ctx, err)
			}
			for _, id := range []string{"global", record.Scope.OwnerID} {
				usageCache[id].RowCount += rowsDelta
				usageCache[id].Bytes += bytes - old.ReservedBytes
			}
		}
		return nil
	})
}

const diagnosticColumns = `attempt_id,root_id,operation_id,parent_attempt_id,sequence,started_at,observed_at,expires_at,terminal_at,ciphertext,reserved_bytes`

type diagnosticRow struct {
	AttemptID, RootID, OperationID, ParentAttemptID string
	Sequence                                        uint64
	StartedAt, ObservedAt, ExpiresAt, TerminalAt    int64
	Ciphertext                                      string
	ReservedBytes                                   int64
}

func (row diagnosticRow) record(scope diagnostics.Scope) diagnostics.StoredRecord {
	return diagnostics.StoredRecord{AttemptID: row.AttemptID, RootID: row.RootID, OperationID: row.OperationID, ParentAttemptID: row.ParentAttemptID, Scope: scope, Sequence: row.Sequence, StartedAt: time.Unix(0, row.StartedAt).UTC(), ObservedAt: time.Unix(0, row.ObservedAt).UTC(), ExpiresAt: time.Unix(0, row.ExpiresAt).UTC(), Terminal: row.TerminalAt != 0, Ciphertext: row.Ciphertext, ReservedBytes: row.ReservedBytes}
}

func (r *diagnosticRepository) readScope(ctx context.Context, scope diagnostics.Scope) error {
	epoch, err := r.Epoch(ctx, scope)
	if err != nil {
		return err
	}
	if epoch != scope.Generation {
		return diagnostics.ErrStaleScope
	}
	return nil
}

// Get resolves one unexpired attempt through its exact current scope.
func (r *diagnosticRepository) Get(ctx context.Context, scope diagnostics.Scope, attempt string) (diagnostics.StoredRecord, error) {
	if !diagnosticUUID(attempt) {
		return diagnostics.StoredRecord{}, diagnostics.ErrNotFound
	}
	if err := r.readScope(ctx, scope); err != nil {
		return diagnostics.StoredRecord{}, err
	}
	var row diagnosticRow
	err := r.store.diagnosticDB.NewRaw(`SELECT `+diagnosticColumns+` FROM diagnostic_operations WHERE owner_id=? AND conversation_id=? AND scope_key=? AND generation=? AND attempt_id=? AND expires_at>?`, scope.OwnerID, scope.ConversationID, diagnosticScopeKey(scope), scope.Generation, attempt, time.Now().UnixNano()).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return diagnostics.StoredRecord{}, diagnostics.ErrNotFound
	}
	if err != nil {
		return diagnostics.StoredRecord{}, diagnostics.ErrUnavailable
	}
	if scopeErr := r.readScope(ctx, scope); scopeErr != nil {
		return diagnostics.StoredRecord{}, scopeErr
	}
	return row.record(scope), nil
}

// List returns a bounded page in immutable timestamp/attempt order.
func (r *diagnosticRepository) List(ctx context.Context, scope diagnostics.Scope, query diagnostics.Query) ([]diagnostics.StoredRecord, error) {
	if query.Limit < 1 || query.Limit > 100 || query.RootID != "" && !diagnosticUUID(query.RootID) || query.AfterAttemptID != "" && !diagnosticUUID(query.AfterAttemptID) {
		return nil, diagnostics.ErrInvalid
	}
	if err := r.readScope(ctx, scope); err != nil {
		return nil, err
	}
	sqlText := `SELECT ` + diagnosticColumns + ` FROM diagnostic_operations WHERE owner_id=? AND conversation_id=? AND scope_key=? AND generation=? AND expires_at>?`
	args := []any{scope.OwnerID, scope.ConversationID, diagnosticScopeKey(scope), scope.Generation, time.Now().UnixNano()}
	if query.RootID != "" {
		sqlText += ` AND root_id=?`
		args = append(args, query.RootID)
	}
	if !query.Before.IsZero() {
		sqlText += ` AND started_at<=?`
		args = append(args, query.Before.UnixNano())
	}
	if !query.AfterStartedAt.IsZero() {
		sqlText += ` AND (started_at<? OR (started_at=? AND attempt_id<?))`
		args = append(args, query.AfterStartedAt.UnixNano(), query.AfterStartedAt.UnixNano(), query.AfterAttemptID)
	}
	sqlText += ` ORDER BY started_at DESC,attempt_id DESC LIMIT ?`
	args = append(args, query.Limit)
	var rows []diagnosticRow
	if err := r.store.diagnosticDB.NewRaw(sqlText, args...).Scan(ctx, &rows); err != nil {
		return nil, diagnostics.ErrUnavailable
	}
	if err := r.readScope(ctx, scope); err != nil {
		return nil, err
	}
	result := make([]diagnostics.StoredRecord, 0, len(rows))
	for index := range rows {
		result = append(result, rows[index].record(scope))
	}
	return result, nil
}

// Purge is for an existing canonical privacy lifecycle action. Native mobile
// callers purge within their native Clear transaction, which advances its
// generation; this method does not invent a separate mobile generation.
func (r *diagnosticRepository) Purge(ctx context.Context, scope diagnostics.Scope) error {
	return r.store.diagnosticWrite(ctx, func(ctx context.Context, db bun.IDB) error {
		epoch, err := diagnosticEpoch(ctx, db, scope)
		if err != nil {
			return err
		}
		if epoch != scope.Generation {
			return diagnostics.ErrStaleScope
		}
		if scope.Domain == diagnostics.DomainMobile {
			return diagnostics.ErrInvalid
		}
		return invalidateDiagnosticConversation(ctx, db, scope.ConversationID)
	})
}

// Cleanup expires a bounded batch without deleting claimed unknown fences.
func (r *diagnosticRepository) Cleanup(parent context.Context, now time.Time, limit int) (count int, err error) {
	if limit < 1 || limit > 100 {
		return 0, diagnostics.ErrInvalid
	}
	err = r.store.diagnosticWrite(parent, func(ctx context.Context, db bun.IDB) error {
		result, e := db.ExecContext(ctx, `DELETE FROM diagnostic_operations WHERE attempt_id IN (SELECT attempt_id FROM diagnostic_operations WHERE expires_at<=? ORDER BY expires_at,attempt_id LIMIT ?)`, now.UnixNano(), limit)
		if e != nil {
			return diagnostics.ErrUnavailable
		}
		n, e := result.RowsAffected()
		count = int(n)
		if e != nil {
			return e
		}
		if remaining := limit - count; remaining > 0 {
			// Only reconciled terminal controls beyond both detail retention
			// and their authorization/replay expiry may be removed. Opaque
			// unknown fences are never generic-TTL evicted.
			result, e = db.ExecContext(ctx, `DELETE FROM diagnostic_controls WHERE id IN (SELECT id FROM diagnostic_controls WHERE (terminal_at>0 AND terminal_at<=? AND expires_at<=?) OR (run_id='' AND expires_at<=?) ORDER BY terminal_at,id LIMIT ?)`, now.Add(-14*24*time.Hour).UnixNano(), now.UnixNano(), now.UnixNano(), remaining)
			if e != nil {
				return diagnostics.ErrUnavailable
			}
			n, e = result.RowsAffected()
			count += int(n)
		}
		return e
	})
	if err != nil {
		return 0, err
	}
	return
}
