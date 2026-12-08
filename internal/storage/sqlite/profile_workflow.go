package sqlite

import (
	"context"
	"fmt"
	"time"
)

const workflowEvidenceUnavailable = "verify_tool_result"

const verifyToolResultLesson = "Verify the tool result before treating an operation as complete. A failed or empty result needs an explicit explanation."

// RecordWorkflowLesson records an internal procedural observation. It uses
// the previous lesson's existence to deduplicate repeats in the same scope.
func (s *Store) RecordWorkflowLesson(ctx context.Context, owner, chat string, replyID int64) error {
	if replyID <= 0 || !privateWorkflowRoute(ctx, s, owner, chat) {
		return nil
	}
	now := time.Now()
	_, err := s.db.ExecContext(ctx, `INSERT INTO workflow_lessons(id,owner_id,chat,kind,content,source_id,created_ms,expires_ms)
		SELECT ?,?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM chat_messages WHERE id=? AND user_id=? AND chat_id=? AND role='assistant')
		ON CONFLICT(id) DO UPDATE SET source_id=excluded.source_id,created_ms=excluded.created_ms,expires_ms=excluded.expires_ms
		 WHERE workflow_lessons.expires_ms<=excluded.created_ms`,
		fmt.Sprintf("tool-verification:%s:%s", owner, chat), owner, chat, workflowEvidenceUnavailable, verifyToolResultLesson, replyID,
		now.UnixMilli(), now.AddDate(0, 0, 90).UnixMilli(), replyID, owner, chat)
	return err
}

func privateWorkflowRoute(ctx context.Context, s *Store, owner, chat string) bool {
	allowed, err := s.CanUsePersonalMemory(ctx, owner)
	if err != nil || !allowed {
		return false
	}
	route, err := s.GetTelegramRoute(ctx, chat)
	if err != nil {
		return false
	}
	if route != nil {
		return route.OwnerID == owner && route.Private && route.BotID > 0
	}
	if chat == "web:"+owner {
		return true
	}
	user, err := s.GetUserByChannel(ctx, "telegram", chat)
	return err == nil && user != nil && user.ID == owner && !user.Disabled
}
