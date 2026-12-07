package conversations

import "context"

// BrowserSkill records a requested skill and its outcome for the browser transcript.
type BrowserSkill struct {
	Kind  string `json:"kind"`
	ID    string `json:"id"`
	State string `json:"state"`
}

func saveBrowserSkills(ctx context.Context, tx *repoTx, turn Turn, in Input) error {
	for kind, names := range map[string][]string{"tool": in.PreferredTools, "instruction": in.PreferredInstructions} {
		for _, name := range names {
			if _, err := tx.ExecContext(ctx, `INSERT INTO web_skill_results(turn_id,kind,skill_id,state) VALUES(?,?,?,'selected')`, turn.ID, kind, name); err != nil {
				return err
			}
		}
	}
	return nil
}

// RecordBrowserSkill stores an execution observation without retaining tool
// input, output, or error bodies.
func (r *Repository) RecordBrowserSkill(ctx context.Context, f Fence, kind, id, state string) {
	if !r.browser {
		return
	}
	tx, err := r.begin(ctx)
	if err != nil {
		return
	}
	defer tx.Rollback() //nolint:errcheck // Cleanup must preserve the operation result.
	if r.fence(ctx, tx, f) != nil {
		return
	}
	res, err := tx.ExecContext(ctx, `UPDATE web_skill_results SET state=? WHERE turn_id=? AND kind=? AND skill_id=?`, state, f.TurnID, kind, id)
	if err != nil {
		return
	}
	rows, affectedErr := res.RowsAffected()
	if affectedErr != nil {
		return
	}
	if rows > 0 {
		tx.changedOwner(f.OwnerID)
	}
	_ = tx.Commit() //nolint:errcheck // This observation is best-effort; it cannot change the turn result.
}

func readBrowserSkills(ctx context.Context, tx promptReader, turn *Turn) error {
	rows, err := tx.QueryContext(ctx, `SELECT kind,skill_id,state FROM web_skill_results WHERE turn_id=? ORDER BY kind,skill_id`, turn.ID)
	if err != nil {
		return err
	}
	defer rows.Close() //nolint:errcheck // Cleanup must preserve the operation result.
	for rows.Next() {
		var ref BrowserSkill
		if scanErr := rows.Scan(&ref.Kind, &ref.ID, &ref.State); scanErr != nil {
			return scanErr
		}
		if ref.State == "selected" {
			switch turn.State {
			case "completed":
				ref.State = "unused"
			case "failed", "cancelled", "unknown_outcome":
				ref.State = "not_executed"
			}
		} else if ref.State == "running" && turn.State != "running" && turn.State != "awaiting_prompt" {
			ref.State = "unverified"
		}
		turn.BrowserSkills = append(turn.BrowserSkills, ref)
	}
	return rows.Err()
}
