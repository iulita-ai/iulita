package conversations

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/iulita-ai/iulita/internal/profile"
)

const eligibleProfileSource = `m.role='user' AND t.state='completed' AND t.memory_mode='account'
 AND c.memory_mode='account' AND c.archived=0 AND u.disabled=0
 AND json_extract(t.policy_snapshot,'$.ProfileEligible')=1`

const profileSourceJoin = ` FROM mobile_messages m
 JOIN mobile_turns t ON t.id=m.turn_id AND t.owner_id=m.owner_id AND t.conversation_id=m.conversation_id AND t.generation=m.generation
 JOIN mobile_conversations c ON c.id=m.conversation_id AND c.owner_id=m.owner_id AND c.generation=m.generation
 JOIN users u ON u.id=m.owner_id `

// ReadProfileSource verifies an accepted input against its current native scope.
func (r *Repository) ReadProfileSource(ctx context.Context, ref profile.Source) (string, error) {
	var text string
	err := r.authorityReads.QueryRowContext(ctx, `SELECT m.text`+profileSourceJoin+`
	WHERE m.owner_id=? AND m.conversation_id=? AND m.generation=? AND m.id=? AND m.turn_seq=? AND m.created_at=? AND `+eligibleProfileSource,
		ref.Owner, ref.Chat, ref.Generation, ref.ID, ref.Sequence, ref.At.UnixMilli()).Scan(&text)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return text, err
}

// ProfileHistory reads a bounded authorized range in native sequence order.
func (r *Repository) ProfileHistory(ctx context.Context, scope profile.Scope, after uint64, from time.Time, limit int) ([]profile.HistoricalInput, error) {
	rows, err := r.authorityReads.QueryContext(ctx, `SELECT m.id,m.turn_seq,m.created_at,m.text`+profileSourceJoin+`
	WHERE m.owner_id=? AND m.conversation_id=? AND m.generation=? AND m.turn_seq>? AND m.created_at>=? AND `+eligibleProfileSource+
		` ORDER BY m.turn_seq LIMIT ?`, scope.Owner, scope.Chat, scope.Generation, after, from.UnixMilli(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close() //nolint:errcheck // rows.Err reports scan failures.
	var out []profile.HistoricalInput
	for rows.Next() {
		ref := profile.Source{Owner: scope.Owner, Kind: scope.Kind, Chat: scope.Chat, Instance: scope.Instance, Actor: scope.Actor, Generation: scope.Generation}
		var at int64
		var text string
		if err := rows.Scan(&ref.ID, &ref.Sequence, &at, &text); err != nil {
			return nil, err
		}
		ref.At = time.UnixMilli(at)
		out = append(out, profile.HistoricalInput{Source: ref, Text: text})
	}
	return out, rows.Err()
}

// MarkProfileReply excludes a sensitive turn from future model context.
func (r *Repository) MarkProfileReply(ctx context.Context, f Fence) error {
	tx, err := r.begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback() //nolint:errcheck // Preserve the main operation result.
	if err := r.fence(ctx, tx, f); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE mobile_turns SET policy_snapshot=json_set(policy_snapshot,'$.PrivateProfileReply',1)
	WHERE owner_id=? AND conversation_id=? AND generation=? AND id=?`, f.OwnerID, f.ConversationID, f.Generation, f.TurnID); err != nil {
		return err
	}
	return tx.Commit()
}
