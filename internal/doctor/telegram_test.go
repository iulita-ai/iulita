package doctor

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type telegramDoctorTransport func(*http.Request) (*http.Response, error)

func (f telegramDoctorTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestTelegramDoctorUsesSelectedEnvironmentAndRedactsError(t *testing.T) {
	const token = "7:test"
	var calls int
	client := &http.Client{Transport: telegramDoctorTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		if !strings.HasSuffix(r.URL.Path, "/test/getMe") {
			t.Fatal("doctor probed the production environment")
		}
		return nil, &url.Error{Op: "POST", URL: r.URL.String(), Err: errors.New(token)}
	})}
	result := CheckTelegramRoute(token, true, client, "")(context.Background())
	if calls != 1 || result.Status != "FAIL" || strings.Contains(result.Details, token) || strings.Contains(result.Details, "/bot") {
		t.Fatal("doctor exposed a token-bearing error")
	}
	result = CheckTelegramRoute(token, true, client, "bad-proxy")(context.Background())
	if calls != 1 || result.Status != "FAIL" || !strings.Contains(result.Details, "telegram.proxy_url") {
		t.Fatal("doctor bypassed invalid routing")
	}
}
