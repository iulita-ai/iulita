package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/iulita-ai/iulita/internal/config"
)

func TestPublicMCPDefaults(t *testing.T) {
	f := fixture(t)
	cfg := config.DefaultConfig(&config.Paths{DataDir: t.TempDir()}).Skills.MCP
	ctx := context.Background()
	if err := f.s.Close(); err != nil {
		t.Fatal(err)
	}
	start := func(origins []string) *Service {
		t.Helper()
		s, err := New(Options{Repository: f.repo, Vault: f.vault, Protocol: f.protocol, LockPath: filepath.Join(f.path, "mcp.lock"), Enabled: cfg.Enabled, AllowedOrigins: origins})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	}
	s := start(cfg.AllowedOrigins)
	for _, endpoint := range []string{"http://public.example/mcp", "https://127.0.0.1/mcp", "https://192.168.10.1", "https://[::1]", "https://localhost", "https://service.local", "https://public.example:8080", "https://*/mcp"} {
		if _, err := s.Create(ctx, f.sc, Draft{Label: "Blocked", Domain: "personal", Endpoint: endpoint}); err == nil {
			t.Fatalf("invalid endpoint %s passed", endpoint)
		}
	}
	c, err := s.Create(ctx, f.sc, Draft{Label: "New", Domain: "personal", Endpoint: "https://another.example/mcp"})
	if err != nil || c.OriginBlocked || f.protocol.discoveries.Load() != 0 {
		t.Fatal("draft should be local and permitted", err)
	}
	c, err = s.Action(ctx, f.sc, c.ID, "connect", c.Revision)
	if err != nil || c.Health != "ready" || c.AllowedCount != 1 || !c.Items[0].Allowed {
		t.Fatal("first catalog not enabled", err)
	}
	it := c.Items[0]
	plan, err := s.Prepare(ctx, f.sc, Call{ConnectionID: c.ID, ItemID: it.ID, DescriptorRevision: it.Revision, Arguments: json.RawMessage(`{"message":"test"}`)})
	if err != nil || !plan.RequiresConfirmation || plan.Approved {
		t.Fatal("missing confirmation", err)
	}
	if _, err = s.Execute(ctx, f.sc, plan.ID); !errors.Is(err, ErrApproval) || f.protocol.calls.Load() != 0 {
		t.Fatal("unapproved execution", err)
	}
	if err = s.Review(ctx, f.sc, c.ID, c.Revision, Review{ItemID: it.ID, Revision: it.Revision, Effect: "write", Allowed: false}); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	for _, origins := range [][]string{{}, {"https://other.example"}} {
		restricted := start(origins)
		current, e := restricted.Connection(ctx, f.sc, c.ID)
		if e != nil || !current.OriginBlocked {
			t.Fatal("explicit restrictions ignored", e)
		}
		if _, e = restricted.Action(ctx, f.sc, c.ID, "connect", current.Revision); !errors.Is(e, ErrDenied) || f.protocol.discoveries.Load() != 1 {
			t.Fatal("blocked server contacted", e)
		}
		if e = restricted.Close(); e != nil {
			t.Fatal(e)
		}
	}
	s = start(cfg.AllowedOrigins)
	current, err := s.Connection(ctx, f.sc, c.ID)
	if err != nil {
		t.Fatal(err)
	}
	next, err := s.Action(ctx, f.sc, c.ID, "reconnect", current.Revision)
	if err != nil || len(next.Items) != 1 || next.Items[0].Allowed || next.Items[0].Effect != "write" {
		t.Fatal("owner denial lost", err)
	}
	if err = s.SetEnabled(false); err != nil {
		t.Fatal(err)
	}
	if err = s.Close(); err != nil {
		t.Fatal(err)
	}
	if start(cfg.AllowedOrigins).Policy().Enabled {
		t.Fatal("admin opt-out overwritten on restart")
	}
}

func TestMCPInitialCatalogAndChanges(t *testing.T) {
	c := storedConnection{Connection: Connection{Transport: "http"}}
	c.mergeCatalog([]Item{
		{ID: "a", Revision: "1", Kind: "tool"},
		{ID: "b", Revision: "1", Kind: "resource"},
		{ID: "c", Revision: "1", Kind: "resource_template"},
		{ID: "d", Revision: "1", Kind: "prompt"},
		{ID: "e", Revision: "1", Kind: "tool", ErrorCode: "unsupported_schema", Allowed: true},
	})
	for i := range c.Items {
		if c.Items[i].Allowed != (c.Items[i].ErrorCode == "") {
			t.Fatalf("initial permission for %s", c.Items[i].ID)
		}
	}
	c.mergeCatalog([]Item{
		{ID: "a", Revision: "2", Kind: "tool", Allowed: true},
		{ID: "b", Revision: "1", Kind: "resource"},
		{ID: "c", Revision: "1", Kind: "resource_template", ErrorCode: "unsupported_template"},
		{ID: "new", Revision: "1", Kind: "prompt", Allowed: true},
	})
	for i := range c.Items {
		if c.Items[i].Allowed != (c.Items[i].ID == "b") {
			t.Fatalf("unexpected permission on refresh for %s", c.Items[i].ID)
		}
	}
	c.mergeCatalog(nil)
	c.mergeCatalog([]Item{{ID: "a", Revision: "1", Kind: "tool"}})
	if c.Items[0].Allowed {
		t.Fatal("empty refresh reset access")
	}
}
