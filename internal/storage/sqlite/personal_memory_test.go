package sqlite

import (
	"context"
	"testing"

	"github.com/iulita-ai/iulita/internal/domain"
)

func TestAmbiguousTelegramBindingStaysQuarantinedAfterUnbind(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	for _, owner := range []string{"ambiguous", "unrelated"} {
		if err := s.CreateUser(ctx, &domain.User{ID: owner, Username: owner, PasswordHash: "fixture"}); err != nil {
			t.Fatal(err)
		}
	}
	for i, sender := range []string{"111", "222"} {
		binding := &domain.UserChannel{ChannelType: "telegram", ChannelUserID: sender, UserID: "ambiguous", Enabled: true}
		if err := s.BindChannel(ctx, binding); err != nil {
			t.Fatal(err)
		}
		if allowed, err := s.CanUsePersonalMemory(ctx, "ambiguous"); err != nil || allowed != (i == 0) {
			t.Fatalf("incorrect initial decision after binding %d: %t, %v", i, allowed, err)
		}
	}
	bindings, err := s.ListUserChannels(ctx, "ambiguous")
	if err != nil || len(bindings) != 2 {
		t.Fatalf("expected two historic bindings, got %d: %v", len(bindings), err)
	}
	if err := s.UnbindChannel(ctx, bindings[1].ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	if allowed, err := s.CanUsePersonalMemory(ctx, "ambiguous"); err != nil || allowed {
		t.Fatalf("unbinding a sender reopened mixed memory: %t, %v", allowed, err)
	}
	if allowed, err := s.CanUsePersonalMemory(ctx, "unrelated"); err != nil || !allowed {
		t.Fatalf("unrelated owner lost memory: %t, %v", allowed, err)
	}
}
