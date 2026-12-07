package conversations

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/domain"
)

func TestBrowserHistorySwitchReconcilesOldCopyWithoutRenumberingNewMessages(t *testing.T) {
	r, _, owner, _, _ := fixture(t)
	if err := r.EnableBrowserDrafts(ctx); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(5, 0)
	account := Settings{ProfileID: "default", MemoryMode: "account"}
	chat, err := r.Create(ctx, owner, "Previous workspace copy", account)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.execWriter(ctx, "INSERT INTO web_legacy_imports(owner_id,conversation_id) VALUES(?,?)", owner, chat.ID); err != nil {
		t.Fatal(err)
	}
	oldID := uuid.NewString()
	copiedTurn, newTurn := uuid.NewString(), uuid.NewString()
	for _, row := range []struct {
		turn, id, text string
		seq            int
	}{
		{copiedTurn, oldID, "original", 1},
		{newTurn, uuid.NewString(), "new UI message", 2},
	} {
		if err = r.execWriter(ctx, "INSERT INTO mobile_transcript_turns(id,owner_id,conversation_id,generation,turn_seq) VALUES(?,?,?,1,?)", row.turn, owner, chat.ID, row.seq); err != nil {
			t.Fatal(err)
		}
		if err = r.execWriter(ctx, `INSERT INTO mobile_messages(id,owner_id,conversation_id,generation,turn_id,turn_seq,message_seq,role,text,created_at)
		  VALUES(?,?,?,1,?,?,?,'assistant',?,?)`, row.id, owner, chat.ID, row.turn, row.seq, row.seq, row.text, stamp.UnixMilli()); err != nil {
			t.Fatal(err)
		}
	}
	if err = r.execWriter(ctx, "INSERT INTO web_legacy_messages(owner_id,legacy_id,message_id) VALUES(?,?,?)", owner, 6, oldID); err != nil {
		t.Fatal(err)
	}
	if err = r.execWriter(ctx, "UPDATE mobile_conversations SET next_turn_seq=2,message_seq=2,read_seq=2 WHERE id=?", chat.ID); err != nil {
		t.Fatal(err)
	}
	source := []domain.ChatMessage{
		{ID: 6, ChatID: "web:" + owner, Role: domain.RoleAssistant, Content: "original", CreatedAt: stamp},
		{ID: 8, ChatID: "web:" + owner, UserID: owner, Role: domain.RoleUser, Content: "legacy tail", CreatedAt: stamp},
	}
	switched, err := r.ImportBrowserHistory(ctx, owner, "Main chat", "default", source, 10)
	if err != nil || switched.ID != chat.ID || switched.MessageSeq != 3 || switched.ReadSeq != 3 {
		t.Fatalf("switch failed: %+v %v", switched, err)
	}
	legacy, err := r.BrowserLegacyPage(ctx, owner, 0, 10)
	if err != nil || len(legacy) != 3 || legacy[0].ID != 6 || legacy[1].ID != 8 || legacy[2].ID != 11 || legacy[2].Content != "new UI message" {
		t.Fatalf("stable order and IDs missing: %+v %v", legacy, err)
	}
	if number, err := r.BrowserLegacyMessageID(ctx, owner, oldID); err != nil || number != 6 {
		t.Fatalf("retained message UUID lost: %d %v", number, err)
	}
	if replay, err := r.ImportBrowserHistory(ctx, owner, "Main chat", "default", source, 10); err != nil || replay.ID != chat.ID || replay.MessageSeq != switched.MessageSeq {
		t.Fatal("switch replay changed history", err)
	}
}

func TestBrowserRepositorySelectionRequiresOwnedPublishedAccountChat(t *testing.T) {
	r, _, owner, other, _ := fixture(t)
	if err := r.EnableBrowserDrafts(ctx); err != nil {
		t.Fatal(err)
	}
	binding := strings.Repeat("a", 64)
	draft, err := r.CreateBrowserDraft(ctx, owner, "Coding", Settings{ProfileID: "default", MemoryMode: "account"})
	if err != nil {
		t.Fatal(err)
	}
	isolated := create(t, r, owner)
	for _, id := range []string{draft.ID, isolated.ID} {
		if err = r.SelectBrowserRepository(ctx, owner, id, "alpha", binding); !errors.Is(err, ErrNotFound) {
			t.Fatalf("unpublished or isolated chat was accepted: %v", err)
		}
	}
	chat, err := r.NameBrowserDraft(ctx, owner, draft.ID, draft.Version, "Coding")
	if err != nil {
		t.Fatal(err)
	}
	if err = r.SelectBrowserRepository(ctx, other, chat.ID, "alpha", binding); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign owner selected repo in chat", err)
	}
	for _, id := range []string{"alpha", "beta"} {
		if err = r.SelectBrowserRepository(ctx, owner, chat.ID, id, binding); err != nil {
			t.Fatal(err)
		}
		selected, gotBinding, checkErr := r.BrowserRepositorySelection(ctx, owner, chat.ID)
		if checkErr != nil || selected != id || gotBinding != binding {
			t.Fatalf("selection failed: %s %s %v", selected, gotBinding, checkErr)
		}
	}
	if _, err = r.Archive(ctx, owner, chat.ID, chat.Version, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := r.BrowserRepositorySelection(ctx, owner, chat.ID); !errors.Is(err, ErrNotFound) {
		t.Fatal("archived chat retained repository access", err)
	}
}
