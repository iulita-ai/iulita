package conversations

import (
	"context"
	"database/sql"
	"errors"
)

// BrowserEvent contains only replayable, owner-scoped invalidation metadata.
// Prompt details, message bodies, and transient chunks are never replayed here.
type BrowserEvent struct {
	Sequence     uint64 `json:"sequence,string"`
	Conversation string `json:"conversation"`
	Generation   uint64 `json:"generation"`
	Type         string `json:"type"`
}

// BrowserEvents reads the bounded replay of durable events visible to the browser owner.
func (r *Repository) BrowserEvents(ctx context.Context, owner string, after uint64) (events []BrowserEvent, next uint64, reset bool, err error) {
	if !r.browser || !validID(owner) {
		return nil, 0, false, ErrNotFound
	}
	tx, err := r.authorityReads.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, false, err
	}
	defer tx.Rollback() //nolint:errcheck // Cleanup must preserve the operation result.
	var head uint64
	err = tx.QueryRowContext(ctx, `SELECT last_seq FROM mobile_event_sequences WHERE owner_id=?`, owner).Scan(&head)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, 0, false, err
	}
	if after == head {
		return nil, head, false, nil
	}
	if after > head || head-after > 100 {
		return nil, head, true, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT event_seq,conversation_id,generation,event_type FROM mobile_events
		WHERE owner_id=? AND event_seq>? ORDER BY event_seq LIMIT 100`, owner, after)
	if err != nil {
		return nil, 0, false, err
	}
	defer rows.Close() //nolint:errcheck // Cleanup must preserve the operation result.
	expected := after + 1
	for rows.Next() {
		var event BrowserEvent
		if scanErr := rows.Scan(&event.Sequence, &event.Conversation, &event.Generation, &event.Type); scanErr != nil {
			return nil, 0, false, scanErr
		}
		if event.Sequence != expected {
			return nil, head, true, nil
		}
		expected++
		events = append(events, event)
	}
	if rowsErr := rows.Err(); rowsErr != nil {
		return nil, 0, false, rowsErr
	}
	if expected != head+1 {
		return nil, head, true, nil
	}
	return events, head, false, nil
}
