package slack

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/channel"
	slackapi "github.com/slack-go/slack"
	"go.uber.org/zap"
)

type immutableBookmark struct{ calls int }

func (b *immutableBookmark) Save(context.Context, string, string, string) (int64, error) {
	b.calls++
	return 1, nil
}

func TestImmutableFormattedReplyKeepsSlackLiteralSafetyWithoutBookmark(t *testing.T) {
	calls := 0
	const text = "**Cluster**: `Ready`\n<@U123> <!channel> <!subteam^S123>\n[docs](https://example.invalid/docs) [user](@U123)"
	transport := presentationTransport(func(req *http.Request) (*http.Response, error) {
		calls++
		if !strings.HasSuffix(req.URL.Path, "/chat.postMessage") {
			t.Fatal("unexpected Slack API method")
		}
		if err := req.ParseForm(); err != nil {
			t.Fatal(err)
		}
		if req.FormValue("text") != text || req.FormValue("thread_ts") != "10.20" {
			t.Fatal("literal text or thread scope was lost")
		}
		var blocks []struct {
			Type string `json:"type"`
			Text struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"text"`
		}
		if json.Unmarshal([]byte(req.FormValue("blocks")), &blocks) != nil || len(blocks) != 1 || blocks[0].Type != "section" || blocks[0].Text.Type != "plain_text" || blocks[0].Text.Text != text {
			t.Fatal("immutable analysis enabled Slack mention markup or bookmark controls")
		}
		if req.FormValue("mrkdwn") != "false" || req.FormValue("parse") != "none" || req.FormValue("unfurl_links") != "false" || req.FormValue("unfurl_media") != "false" {
			t.Fatal("untrusted analysis enabled parsing or URL/media previews")
		}
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"ok":true,"channel":"C1","ts":"11.22"}`))}, nil
	})
	bookmark := &immutableBookmark{}
	c := &Channel{client: slackapi.New("fixture", slackapi.OptionAPIURL("https://slack.test/api/"), slackapi.OptionHTTPClient(&http.Client{Transport: transport})), logger: zap.NewNop(), chatMetaM: make(map[string]*chatMeta), rememberSvc: bookmark, remembers: newRememberState()}
	c.storeChatMeta("slack:C1:U1", &chatMeta{channelID: "C1", userID: "U1", threadTS: "10.20"})
	c.processMessage(context.Background(), func(ctx context.Context, _ channel.IncomingMessage) (string, error) {
		channel.MarkImmutableFormattedResponse(ctx)
		return text, nil
	}, channel.IncomingMessage{ChatID: "slack:C1:U1", ResolvedUserID: "owner"})
	if calls != 1 || bookmark.calls != 0 || len(c.remembers.entries) != 0 {
		t.Fatal("immutable Slack analysis became reusable bookmark content")
	}
}
