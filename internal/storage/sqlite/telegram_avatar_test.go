package sqlite

import (
	"context"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
)

func TestTelegramAvatarReservationAcrossRuntimes(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "avatars.db")
	open := func() *Store {
		s, err := New(dbPath)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	first, second := open(), open()
	if err := first.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	var claimed atomic.Int32
	for _, s := range []*Store{first, second} {
		wg.Go(func() {
			ok, _, err := s.ClaimTelegramAvatar(ctx, 10, "new", "first", false)
			if err != nil {
				t.Error(err)
			}
			if ok {
				claimed.Add(1)
			}
		})
	}
	wg.Wait()
	if claimed.Load() != 1 {
		t.Fatalf("concurrent processes acquired %d claims", claimed.Load())
	}
	if ok, wait, err := second.ClaimTelegramAvatar(ctx, 10, "next-release", "rolling", false); ok || wait <= 0 || err != nil {
		t.Fatal("rolling release did not schedule a retry after the live lease", err)
	}
	if ok, _, err := second.ClaimTelegramAvatar(ctx, 10, "new", "manual", true); ok || err != nil {
		t.Fatal("manual upload raced a live upload", err)
	}
	if _, err := first.db.ExecContext(ctx, "UPDATE telegram_avatars SET lease_until = 0"); err != nil {
		t.Fatal(err)
	}
	if ok, wait, err := second.ClaimTelegramAvatar(ctx, 10, "new", "replay", false); ok || wait != 0 || err != nil {
		t.Fatal("automatic replay of unacknowledged photo", err)
	}
	if ok, _, err := second.ClaimTelegramAvatar(ctx, 10, "new", "manual", true); !ok || err != nil {
		t.Fatal("manual recovery blocked", err)
	}
	if err := first.FinishTelegramAvatar(ctx, 10, "first", true); err == nil {
		t.Fatal("superseded attempt consumed the new reservation")
	}
	if err := second.FinishTelegramAvatar(ctx, 10, "manual", false); err != nil {
		t.Fatal(err)
	}
	if ok, wait, err := second.ClaimTelegramAvatar(ctx, 10, "new", "replay", false); ok || wait != 0 || err != nil {
		t.Fatal("a rejected manual retry lost the previous uncertain outcome", err)
	}
	// If an intervening release lost its acknowledgement, the actual photo may
	// have changed. Rolling back must still be able to restore a confirmed SHA.
	if ok, _, err := first.ClaimTelegramAvatar(ctx, 10, "new", "resolve", true); !ok || err != nil {
		t.Fatal("manual recovery blocked", err)
	}
	if err := first.FinishTelegramAvatar(ctx, 10, "resolve", true); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := second.ClaimTelegramAvatar(ctx, 10, "future", "unacknowledged", false); !ok || err != nil {
		t.Fatal("new version blocked", err)
	}
	if _, err := first.db.ExecContext(ctx, "UPDATE telegram_avatars SET lease_until = 0"); err != nil {
		t.Fatal(err)
	}
	if ok, _, err := first.ClaimTelegramAvatar(ctx, 10, "new", "rollback", false); !ok || err != nil {
		t.Fatal("rollback skipped despite intervening uncertain upload", err)
	}

}
