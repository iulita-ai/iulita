package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mobile/browseroauth"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/mobile/securetoken"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

func TestAccountMemoryIsolationAtProviderBoundary(t *testing.T) {
	for _, browser := range []bool{false, true} {
		t.Run(fmt.Sprintf("browser=%t", browser), func(t *testing.T) {
			ctx := context.Background()
			path := filepath.Join(t.TempDir(), "mobile.sqlite")
			db, openErr := sqlite.New(path)
			if openErr != nil {
				t.Fatal(openErr)
			}
			t.Cleanup(func() { _ = db.Close() })
			if err := db.RunMigrations(ctx); err != nil {
				t.Fatal(err)
			}
			signer, setupErr := securetoken.New(make([]byte, 32))
			if setupErr != nil {
				t.Fatal(setupErr)
			}
			repo, setupErr := conversations.OpenExisting(ctx, path, signer)
			if setupErr != nil {
				t.Fatal(setupErr)
			}
			t.Cleanup(func() { _ = repo.Close() })
			if browser {
				if err := repo.EnableBrowserDrafts(ctx); err != nil {
					t.Fatal(err)
				}
			}

			type fixture struct {
				id, name string
				chat     conversations.Conversation
			}
			users := []fixture{{id: uuid.NewString(), name: "ALPHA"}, {id: uuid.NewString(), name: "BRAVO"}}
			for i := range users {
				u := &users[i]
				if err := db.CreateUser(ctx, &domain.User{ID: u.id, Username: u.name, PasswordHash: "fixture"}); err != nil {
					t.Fatal(err)
				}
				chat, createErr := repo.Create(ctx, u.id, u.name, conversations.Settings{ProfileID: "default", MemoryMode: "account"})
				if createErr != nil {
					t.Fatal(createErr)
				}
				u.chat = chat
				if err := db.SaveFact(ctx, &domain.Fact{UserID: u.id, Content: "lighthouse " + u.name + "_FACT"}); err != nil {
					t.Fatal(err)
				}
				if err := db.WriteAccountDirective(ctx, u.id, u.name+"_DIRECTIVE"); err != nil {
					t.Fatal(err)
				}
				if err := db.SaveInsight(ctx, &domain.Insight{UserID: u.id, Content: "Workflow lesson: " + u.name + "_LESSON"}); err != nil {
					t.Fatal(err)
				}
				if err := db.UpsertTechFact(ctx, &domain.TechFact{ChatID: "old-topic", UserID: u.id, Category: "pattern", Key: u.name, Value: u.name + "_GUESS"}); err != nil {
					t.Fatal(err)
				}
			}

			var requests []llm.Request
			e, setupErr := New(repo, func(context.Context, string, string) (Profile, error) {
				return Profile{Provider: providerFunc(func(_ context.Context, req llm.Request) (llm.Response, error) {
					requests = append(requests, req)
					return llm.Response{Content: "Safe reply"}, nil
				}), Revision: 1, Digest: "test-model"}, nil
			}, "test system", nil)
			if setupErr != nil {
				t.Fatal(setupErr)
			}
			e.Browser = browser
			accounts := browseroauth.PasswordAccounts{Users: db}
			e.AccountMemory = accounts
			kind := "mobile"
			if browser {
				kind = "workspace"
			}
			e.PersonalProfile = accounts.ConfigurePersonalProfile(kind, repo.ReadProfileSource, repo.ProfileHistory)

			a := users[0]
			for _, label := range []string{"old completed", "old queued"} {
				turn, _, err := repo.Admit(ctx, a.id, a.chat.ID, conversations.Input{ClientMessageID: uuid.NewString(), Generation: 1, Text: label}, func(conversations.Turn) ([]byte, error) {
					return []byte(`{"Version":1,"ProfileRevision":1,"ProfileDigest":"test-model","MemoryMode":"account","SavedMemory":"BRAVO_OLD_SNAPSHOT"}`), nil
				})
				if err != nil {
					t.Fatal(err)
				}
				if label == "old completed" {
					rt, err := repo.AcquireRuntime(ctx)
					if err != nil {
						t.Fatal(err)
					}
					_, fence, err := repo.Claim(ctx, rt, a.id)
					if err != nil {
						t.Fatal(err)
					}
					if err := repo.Complete(ctx, fence, "BRAVO_OLD_REPLY", "completed"); err != nil {
						t.Fatal(err)
					}
					repo.ReleaseRuntime(ctx, rt)
				} else {
					runOne(t, e, a.id)
					got, err := repo.GetTurn(ctx, a.id, a.chat.ID, turn.ID)
					if err != nil || len(requests) != 0 || got.State != "failed" {
						t.Fatalf("queued legacy snapshot reached model: %s, %v, %d calls", got.State, err, len(requests))
					}
				}
			}

			for i, u := range users {
				accepted(t, e, u.id, u.chat.ID, "Find the saved lighthouse note")
				runOne(t, e, u.id)
				if len(requests) != i+1 {
					t.Fatalf("expected one successful dispatch for %s", u.name)
				}
				req := requests[i]
				wire := fmt.Sprint(req.StaticSystemPrompt, req.SystemPrompt, req.Message, req.History, req.ToolExchanges)
				if !strings.Contains(wire, u.name+"_FACT") || !strings.Contains(wire, u.name+"_DIRECTIVE") {
					t.Fatalf("authorized memory missing for %s", u.name)
				}
				for _, bad := range []string{users[1-i].name + "_FACT", users[1-i].name + "_DIRECTIVE", "_LESSON", "_GUESS", "_OLD_REPLY", "_OLD_SNAPSHOT"} {
					if strings.Contains(wire, bad) {
						t.Fatalf("%s entered request for %s", bad, u.name)
					}
				}
			}

			queued := accepted(t, e, a.id, a.chat.ID, "queued in account mode")
			if _, err := repo.Update(ctx, a.id, a.chat.ID, a.chat.Version, nil, &conversations.Settings{
				ProfileID: "default", MemoryMode: "isolated",
			}); err != nil {
				t.Fatal(err)
			}
			runOne(t, e, a.id)
			got, lookupErr := repo.GetTurn(ctx, a.id, a.chat.ID, queued.ID)
			if lookupErr != nil || len(requests) != 2 || got.State != "cancelled" {
				t.Fatalf("queued account turn escaped mode change: %s %v (%d calls)", got.State, lookupErr, len(requests))
			}
			accepted(t, e, a.id, a.chat.ID, "isolated continuation")
			runOne(t, e, a.id)
			if len(requests) != 3 || len(requests[2].History) != 0 || strings.Contains(requests[2].SystemPrompt, "_FACT") {
				t.Fatal("account memory or account-mode history reached an isolated turn")
			}

			b := users[1]
			accepted(t, e, b.id, b.chat.ID, "I live in Warsaw")
			runOne(t, e, b.id)
			if entries, err := db.ProfileEntries(ctx, b.id); err != nil || len(entries) != 0 {
				t.Fatalf("unconsented native text entered the profile: %+v %v", entries, err)
			}
			accepted(t, e, b.id, b.chat.ID, "/memory history 30")
			runOne(t, e, b.id)
			if err := db.ProfileMaintenance(ctx); err != nil {
				t.Fatal(err)
			}
			entries, err := db.ProfileEntries(ctx, b.id)
			if err != nil || len(entries) != 1 || entries[0].Value != "Warsaw" {
				t.Fatalf("explicit range did not recover the owned native source: %+v %v", entries, err)
			}
			if entries, err := db.ProfileEntries(ctx, a.id); err != nil || len(entries) != 0 {
				t.Fatalf("native profile crossed ownership: %+v %v", entries, err)
			}
			accepted(t, e, b.id, b.chat.ID, "/memory off")
			runOne(t, e, b.id)
			if entries, err := db.ProfileEntries(ctx, b.id); err != nil || len(entries) != 0 {
				t.Fatalf("revoked source still appears in the native profile: %+v %v", entries, err)
			}
		})
	}
}
