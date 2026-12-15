package conversations

import (
	"context"
	"encoding/json"
	"time"
)

func browserGrant(ctx context.Context, q queryer, owner, id string, generation uint64) (bool, error) {
	var enabled bool
	err := q.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM web_full_access WHERE owner_id=? AND conversation_id=? AND generation=?)`,
		owner, id, generation).Scan(&enabled)
	return enabled, err
}

// UpdateBrowserFullAccess binds a PATCH to its authenticated browser session,
// and shares the UpdateConversation idempotency namespace. Revocation remains
// available even if the operation response cache has reached its quota.
func (r *Repository) UpdateBrowserFullAccess(ctx context.Context, actor ApprovalAuthority, id string, version uint64, enabled bool, key string, payload []byte) (responseBody []byte, wasReplayed bool, returnErr error) {
	if !r.browser || actor.PrincipalType != "dashboard-web" || !validID(actor.FamilyID) || actor.OwnerEpoch == 0 {
		return nil, false, ErrInvalid
	}
	return r.operation(ctx, actor.OwnerID, "dashboard-web", "UpdateConversation", key, payload, func(ctx context.Context) ([]byte, error) {
		tx, err := r.begin(ctx)
		if err != nil {
			return nil, err
		}
		defer tx.Rollback() //nolint:errcheck // Nested in the idempotency transaction.
		var valid bool
		if verifyErr := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM users WHERE id=? AND security_epoch=?
			AND disabled=0 AND must_change_pass=0 AND NOT EXISTS(
			SELECT 1 FROM web_revoked_sessions WHERE owner_id=? AND session_id=?))`,
			actor.OwnerID, actor.OwnerEpoch, actor.OwnerID, actor.FamilyID).Scan(&valid); verifyErr != nil {
			return nil, verifyErr
		}
		if !valid || time.Now().Unix() >= actor.AuthTime {
			return nil, ErrFenced
		}
		chat, err := r.SetBrowserFullAccess(ctx, actor.OwnerID, id, version, enabled)
		if err != nil {
			return nil, err
		}
		return json.Marshal(chat)
	}, !enabled, id)
}

// SetBrowserFullAccess grants or revokes automatic tool approvals for this
// generation only. An activation starts at the next conversation version, so
// an already admitted turn never gains access, even after an off/on cycle.
func (r *Repository) SetBrowserFullAccess(ctx context.Context, owner, id string, version uint64, enabled bool) (Conversation, error) {
	if !r.browser || version == 0 {
		return Conversation{}, ErrInvalid
	}
	return r.mutate(ctx, owner, id, version, 0, func(tx *repoTx, c Conversation) error {
		if enabled {
			if c.Archived {
				return ErrArchived
			}
			var expired bool
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM web_drafts WHERE conversation_id=? AND expires_at<=?)`,
				id, time.Now().Unix()).Scan(&expired); err != nil {
				return err
			}
			if expired {
				return ErrDraftExpired
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO web_full_access(owner_id,conversation_id,generation,enabled_version)
				VALUES(?,?,?,?) ON CONFLICT(owner_id,conversation_id) DO UPDATE SET
				generation=excluded.generation,enabled_version=excluded.enabled_version
				WHERE web_full_access.generation<>excluded.generation`, owner, id, c.Generation, c.Version+1); err != nil {
				return err
			}
		} else if err := revokeBrowserFullAccess(ctx, tx, owner, id); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE mobile_conversations SET version=version+1,updated_at=? WHERE owner_id=? AND id=?`, time.Now().UnixMilli(), owner, id)
		return err
	})
}

func revokeBrowserFullAccess(ctx context.Context, tx *repoTx, owner, id string) error {
	_, err := tx.ExecContext(ctx, `DELETE FROM web_full_access WHERE owner_id=? AND conversation_id=?`, owner, id)
	return err
}

// BrowserFullAccess checks the running turn and grant in one snapshot. The
// independent WAL reader also works inside the writer's dispatch verifier.
func (r *Repository) BrowserFullAccess(ctx context.Context, f Fence) (bool, error) {
	if !r.browser {
		return false, nil
	}
	tx, err := r.authorityReads.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback() //nolint:errcheck // Read-only cleanup.
	if fenceErr := r.fence(ctx, tx, f); fenceErr != nil {
		return false, fenceErr
	}
	var enabled bool
	err = tx.QueryRowContext(ctx, `SELECT EXISTS(
		SELECT 1 FROM mobile_turns t
		JOIN web_full_access a ON a.owner_id=t.owner_id AND a.conversation_id=t.conversation_id AND a.generation=t.generation
		JOIN mobile_conversations c ON c.owner_id=t.owner_id AND c.id=t.conversation_id
		WHERE t.id=? AND t.owner_id=? AND t.state='running' AND c.archived=0 AND t.conversation_version>=a.enabled_version
	)`, f.TurnID, f.OwnerID).Scan(&enabled)
	return enabled, err
}
