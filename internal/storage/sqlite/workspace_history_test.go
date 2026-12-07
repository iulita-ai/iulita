package sqlite

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/domain"
)

func TestWorkspaceCutoverDrainsAndPersistsFence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	db := filepath.Join(t.TempDir(), "legacy.db")
	s, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	peer, err := New(db)
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	owner := uuid.NewString()
	chat := "web:" + owner
	release, frozen, err := peer.BeginWorkspaceLegacyWrite(ctx, owner, false)
	if err != nil || frozen {
		t.Fatalf("first lease %v %v", frozen, err)
	}
	defer release()
	read := make(chan int, 1)
	done := make(chan error, 1)
	go func() {
		done <- s.WithWorkspaceHistoryFrozen(ctx, owner, func(ctx context.Context) error {
			rows, e := s.WorkspaceHistory(ctx, owner)
			if e == nil {
				read <- len(rows)
			}
			return e
		})
	}()
	for {
		r, _, e := s.BeginWorkspaceLegacyWrite(ctx, owner, false)
		if errors.Is(e, ErrWorkspaceSwitching) {
			break
		}
		if e != nil {
			t.Fatal(e)
		}
		r()
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(time.Millisecond)
	}
	select {
	case <-read:
		t.Fatal("cutover ran before queued write")
	default:
	}
	if err = s.SaveMessage(ctx, &domain.ChatMessage{ChatID: chat, UserID: owner, Role: domain.RoleUser, Content: "in flight"}); err != nil {
		t.Fatal(err)
	}
	release()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
	if rows := <-read; rows != 1 {
		t.Fatalf("captured %d rows", rows)
	}
	if frozen, err = peer.WorkspaceHistoryFrozen(ctx, owner); err != nil || !frozen {
		t.Fatalf("fence lost on reopen %v %v", frozen, err)
	}
	if err = peer.SaveMessage(ctx, &domain.ChatMessage{ChatID: chat, UserID: owner, Role: domain.RoleUser, Content: "must fail"}); err == nil {
		t.Fatal("another store bypassed the fence")
	}
	if err = peer.SaveMessage(ctx, &domain.ChatMessage{ChatID: "web:" + uuid.NewString(), Role: domain.RoleUser, Content: "unrelated"}); err != nil {
		t.Fatal(err)
	}
}
