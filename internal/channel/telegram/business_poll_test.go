package telegram

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-telegram/bot/models"
	business "github.com/iulita-ai/iulita/internal/telegrambusiness"
)

func TestBusinessPollRecoversAfterWebhookTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
		defer cancel()
		checks, polls := 0, 0
		var throttled time.Time
		c := businessTestChannel(t, func(r *http.Request) (*http.Response, error) {
			if strings.HasSuffix(r.URL.Path, "/getWebhookInfo") {
				checks++
				switch checks {
				case 1:
					if _, bounded := r.Context().Deadline(); !bounded {
						t.Fatal("unbounded webhook check")
					}
					<-r.Context().Done()
					return nil, r.Context().Err()
				case 2:
					return businessHTTPResponse(502, "bad gateway"), nil
				case 3:
					throttled = time.Now()
					return businessHTTPResponse(429, `{"ok":false,"parameters":{"retry_after":120}}`), nil
				case 4:
					if time.Since(throttled) < 120*time.Second {
						t.Fatal("retried before the Telegram retry delay")
					}
					return businessHTTPResponse(200, `{"ok":true,"result":{"url":""}}`), nil
				}
			}
			if !strings.HasSuffix(r.URL.Path, "/getUpdates") || checks != 4 {
				t.Fatal("unexpected method or polling before webhook verification")
			}
			polls++
			if polls == 1 {
				return nil, context.DeadlineExceeded
			}
			cancel()
			return nil, context.Canceled
		})
		c.businessPoll = &businessPollFixture{}
		err := c.pollBusinessUpdates(ctx, func(models.Update) { t.Fatal("unexpected update") })
		if !errors.Is(err, context.Canceled) || checks != 4 || polls != 2 {
			t.Fatalf("checks=%d polls=%d err=%v", checks, polls, err)
		}
	})
}

func TestBusinessWebhookCheckStopsOnCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		calls := 0
		c := businessTestChannel(t, func(*http.Request) (*http.Response, error) {
			calls++
			return businessHTTPResponse(429, `{"ok":false,"parameters":{"retry_after":120}}`), nil
		})
		start := time.Now()
		time.AfterFunc(time.Second, cancel)
		err := c.waitForWebhookCheck(ctx)
		if !errors.Is(err, context.Canceled) || calls != 1 || time.Since(start) != time.Second {
			t.Fatalf("cancellation during backoff: calls=%d elapsed=%v err=%v", calls, time.Since(start), err)
		}
	})
}

func TestBusinessWebhookCheckRejectsPermanentFailures(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status int
		body   string
		deny   bool
	}{
		{"webhook present", 200, `{"ok":true,"result":{"url":"https://example.invalid/private"}}`, true},
		{"missing URL", 200, `{"ok":true,"result":{}}`, true},
		{"unauthorized", 401, "unauthorized", false},
		{"conflict", 200, `{"ok":false,"error_code":409}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), time.Second)
			defer cancel()
			calls := 0
			c := businessTestChannel(t, func(*http.Request) (*http.Response, error) {
				calls++
				return businessHTTPResponse(tc.status, tc.body), nil
			})
			err := c.waitForWebhookCheck(ctx)
			if err == nil || ctx.Err() != nil || calls != 1 {
				t.Fatalf("expected a single rejected check, got %d calls and %v", calls, err)
			}
			if tc.deny && !errors.Is(err, business.ErrDenied) {
				t.Fatal("invalid webhook configuration was not explicitly denied")
			}
		})
	}
}
