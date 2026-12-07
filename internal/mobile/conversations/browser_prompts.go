package conversations

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// ReissueBrowserPrompt changes the authorizing view while a confirmation is
// still open. The stable prompt ID lets the waiting worker observe the same
// operation; the old nonce and view are no longer valid.
func (r *Repository) ReissueBrowserPrompt(ctx context.Context, owner, conversation, turn, id string, generation uint64, actor ApprovalAuthority, verify func(Prompt) bool) error {
	if !r.browser || !validID(actor.DeviceID) || !validID(actor.FamilyID) {
		return ErrApproval
	}
	tx, err := r.begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // Cleanup must preserve the operation result.
	chat, err := get(ctx, tx, owner, conversation)
	if err != nil {
		return err
	}
	p, err := r.readPrompt(ctx, tx, owner, conversation, turn, id)
	if err != nil {
		return err
	}
	if chat.Generation != generation || p.Generation != generation || p.State != "open" ||
		p.Kind != "confirmation" || !p.ExpiresAt.After(time.Now()) || !approvalPermits(p, actor) || !verify(p) {
		return ErrConflict
	}
	fence := Fence{OwnerID: owner, ConversationID: conversation, TurnID: turn, Generation: generation, ProcessingEpoch: p.ProcessingEpoch, Runtime: p.BrowserRuntime}
	if checkErr := r.fence(ctx, tx, fence); checkErr != nil {
		return checkErr
	}
	p.ExpectedDevice, p.ExpectedFamily = actor.DeviceID, actor.FamilyID
	p.BrowserNonceRevision = uuid.NewString()
	hash := sha256.Sum256([]byte(r.promptNonce(p)))
	p.Nonce = ""
	body, err := json.Marshal(p)
	if err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `UPDATE mobile_prompts SET nonce_hash=?,body=? WHERE id=? AND owner_id=? AND state='open'`, hash[:], body, id, owner); err != nil {
		return err
	}
	if checkErr := r.event(ctx, tx, owner, conversation, generation, turn, 0, id, "prompt.changed"); checkErr != nil {
		return checkErr
	}
	return tx.Commit()
}
