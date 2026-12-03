package sqlite

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/uptrace/bun"
)

var _ diagnostics.ControlRepository = (*diagnosticRepository)(nil)

const (
	diagnosticControlGlobalBytes      = 64 << 20
	diagnosticControlOwnerBytes       = 16 << 20
	diagnosticControlTerminalSlots    = 10000
	diagnosticControlOwnerUnresolved  = 100
	diagnosticControlGlobalUnresolved = 500
	// Reserve maximum ciphertext plus bounded identity/row overhead BEFORE
	// any effect. A growing completion payload must not exhaust its budget
	// after the native action has already run. Projection uses actual bytes.
	diagnosticControlReservation = 16 << 10
)

func diagnosticControlBytes(diagnostics.ControlRecord) int64 { return diagnosticControlReservation }

func validDiagnosticControl(record diagnostics.ControlRecord) bool {
	decoded, err := base64.StdEncoding.DecodeString(record.Ciphertext)
	return err == nil && len(decoded) >= 28 && len(decoded) <= diagnostics.MaxRecordBytes+28 &&
		diagnosticUUID(record.ID) && diagnosticValidScope(record.Scope) && record.Scope.Generation > 0 && record.Scope.Generation < 1<<62 &&
		record.Revision > 0 && record.Revision < 1<<62 && (record.RunID == "" || diagnosticUUID(record.RunID)) &&
		!record.CreatedAt.IsZero() && !record.CreatedAt.After(time.Now().Add(time.Minute)) && record.ExpiresAt.After(record.CreatedAt) &&
		!record.ExpiresAt.After(record.CreatedAt.Add(10*time.Minute+time.Second))
}

type diagnosticControlRow struct {
	ID, OwnerID, ConversationID, ScopeKey, RunID string
	Generation, Revision                         uint64
	CreatedAt, ExpiresAt, TerminalAt             int64
	Ciphertext                                   string
	ReservedBytes                                int64
}

const diagnosticControlColumns = `id,owner_id,conversation_id,scope_key,generation,revision,run_id,created_at,expires_at,terminal_at,ciphertext,reserved_bytes`

func (row diagnosticControlRow) record(scope diagnostics.Scope) diagnostics.ControlRecord {
	return diagnostics.ControlRecord{ID: row.ID, Scope: scope, Revision: row.Revision, RunID: row.RunID, CreatedAt: time.Unix(0, row.CreatedAt).UTC(), ExpiresAt: time.Unix(0, row.ExpiresAt).UTC(), Terminal: row.TerminalAt > 0, Ciphertext: row.Ciphertext, ReservedBytes: row.ReservedBytes}
}

func diagnosticControlQuota(ctx context.Context, db bun.IDB, record diagnostics.ControlRecord, old *diagnosticControlRow) error {
	bytesDelta := diagnosticControlBytes(record)
	terminalDelta, unresolvedDelta := int64(0), int64(1)
	if record.Terminal {
		terminalDelta, unresolvedDelta = 1, 0
	}
	if old != nil {
		bytesDelta -= old.ReservedBytes
		if old.TerminalAt > 0 {
			terminalDelta--
		} else {
			unresolvedDelta--
		}
	}
	for _, cap := range []struct {
		id                           string
		bytes, terminals, unresolved int64
	}{
		{"global", diagnosticControlGlobalBytes, diagnosticControlTerminalSlots, diagnosticControlGlobalUnresolved}, {record.Scope.OwnerID, diagnosticControlOwnerBytes, diagnosticControlTerminalSlots, diagnosticControlOwnerUnresolved},
	} {
		var usage struct{ Bytes, TerminalCount, Unresolved int64 }
		err := db.NewRaw(`SELECT bytes,terminal_count,unresolved FROM diagnostic_control_usage WHERE scope_id=?`, cap.id).Scan(ctx, &usage)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return diagnostics.ErrUnavailable
		}
		// Each unresolved row also reserves its eventual terminal slot. A
		// concurrently completed plan cannot take another plan's final slot.
		if usage.Bytes+bytesDelta > cap.bytes || usage.TerminalCount+usage.Unresolved+terminalDelta+unresolvedDelta > cap.terminals || usage.Unresolved+unresolvedDelta > cap.unresolved {
			return diagnostics.ErrCapacity
		}
	}
	return nil
}

// CreateControl reserves durable capacity before a new diagnostic plan can run.
func (r *diagnosticRepository) CreateControl(ctx context.Context, record diagnostics.ControlRecord) error {
	if !validDiagnosticControl(record) || record.Revision != 1 {
		return diagnostics.ErrInvalid
	}
	if err := r.CheckDiagnosticAdmission(ctx); err != nil {
		return err
	}
	return r.store.diagnosticWrite(ctx, func(ctx context.Context, db bun.IDB) error {
		epoch, err := diagnosticEpoch(ctx, db, record.Scope)
		if err != nil {
			return err
		}
		if epoch != record.Scope.Generation {
			return diagnostics.ErrStaleScope
		}
		var exists int
		if err = db.NewRaw(`SELECT COUNT(*) FROM diagnostic_controls WHERE id=?`, record.ID).Scan(ctx, &exists); err != nil {
			return diagnostics.ErrUnavailable
		}
		if exists != 0 {
			return diagnostics.ErrInvalid
		}
		if quotaErr := diagnosticControlQuota(ctx, db, record, nil); quotaErr != nil {
			return quotaErr
		}
		terminalAt := int64(0)
		if record.Terminal {
			terminalAt = time.Now().UnixNano()
		}
		_, err = db.ExecContext(ctx, `INSERT INTO diagnostic_controls(id,owner_id,conversation_id,scope_key,generation,revision,run_id,created_at,expires_at,terminal_at,ciphertext,reserved_bytes) VALUES(?,?,?,?,?,?,?,?,?,?,?,?)`, record.ID, record.Scope.OwnerID, record.Scope.ConversationID, diagnosticScopeKey(record.Scope), record.Scope.Generation, record.Revision, record.RunID, record.CreatedAt.UnixNano(), record.ExpiresAt.UnixNano(), terminalAt, record.Ciphertext, diagnosticControlBytes(record))
		if err != nil {
			return diagnostics.ErrUnavailable
		}
		return nil
	})
}

// GetControl reads an encrypted plan only through its current owned scope.
func (r *diagnosticRepository) GetControl(ctx context.Context, scope diagnostics.Scope, id string) (diagnostics.ControlRecord, error) {
	if !diagnosticUUID(id) {
		return diagnostics.ControlRecord{}, diagnostics.ErrNotFound
	}
	if err := r.readScope(ctx, scope); err != nil {
		return diagnostics.ControlRecord{}, err
	}
	var row diagnosticControlRow
	err := r.store.diagnosticDB.NewRaw(`SELECT `+diagnosticControlColumns+` FROM diagnostic_controls WHERE owner_id=? AND conversation_id=? AND scope_key=? AND generation=? AND id=? AND ciphertext<>''`, scope.OwnerID, scope.ConversationID, diagnosticScopeKey(scope), scope.Generation, id).Scan(ctx, &row)
	if errors.Is(err, sql.ErrNoRows) {
		return diagnostics.ControlRecord{}, diagnostics.ErrNotFound
	}
	if err != nil {
		return diagnostics.ControlRecord{}, diagnostics.ErrUnavailable
	}
	if scopeErr := r.readScope(ctx, scope); scopeErr != nil {
		return diagnostics.ControlRecord{}, scopeErr
	}
	return row.record(scope), nil
}

// CompareAndSwapControl fences concurrent claims and preserves immutable run IDs.
func (r *diagnosticRepository) CompareAndSwapControl(ctx context.Context, scope diagnostics.Scope, id string, expected uint64, record diagnostics.ControlRecord) (swapped bool, err error) {
	if expected == 0 || expected >= 1<<62 || id != record.ID || scope != record.Scope || record.Revision != expected+1 || !validDiagnosticControl(record) {
		return false, diagnostics.ErrInvalid
	}
	err = r.store.diagnosticWrite(ctx, func(ctx context.Context, db bun.IDB) error {
		epoch, e := diagnosticEpoch(ctx, db, scope)
		if e != nil {
			return e
		}
		if epoch != scope.Generation {
			return diagnostics.ErrStaleScope
		}
		var old diagnosticControlRow
		e = db.NewRaw(`SELECT `+diagnosticControlColumns+` FROM diagnostic_controls WHERE id=? AND owner_id=? AND conversation_id=? AND scope_key=? AND generation=? AND ciphertext<>''`, id, scope.OwnerID, scope.ConversationID, diagnosticScopeKey(scope), scope.Generation).Scan(ctx, &old)
		if errors.Is(e, sql.ErrNoRows) {
			return diagnostics.ErrNotFound
		}
		if e != nil {
			return diagnostics.ErrUnavailable
		}
		if old.Revision != expected {
			return nil
		}
		if old.CreatedAt != record.CreatedAt.UnixNano() || old.ExpiresAt != record.ExpiresAt.UnixNano() || old.RunID != "" && old.RunID != record.RunID || old.TerminalAt > 0 && !record.Terminal {
			return diagnostics.ErrInvalid
		}
		if quotaErr := diagnosticControlQuota(ctx, db, record, &old); quotaErr != nil {
			return quotaErr
		}
		terminalAt := old.TerminalAt
		if terminalAt == 0 && record.Terminal {
			terminalAt = time.Now().UnixNano()
		}
		result, e := db.ExecContext(ctx, `UPDATE diagnostic_controls SET revision=?,run_id=?,terminal_at=?,ciphertext=?,reserved_bytes=? WHERE id=? AND revision=?`, record.Revision, record.RunID, terminalAt, record.Ciphertext, diagnosticControlBytes(record), id, expected)
		if e != nil {
			return diagnostics.ErrUnavailable
		}
		n, e := result.RowsAffected()
		swapped = n == 1
		return e
	})
	if err != nil {
		return false, err
	}
	return swapped, nil
}
