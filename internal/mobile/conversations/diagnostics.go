package conversations

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// Clear's canonical native transaction also removes this optional projection.
// A legacy installation without diagnostic tables must continue to clear. The
// generation increment in that SAME transaction fences late queued flushes.
func purgeDiagnosticProjection(ctx context.Context, tx *repoTx, owner, conversation string) error {
	var exists int
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM sqlite_master WHERE type='table' AND name='diagnostic_operations'`).Scan(&exists); err != nil {
		return err
	}
	if exists == 0 {
		return nil
	}
	scope := diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: conversation, Domain: diagnostics.DomainMobile, Private: true}
	raw, err := json.Marshal(scope)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(raw)
	_, err = tx.ExecContext(ctx, `DELETE FROM diagnostic_operations WHERE owner_id=? AND conversation_id=? AND scope_key=?`, owner, conversation, hex.EncodeToString(hash[:]))
	if err != nil {
		return err
	}
	_, err = tx.ExecContext(ctx, `UPDATE diagnostic_controls SET ciphertext='',reserved_bytes=length(id)+length(owner_id)+length(conversation_id)+length(scope_key)+length(run_id)+512 WHERE owner_id=? AND conversation_id=? AND scope_key=?`, owner, conversation, hex.EncodeToString(hash[:]))
	return err
}
