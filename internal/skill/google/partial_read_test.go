package google

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/skill"
	"go.uber.org/zap"
	"golang.org/x/oauth2"
)

func TestGooglePartialRead(t *testing.T) {
	const list = `{"resultSizeEstimate":3,"messages":[{"id":"ok"},{"id":"bad-secret"},{"id":"invalid-secret"}]}`
	const one = `{"id":"ok","payload":{"headers":[{"name":"Subject","value":"readable subject"}]}}`
	const mismatched = `{"id":"other","payload":{"headers":[{"name":"Subject","value":"secret"}]}}`
	const contacts = `{"results":[{"person":{"names":[{"displayName":"Ada"}]}}]}`
	type reply struct {
		status int
		body   string
	}
	outage := reply{503, `{"error":{"code":503,"message":"secret"}}`}
	refusal := reply{403, `{"error":{"code":403,"message":"secret"}}`}
	for _, tt := range []struct {
		name, input string
		responses   []reply
		want        diagnostics.Outcome
		text        string
	}{
		{"unread", `{"action":"unread"}`, []reply{{200, list}, {200, one}, outage, {200, mismatched}}, diagnostics.OutcomePartial, "readable subject"},
		{"summary", `{"action":"summary"}`, []reply{{200, list}, {200, one}, {200, mismatched}, outage}, diagnostics.OutcomePartial, "readable subject"},
		{"summary estimate only", `{"action":"summary"}`, []reply{{200, list}, outage, outage, outage}, diagnostics.OutcomePartial, "~3"},
		{"no message data", `{"action":"unread"}`, []reply{{200, list}, outage, outage, outage}, diagnostics.OutcomeUnknown, ""},
		{"access lost", `{"action":"unread"}`, []reply{{200, list}, {200, one}, refusal}, diagnostics.OutcomeFailed, ""},
		{"contact warmup", `{"action":"search","query":"Ada"}`, []reply{outage, {200, contacts}}, diagnostics.OutcomePartial, "Ada"},
		{"contact search failed", `{"action":"search","query":"Ada"}`, []reply{outage, outage}, diagnostics.OutcomeFailed, ""},
		{"contact search empty", `{"action":"search","query":"Ada"}`, []reply{outage, {200, `{}`}}, diagnostics.OutcomeUnknown, ""},
		{"contact access lost", `{"action":"search","query":"Ada"}`, []reply{refusal}, diagnostics.OutcomeFailed, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			store := &mockTokenStore{accounts: []domain.GoogleAccount{{ID: 1, UserID: "owner", IsDefault: true, EncryptedAccessToken: "owned", TokenExpiry: time.Now().Add(time.Hour)}}}
			client := NewClient("id", "secret", "", store, nil, zap.NewNop())
			calls := 0
			api := &http.Client{Transport: nativeRoundTrip(func(r *http.Request) (*http.Response, error) {
				if r.Method != http.MethodGet || calls >= len(tt.responses) {
					t.Fatalf("unexpected request %d", calls+1)
				}
				resp := tt.responses[calls]
				calls++
				return &http.Response{StatusCode: resp.status, Header: http.Header{"Content-Type": {"application/json"}}, Body: io.NopCloser(strings.NewReader(resp.body)), Request: r}, nil
			})}
			ctx := WithAccountPrincipal(context.WithValue(context.Background(), oauth2.HTTPClient, api), "owner")
			ctx = skill.WithUserID(ctx, "owner")
			var tool skill.Skill = NewMail(client)
			if strings.HasPrefix(tt.name, "contact") {
				tool = NewContacts(client)
			}
			input := json.RawMessage(tt.input)
			res, err := skill.Invoke(ctx, tool, input)
			if calls != len(tt.responses) || res.Diagnostic.Outcome != tt.want || res.Diagnostic.EffectKind != diagnostics.EffectNone ||
				skill.IsPartialRead(tool.Name(), input, *res.Diagnostic) != (tt.want == diagnostics.OutcomePartial) ||
				(err != nil) != (tt.want == diagnostics.OutcomeFailed) || err != nil && strings.Contains(err.Error(), "secret") ||
				!strings.Contains(res.Text, tt.text) || strings.Contains(res.Text, "secret") {
				t.Fatalf("calls=%d result=%+v %q err=%v", calls, res.Diagnostic, res.Text, err)
			}
		})
	}
}
