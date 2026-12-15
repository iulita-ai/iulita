package telegram

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"go.uber.org/zap"
)

func TestStartupIdentityErrorsAreSafe(t *testing.T) {
	const token = "7:test"
	for _, tc := range []struct {
		name, body, want string
		code             int
		transportErr     error
		retry            bool
		header           string
		delay            time.Duration
	}{
		{name: "unauthorized", code: 401, body: "proxy body /bot" + token + "/getMe", want: "HTTP 401"},
		{name: "forbidden", code: 403, header: "60", want: "HTTP 403"},
		{name: "request timeout", code: 408, want: "HTTP 408", retry: true},
		{name: "unavailable", code: 503, body: "proxy body /bot" + token + "/getMe", want: "HTTP 503", retry: true, header: "30", delay: 30 * time.Second},
		{name: "flood limit", code: 429, body: `{"ok":false,"error_code":429,"parameters":{"retry_after":17}}`, header: "5", want: "HTTP 429", retry: true, delay: 17 * time.Second},
		{name: "proxy flood limit", code: 429, body: token, header: "42", want: "HTTP 429", retry: true, delay: 42 * time.Second},
		{name: "bounded hint", code: 429, body: `{"ok":false,"parameters":{"retry_after":9223372036854775807}}`, want: "HTTP 429", retry: true, delay: 24 * time.Hour},
		{name: "bad envelope", code: 200, body: "/bot" + token + "/getMe", want: "invalid identity response"},
		{name: "no identity", code: 200, body: `{"ok":true,"result":null}`, want: "missing bot identity"},
		{name: "api denied", code: 200, body: `{"ok":false,"error_code":401}`, want: "API error 401"},
		{name: "api", code: 200, body: `{"ok":false,"error_code":429,"parameters":{"retry_after":8},"description":"` + token + `"}`, want: "API error 429", retry: true, delay: 8 * time.Second},
		{name: "api outage", code: 200, body: `{"ok":false,"error_code":502}`, want: "API error 502", retry: true},
		{name: "proxy down", transportErr: proxyStatusError(502), want: "proxy CONNECT HTTP 502", retry: true},
		{name: "proxy auth", transportErr: proxyStatusError(407), want: "proxy CONNECT HTTP 407"},
		{name: "certificate", transportErr: &tls.CertificateVerificationError{Err: errors.New(token)}, want: "network or TLS connection failed"},
		{name: "network", transportErr: &url.Error{Op: "POST", URL: "https://api.telegram.org/bot" + token + "/getMe", Err: errors.New("nested " + token)}, want: "network or TLS connection failed", retry: true},
		{name: "timeout", transportErr: context.DeadlineExceeded, want: "deadline exceeded", retry: true},
		{name: "canceled", transportErr: context.Canceled, want: "context canceled"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			client := &http.Client{Transport: presentationTransport(func(r *http.Request) (*http.Response, error) {
				calls++
				if _, ok := r.Context().Deadline(); !ok {
					t.Fatal("identity request is unbounded")
				}
				if tc.transportErr != nil {
					return nil, tc.transportErr
				}
				header := http.Header{"Retry-After": {tc.header}}
				return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body)), Header: header}, nil
			})}
			_, err := New(token, nil, nil, 0, client, zap.NewNop())
			if calls != 1 || err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "/bot") || strings.Contains(err.Error(), "https://") {
				t.Fatalf("unexpected identity result for %s", tc.name)
			}
			if delay, retry := RetryableIdentityError(fmt.Errorf("starting channel: %w", err)); retry != tc.retry || delay != tc.delay {
				t.Fatalf("delay=%v retry=%v, want %v and %v", delay, retry, tc.delay, tc.retry)
			}
		})
	}
}

func TestBotMetadataReadOnly(t *testing.T) {
	client := &http.Client{Transport: presentationTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("sent a non-metadata request")
		return nil, nil
	})}
	if err := readBotMetadata(t.Context(), client, "7:test", false, "sendMessage", nil); err == nil {
		t.Fatal("accepted mutating method")
	}
}

func TestRetryAfterHTTPDate(t *testing.T) {
	future := time.Now().UTC().Add(time.Hour).Format(http.TimeFormat)
	if delay := retryAfterDelay(future, 20); delay < 59*time.Minute || delay > time.Hour {
		t.Fatalf("unexpected delay for HTTP date: %v", delay)
	}
}
