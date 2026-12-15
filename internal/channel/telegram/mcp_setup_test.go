package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
	"go.uber.org/zap"
)

const (
	setupRedirect = "https://assistant.example/api/mcp/oauth/callback"
	setupID       = "6656de43-13bf-4a2f-9f4f-80b9f4d0eaea"
)

func bindMCPSetupOwner(t *testing.T, c *Channel, locale string) int64 {
	t.Helper()
	binding := &domain.UserChannel{UserID: "canonical-owner", ChannelType: "telegram", ChannelUserID: "42", ChannelID: "42", ChannelInstanceID: c.instanceID, Enabled: true, Locale: locale}
	if err := c.store.BindChannel(t.Context(), binding); err != nil {
		t.Fatal(err)
	}
	return binding.ID
}

func setupCall(ctx context.Context, msg channel.IncomingMessage) context.Context {
	ctx = skill.WithUserID(skill.WithChatID(ctx, msg.ChatID), msg.ResolvedUserID)
	return interact.WithTurnActor(ctx, interact.Actor{
		UserID: msg.ResolvedUserID, ExternalID: msg.UserID, Channel: msg.ChannelType, ChannelInstance: msg.ChannelInstanceID,
	})
}

func TestMCPSetupFinalReply(t *testing.T) {
	for _, tc := range []struct{ lang, thread, id, label, query string }{
		{"ru", "77", setupID, "Авторизовать MCP", setupID},
		{"en", "", "", "Authorize MCP", "select"},
	} {
		t.Run(tc.lang, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			fixture, store, _ := memoryCommandFixture(t)
			bindMCPSetupOwner(t, fixture, tc.lang)
			if err := store.EnsureTelegramTopics(ctx); err != nil {
				t.Fatal(err)
			}
			var polled atomic.Bool
			sends := make(chan url.Values, 3)
			client := &http.Client{Transport: presentationTransport(func(req *http.Request) (*http.Response, error) {
				result := "true"
				switch path.Base(req.URL.Path) {
				case "getMe":
					result = `{"id":123,"is_bot":true,"first_name":"fixture","username":"FixtureBot"}`
				case "getUpdates":
					if polled.Swap(true) {
						<-req.Context().Done()
						return nil, req.Context().Err()
					}
					thread := ""
					if tc.thread != "" {
						thread = `"message_thread_id":` + tc.thread + ","
					}
					result = `[{"update_id":1,"message":{"message_id":9,` + thread + `"chat":{"id":42,"type":"private"},"from":{"id":42,"first_name":"owner","language_code":"` + tc.lang + `"},"text":"MCP OAuth"}}]`
				case "sendMessage", "sendRichMessage":
					if err := req.ParseMultipartForm(1 << 20); err != nil {
						t.Error(err)
					}
					sends <- req.PostForm
					result = `{"message_id":1234,"chat":{"id":42,"type":"private"}}`
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
			})}
			c, err := New("123:fixture", []int64{42}, nil, 0, client, zap.NewNop())
			if err != nil {
				t.Fatal(err)
			}
			c.SetInstanceID(fixture.instanceID)
			c.SetStore(store)
			c.SetUserResolver(channel.NewDBUserResolver(store, false, zap.NewNop()))
			c.SetMCPOAuthRedirect(setupRedirect)
			bookmarks := &immutableBookmark{}
			c.SetBookmarkService(bookmarks)
			const response = "**MCP**"
			done := make(chan error, 1)
			go func() {
				done <- c.Start(ctx, func(work context.Context, msg channel.IncomingMessage) (string, error) {
					sender, ok := interact.MCPSetupSenderFrom(work)
					if !ok || sender(setupCall(work, msg), msg.ResolvedUserID, tc.id) != nil {
						t.Error("could not register a private setup button")
						cancel()
						return "", errMCPSetupUnavailable
					}
					if len(sends) != 0 {
						t.Error("sent before the handler completed")
					}
					channel.MarkVerbatimResponse(work)
					return response, nil
				})
			}()
			var form url.Values
			select {
			case form = <-sends:
			case <-ctx.Done():
				t.Fatalf("no protected reply: %v", ctx.Err())
			}
			cancel()
			if err := <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("channel shutdown: %v", err)
			}
			if len(sends) != 0 || bookmarks.calls != 0 || form.Get("chat_id") != "42" || form.Get("message_thread_id") != tc.thread ||
				form.Get("protect_content") != "true" || form.Get("text") != response || form.Get("parse_mode") != "" ||
				!strings.Contains(form.Get("reply_parameters"), `"message_id":9`) || !strings.Contains(form.Get("link_preview_options"), `"is_disabled":true`) {
				t.Fatalf("expected one literal protected reply to the owner: %v", form)
			}
			var keyboard models.InlineKeyboardMarkup
			if json.Unmarshal([]byte(form.Get("reply_markup")), &keyboard) != nil || len(keyboard.InlineKeyboard) != 1 || len(keyboard.InlineKeyboard[0]) != 1 {
				t.Fatal("expected one native button")
			}
			button := keyboard.InlineKeyboard[0][0]
			if button.Text != tc.label || button.URL != "https://assistant.example/mcp?authorize="+tc.query || button.CallbackData != "" {
				t.Fatalf("unexpected setup button: %+v", button)
			}
		})
	}
}

func TestMCPSetupBindsOneRequestAndRechecksDelivery(t *testing.T) {
	c, store, sent := memoryCommandFixture(t)
	bindingID := bindMCPSetupOwner(t, c, "en")
	c.SetMCPOAuthRedirect(setupRedirect)
	m, msg, target := accessMessage(t, c, 77)
	msg.TelegramDirect = c.directOwnerMessage(m, msg, target)
	ctx, setup := c.withMCPSetup(t.Context(), msg, target)
	sender, ok := interact.MCPSetupSenderFrom(ctx)
	if !ok {
		t.Fatal("missing setup sender")
	}
	call := setupCall(ctx, msg)
	sibling, _ := c.withMCPSetup(t.Context(), msg, target)
	wrongActor := setup.actor
	wrongActor.ChannelInstance = "other"
	expired, cancel := context.WithCancel(call)
	cancel()
	for _, invalid := range []context.Context{
		ctx, expired, setupCall(sibling, msg), interact.WithTurnActor(call, wrongActor),
		skill.WithChatID(call, c.routeKey(42, 78)), skill.WithUserID(call, "other"), skill.WithRemoteCaller(call, "agent"),
	} {
		if sender(invalid, msg.ResolvedUserID, setupID) == nil {
			t.Fatal("accepted another request, actor, caller or topic")
		}
	}
	if sender(call, "other", setupID) == nil || sender(call, msg.ResolvedUserID, "https://example.net") == nil {
		t.Fatal("accepted different owner or arbitrary URL")
	}
	if sender(call, msg.ResolvedUserID, setupID) != nil || sender(call, msg.ResolvedUserID, "") == nil {
		t.Fatal("expected exactly one registration")
	}
	if c.sendMCPSetup(expired, ctx, setup, "MCP", 1) == nil {
		t.Fatal("delivered after shutdown")
	}
	if err := store.PutTelegramTopicState(ctx, &domain.TelegramTopicState{ConversationID: msg.ChatID, Status: "paused"}); err != nil {
		t.Fatal(err)
	}
	if c.sendMCPSetup(t.Context(), ctx, setup, "MCP", 1) == nil {
		t.Fatal("delivered after topic was paused")
	}
	if err := store.PutTelegramTopicState(ctx, &domain.TelegramTopicState{ConversationID: msg.ChatID, Status: "active"}); err != nil {
		t.Fatal(err)
	}
	if err := store.UnbindChannel(ctx, bindingID); err != nil {
		t.Fatal(err)
	}
	if c.sendMCPSetup(t.Context(), ctx, setup, "MCP", 1) == nil || len(*sent) != 0 {
		t.Fatal("delivered after unbinding")
	}
}

func TestMCPSetupOnlyForConfiguredDirectMessages(t *testing.T) {
	c, _, _ := memoryCommandFixture(t)
	m, msg, target := accessMessage(t, c, 77)
	msg.TelegramDirect = c.directOwnerMessage(m, msg, target)
	reject := func(in channel.IncomingMessage) {
		t.Helper()
		ctx, setup := c.withMCPSetup(t.Context(), in, target)
		if _, ok := interact.MCPSetupSenderFrom(ctx); ok || setup != nil {
			t.Fatal("unexpected setup sender")
		}
	}
	reject(msg)
	c.SetMCPOAuthRedirect("https://example.net/")
	reject(msg)
	c.SetMCPOAuthRedirect(setupRedirect)
	for _, change := range []func(*models.Message){
		func(m *models.Message) { m.ForwardOrigin = &models.MessageOrigin{} },
		func(m *models.Message) { m.BusinessConnectionID = "business" },
		func(m *models.Message) { m.Chat.Type = models.ChatTypeGroup },
		func(m *models.Message) { m.ViaBot = &models.User{ID: 8} },
	} {
		untrusted, in := *m, msg
		change(&untrusted)
		in.TelegramDirect = c.directOwnerMessage(&untrusted, in, target)
		reject(in)
		reject(mergeMessages([]channel.IncomingMessage{msg, in}))
	}
}
