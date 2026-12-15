package conversations

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestBrowserFullAccessIsBoundToAdmissionAndLiveGrant(t *testing.T) {
	r, _, owner, other, _ := fixture(t)
	chat := create(t, r, owner)
	if _, err := r.SetBrowserFullAccess(ctx, owner, chat.ID, chat.Version, true); !errors.Is(err, ErrInvalid) {
		t.Fatal("mobile changed access", err)
	}
	if raw, err := json.Marshal(chat); err != nil || bytes.Contains(raw, []byte("full_access")) {
		t.Fatal("mobile contract changed", err)
	}
	if err := r.EnableBrowserDrafts(ctx); err != nil {
		t.Fatal(err)
	}
	rt, acquireErr := r.AcquireRuntime(ctx)
	if acquireErr != nil {
		t.Fatal(acquireErr)
	}
	admit := func(c Conversation, expected bool) Fence {
		t.Helper()
		in := input("run")
		_, replay, err := r.Admit(ctx, owner, c.ID, in, func(turn Turn) ([]byte, error) {
			if turn.BrowserFullAccess != expected {
				t.Fatalf("admitted access=%t want %t", turn.BrowserFullAccess, expected)
			}
			return []byte("{}"), nil
		})
		if err != nil || replay {
			t.Fatal("admission", err)
		}
		_, f, err := r.Claim(ctx, rt, owner)
		if err != nil {
			t.Fatal(err)
		}
		return f
	}
	check := func(f Fence, expected bool) {
		t.Helper()
		// CheckFence runs its verifier while holding the SQLite write lock.
		bounded, cancel := context.WithTimeout(ctx, time.Second)
		defer cancel()
		if err := r.CheckFence(WithVerifier(bounded, func(call context.Context) error {
			actual, err := r.BrowserFullAccess(call, f)
			if err != nil || actual != expected {
				t.Fatalf("live access=%t want %t, %v", actual, expected, err)
			}
			return nil
		}), f); err != nil {
			t.Fatal(err)
		}
	}
	set := func(enabled bool) {
		t.Helper()
		previous := chat.Version
		var err error
		chat, err = r.SetBrowserFullAccess(ctx, owner, chat.ID, chat.Version, enabled)
		if err != nil || chat.FullAccess != enabled || chat.Version != previous+1 {
			t.Fatal("set", chat, err)
		}
	}

	if _, err := r.SetBrowserFullAccess(ctx, other, chat.ID, chat.Version, true); !errors.Is(err, ErrNotFound) {
		t.Fatal("foreign owner", err)
	}
	prior := admit(chat, false)
	set(true)
	check(prior, false)
	if err := r.Complete(ctx, prior, "ok", "completed"); err != nil {
		t.Fatal(err)
	}
	live := admit(chat, true)
	check(live, true)
	second := admit(create(t, r, owner), false)
	check(second, false)
	foreign := live
	foreign.OwnerID = other
	if ok, err := r.BrowserFullAccess(ctx, foreign); ok || !errors.Is(err, ErrFenced) {
		t.Fatal("forged fence", err)
	}
	set(false)
	check(live, false)
	set(true)
	check(live, false)
	if err := r.Complete(ctx, live, "ok", "completed"); err != nil {
		t.Fatal(err)
	}
	fresh := admit(chat, true)
	check(fresh, true)
	if _, err := r.Cancel(ctx, owner, chat.ID, fresh.TurnID, fresh.Generation); err != nil {
		t.Fatal(err)
	}
	if ok, err := r.BrowserFullAccess(ctx, fresh); ok || !errors.Is(err, ErrFenced) {
		t.Fatal("cancelled turn", err)
	}
}

func TestBrowserFullAccessPersistenceAndRevocation(t *testing.T) {
	r, path, owner, _, signer := fixture(t)
	if err := r.EnableBrowserDrafts(ctx); err != nil {
		t.Fatal(err)
	}
	chat := create(t, r, owner)
	chat, err := r.SetBrowserFullAccess(ctx, owner, chat.ID, chat.Version, true)
	if err != nil {
		t.Fatal(err)
	}
	if err = r.Close(); err != nil {
		t.Fatal(err)
	}
	r, err = OpenExisting(ctx, path, signer)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if err = r.EnableBrowserDrafts(ctx); err != nil {
		t.Fatal(err)
	}
	chats, _, err := r.BrowserCatalog(ctx, owner, "", false, 10, "")
	if err != nil || len(chats) != 1 || !chats[0].FullAccess {
		t.Fatal("restart", chats, err)
	}
	chat, err = r.ArchiveBrowser(ctx, owner, chat.ID, chat.Version, true)
	if err != nil || chat.FullAccess {
		t.Fatal("archive", chat, err)
	}
	if _, err = r.SetBrowserFullAccess(ctx, owner, chat.ID, chat.Version, true); !errors.Is(err, ErrArchived) {
		t.Fatal("archived activation", err)
	}
	chat, err = r.ArchiveBrowser(ctx, owner, chat.ID, chat.Version, false)
	if err != nil || chat.FullAccess {
		t.Fatal("restore", chat, err)
	}
	chat, err = r.SetBrowserFullAccess(ctx, owner, chat.ID, chat.Version, true)
	if err != nil {
		t.Fatal(err)
	}
	chat, err = r.Clear(ctx, owner, chat.ID, chat.Generation)
	if err != nil || chat.FullAccess {
		t.Fatal("clear", chat, err)
	}
	chat, err = r.SetBrowserFullAccess(ctx, owner, chat.ID, chat.Version, true)
	if err != nil || !chat.FullAccess {
		t.Fatal("fresh generation", chat, err)
	}
	if _, err = r.db.ExecContext(ctx, `UPDATE users SET security_epoch=99 WHERE id=?`, owner); err != nil {
		t.Fatal(err)
	}
	after, err := r.Get(ctx, owner, chat.ID)
	if err != nil || after.FullAccess || after.Version <= chat.Version {
		t.Fatal("account revocation", after, err)
	}
	actor := ApprovalAuthority{PrincipalType: "dashboard-web", OwnerID: owner, FamilyID: uuid.NewString(), OwnerEpoch: 99, AuthTime: time.Now().Add(time.Hour).Unix()}
	if err = r.RevokeBrowserSession(ctx, owner, actor.FamilyID); err != nil {
		t.Fatal(err)
	}
	if _, _, err = r.UpdateBrowserFullAccess(ctx, actor, chat.ID, after.Version, true, uuid.NewString(), []byte("enable")); !errors.Is(err, ErrFenced) {
		t.Fatal("revoked session changed access", err)
	}
}
