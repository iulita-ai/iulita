package channelmgr

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/channel/telegram"
	"go.uber.org/zap"
)

type telegramAvatarStore interface {
	ClaimTelegramAvatar(ctx context.Context, botID int64, version, attempt string, manual bool) (bool, time.Duration, error)
	FinishTelegramAvatar(ctx context.Context, botID int64, attempt string, accepted bool) error
}

// Username and numeric ID come from getMe on this channel's actual transport.
func (m *Manager) managesAvatar(tg *telegram.Channel) bool {
	return m.brandedAvatarUsername != "" && !tg.IsTestEnvironment() &&
		tg.BusinessBotID() > 0 && strings.EqualFold(tg.Username(), m.brandedAvatarUsername)
}

// Only definitive throttling and active local reservations are replayable.
// Keep waits off the polling goroutine and cancel them when this instance stops.
func (m *Manager) syncBrandedAvatar(ctx context.Context, tg *telegram.Channel) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	for attempt := 0; attempt < 4; attempt++ {
		err := m.updateBrandedAvatar(ctx, tg, nil, false)
		if err == nil || ctx.Err() != nil {
			return
		}
		var retry *telegram.PhotoRetryError
		if !errors.As(err, &retry) || attempt == 3 {
			m.logger.Warn("updating Telegram bot avatar", zap.Error(err))
			return
		}
		wait := max(retry.After, time.Second<<attempt)
		if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= wait {
			m.logger.Warn("Telegram avatar retry exceeds startup retry window", zap.Duration("wait", wait))
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
}

func (m *Manager) updateBrandedAvatar(ctx context.Context, tg *telegram.Channel, photo []byte, manual bool) error {
	store, ok := m.store.(telegramAvatarStore)
	if !ok || m.loadBrandedAvatar == nil {
		return errors.New("telegram avatar storage or bundled asset unavailable")
	}
	bundled, err := m.loadBrandedAvatar()
	if err != nil || len(bundled) == 0 || len(bundled) > 5<<20 {
		return errors.New("bundled Telegram avatar unavailable")
	}
	sum := sha256.Sum256(bundled)
	version := hex.EncodeToString(sum[:])
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	botID, attempt := tg.BusinessBotID(), uuid.NewString()
	claimed, wait, err := store.ClaimTelegramAvatar(ctx, botID, version, attempt, manual)
	if err != nil {
		return fmt.Errorf("reserving Telegram avatar update: %w", err)
	}
	if !claimed {
		if wait > 0 {
			return &telegram.PhotoRetryError{After: wait}
		}
		return nil
	}
	if !manual {
		photo = bundled
	}
	uploadErr := tg.SetBotPhoto(ctx, photo)
	if uploadErr != nil && !errors.Is(uploadErr, telegram.ErrPhotoRejected) {
		// The API has no idempotency key. A repeat can add another public photo.
		return fmt.Errorf("%w; verify the profile before updating it in the dashboard", uploadErr)
	}
	// A caller can disconnect just as Telegram acknowledges the write.
	saveCtx, saveCancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer saveCancel()
	if err := store.FinishTelegramAvatar(saveCtx, botID, attempt, uploadErr == nil); err != nil {
		return fmt.Errorf("recording Telegram avatar outcome: %w", err)
	}
	if uploadErr == nil {
		m.logger.Info("Telegram bot avatar updated", zap.String("username", tg.Username()), zap.String("bundled_sha256", version), zap.Bool("manual", manual))
	}
	return uploadErr
}
