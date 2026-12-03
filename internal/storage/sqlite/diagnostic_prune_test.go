package sqlite

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/diagnostics"
)

func TestDiagnosticQuotaShortensOnlyItsScopeAndPreservesCurrentBatch(t *testing.T) {
	s, repo, scope, _ := diagnosticFixture(t)
	ctx := context.Background()
	newRecord := diagnosticRecord(t, scope)
	update := diagnosticRecord(t, scope)
	update.StartedAt = time.Unix(0, 1).UTC()
	update.Sequence = 2
	update.Terminal = true
	foreign := uuid.NewString()
	// Other-scope rows are older than this scope and must never be evicted to
	// pay for its history. One terminal is updated later in the same batch.
	_, err := s.db.ExecContext(ctx, `WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i+1 FROM n WHERE i<10000) INSERT INTO diagnostic_operations(attempt_id,owner_id,conversation_id,scope_key,generation,root_id,operation_id,sequence,started_at,observed_at,expires_at,terminal_at,ciphertext,reserved_bytes) SELECT CASE WHEN i=1 THEN ? WHEN i=2 THEN ? ELSE printf('fixture-%d',i) END,?,?,CASE WHEN i=2 THEN 'another-scope' ELSE ? END,1,?,?,1,1,1,?,1,?,? FROM n`, update.AttemptID, foreign, scope.OwnerID, scope.ConversationID, diagnosticScopeKey(scope), newRecord.RootID, newRecord.OperationID, time.Now().Add(time.Hour).UnixNano(), newRecord.Ciphertext, len(newRecord.Ciphertext)+diagnosticRowOverhead)
	if err != nil {
		t.Fatal(err)
	}
	if err = saveDiagnosticBatch(ctx, repo, []diagnostics.StoredRecord{newRecord, update}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{newRecord.AttemptID, update.AttemptID, foreign} {
		var count int
		if e := s.db.NewRaw(`SELECT count(*) FROM diagnostic_operations WHERE attempt_id=?`, id).Scan(ctx, &count); e != nil || count != 1 {
			t.Fatalf("current/foreign row evicted %s %d %v", id, count, e)
		}
	}
	var count int
	if err = s.db.NewRaw(`SELECT row_count FROM diagnostic_usage WHERE scope_id=?`, scope.OwnerID).Scan(ctx, &count); err != nil || count != 10000 {
		t.Fatalf("bounded pressure %d %v", count, err)
	}
}
