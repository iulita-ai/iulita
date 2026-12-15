package assistant

import (
	"context"
	"testing"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

func TestTelegramFullAccessIsPrivateAndRevocable(t *testing.T) {
	ctx := context.Background()
	a := newTestAssistant(t, &mockProvider{})
	store := a.store.(*sqlite.Store)
	u := &domain.User{ID: "owner", Username: "owner", PasswordHash: "test"}
	if err := store.CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	link := &domain.UserChannel{UserID: u.ID, ChannelType: "telegram", ChannelInstanceID: "bot", ChannelUserID: "42", ChannelID: "42", Enabled: true}
	if err := store.BindChannel(ctx, link); err != nil {
		t.Fatal(err)
	}
	if err := store.PutTelegramRoute(ctx, &domain.TelegramConversationRoute{ConversationID: "tgconv:topic", InstanceID: "bot", ChatID: 42, ThreadID: 1, Private: true, OwnerID: u.ID}); err != nil {
		t.Fatal(err)
	}
	set := func(rev int64, enabled bool) {
		t.Helper()
		if err := store.SetTelegramFullAccess(ctx, u.ID, "42", rev, enabled); err != nil {
			t.Fatal(err)
		}
	}
	set(0, true)
	if err := store.SetTelegramFullAccess(ctx, u.ID, "42", 0, true); err == nil {
		t.Fatal("stale button accepted")
	}
	if err := store.SetTelegramFullAccess(ctx, u.ID, "43", 0, true); err == nil {
		t.Fatal("different identity was allowed")
	}
	bind := func(chat string, revision int64) context.Context {
		turn := skill.WithChatID(skill.WithUserID(ctx, u.ID), chat)
		turn = interact.WithTurnActor(turn, interact.Actor{Channel: "telegram", ChannelInstance: "bot", ExternalID: "42", UserID: u.ID})
		return a.withTelegramFullAccess(turn, channel.IncomingMessage{ChatID: chat, ChannelType: "telegram", ChannelInstanceID: "bot", UserID: "42", ResolvedUserID: u.ID, ProvenPrivateRoute: true, TelegramFullAccessRevision: revision})
	}
	root, topic := bind("42", 1), bind("tgconv:topic", 1)
	if !interact.FullAccess(root, u.ID) || !interact.FullAccess(topic, u.ID) || interact.FullAccess(topic, "other") || interact.FullAccess(bind("tgconv:unrelated", 1), u.ID) || interact.FullAccess(bind("42", 0), u.ID) {
		t.Fatal("automatic approvals crossed route, owner or revision boundary")
	}
	tool := &requiredFixtureSkill{approval: skill.ApprovalPrompt}
	a.registry.Register(tool)
	call := llm.ToolCall{ID: "op", Name: tool.Name(), Input: []byte("{}")}
	if result := a.executeSkill(root, "42", call, 0); result.PendingApproval || tool.calls != 1 {
		t.Fatalf("ordinary action wasn't automatic: %+v", result)
	}
	tool.approval = skill.ApprovalManual
	if result := a.executeSkill(root, "42", call, 0); !result.PendingApproval || tool.calls != 1 {
		t.Fatal("full access granted admin rights")
	}
	set(1, false)
	set(2, true)
	if interact.FullAccess(topic, u.ID) || !interact.FullAccess(bind("42", 3), u.ID) {
		t.Fatal("old queued turn inherited a newer grant")
	}
	if err := store.UnbindChannel(ctx, link.ID); err != nil {
		t.Fatal(err)
	}
	link.ID = 0
	if err := store.BindChannel(ctx, link); err != nil {
		t.Fatal(err)
	}
	if enabled, rev, err := store.TelegramFullAccess(ctx, u.ID, "42"); err != nil || enabled || rev <= 3 {
		t.Fatal("grant survived unlink", enabled, rev, err)
	}
}
