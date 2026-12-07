package telegram

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"go.uber.org/zap"
)

func TestStartupIdentityErrorsAreSafe(t *testing.T) {
	const token = "7:test"
	for _, tc := range []struct {
		name, body, want string
		code             int
		transportErr     error
	}{
		{name: "unauthorized", code: 401, body: "proxy body /bot" + token + "/getMe", want: "HTTP 401"},
		{name: "unavailable", code: 503, body: "proxy body /bot" + token + "/getMe", want: "HTTP 503"},
		{name: "bad envelope", code: 200, body: "/bot" + token + "/getMe", want: "invalid identity response"},
		{name: "api", code: 200, body: `{"ok":false,"error_code":429,"description":"` + token + `"}`, want: "API error 429"},
		{name: "network", transportErr: &url.Error{Op: "POST", URL: "https://api.telegram.org/bot" + token + "/getMe", Err: errors.New("nested " + token)}, want: "network or TLS connection failed"},
		{name: "timeout", transportErr: context.DeadlineExceeded, want: "deadline exceeded"},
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
				return &http.Response{StatusCode: tc.code, Body: io.NopCloser(strings.NewReader(tc.body)), Header: make(http.Header)}, nil
			})}
			_, err := New(token, nil, nil, 0, client, zap.NewNop())
			if calls != 1 || err == nil || !strings.Contains(err.Error(), tc.want) || strings.Contains(err.Error(), token) || strings.Contains(err.Error(), "/bot") || strings.Contains(err.Error(), "https://") {
				t.Fatalf("unexpected identity result for %s", tc.name)
			}
		})
	}
}
