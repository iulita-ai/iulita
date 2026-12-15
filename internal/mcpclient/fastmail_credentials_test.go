package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestFastmailCredentialsBindDestinationAndRevision(t *testing.T) {
	ctx := t.Context()
	f := fixture(t)
	setOAuthTestOrigins(f.s, "*")
	const value = "FM-TOKEN-FIXTURE"
	for _, endpoint := range []string{"https://api.fastmail.com.example/mcp", "https://mail.example/mcp", FastmailEndpoint + "/", FastmailEndpoint + "?route=other", "https://api.fastmail.com/other"} {
		c, err := f.s.Create(ctx, f.sc, Draft{Label: "Fastmail", Domain: "personal", Endpoint: endpoint})
		if err != nil {
			t.Fatal(err)
		}
		if err = f.s.SetCredentials(ctx, f.sc, c.ID, c.Revision, "fastmail_mcp", value, nil); !errors.Is(err, ErrDenied) {
			t.Fatal("accepted a different destination", endpoint, err)
		}
	}
	c, err := f.s.Create(ctx, f.sc, Draft{Label: "Personal", Domain: "personal", Endpoint: FastmailEndpoint})
	if err != nil {
		t.Fatal(err)
	}
	save := func(sc Scope, rev int64, token string, headers map[string]string) error {
		return f.s.SetCredentials(ctx, sc, c.ID, rev, "fastmail_mcp", token, headers)
	}
	for _, invalid := range []string{"", "  ", "Bearer " + value, "bad\r\nheader", "bad\x00", strings.Repeat("x", 16385)} {
		if err = save(f.sc, c.Revision, invalid, nil); !errors.Is(err, ErrInvalid) {
			t.Fatal("accepted invalid token")
		}
	}
	if err = save(f.sc, c.Revision, value, map[string]string{"X-Other": "extra"}); !errors.Is(err, ErrInvalid) {
		t.Fatal("accepted extra headers")
	}
	for _, sc := range []Scope{{OwnerID: "other", Private: true, CallerID: "dashboard"}, {OwnerID: f.sc.OwnerID, Private: true, CallerID: "main"}} {
		if err = save(sc, c.Revision, value, nil); !errors.Is(err, ErrDenied) {
			t.Fatal("accepted non-owner or agent credential write", err)
		}
	}
	setOAuthTestOrigins(f.s, "https://other.example")
	if err = save(f.sc, c.Revision, value, nil); !errors.Is(err, ErrDenied) {
		t.Fatal("accepted blocked origin", err)
	}
	setOAuthTestOrigins(f.s, "*")
	if err = save(f.sc, c.Revision, value, nil); err != nil {
		t.Fatal(err)
	}
	if err = save(f.sc, c.Revision, "other", nil); !errors.Is(err, ErrConflict) {
		t.Fatal("stale form overwrote credentials")
	}
	c, err = f.s.Connection(ctx, f.sc, c.ID)
	if err != nil || c.AuthMode != "bearer" || c.Token != "" || c.Desired != "disabled" {
		t.Fatal("unexpected saved state", err)
	}
	row, err := f.repo.GetMCPRecord(ctx, f.sc.OwnerID, c.ID, "connection")
	if err != nil || strings.Contains(row.Payload, value) {
		t.Fatal("token not encrypted")
	}
	detail, err := f.s.DashboardConnection(ctx, f.sc, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(detail)
	if err != nil || strings.Contains(string(data), value) {
		t.Fatal("dashboard revealed token")
	}
	oldRevision := c.Revision
	c, err = f.s.Update(ctx, f.sc, c.ID, oldRevision, Draft{Label: "Fastmail", Domain: "personal", Endpoint: "https://other.example/mcp", Transport: "http", ResultMode: "private"})
	if err != nil || c.AuthMode != "none" {
		t.Fatal("credential survived destination edit", err)
	}
	if err = save(f.sc, oldRevision, value, nil); !errors.Is(err, ErrConflict) {
		t.Fatal("accepted save after destination change")
	}
	if err = save(f.sc, c.Revision, value, nil); !errors.Is(err, ErrDenied) {
		t.Fatal("reused token with new endpoint")
	}
}

func TestFastmailTokenCatalog(t *testing.T) {
	ctx := t.Context()
	f := fixture(t)
	setOAuthTestOrigins(f.s, "https://api.fastmail.com")
	server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
	sdk.AddTool(server, &sdk.Tool{Name: "mail_list"}, func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, any, error) {
		t.Error("discovery invoked a tool")
		return nil, nil, nil
	})
	handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{Stateless: true})
	var calls atomic.Int32
	mock := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.URL.Path != "/mcp" || r.Header.Get("Authorization") != "Bearer FM-TOKEN-FIXTURE" || len(r.Header.Values("Authorization")) != 1 {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer mock.Close()
	target, err := url.Parse(mock.URL)
	if err != nil {
		t.Fatal(err)
	}
	f.s.protocol = &SDKProtocol{Transport: &routeTransport{target: target, base: mock.Client().Transport}}
	c, err := f.s.Create(ctx, f.sc, Draft{Label: "Mail", Domain: "personal", Endpoint: FastmailEndpoint})
	if err != nil {
		t.Fatal(err)
	}
	for i, token := range []string{"invalid", "  FM-TOKEN-FIXTURE  "} {
		before := calls.Load()
		if err = f.s.SetCredentials(ctx, f.sc, c.ID, c.Revision, "fastmail_mcp", token, nil); err != nil {
			t.Fatal(err)
		}
		c, err = f.s.Connection(ctx, f.sc, c.ID)
		if err != nil || calls.Load() != before || c.ErrorCode != "" || c.AuthMode != "bearer" {
			t.Fatal("unexpected network operation or stale status on save", err)
		}
		c, err = f.s.Action(ctx, f.sc, c.ID, "connect", c.Revision)
		if err != nil {
			t.Fatal(err)
		}
		if i == 0 && c.ErrorCode != "auth_required" {
			t.Fatal("refused token was not reported")
		}
	}
	if c.Health != "ready" || c.ErrorCode != "" || len(c.Items) != 1 || c.AllowedCount != 1 {
		t.Fatal("expected a verified catalog after token replacement")
	}
}
