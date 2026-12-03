package telegram

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
)

type doctorClearAfterRead struct {
	diagnostics.Repository
	clear func() error
}

func (r *doctorClearAfterRead) List(ctx context.Context, scope diagnostics.Scope, query diagnostics.Query) ([]diagnostics.StoredRecord, error) {
	rows, err := r.Repository.List(ctx, scope, query)
	if err == nil && r.clear != nil {
		clearHistory := r.clear
		r.clear = nil
		if e := clearHistory(); e != nil {
			return nil, e
		}
	}
	return rows, err
}

func TestDoctorDoesNotDeliverEvidenceClearedAfterRead(t *testing.T) {
	testDoctorClearRace(t, false)
}

func TestDoctorDoesNotDeliverEvidenceClearedAfterRender(t *testing.T) {
	testDoctorClearRace(t, true)
}

func testDoctorClearRace(t *testing.T, afterRender bool) {
	c, store, texts := memoryCommandFixture(t)
	ctx := context.Background()
	owner := uuid.NewString()
	if err := store.CreateUser(ctx, &domain.User{ID: owner, Username: owner, PasswordHash: "synthetic"}); err != nil {
		t.Fatal(err)
	}
	m := &models.Message{Text: "/doctor", Chat: models.Chat{ID: 42, Type: models.ChatTypePrivate}, From: &models.User{ID: 42}, MessageThreadID: 77}
	conversation := c.routeKey(42, 77)
	if err := c.persistRoute(ctx, conversation, m, owner); err != nil {
		t.Fatal(err)
	}
	cipher, _ := config.NewEncryptor(bytes.Repeat([]byte{7}, 32))
	opts := diagnostics.DefaultOptions()
	opts.Observe, opts.Persist, opts.Explain = true, true, true
	opts.FlushInterval = time.Millisecond
	writer, err := diagnostics.NewService(store.DiagnosticRepository(), cipher, opts)
	if err != nil {
		t.Fatal(err)
	}
	writer.Start(ctx)
	defer writer.Close(ctx)
	bound, err := writer.BindScope(ctx, diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: conversation, Domain: diagnostics.DomainPersonal, Private: true})
	if err != nil {
		t.Fatal(err)
	}
	bound, o := diagnostics.Begin(bound, diagnostics.FamilySSH, "invoke")
	r := diagnostics.Result{Outcome: diagnostics.OutcomeFailed, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationUnverified, Cause: &diagnostics.Cause{Category: diagnostics.CategoryAuthentication, Code: "authentication_rejected"}}
	diagnostics.End(bound, o, r)
	scope, _ := diagnostics.ScopeFrom(bound)
	deadline := time.Now().Add(time.Second)
	for {
		record, e := writer.Read(ctx, scope, o.AttemptID)
		if e == nil && record.Result.Cause != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("journal did not flush")
		}
		time.Sleep(time.Millisecond)
	}
	wrapped := &doctorClearAfterRead{Repository: store.DiagnosticRepository()}
	if !afterRender {
		wrapped.clear = func() error { return store.ClearHistory(ctx, conversation) }
	}
	reader, err := diagnostics.NewService(wrapped, cipher, opts)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close(ctx)
	c.RegisterDoctorCommand(reader)
	if afterRender {
		original := c.commands["/doctor"]
		c.commands["/doctor"] = func(ctx context.Context, key string) string {
			text := original(ctx, key)
			if !strings.Contains(text, "authentication") {
				t.Fatal("render stage not exercised", text)
			}
			if e := store.ClearHistory(ctx, key); e != nil {
				t.Fatal(e)
			}
			return text
		}
	}
	msg := channel.IncomingMessage{ChatID: conversation, UserID: "42", ResolvedUserID: owner, ProvenPrivateRoute: true, LanguageCode: "en"}
	if !c.handleRegisteredCommand(ctx, m, msg) {
		t.Fatal("doctor not handled")
	}
	if wrapped.clear != nil {
		t.Fatal("read-clear race was not exercised")
	}
	if len(*texts) != 0 {
		t.Fatal("diagnostic evidence released after clear", *texts)
	}
}

func TestDoctorPrivateRouteAndTopicGuards(t *testing.T) {
	for _, scenario := range []string{"private", "missing owner", "group", "wrong actor", "wrong topic", "foreign instance", "unproven"} {
		t.Run(scenario, func(t *testing.T) {
			c, _, texts := memoryCommandFixture(t)
			c.RegisterDoctorCommand(nil)
			m, msg := memoryCommandMessage(t, c, 77)
			m.Text = "/doctor"
			switch scenario {
			case "missing owner":
				msg.ResolvedUserID = ""
			case "group":
				m.Chat.Type = models.ChatTypeGroup
			case "wrong actor":
				m.From.ID = 43
			case "wrong topic":
				m.MessageThreadID = 78
			case "foreign instance":
				c.instanceID = "foreign"
			case "unproven":
				msg.ProvenPrivateRoute = false
			}
			if !c.handleRegisteredCommand(context.Background(), m, msg) {
				t.Fatal("doctor not handled")
			}
			if scenario == "private" {
				if len(*texts) != 1 || !strings.Contains((*texts)[0], "disabled") {
					t.Fatal(*texts)
				}
			} else if len(*texts) != 0 {
				t.Fatal("private reply escaped guard")
			}
		})
	}
}
