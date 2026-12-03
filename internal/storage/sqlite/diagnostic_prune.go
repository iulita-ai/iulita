package sqlite

import (
	"context"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/uptrace/bun"
)

// Only this exact incoming scope can pay for its new projection by shortening
// its own completed history. Running observations, the entire incoming batch
// and all native/control fences are excluded. The caller shares one transaction
// budget of at most 100 deletions; normal writer deadlines still apply.
func pruneDiagnosticScope(ctx context.Context, db bun.IDB, scope diagnostics.Scope, key string, before time.Time, exclude []string, limit int) (int, error) {
	var ids []string
	err := db.NewRaw(`SELECT attempt_id FROM diagnostic_operations WHERE owner_id=? AND conversation_id=? AND scope_key=? AND generation=? AND terminal_at>0 AND started_at<? AND attempt_id NOT IN (?) ORDER BY started_at,attempt_id LIMIT ?`, scope.OwnerID, scope.ConversationID, key, scope.Generation, before.UnixNano(), bun.List(exclude), limit).Scan(ctx, &ids)
	if err != nil {
		return 0, diagnosticStorageError(ctx, err)
	}
	if len(ids) == 0 {
		return 0, nil
	}
	result, err := db.ExecContext(ctx, `DELETE FROM diagnostic_operations WHERE attempt_id IN (?)`, bun.List(ids))
	if err != nil {
		return 0, diagnosticStorageError(ctx, err)
	}
	n, err := result.RowsAffected()
	if err != nil {
		return 0, diagnosticStorageError(ctx, err)
	}
	return int(n), nil
}
