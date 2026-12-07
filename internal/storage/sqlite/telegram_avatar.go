package sqlite

import (
	"context"
	"errors"
	"time"

	"github.com/uptrace/bun"
)

type telegramAvatar struct {
	bun.BaseModel `bun:"table:telegram_avatars"`
	BotID         int64  `bun:"bot_id,pk"`
	HandledSHA    string `bun:",notnull,default:''"`
	PendingSHA    string `bun:",notnull,default:''"`
	PreviousSHA   string `bun:",notnull,default:''"`
	Attempt       string `bun:",notnull,default:''"`
	LeaseUntil    int64  `bun:",notnull,default:0"`
}

// ClaimTelegramAvatar durably reserves the upload before Telegram sees it.
// An unacknowledged request survives a restart and suppresses automatic replay.
// A manual operator can resolve it once any live upload's lease has expired.
func (s *Store) ClaimTelegramAvatar(ctx context.Context, botID int64, version, attempt string, manual bool) (bool, time.Duration, error) {
	result, err := s.db.ExecContext(ctx, `
		INSERT INTO telegram_avatars (bot_id, pending_sha, attempt, lease_until)
		VALUES (?, ?, ?, unixepoch() + 60)
		ON CONFLICT (bot_id) DO UPDATE SET
			previous_sha = pending_sha, pending_sha = excluded.pending_sha,
			attempt = excluded.attempt, lease_until = excluded.lease_until
		WHERE lease_until <= unixepoch()
		  AND (? OR (pending_sha <> excluded.pending_sha AND (pending_sha <> '' OR handled_sha <> excluded.pending_sha)))`,
		botID, version, attempt, manual)
	if err != nil {
		return false, 0, err
	}
	n, err := result.RowsAffected()
	if err != nil || n == 1 {
		return n == 1, 0, err
	}
	// The conflicting upload may finish between the conditional write and this
	// read. Recheck a newly eligible version, including on a racing rejection.
	var wait int64
	err = s.db.NewRaw(`
		SELECT CASE WHEN lease_until > unixepoch() THEN lease_until - unixepoch()
		            WHEN ? OR (pending_sha <> ? AND (pending_sha <> '' OR handled_sha <> ?)) THEN 1 ELSE 0 END
		FROM telegram_avatars WHERE bot_id = ?`, manual, version, version, botID).Scan(ctx, &wait)
	return false, time.Duration(wait) * time.Second, err
}

// FinishTelegramAvatar records an acknowledgement or restores the previous
// pending version on a definite rejection. Ambiguous writes stay reserved.
func (s *Store) FinishTelegramAvatar(ctx context.Context, botID int64, attempt string, accepted bool) error {
	result, err := s.db.ExecContext(ctx, `
		UPDATE telegram_avatars SET
			handled_sha = CASE WHEN ? THEN pending_sha ELSE handled_sha END,
			pending_sha = CASE WHEN ? THEN '' ELSE previous_sha END,
			previous_sha = '', attempt = '', lease_until = 0
		WHERE bot_id = ? AND attempt = ?`, accepted, accepted, botID, attempt)
	if err != nil {
		return err
	}
	n, err := result.RowsAffected()
	if err == nil && n != 1 {
		return errors.New("telegram avatar reservation has expired")
	}
	return err
}
