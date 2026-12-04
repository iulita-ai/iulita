package telegram

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-telegram/bot/models"
	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
)

type immutableBookmark struct{ calls int }

func (b *immutableBookmark) Save(context.Context, string, string, string) (int64, error) {
	b.calls++
	return 1, nil
}

type immutableTelegramSend struct {
	method, text, mode, markup, reply, thread, ephemeral, previews string
}

func TestImmutableFormattedFinalReplyUsesHTMLWithoutQuoteOrBookmark(t *testing.T) {
	for _, mode := range []string{"formatted", "sensitive", "literal"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			store, err := sqlite.New(":memory:")
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if err = store.RunMigrations(ctx); err != nil {
				t.Fatal(err)
			}
			if err = store.EnsureTelegramTopics(ctx); err != nil {
				t.Fatal(err)
			}
			var polled atomic.Bool
			sends := make(chan immutableTelegramSend, 2)
			client := &http.Client{Transport: presentationTransport(func(req *http.Request) (*http.Response, error) {
				method := req.URL.Path[strings.LastIndex(req.URL.Path, "/")+1:]
				result := "true"
				switch method {
				case "getMe":
					result = `{"id":123,"is_bot":true,"first_name":"fixture","username":"FixtureBot"}`
				case "getUpdates":
					if polled.Swap(true) {
						<-req.Context().Done()
						return nil, req.Context().Err()
					}
					result = `[{"update_id":1,"message":{"message_id":9,"message_thread_id":77,"chat":{"id":42,"type":"private"},"from":{"id":42,"first_name":"owner"},"text":"Check the cluster","quote":{"text":"chosen","position":0},"reply_to_message":{"message_id":8,"message_thread_id":77,"chat":{"id":42,"type":"private"},"text":"chosen"}}}]`
				case "sendMessage", "sendRichMessage":
					if parseErr := req.ParseMultipartForm(1 << 20); parseErr != nil {
						t.Error(parseErr)
					}
					sends <- immutableTelegramSend{method: method, text: req.FormValue("text"), mode: req.FormValue("parse_mode"), markup: req.FormValue("reply_markup"), reply: req.FormValue("reply_parameters"), thread: req.FormValue("message_thread_id"), ephemeral: req.FormValue("ephemeral_message_parameters"), previews: req.FormValue("link_preview_options")}
					result = `{"message_id":1234,"chat":{"id":42,"type":"private"}}`
				}
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"ok":true,"result":` + result + `}`))}, nil
			})}
			logs, observed := observer.New(zap.DebugLevel)
			c, err := New("123:fixture", []int64{42}, nil, 0, client, zap.New(logs))
			if err != nil {
				t.Fatal(err)
			}
			c.SetStore(store)
			c.SetInstanceID("immutable-fixture")
			bookmark := &immutableBookmark{}
			c.SetBookmarkService(bookmark)
			response := "**Узлы кластера**\n\n`Ready`: три узла.\n\n```text\nNAME       STATUS\nfixture-1  Ready\n```"
			if mode == "sensitive" {
				response = "**Private**\npassword=abcdefghijk" // gitleaks:allow -- Synthetic classifier fixture.
			}
			done := make(chan error, 1)
			go func() {
				done <- c.Start(ctx, func(work context.Context, message channel.IncomingMessage) (string, error) {
					if message.Quote == nil || !message.Quote.Verified {
						t.Error("fixture did not exercise a verified quote")
					}
					channel.MarkImmutableFormattedResponse(work)
					if mode == "literal" {
						channel.MarkVerbatimResponse(work)
					}
					return response, nil
				})
			}()
			var sent immutableTelegramSend
			select {
			case sent = <-sends:
			case <-ctx.Done():
				t.Fatalf("final response was not delivered: logs=%+v", observed.AllUntimed())
			}
			cancel()
			if err = <-done; !errors.Is(err, context.Canceled) {
				t.Fatalf("channel shutdown: %v", err)
			}
			if sent.method != "sendMessage" || sent.markup != "" || sent.thread != "77" {
				t.Fatal("immutable response used rich enrichment, controls or the wrong topic")
			}
			var previews models.LinkPreviewOptions
			if json.Unmarshal([]byte(sent.previews), &previews) != nil || previews.IsDisabled == nil || !*previews.IsDisabled {
				t.Fatal("immutable response enabled previews of untrusted URLs")
			}
			var reply models.ReplyParameters
			if err = json.Unmarshal([]byte(sent.reply), &reply); err != nil || reply.MessageID != 9 || reply.Quote != "" || len(reply.QuoteRichTexts) != 0 {
				t.Fatal("final response changed its reply target or copied the quoted source")
			}
			if mode == "literal" {
				if sent.mode != "" || sent.text != response {
					t.Fatal("formatting downgraded a real literal-delivery mark")
				}
			} else if sent.mode != "HTML" || !strings.Contains(sent.text, "<b>") || strings.Contains(sent.text, "**") {
				t.Fatal("immutable response was sent as raw Markdown")
			}
			if mode == "formatted" && (!strings.Contains(sent.text, "<code>Ready</code>") || !strings.Contains(sent.text, "<pre>")) {
				t.Fatal("code and table formatting was lost")
			}
			if mode == "sensitive" {
				var ephemeral models.EphemeralMessageParameters
				if json.Unmarshal([]byte(sent.ephemeral), &ephemeral) != nil || ephemeral.ReceiverUserID != 42 || len(c.sentMsgs.msgs) != 0 {
					t.Fatal("sensitive-first delivery lost owner isolation or populated the response cache")
				}
			} else if sent.ephemeral != "" {
				t.Fatal("ordinary analysis became ephemeral")
			}
			if mode == "formatted" {
				tracked := c.sentMsgs.msgs[42]
				if len(tracked) != 1 || tracked[0].msgID != 1234 || tracked[0].threadID != 77 || tracked[0].text != "" {
					t.Fatal("deletion metadata or no-content-cache policy was lost")
				}
			}
			if len(c.remembers.entries) != 0 || bookmark.calls != 0 {
				t.Fatal("immutable reply became a bookmark or reusable selection")
			}
		})
	}
}

func TestImmutableFormattedDeliveryKeepsDeletionFenceBetweenChunks(t *testing.T) {
	f := newDeletionFixture(t)
	f.mode = "existing"
	ctx, _ := channel.WithResponsePresentation(context.Background())
	channel.MarkImmutableFormattedResponse(ctx)
	f.onSend = func(*http.Request) {
		if err := f.s.PutTelegramTopicState(context.Background(), &domain.TelegramTopicState{ConversationID: f.key, Status: "deleted"}); err != nil {
			t.Error(err)
		}
	}
	f.c.sendResponseContext(ctx, 42, strings.Repeat("**Ready** node\n", 1000), 9, 77)
	if f.sends != 1 {
		t.Fatalf("later formatted chunks escaped the topic deletion fence: sends=%d", f.sends)
	}
	for _, sent := range f.c.sentMsgs.msgs[42] {
		if sent.text != "" {
			t.Fatal("immutable chunk content remained reusable")
		}
	}
}

func TestDeletionOnlyResponseCannotBecomeReactionBookmark(t *testing.T) {
	tracker := newSentTracker()
	tracker.record(42, 123, "")
	if _, ok := tracker.text(42, 123); ok {
		t.Fatal("deletion-only receipt exposed reusable response text")
	}
	if ids := tracker.deletable(42); len(ids) != 1 || ids[0] != 123 {
		t.Fatal("suppressing bookmark content removed deletion tracking")
	}
}
