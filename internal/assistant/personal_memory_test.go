package assistant

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
	memoryskill "github.com/iulita-ai/iulita/internal/skill/memory"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

func bindPrivateTopic(t *testing.T, store *sqlite.Store, msg channel.IncomingMessage) {
	t.Helper()
	ctx := context.Background()
	owner, err := store.GetUser(ctx, msg.ResolvedUserID)
	if err != nil {
		t.Fatal(err)
	}
	if owner == nil {
		err = store.CreateUser(ctx, &domain.User{ID: msg.ResolvedUserID, Username: msg.ResolvedUserID, PasswordHash: "fixture"})
		if err != nil {
			t.Fatal(err)
		}
		if err = store.BindChannel(ctx, &domain.UserChannel{ChannelType: "telegram", ChannelUserID: msg.UserID, UserID: msg.ResolvedUserID, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	var sender int64
	if _, parseErr := fmt.Sscan(msg.UserID, &sender); parseErr != nil {
		t.Fatal(parseErr)
	}
	if err = store.PutTelegramRoute(ctx, &domain.TelegramConversationRoute{ConversationID: msg.ChatID, InstanceID: msg.ChannelInstanceID, OwnerID: msg.ResolvedUserID, ChatID: sender, ThreadID: 1, BotID: 123, Private: true}); err != nil {
		t.Fatal(err)
	}
}

func TestPersonalMemoryIsolationAtProviderBoundary(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "memory.sqlite")
	store, openErr := sqlite.New(path)
	if openErr != nil {
		t.Fatal(openErr)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := store.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}

	accounts := []channel.IncomingMessage{
		{ChatID: "tgconv:first", UserID: "101", ResolvedUserID: "first", ChannelType: "telegram", ChannelInstanceID: "bot", ProvenPrivateRoute: true, Text: "Find the saved lighthouse note."},
		{ChatID: "tgconv:second", UserID: "202", ResolvedUserID: "second", ChannelType: "telegram", ChannelInstanceID: "bot", ProvenPrivateRoute: true, Text: "Find the saved lighthouse note."},
	}
	for i, msg := range accounts {
		bindPrivateTopic(t, store, msg)
		owner := msg.ResolvedUserID
		if err := store.SaveFact(ctx, &domain.Fact{UserID: owner, Content: "lighthouse " + owner + "_FACT"}); err != nil {
			t.Fatal(err)
		}
		if err := store.WriteAccountDirective(ctx, owner, owner+"_DIRECTIVE"); err != nil {
			t.Fatal(err)
		}
		if err := store.SaveInsight(ctx, &domain.Insight{UserID: owner, Content: "Workflow lesson: " + owner + "_LESSON"}); err != nil {
			t.Fatal(err)
		}
		if err := store.UpsertTechFact(ctx, &domain.TechFact{ChatID: msg.ChatID, UserID: owner, Category: "pattern", Key: "residence", Value: owner + "_GUESS"}); err != nil {
			t.Fatal(err)
		}
		// Old model output already contains the other account's text.
		if err := store.SaveMessage(ctx, &domain.ChatMessage{ChatID: msg.ChatID, UserID: owner, Role: domain.RoleAssistant, Content: accounts[1-i].ResolvedUserID + "_OLD_REPLY"}); err != nil {
			t.Fatal(err)
		}
	}
	// A historical owner stamp is insufficient when the source has a
	// proven route to the other account.
	if err := store.SaveFact(ctx, &domain.Fact{
		UserID: accounts[0].ResolvedUserID, ChatID: accounts[1].ChatID,
		Content: "lighthouse second_MISATTRIBUTED_FACT",
	}); err != nil {
		t.Fatal(err)
	}
	// Recreate the first migration against rows written before this boundary.
	raw, openErr := sql.Open("sqlite", path)
	if openErr != nil {
		t.Fatal(openErr)
	}
	t.Cleanup(func() { _ = raw.Close() })
	if _, err := raw.ExecContext(ctx, "DROP TABLE personal_memory_boundary"); err != nil {
		t.Fatal(err)
	}
	if err := store.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveMessage(ctx, &domain.ChatMessage{ChatID: accounts[0].ChatID, UserID: accounts[1].ResolvedUserID, Role: domain.RoleUser, Content: "second_MIXED_HISTORY"}); err != nil {
		t.Fatal(err)
	}

	logCore, logs := observer.New(zap.InfoLevel)
	registry := skill.NewRegistry()
	registry.SetCapabilities([]string{"memory"})
	registry.Register(memoryskill.NewRecall(store))
	var requests []llm.Request
	a := New(&funcProvider{fn: func(_ context.Context, req llm.Request) (llm.Response, error) {
		requests = append(requests, req)
		if len(req.ToolExchanges) == 0 && req.Message == accounts[0].Text {
			return llm.Response{ToolCalls: []llm.ToolCall{{ID: "recall", Name: "recall", Input: json.RawMessage(`{"query":"lighthouse"}`)}}}, nil
		}
		return llm.Response{Content: "Safe reply"}, nil
	}}, store, registry, "test system", "UTC", 200000, zap.New(logCore))
	t.Cleanup(a.Shutdown)

	for i, msg := range accounts {
		requests = nil
		if _, err := a.HandleMessage(ctx, msg); err != nil {
			t.Fatal(err)
		}
		if len(requests) != 2 || len(requests[1].ToolExchanges) != 1 {
			t.Fatalf("expected model call and recall synthesis, got %d calls", len(requests))
		}
		owner, other := msg.ResolvedUserID, accounts[1-i].ResolvedUserID
		for _, req := range requests {
			wire := fmt.Sprint(req.StaticSystemPrompt, req.SystemPrompt, req.History, req.Message, req.ToolExchanges)
			if !strings.Contains(wire, owner+"_FACT") || !strings.Contains(wire, owner+"_DIRECTIVE") {
				t.Fatalf("request for %s lost authorized memory", owner)
			}
			for _, secret := range []string{other + "_FACT", other + "_DIRECTIVE", "_OLD_REPLY", "_MIXED_HISTORY", "_MISATTRIBUTED_FACT", "_LESSON", "_GUESS"} {
				if strings.Contains(wire, secret) {
					t.Fatalf("unexpected %q in provider request for %s", secret, owner)
				}
			}
		}
		if !strings.Contains(fmt.Sprint(requests[1].ToolExchanges), owner+"_FACT") {
			t.Fatalf("recall did not return the owner's fact: %+v", requests[1].ToolExchanges[0].Results)
		}
	}
	if strings.Contains(fmt.Sprint(logs.All()), "lighthouse") {
		t.Fatal("recall result entered application logs")
	}

	requests = nil
	profile := accounts[0]
	profile.Text = "Расскажи что знаешь обо мне"
	reply, err := a.HandleMessage(ctx, profile)
	if err != nil || len(requests) != 0 || !strings.Contains(reply, "Пока нет") {
		t.Fatalf("profile response used model: %q, %v, %d calls", reply, err, len(requests))
	}

	unbound := accounts[0]
	unbound.UserID = accounts[1].UserID
	unbound.Text = "new unrelated question"
	if _, err := a.HandleMessage(ctx, unbound); err != nil {
		t.Fatal(err)
	}
	if len(requests) != 1 || strings.Contains(fmt.Sprint(requests[0]), "_FACT") || strings.Contains(fmt.Sprint(requests[0]), "_DIRECTIVE") {
		t.Fatal("mismatched sender got personal memory")
	}
}

func TestProfileResponseAndOldGroundingNeverReplayAfterCorrection(t *testing.T) {
	ctx := context.Background()
	db := newSynthTestStore(t)
	first := channel.IncomingMessage{ChatID: "tgconv:first-topic", UserID: "101", ResolvedUserID: "alpha",
		ChannelType: "telegram", ChannelInstanceID: "bot", ProvenPrivateRoute: true, ProfileTextEligible: true}
	second := first
	second.ChatID = "tgconv:second-topic"
	bindPrivateTopic(t, db, first)
	bindPrivateTopic(t, db, second)
	var requests []llm.Request
	a := New(&funcProvider{fn: func(_ context.Context, req llm.Request) (llm.Response, error) {
		requests = append(requests, req)
		return llm.Response{Content: "PRE_CORRECTION_ASSISTANT_CANARY"}, nil
	}}, db, skill.NewRegistry(), "system fixture", "UTC", 200000, zap.NewNop())
	t.Cleanup(a.Shutdown)

	first.Text = "Я живу в Берлине"
	if _, err := a.HandleMessage(ctx, first); err != nil {
		t.Fatal(err)
	}
	first.Text = "Расскажи что знаешь обо мне"
	text, err := a.HandleMessage(ctx, first)
	if err != nil || !strings.Contains(text, "Берлине") || len(requests) != 1 {
		t.Fatalf("profile answer was not a deterministic private response: %q, %v", text, err)
	}
	entries, err := db.ProfileEntries(ctx, "alpha")
	if err != nil || len(entries) != 1 {
		t.Fatalf("expected profile entry: %v, %v", entries, err)
	}
	second.Text = "/memory correct " + entries[0].ID + " " + entries[0].Revision + " Прага"
	if reply, err := a.HandleMessage(ctx, second); err != nil || !strings.Contains(reply, "сохранено") || len(requests) != 1 {
		t.Fatalf("cross-topic correction was not deterministic: %q, %v", reply, err)
	}
	first.Text = "Помоги составить план на день"
	if _, err := a.HandleMessage(ctx, first); err != nil {
		t.Fatal(err)
	}
	last := requests[len(requests)-1]
	if !strings.Contains(last.SystemPrompt, "Прага") || strings.Contains(last.SystemPrompt, "Берлине") ||
		strings.Contains(fmt.Sprint(last.History), "PRE_CORRECTION_ASSISTANT_CANARY") ||
		strings.Contains(fmt.Sprint(last.History), "Ты сообщил") || strings.Contains(fmt.Sprint(last.History), "Берлине") {
		t.Fatal("former conclusion reappeared in a new provider request")
	}
}
