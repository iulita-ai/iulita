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
	"time"

	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestDiscoveryHTTPStatus(t *testing.T) {
	for _, tc := range []struct {
		name, method, code string
		status             int
	}{
		{"handshake", "", "auth_required", http.StatusUnauthorized},
		{"catalog", "tools/list", "auth_required", http.StatusUnauthorized},
		{"forbidden", "", "discovery_failed", http.StatusForbidden},
		{"unavailable", "", "discovery_failed", http.StatusServiceUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			f := fixture(t)
			server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
			sdk.AddTool(server, &sdk.Tool{Name: "echo"}, func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, any, error) {
				t.Error("discovery invoked a tool")
				return nil, nil, nil
			})
			handler := sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{Stateless: true})
			var rejected atomic.Int32
			httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost && (tc.method == "" || r.Header.Get("Mcp-Method") == tc.method) && r.Header.Get("Authorization") == "" {
					rejected.Add(1)
					w.Header().Set("WWW-Authenticate", `Bearer realm="CHALLENGE-CANARY"`)
					http.Error(w, "401 Unauthorized: BODY-CANARY", tc.status)
					return
				}
				handler.ServeHTTP(w, r)
			}))
			defer httpServer.Close()
			target, err := url.Parse(httpServer.URL)
			if err != nil {
				t.Fatal(err)
			}
			f.s.protocol = &SDKProtocol{Transport: &routeTransport{target: target, base: httpServer.Client().Transport}}
			c, err := f.s.Create(ctx, f.sc, Draft{Label: "Fixture", Domain: "personal", Endpoint: "https://fixture.example/mcp"})
			if err != nil {
				t.Fatal(err)
			}
			c, err = f.s.Action(ctx, f.sc, c.ID, "connect", c.Revision)
			if err != nil || c.Health != "degraded" || c.ErrorCode != tc.code || c.CheckedAt.IsZero() || len(c.Items) != 0 {
				t.Fatalf("unexpected discovery status: %s %s %v", c.Health, c.ErrorCode, err)
			}
			if rejected.Load() == 0 || tc.status == http.StatusUnauthorized && rejected.Load() != 1 {
				t.Fatalf("unexpected attempts: %d", rejected.Load())
			}
			record, err := f.repo.GetMCPRecord(ctx, f.sc.OwnerID, c.ID, "connection")
			if err != nil {
				t.Fatal(err)
			}
			raw, err := f.vault.OpenPrivate(record.Payload)
			var stored storedConnection
			if err != nil || strings.Contains(raw, "CANARY") || json.Unmarshal([]byte(raw), &stored) != nil ||
				stored.ErrorCode != tc.code || stored.CatalogInitialized {
				t.Fatal("unexpected persisted discovery failure or leaked response")
			}
			if err = f.s.SetCredentials(ctx, f.sc, c.ID, c.Revision, "bearer", "fixture-only", nil); err != nil {
				t.Fatal(err)
			}
			c, err = f.s.Connection(ctx, f.sc, c.ID)
			if err != nil || c.Health != "stopped" || c.Desired != "disabled" || c.ErrorCode != "" || !c.CheckedAt.IsZero() {
				t.Fatal("retained stale status after updating credentials", err)
			}
			c, err = f.s.Action(ctx, f.sc, c.ID, "connect", c.Revision)
			if err != nil || c.Health != "ready" || c.ErrorCode != "" || c.CheckedAt.IsZero() || c.AllowedCount != 1 {
				t.Fatal("first verified catalog did not recover", err)
			}
		})
	}
}

func TestDiscoveryCredentialChangesPreserveReviewedCatalog(t *testing.T) {
	ctx := t.Context()
	f := fixture(t)
	c, it := setup(t, f)
	c, err := f.s.Connection(ctx, f.sc, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.s.Review(ctx, f.sc, c.ID, c.Revision, Review{ItemID: it.ID, Revision: it.Revision, Effect: "write", Allowed: false}); err != nil {
		t.Fatal(err)
	}
	c, err = f.s.Connection(ctx, f.sc, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err = f.s.SetCredentials(ctx, f.sc, c.ID, c.Revision, "bearer", "", nil); !errors.Is(err, ErrInvalid) {
		t.Fatal("empty token accepted")
	}
	c, err = f.s.Connection(ctx, f.sc, c.ID)
	if err != nil || c.CheckedAt.IsZero() {
		t.Fatal("rejected credential change lost a completed check")
	}
	if err = f.s.SetCredentials(ctx, f.sc, c.ID, c.Revision, "bearer", "fixture-only", nil); err != nil {
		t.Fatal(err)
	}
	c, err = f.s.Connection(ctx, f.sc, c.ID)
	if err != nil || !c.CheckedAt.IsZero() || len(c.Items) != 1 || c.Items[0].Allowed {
		t.Fatal("reviewed permissions were lost")
	}
	f.protocol.changed = true
	c, err = f.s.Action(ctx, f.sc, c.ID, "connect", c.Revision)
	if err != nil || len(c.Items) != 1 || c.Items[0].Allowed {
		t.Fatal("credential update treated a changed tool as the initial catalog")
	}
	c, err = f.s.Update(ctx, f.sc, c.ID, c.Revision, Draft{Label: c.Label, Domain: c.Domain, Transport: "http", ResultMode: c.ResultMode, Endpoint: "https://fixture.example/other"})
	if err != nil || !c.CheckedAt.IsZero() || c.ErrorCode != "" || c.AuthMode != "none" || len(c.Items) != 0 {
		t.Fatal("new destination inherited credentials, status or catalog")
	}
}
