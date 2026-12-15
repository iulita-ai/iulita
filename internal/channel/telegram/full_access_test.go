package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

type accessFixture struct {
	on                              bool
	version                         int64
	reads, writes, sends, documents int
	text, keyboard                  string
}

func (f *accessFixture) TelegramFullAccess(_ context.Context, owner, external string) (enabled bool, revision int64, err error) {
	f.reads++
	if owner != "canonical-owner" || external != "42" {
		return false, 0, errors.New("owner mismatch")
	}
	return f.on, f.version, nil
}

func (f *accessFixture) SetTelegramFullAccess(_ context.Context, owner, external string, revision int64, enabled bool) error {
	if owner != "canonical-owner" || external != "42" || revision != f.version {
		return errors.New("invalid or stale")
	}
	f.writes++
	f.on, f.version = enabled, f.version+1
	return nil
}

func fullAccessFixture(t *testing.T) (*Channel, *accessFixture) {
	t.Helper()
	c, _, _ := memoryCommandFixture(t)
	f := &accessFixture{}
	c.SetFullAccessStore(f)
	b, err := bot.New("123:fixture", bot.WithSkipGetMe(), bot.WithHTTPClient(time.Second, &http.Client{Transport: presentationTransport(func(r *http.Request) (*http.Response, error) {
		if parseErr := r.ParseMultipartForm(1 << 20); parseErr != nil {
			t.Error(parseErr)
		}
		body := `{"ok":true,"result":{"message_id":19}}`
		switch {
		case strings.HasSuffix(r.URL.Path, "/sendMessage"):
			f.sends++
			if r.FormValue("protect_content") != "true" || r.FormValue("chat_id") != "42" {
				t.Error("not a private full access message")
			}
			f.text, f.keyboard = r.FormValue("text"), r.FormValue("reply_markup")
		case strings.HasSuffix(r.URL.Path, "/editMessageText"):
			if strings.Contains(r.FormValue("reply_markup"), "callback_data") {
				t.Error("button not removed")
			}
			f.text = r.FormValue("text")
		case strings.HasSuffix(r.URL.Path, "/answerCallbackQuery"):
			body = `{"ok":true,"result":true}`
		case strings.HasSuffix(r.URL.Path, "/sendDocument"):
			if r.FormValue("protect_content") != "true" || r.FormValue("chat_id") != "42" || r.FormValue("message_thread_id") != "77" {
				t.Error("wrong private result target")
			}
			f.documents++
		default:
			t.Error("unexpected Telegram request")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})}))
	if err != nil {
		t.Fatal(err)
	}
	c.bot = b
	return c, f
}

func accessMessage(t *testing.T, c *Channel, thread int) (*models.Message, channel.IncomingMessage, channel.TelegramTarget) {
	t.Helper()
	m, msg := memoryCommandMessage(t, c, thread)
	m.Text, msg.ChannelType, msg.ChannelInstanceID = "/fullaccess", "telegram", c.instanceID
	target, err := c.resolveTarget(context.Background(), msg.ChatID)
	if err != nil {
		t.Fatal(err)
	}
	return m, msg, target
}

func (f *accessFixture) callback(t *testing.T, thread int) *models.CallbackQuery {
	t.Helper()
	var keyboard models.InlineKeyboardMarkup
	if json.Unmarshal([]byte(f.keyboard), &keyboard) != nil || len(keyboard.InlineKeyboard) != 1 || len(keyboard.InlineKeyboard[0]) != 1 {
		t.Fatal("expected one explicit action")
	}
	data := keyboard.InlineKeyboard[0][0].CallbackData
	if !strings.HasPrefix(data, accessPrefix) || len(data) > 64 {
		t.Fatal("invalid callback handle")
	}
	return &models.CallbackQuery{ID: "click", Data: data, From: models.User{ID: 42},
		Message: models.MaybeInaccessibleMessage{Message: &models.Message{ID: 19, From: &models.User{ID: 7, IsBot: true}, Chat: models.Chat{ID: 42, Type: models.ChatTypePrivate}, MessageThreadID: thread}}}
}

func TestFullAccessRequiresFreshBoundButtonAndAppliesAcrossTopics(t *testing.T) {
	c, f := fullAccessFixture(t)
	ctx := context.Background()
	m, msg, target := accessMessage(t, c, 77)
	msg.Locale = "ru"
	m.Text = "/fullaccess@FixtureBot on"
	if !isFullAccessCommand(m.Text) || isFullAccessCommand("tell me about /fullaccess") {
		t.Fatal("incorrect command boundary")
	}
	c.handleFullAccessCommand(ctx, m, msg, target)
	q := f.callback(t, 77)
	if f.on || f.writes != 1 || f.version != 1 || !strings.Contains(f.text, "SSH") || !strings.Contains(f.text, "MCP") || !strings.Contains(f.keyboard, "Включить полный доступ") {
		t.Fatal("missing explicit informed consent")
	}
	c.handleFullAccessCallback(ctx, f.callback(t, 78))
	wrong := f.callback(t, 77)
	wrong.From.ID = 9
	c.handleFullAccessCallback(ctx, wrong)
	wrong = f.callback(t, 77)
	wrong.Message.Message.ID++
	c.handleFullAccessCallback(ctx, wrong)
	if f.writes != 1 {
		t.Fatal("wrong actor, thread or message approved")
	}
	c.handleFullAccessCallback(ctx, q)
	c.handleFullAccessCallback(ctx, q)
	if !f.on || f.writes != 2 || !strings.Contains(f.text, "/fullaccess off") {
		t.Fatal("button failed or replayed")
	}
	m, msg, target = accessMessage(t, c, 0)
	if c.fullAccessRevision(ctx, m, msg, target) != 2 {
		t.Fatal("setting unavailable in root chat")
	}
	c.handleFullAccessCommand(ctx, m, msg, target)
	if !strings.Contains(f.keyboard, "Disable full access") {
		t.Fatal("missing immediate disable")
	}
	c.handleFullAccessCallback(ctx, f.callback(t, 0))
	if f.on || c.fullAccessRevision(ctx, m, msg, target) != 0 {
		t.Fatal("setting not disabled")
	}
	c.handleFullAccessCommand(ctx, m, msg, target)
	earlier := f.callback(t, 0)
	c.handleFullAccessCommand(ctx, m, msg, target)
	c.handleFullAccessCallback(ctx, earlier)
	if f.on {
		t.Fatal("older prompt enabled access")
	}
	expired := c.fullAccess.pending[42]
	expired.expires = time.Now().Add(-time.Minute)
	c.fullAccess.pending[42] = expired
	c.handleFullAccessCallback(ctx, f.callback(t, 0))
	if f.on {
		t.Fatal("expired prompt enabled access")
	}
	c.handleFullAccessCommand(ctx, m, msg, target)
	f.version++ // Preference changed in another instance.
	c.handleFullAccessCallback(ctx, f.callback(t, 0))
	if f.on || !strings.Contains(f.text, "Could not verify") {
		t.Fatal("stale setting acknowledged as enabled")
	}
	c.handleFullAccessCommand(ctx, m, msg, target)
	pending := f.callback(t, 0)
	m.Text = "/fullaccess off"
	c.handleFullAccessCommand(ctx, m, msg, target)
	c.handleFullAccessCallback(ctx, pending)
	if f.on || f.writes != 4 {
		t.Fatal("explicit off failed to invalidate pending button")
	}
}

func TestFullAccessRejectsUntrustedMessagesAndMixedDebounce(t *testing.T) {
	c, f := fullAccessFixture(t)
	ctx := context.Background()
	f.on, f.version = true, 10
	for _, scenario := range []string{"group", "wrong actor", "forward", "business", "via bot", "unresolved", "wrong topic", "unproven", "foreign instance"} {
		m, msg, target := accessMessage(t, c, 77)
		switch scenario {
		case "group":
			m.Chat.Type = models.ChatTypeGroup
		case "wrong actor":
			m.From.ID++
		case "forward":
			m.ForwardOrigin = &models.MessageOrigin{}
		case "business":
			m.BusinessConnectionID = "account"
		case "via bot":
			m.ViaBot = &models.User{ID: 9}
		case "unresolved":
			msg.ResolvedUserID = ""
		case "wrong topic":
			m.MessageThreadID++
		case "unproven":
			msg.ProvenPrivateRoute = false
		case "foreign instance":
			msg.ChannelInstanceID = "other"
		}
		c.handleFullAccessCommand(ctx, m, msg, target)
		if c.fullAccessRevision(ctx, m, msg, target) != 0 || f.reads != 0 || f.sends != 0 {
			t.Fatal("accepted " + scenario)
		}
	}
	_, msg, _ := accessMessage(t, c, 77)
	msg.TelegramFullAccessRevision = 10
	other := msg
	if mergeMessages([]channel.IncomingMessage{msg, other}).TelegramFullAccessRevision != 10 {
		t.Fatal("lost access across identical messages")
	}
	other.TelegramFullAccessRevision = 11
	if mergeMessages([]channel.IncomingMessage{msg, other}).TelegramFullAccessRevision != 0 {
		t.Fatal("burst crossed grant revisions")
	}
}

func TestFullAccessApprovesExactAgentOperationsAndKeepsPrivateDelivery(t *testing.T) {
	c, f := fullAccessFixture(t)
	_, msg, _ := accessMessage(t, c, 77)
	actor := interact.Actor{UserID: msg.ResolvedUserID, Channel: "telegram", ChannelInstance: c.instanceID, ExternalID: msg.UserID}
	ctx := interact.WithTurnActor(context.Background(), actor)
	ctx = interact.WithFullAccess(ctx, func(_ context.Context, owner string) bool { return owner == actor.UserID })
	tc := c.ConfirmerForActor(ctx, msg.ChatID, actor)
	action := interact.Confirmation{Nonce: "ssh-1", OperationID: "ssh-1", Reason: interact.ConfirmSSHCommand, Fingerprint: "plan", IssuedAt: time.Now(), ExpiresAt: time.Now().Add(time.Minute)}
	expected := interact.Actor{UserID: actor.UserID}
	for _, scenario := range []string{"expired", "no fingerprint", "wrong instance", "switched actor"} {
		in, expect, call := action, expected, ctx
		switch scenario {
		case "expired":
			in.ExpiresAt = time.Now().Add(-time.Second)
		case "no fingerprint":
			in.Fingerprint = ""
		case "wrong instance":
			expect.ChannelInstance = "other"
		case "switched actor":
			call = interact.WithTurnActor(ctx, interact.Actor{UserID: "other", ExternalID: "42"})
		}
		if d, err := tc.Confirm(call, in, expect); !errors.Is(err, interact.ErrConfirmRejected) || d.Approved {
			t.Fatal("invalid operation accepted: " + scenario)
		}
	}
	if d, err := tc.Confirm(ctx, action, expected); err != nil || !d.Approved || d.Actor != actor || d.Standing != "" {
		t.Fatalf("SSH approval failed: %+v %v", d, err)
	}
	if d, err := tc.Confirm(ctx, action, expected); err == nil || d.Approved {
		t.Fatal("nonce replayed")
	}
	delivery, ok := tc.(interact.PrivateResultDeliverer)
	if !ok || delivery.DeliverPrivateResult(ctx, expected, action.OperationID, "private") != nil || delivery.DeliverPrivateResult(ctx, expected, action.OperationID, "again") == nil || f.documents != 1 {
		t.Fatal("private delivery did not remain one-shot")
	}
	for _, reason := range []string{interact.ConfirmMutation, interact.ConfirmMCP, interact.ConfirmDiagnosticPlan, interact.ConfirmLargeDownload} {
		action.Nonce, action.OperationID, action.Reason, action.MaxBytes = reason, reason, reason, 512
		if d, err := tc.Confirm(ctx, action, expected); err != nil || !d.Approved || d.Standing != "" || d.MaxBytes != 512 {
			t.Fatal("unexpected automatic decision for " + reason)
		}
	}
	if f.sends != 0 {
		t.Fatal("asked for interactive approval")
	}
}
