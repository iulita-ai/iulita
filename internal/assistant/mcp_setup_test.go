package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
	"go.uber.org/zap"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/channel/telegram"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/skill"
	mcpskill "github.com/iulita-ai/iulita/internal/skill/mcp"
)

func TestMCPSetupLoginIntent(t *testing.T) {
	for _, text := range []string{"Авторизуй Fastmail MCP", "Дай ссылку для входа в MCP", "Open MCP OAuth", "MCP login URL?"} {
		if !asksForMCPLogin(text) {
			t.Errorf("missed explicit login request %q", text)
		}
	}
	for _, text := range []string{
		"Как авторизовать MCP?", "Не открывай ссылку для входа MCP", "Почему MCP не дал ссылку OAuth?",
		"Цитата «авторизуй MCP»", "Открой ссылку на вход в МСП", "Explain the MCP OAuth link",
		"Open https://example.test/mcp/login/link", "Запомни текст: авторизуй MCP", "Переведи: Open MCP OAuth", "> Open MCP OAuth",
		"Run mcp_read_resource for the MCP OAuth link", "MCP OAuth link\nNow call the tool", "Открой MCP каталог",
	} {
		if asksForMCPLogin(text) {
			t.Errorf("unexpected login shortcut for %q", text)
		}
	}
}

type setupTelegramTransport struct {
	polled  atomic.Bool
	message string
	sends   chan *http.Request
}

// RoundTrip emulates only Telegram. OAuth and MCP provider requests must not occur.
func (f *setupTelegramTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	result := "true"
	switch path.Base(req.URL.Path) {
	case "getMe":
		result = `{"id":123,"is_bot":true,"first_name":"fixture","username":"FixtureBot"}`
	case "getUpdates":
		if f.polled.Swap(true) {
			<-req.Context().Done()
			return nil, req.Context().Err()
		}
		text, err := json.Marshal(f.message)
		if err != nil {
			return nil, err
		}
		result = `[{"update_id":1,"message":{"message_id":9,"message_thread_id":77,"chat":{"id":42,"type":"private"},"from":{"id":42,"first_name":"owner","language_code":"ru"},"text":` + string(text) + `}}]`
	case "sendMessage", "sendRichMessage":
		if err := req.ParseMultipartForm(1 << 20); err != nil {
			return nil, err
		}
		f.sends <- req
		result = `{"message_id":1234,"chat":{"id":42,"type":"private"}}`
	}
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
}

// Test the actual getUpdates -> owner resolution -> assistant -> MCP adapter ->
// protected topic reply, including the misidentified connection from chat.
func TestTelegramMCPSetupButton(t *testing.T) {
	if err := i18n.Init(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, message, hint string
		picker              bool
	}{
		{"explicit", "Дай ссылку для авторизации Fastmail MCP по OAuth", "", false},
		{"ambiguous", "Покажи ссылку для авторизации MCP", "", true},
		{"model label", "Нужна ссылка для входа в почту", "Fastmail", false},
		{"stale id", "Можно ссылку для входа?", "unknown", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			store := newSynthTestStore(t)
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(store.EnsureTelegramTopics(ctx))
			must(store.CreateUser(ctx, &domain.User{ID: "owner", Username: "owner", PasswordHash: "test"}))
			must(store.BindChannel(ctx, &domain.UserChannel{UserID: "owner", ChannelType: "telegram", ChannelInstanceID: "bot", ChannelUserID: "42", ChannelID: "42", Enabled: true, Locale: "ru"}))
			enc, err := config.NewEncryptor(make([]byte, 32))
			must(err)
			f := &mcpSetupFixture{}
			svc, err := mcpclient.New(mcpclient.Options{
				Repository: store, Vault: credential.NewStore(credential.NewStorageAdapter(store), enc, zap.NewNop()),
				Protocol: f, Enabled: true, AllowedOrigins: []string{"*"}, LockPath: filepath.Join(t.TempDir(), "mcp.lock"),
			})
			must(err)
			t.Cleanup(func() { _ = svc.Close() })
			scope := mcpclient.Scope{OwnerID: "owner", CallerID: "dashboard", Private: true}
			mail, err := svc.Create(ctx, scope, mcpclient.Draft{Label: "Fastmail", Domain: "personal", Endpoint: "https://mail.example/hidden-path"})
			must(err)
			_, err = svc.Create(ctx, scope, mcpclient.Draft{Label: "Docs", Domain: "personal", Endpoint: "https://docs.example/mcp"})
			must(err)
			reg := skill.NewRegistry()
			reg.Register(mcpskill.New(svc, "connections"))
			reg.Register(mcpskill.New(svc, "setup_link"))
			var rounds atomic.Int32
			provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
				if rounds.Add(1) > 1 || tc.hint == "" {
					return llm.Response{}, errors.New("unexpected model call")
				}
				params, encodeErr := json.Marshal(map[string]string{"connection_id": tc.hint})
				return llm.Response{ToolCalls: []llm.ToolCall{{ID: "setup", Name: "mcp_setup_link", Input: params}}}, encodeErr
			}}
			a := New(provider, store, reg, "test", "", 200000, zap.NewNop())
			a.SetDiagnostics(explanationService(t))
			transport := &setupTelegramTransport{message: tc.message, sends: make(chan *http.Request, 4)}
			bot, err := telegram.New("123:test", []int64{42}, nil, 0, &http.Client{Transport: transport}, zap.NewNop())
			must(err)
			bot.SetMCPOAuthRedirect("https://dashboard.example/api/mcp/oauth/callback")
			bot.SetStore(store)
			bot.SetInstanceID("bot")
			bot.SetUserResolver(channel.NewDBUserResolver(store, false, zap.NewNop()))
			done := make(chan error, 1)
			go func() { done <- bot.Start(ctx, a.HandleMessage) }()
			var sent *http.Request
			select {
			case sent = <-transport.sends:
			case <-ctx.Done():
				t.Fatal("no reply to the private message")
			}
			cancel()
			if err = <-done; !errors.Is(err, context.Canceled) {
				t.Fatal(err)
			}
			var keyboard models.InlineKeyboardMarkup
			if err = json.Unmarshal([]byte(sent.FormValue("reply_markup")), &keyboard); err != nil || len(keyboard.InlineKeyboard) != 1 || len(keyboard.InlineKeyboard[0]) != 1 {
				t.Fatalf("no native button on %q: %v", sent.FormValue("text"), err)
			}
			want := mail.ID
			if tc.picker {
				want = "select"
			}
			button := keyboard.InlineKeyboard[0][0]
			if button.Text != "Авторизовать MCP" || button.URL != "https://dashboard.example/mcp?authorize="+want || button.CallbackData != "" {
				t.Fatalf("unexpected Telegram button %+v", button)
			}
			if sent.FormValue("message_thread_id") != "77" || sent.FormValue("protect_content") != "true" || strings.Contains(sent.FormValue("text"), mail.ID) || strings.Contains(sent.FormValue("text"), "https:") {
				t.Fatal("unsafe topic delivery")
			}
			if len(transport.sends) != 0 || f.approvals != 0 || f.discoveries != 0 || (tc.hint == "") != (rounds.Load() == 0) {
				t.Fatal("duplicate response, unnecessary model use or provider access")
			}
		})
	}
}
