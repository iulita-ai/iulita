package assistant

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
	mcpskill "github.com/iulita-ai/iulita/internal/skill/mcp"
	"go.uber.org/zap"
	"golang.org/x/text/language"
)

type mcpSetupFixture struct {
	mcpclient.Protocol
	approvals, discoveries int
	discoveryErr           error
}

func (f *mcpSetupFixture) Discover(context.Context, mcpclient.Connection) ([]mcpclient.Item, error) {
	f.discoveries++
	return nil, f.discoveryErr
}

func (f *mcpSetupFixture) Confirm(_ context.Context, _ interact.Confirmation, actor interact.Actor) (interact.Decision, error) {
	f.approvals++
	return interact.Decision{Actor: actor, Approved: true}, nil
}

// Exercise the real chat adapters and encrypted store. The model and network
// are fakes so an extra draft, approval or discovery cannot go unnoticed.
func TestMCPConnectionFromChat(t *testing.T) {
	if err := i18n.Init(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, origin, reply string
		rounds, probes      int
		next                string
	}{
		{"origin blocked", "https://other.example", "MCPDraftOriginBlocked", 1, 0, ""},
		{"draft alone", "https://mcp.example", "MCPDraftSaved", 2, 0, ""},
		{"repeat draft", "https://mcp.example", "MCPDraftSaved", 2, 0, "repeat"},
		{"switch draft", "https://mcp.example", "MCPDraftSaved", 2, 0, "switch"},
		{"probe only", "https://mcp.example", "MCPDraftSaved", 2, 0, "check"},
		{"approved", "https://mcp.example", "connected", 3, 1, "connect"},
		{"failed discovery", "https://mcp.example", "MCPDiscoveryFailed", 2, 1, "fail"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := newSynthTestStore(t)
			enc, err := config.NewEncryptor(make([]byte, 32))
			if err != nil {
				t.Fatal(err)
			}
			f := &mcpSetupFixture{}
			if tc.next == "fail" {
				f.discoveryErr = mcpclient.ErrUnavailable
			}
			svc, err := mcpclient.New(mcpclient.Options{
				Repository: store, Vault: credential.NewStore(credential.NewStorageAdapter(store), enc, zap.NewNop()),
				Protocol: f, Enabled: true, AllowedOrigins: []string{tc.origin},
				LockPath: filepath.Join(t.TempDir(), "mcp.lock"),
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = svc.Close() })
			reg := skill.NewRegistry()
			for _, name := range []string{"connections", "connection_draft", "connection_action"} {
				reg.Register(mcpskill.New(svc, name))
			}
			rounds := 0
			provider := &funcProvider{fn: func(_ context.Context, req llm.Request) (llm.Response, error) {
				rounds++
				if rounds == 1 || rounds == 2 && tc.next == "repeat" {
					return llm.Response{ToolCalls: []llm.ToolCall{{ID: "d", Name: "mcp_connection_draft", Input: json.RawMessage(`{"label":"Mail","data_domain":"personal","endpoint":"https://mcp.example/private-path"}`)}}}, nil
				}
				if rounds == 2 && tc.next != "" {
					var draft mcpclient.Connection
					if len(req.ToolExchanges) != 1 || json.Unmarshal([]byte(req.ToolExchanges[0].Results[0].Content), &draft) != nil || draft.ID == "" {
						t.Fatal("missing draft")
					}
					action := "connect"
					switch tc.next {
					case "switch":
						draft.ID = "different-id"
					case "check":
						action = "check"
					}
					in, marshalErr := json.Marshal(map[string]string{"action": action, "connection_id": draft.ID})
					if marshalErr != nil {
						t.Fatal(marshalErr)
					}
					return llm.Response{ToolCalls: []llm.ToolCall{{ID: "a", Name: "mcp_connection_action", Input: in}}}, nil
				}
				return llm.Response{Content: "connected"}, nil
			}}
			a := New(provider, store, reg, "test", "", 200000, zap.NewNop())
			a.SetDiagnostics(explanationService(t))
			ctx := i18n.WithLocale(interact.WithConfirmer(context.Background(), f), language.Russian)
			msg := newTestMsg("web:test-user", "Можешь подключить MCP https://mcp.example/private-path?")
			msg.Locale = "ru"
			out, err := a.HandleMessage(ctx, msg)
			want := tc.reply
			if want != "connected" {
				want = i18n.T(ctx, want)
			}
			if err != nil || out != want || strings.Contains(out, "private-path") || rounds != tc.rounds || f.approvals != tc.probes || f.discoveries != tc.probes {
				t.Fatalf("reply=%q err=%v model=%d approvals=%d discovery=%d", out, err, rounds, f.approvals, f.discoveries)
			}
			snap, err := svc.Snapshot(ctx, mcpclient.Scope{OwnerID: "test-user", CallerID: "dashboard", Private: true})
			if err != nil || len(snap.Connections) != 1 || len(snap.Executions) != 0 || tc.probes == 0 && snap.Connections[0].Desired != "draft" {
				t.Fatalf("unexpected state %+v err=%v", snap, err)
			}
		})
	}
}

type mcpProjectionFixture struct {
	mcpSetupFixture
	invocations int
}

func (f *mcpProjectionFixture) Discover(context.Context, mcpclient.Connection) ([]mcpclient.Item, error) {
	return []mcpclient.Item{{ID: "item", Kind: "tool", Name: "search_records", Revision: "hash", Descriptor: json.RawMessage(`{"inputSchema":{"type":"object"}}`)}}, nil
}

func (f *mcpProjectionFixture) Invoke(_ context.Context, _ mcpclient.Connection, _ mcpclient.Item, _ json.RawMessage, before func() error) (payload json.RawMessage, toolError bool, callErr error) {
	if err := before(); err != nil {
		return nil, false, err
	}
	f.invocations++
	return json.RawMessage(`{"content":[{"type":"text","text":"three verified records"}]}`), false, nil
}

// Real MCP dispatcher and encrypted store. The protocol is the only fake
// upstream. An owner-approved read is different from a write's protocol ack.
func TestMCPApprovedReadProjectionWithDiagnostics(t *testing.T) {
	if err := i18n.Init(); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []string{"read", "private", "write", "retry", "revoked", "review changed"} {
		t.Run(tc, func(t *testing.T) {
			store := newSynthTestStore(t)
			enc, err := config.NewEncryptor(make([]byte, 32))
			if err != nil {
				t.Fatal(err)
			}
			f := &mcpProjectionFixture{}
			svc, err := mcpclient.New(mcpclient.Options{
				Repository: store, Vault: credential.NewStore(credential.NewStorageAdapter(store), enc, zap.NewNop()),
				Protocol: f, Enabled: true, AllowedOrigins: []string{"https://mcp.example"}, LockPath: filepath.Join(t.TempDir(), "mcp.lock"),
			})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = svc.Close() })
			ctx := interact.WithConfirmer(context.Background(), f)
			sc := mcpclient.Scope{OwnerID: "test-user", CallerID: "dashboard", Private: true}
			mode, effect := "model", "read"
			if tc == "private" {
				mode = "private"
			}
			if tc == "write" {
				effect = "write"
			}
			c, err := svc.Create(ctx, sc, mcpclient.Draft{Label: "Records", Endpoint: "https://mcp.example", Domain: "personal", ResultMode: mode})
			if err != nil {
				t.Fatal(err)
			}
			c, err = svc.Action(ctx, sc, c.ID, "connect", c.Revision)
			if err != nil {
				t.Fatal(err)
			}
			if err = svc.Review(ctx, sc, c.ID, c.Revision, mcpclient.Review{ItemID: "item", Revision: "hash", Allowed: true, Effect: effect}); err != nil {
				t.Fatal(err)
			}
			reg := skill.NewRegistry()
			reg.Register(mcpskill.New(svc, "connections"))
			reg.Register(mcpskill.New(svc, "call_tool"))
			input, _ := json.Marshal(mcpclient.Call{ConnectionID: c.ID, ItemID: "item", DescriptorRevision: "hash", Arguments: json.RawMessage(`{}`)})
			calls := []llm.ToolCall{{Name: "mcp_call_tool", ID: "one", Input: input}}
			rounds := 0
			provider := &funcProvider{fn: func(_ context.Context, req llm.Request) (llm.Response, error) {
				rounds++
				if rounds == 1 {
					return llm.Response{ToolCalls: calls}, nil
				}
				if rounds > 2 || tc == "private" || tc == "write" || len(req.Tools) > 0 || !req.SingleAttempt || req.RequireToolOutcome || req.BeforeRequest == nil {
					t.Fatalf("unsafe additional model round %d", rounds)
				}
				if !strings.Contains(req.ToolExchanges[0].Results[0].Content, "three verified records") {
					t.Fatal("missing approved projection")
				}
				if tc == "retry" {
					return llm.Response{ToolCalls: calls, Content: "unsafe draft"}, nil
				}
				if tc == "review changed" {
					current, readErr := svc.Connection(ctx, sc, c.ID)
					if readErr != nil {
						t.Fatal(readErr)
					}
					if revokeErr := svc.Review(ctx, sc, c.ID, current.Revision, mcpclient.Review{ItemID: "item", Revision: "hash", Allowed: false, Effect: "read"}); revokeErr != nil {
						t.Fatal(revokeErr)
					}
				}
				if tc == "revoked" {
					if revokeErr := svc.SetEnabled(false); revokeErr != nil {
						t.Fatal(revokeErr)
					}
				}
				return llm.Response{Content: "Found three records."}, nil
			}}
			a := New(provider, store, reg, "test", "", 200000, zap.NewNop())
			a.SetDiagnostics(explanationService(t))
			msg := newTestMsg("web:test-user", "Вызови mcp_call_tool")
			msg.Locale = "ru"
			out, err := a.HandleMessage(ctx, msg)
			wantRounds := 2
			if tc == "private" || tc == "write" {
				wantRounds = 1
			}
			lostAccess := tc == "revoked" || tc == "review changed"
			if (err != nil) != lostAccess || rounds != wantRounds || f.approvals != 1 || f.invocations != 1 ||
				strings.Contains(out, "Found three records.") != (tc == "read") || strings.Contains(out, "unsafe draft") ||
				tc == "private" && !strings.Contains(out, "приватно") {
				t.Fatalf("rounds=%d approvals=%d invocations=%d output=%q err=%v", rounds, f.approvals, f.invocations, out, err)
			}
		})
	}
}
