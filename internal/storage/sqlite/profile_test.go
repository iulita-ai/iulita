package sqlite

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/profile"
	"github.com/iulita-ai/iulita/internal/storage"
)

func profileTestAccount(t *testing.T, s *Store, owner, sender string) {
	t.Helper()
	ctx := context.Background()
	if err := s.CreateUser(ctx, &domain.User{ID: owner, Username: owner, PasswordHash: "fixture"}); err != nil {
		t.Fatal(err)
	}
	if err := s.BindChannel(ctx, &domain.UserChannel{ChannelType: "telegram", ChannelUserID: sender, UserID: owner, Enabled: true}); err != nil {
		t.Fatal(err)
	}
}

func profileTestTopic(t *testing.T, s *Store, owner, chat, sender string, thread int) profile.Scope {
	t.Helper()
	var telegramID int64
	if _, err := fmt.Sscan(sender, &telegramID); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.PutTelegramRoute(ctx, &domain.TelegramConversationRoute{ConversationID: chat, OwnerID: owner, InstanceID: "test", ChatID: telegramID, ThreadID: thread, BotID: 1, Private: true}); err != nil {
		t.Fatal(err)
	}
	return profile.Scope{Owner: owner, Kind: "telegram", Chat: chat, Actor: sender, Instance: "test"}
}

func profileTestSave(t *testing.T, s *Store, scope profile.Scope, at time.Time, text string) *domain.ChatMessage {
	t.Helper()
	m := &domain.ChatMessage{UserID: scope.Owner, ChatID: scope.Chat, CreatedAt: at, Role: domain.RoleUser, Content: text}
	if err := s.SaveMessage(profile.WithEligibleSource(context.Background(), scope), m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestProfileAcrossOwnedTopicsCorrectionAndRevocation(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	now := time.Now().Add(-time.Hour)
	profileTestAccount(t, s, "alpha", "111")
	profileTestAccount(t, s, "bravo", "222")
	one := profileTestTopic(t, s, "alpha", "tgconv:one", "111", 1)
	two := profileTestTopic(t, s, "alpha", "tgconv:two", "111", 2)
	other := profileTestTopic(t, s, "bravo", "tgconv:other", "222", 1)
	profileTestSave(t, s, one, now, "Как добраться от метро до музея")
	profileTestSave(t, s, other, now, "Я живу в Барселоне")
	profileTestSave(t, s, one, now.Add(time.Second), "Как добраться от метро до музея?")
	if entries, err := s.ProfileEntries(ctx, "alpha"); err != nil || len(entries) != 0 {
		t.Fatalf("duplicates or foreign fact entered profile: %+v %v", entries, err)
	}
	witness := profileTestSave(t, s, two, now.Add(2*time.Second), "Как проехать на метро до парка")
	entries, viewErr := s.ProfileEntries(ctx, "alpha")
	if viewErr != nil || len(entries) != 1 || entries[0].ID != "routes" || entries[0].Count != 2 {
		t.Fatalf("expected one cross-topic observation: %+v %v", entries, viewErr)
	}
	route := entries[0]
	proof, proofErr := s.ProfileEvidence(ctx, "alpha", route.ID, route.Revision)
	if proofErr != nil || len(proof) != 2 || proof[0].Source.Chat == proof[1].Source.Chat {
		t.Fatalf("missing distinct topics: %+v %v", proof, proofErr)
	}
	if _, err := s.ProfileEvidence(ctx, "bravo", route.ID, route.Revision); !errors.Is(err, profile.ErrNotFound) {
		t.Fatalf("a foreign revision became visible: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM chat_messages WHERE id=?`, witness.ID); err != nil {
		t.Fatal(err)
	}
	if output, err := s.ProfileEntries(ctx, "alpha"); err != nil || len(output) != 0 {
		t.Fatalf("deleted basis still supported an observation: %+v %v", output, err)
	}

	profileTestSave(t, s, one, now.Add(3*time.Second), "Я живу в Вене")
	profileTestSave(t, s, two, now.Add(4*time.Second), "Я живу в Берлине если меня переведут")
	entries, viewErr = s.ProfileEntries(ctx, "alpha")
	if viewErr != nil || len(entries) != 1 || entries[0].Value != "Вене" {
		t.Fatalf("expected only an explicit fact: %+v %v", entries, viewErr)
	}
	fact := entries[0]
	if err := s.ProfileDecision(ctx, "alpha", fact.ID, fact.Revision, "correct", "Прага"); err != nil {
		t.Fatal(err)
	}
	if err := s.ProfileDecision(ctx, "alpha", fact.ID, fact.Revision, "forget", ""); !errors.Is(err, profile.ErrConflict) {
		t.Fatalf("stale revision succeeded: %v", err)
	}
	entries, viewErr = s.ProfileEntries(ctx, "alpha")
	if viewErr != nil || len(entries) != 1 || entries[0].Value != "Прага" || !entries[0].Manual {
		t.Fatalf("correction missing: %+v %v", entries, viewErr)
	}
	if err := s.ProfileDecision(ctx, "alpha", entries[0].ID, entries[0].Revision, "forget", ""); err != nil {
		t.Fatal(err)
	}
	if err := s.SetProfileScope(ctx, one, true, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := s.ProfileMaintenance(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if output, err := s.ProfileEntries(ctx, "alpha"); err != nil || len(output) != 0 {
		t.Fatalf("backfill resurrected forgotten data: %+v %v", output, err)
	}
}

func TestProfileLegacyJournalAndRecovery(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	profileTestAccount(t, s, "alpha", "111")
	scope := profileTestTopic(t, s, "alpha", "tgconv:one", "111", 1)
	now := time.Now().UTC().Truncate(time.Second)
	expiry := now.Add(90 * 24 * time.Hour)
	for _, item := range []*domain.Insight{
		{UserID: "alpha", ChatID: scope.Chat, Content: "Workflow lesson: safe internal placeholder", Quality: 3, CreatedAt: now, ExpiresAt: &expiry},
		{UserID: "alpha", ChatID: scope.Chat, Content: "unverified profile guess", FactIDs: "999", Quality: 5, CreatedAt: now, ExpiresAt: &expiry},
		{UserID: "alpha", ChatID: scope.Chat, Content: "Workflow lesson: no producer signature", Quality: 4, CreatedAt: now, ExpiresAt: &expiry},
	} {
		if err := s.SaveInsight(ctx, item); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SaveFact(ctx, &domain.Fact{UserID: "alpha", Content: "old saved material", SourceType: "bookmark"}); err != nil {
		t.Fatal(err)
	}
	if err := s.UpsertTechFact(ctx, &domain.TechFact{ChatID: scope.Chat, UserID: "alpha", Category: "pattern", Key: "old", Value: "false home city"}); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM profile_legacy_checkpoints`); err != nil {
		t.Fatal(err)
	}
	if err := s.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := s.ProfileMaintenance(ctx); err != nil {
			t.Fatal(err)
		}
	}
	counts, countErr := s.ProfileMigrationCounts(ctx)
	if countErr != nil || counts["insights/workflow_lesson"] != 1 || counts["insights/quarantined"] != 2 ||
		counts["facts/saved_material"] != 1 || counts["tech_facts/quarantined"] != 1 || counts["active_workflow_lessons"] != 1 {
		t.Fatalf("unexpected migration ledger: %+v %v", counts, countErr)
	}
	profileTestSave(t, s, scope, now, "Я живу в Риме")
	input := profile.Grounding(ctx, s, "alpha")
	if !strings.Contains(input, "Риме") || strings.Contains(input, "placeholder") || strings.Contains(input, "false home") {
		t.Fatalf("legacy content escaped its scope: %q", input)
	}
	copyPath := filepath.Join(t.TempDir(), "restored.sqlite")
	if _, err := s.db.ExecContext(ctx, `VACUUM INTO ?`, copyPath); err != nil {
		t.Fatal(err)
	}
	restored, err := New(copyPath)
	if err != nil {
		t.Fatal(err)
	}
	defer restored.Close()
	if err := restored.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	if err := restored.EnterMemoryRecovery(ctx); err != nil {
		t.Fatal(err)
	}
	if err := restored.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := restored.ProfileEntries(ctx, "alpha"); !errors.Is(err, profile.ErrUnavailable) {
		t.Fatalf("recovered private data reappeared: %v", err)
	}
	if allowed, err := storage.PersonalMemoryOwner(ctx, restored, "alpha"); err != nil || allowed {
		t.Fatalf("P0 read guard did not survive recovery: %t %v", allowed, err)
	}
}

func TestNativeProfileUsesExplicitConsentAndCurrentGeneration(t *testing.T) {
	s := newTestStore(t)
	ctx := context.Background()
	profileTestAccount(t, s, "alpha", "111")
	profileTestAccount(t, s, "bravo", "222")
	verified := make(map[string]string)
	s.RegisterProfileReader("workspace", func(_ context.Context, ref profile.Source) (string, error) {
		return verified[ref.Owner+"/"+ref.Chat+"/"+fmt.Sprint(ref.Generation)+"/"+ref.ID], nil
	}, nil)
	now := time.Now().Add(-time.Hour)
	scope := profile.Scope{Owner: "alpha", Kind: "workspace", Chat: "browser-topic", Actor: "alpha", Generation: 7}
	ref := profile.Source{Owner: scope.Owner, Kind: scope.Kind, Chat: scope.Chat, Actor: scope.Actor, Generation: scope.Generation, Sequence: 1, ID: "first-turn", At: now}
	text := "I live in Warsaw"
	verified["alpha/browser-topic/7/first-turn"] = text
	if err := s.RecordProfileInput(ctx, ref, text); err != nil {
		t.Fatal(err)
	}
	if entries, err := s.ProfileEntries(ctx, "alpha"); err != nil || len(entries) != 0 {
		t.Fatalf("native evidence collected without distinct consent: %+v %v", entries, err)
	}
	if err := s.SetProfileScope(ctx, scope, true, now.Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordProfileInput(ctx, ref, text); err != nil {
		t.Fatal(err)
	}
	if entries, err := s.ProfileEntries(ctx, "alpha"); err != nil || len(entries) != 1 || entries[0].Value != "Warsaw" {
		t.Fatalf("verified consent and generation did not permit evidence: %+v %v", entries, err)
	}
	delete(verified, "alpha/browser-topic/7/first-turn")
	verified["alpha/browser-topic/8/first-turn"] = "I live in Tokyo"
	if entries, err := s.ProfileEntries(ctx, "alpha"); err != nil || len(entries) != 0 {
		t.Fatalf("native generation change exposed an old entry: %+v %v", entries, err)
	}
}
