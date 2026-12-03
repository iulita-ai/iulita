package telegram

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/go-telegram/bot"
	"go.uber.org/zap"
)

func TestHTMLDeliveryDoesNotRetryAmbiguousTransport(t *testing.T) {
	calls := 0
	transportErr := errors.New("private upstream failure")
	b, err := bot.New("123:fixture", bot.WithSkipGetMe(), bot.WithHTTPClient(time.Second, &http.Client{Transport: presentationTransport(func(*http.Request) (*http.Response, error) { calls++; return nil, transportErr })}))
	if err != nil {
		t.Fatal(err)
	}
	c := &Channel{bot: b, logger: zap.NewNop()}
	if _, err = c.sendHTMLContext(context.Background(), 42, "<b>private response</b>", 0, nil, ""); err == nil {
		t.Fatal("ambiguous transport claimed acknowledgement")
	}
	if calls != 1 {
		t.Fatal("HTML formatting fallback replayed unknown transport effect")
	}
}

func TestHTMLDeliveryFallbackRequiresDefinitiveNativeRejection(t *testing.T) {
	calls := 0
	b, err := bot.New("123:fixture", bot.WithSkipGetMe(), bot.WithHTTPClient(time.Second, &http.Client{Transport: presentationTransport(func(*http.Request) (*http.Response, error) {
		calls++
		body := `{"ok":false,"error_code":400,"description":"bad formatting"}`
		if calls == 2 {
			body = `{"ok":true,"result":{"message_id":123}}`
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body)), Header: http.Header{}}, nil
	})}))
	if err != nil {
		t.Fatal(err)
	}
	c := &Channel{bot: b, logger: zap.NewNop()}
	messageID, err := c.sendHTMLContext(context.Background(), 42, "<b>safe response</b>", 0, nil, "")
	if err != nil || messageID != 123 || calls != 2 {
		t.Fatal("definitive rejection fallback lost native receipt", err, calls)
	}
}
