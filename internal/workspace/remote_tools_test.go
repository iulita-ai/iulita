package workspace

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"

	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/mobile/conversations"
	"github.com/iulita-ai/iulita/internal/models"
	"github.com/iulita-ai/iulita/internal/remoteaccess"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/mcp"
	sshskill "github.com/iulita-ai/iulita/internal/skill/remoteaccess"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

// Exercise the actual browser admission, task journal and both service
// approvals without making network calls or using real credentials.
type accessFixture struct {
	profiles           *llm.ProfileSnapshot
	route, connection  string
	sshCalls, mcpCalls atomic.Int32
}

func (f *accessFixture) AcquireProfileSnapshot() *llm.ProfileSnapshot { return f.profiles }

func (f *accessFixture) Run(context.Context, remoteaccess.TransportRequest) (remoteaccess.TransportResult, error) {
	f.sshCalls.Add(1)
	code := 0
	return remoteaccess.TransportResult{Dispatched: true, ExitCode: &code, Stdout: []byte("private-fixture")}, nil
}

func (*accessFixture) Discover(context.Context, mcpclient.Connection) ([]mcpclient.Item, error) {
	return []mcpclient.Item{{ID: "write", Name: "write", Kind: "tool", Revision: "v1", Descriptor: json.RawMessage(`{"inputSchema":{"type":"object"}}`)}}, nil
}

func (f *accessFixture) Invoke(_ context.Context, _ mcpclient.Connection, _ mcpclient.Item, _ json.RawMessage, before func() error) (payload json.RawMessage, toolError bool, callErr error) {
	if err := before(); err != nil {
		return nil, false, err
	}
	f.mcpCalls.Add(1)
	return json.RawMessage(`{"content":[{"type":"text","text":"private-fixture"}]}`), false, nil
}

func (f *accessFixture) Complete(_ context.Context, req llm.Request) (llm.Response, error) {
	for _, ex := range req.ToolExchanges {
		for _, out := range ex.Results {
			if out.IsError || strings.Contains(out.Content, "private-fixture") {
				return llm.Response{Content: "error or privacy failure"}, nil
			}
		}
	}
	var name string
	input := map[string]any{}
	switch len(req.ToolExchanges) {
	case 0:
		name = "remote_status"
	case 1:
		if !strings.Contains(req.ToolExchanges[0].Results[0].Content, f.route) {
			return llm.Response{Content: "missing route"}, nil
		}
		name = "remote_exec"
		input = map[string]any{"route_id": f.route, "command": "printf test"}
	case 2:
		name = "mcp_call_tool"
		input = map[string]any{"connection_id": f.connection, "item_id": "write", "descriptor_revision": "v1", "arguments": map[string]string{"body": strings.Repeat("x", 4500)}}
	default:
		return llm.Response{Content: "finished"}, nil
	}
	raw, err := json.Marshal(input)
	return llm.Response{ToolCalls: []llm.ToolCall{{ID: name, Name: name, Input: raw}}}, err
}

func TestFullAccessWorkspaceRemoteTools(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	dir := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	db, err := sqlite.New(filepath.Join(dir, "accounts.db"))
	must(err)
	defer db.Close()
	must(db.RunMigrations(ctx))
	u := &domain.User{ID: uuid.NewString(), Username: "test", SecurityEpoch: 1}
	must(db.CreateUser(ctx, u))
	crypt, err := config.NewEncryptor(make([]byte, 32))
	must(err)
	vault := credential.NewStore(credential.NewStorageAdapter(db), crypt, zap.NewNop())
	f := &accessFixture{}
	remote, err := remoteaccess.NewService(filepath.Join(dir, "ssh.json"), vault, f)
	must(err)
	defer remote.Close()
	sc := remoteaccess.Scope{OwnerID: u.ID, CallerID: "remote_exec"}
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	must(err)
	pk, err := ssh.NewPublicKey(pub)
	must(err)
	host, err := remote.PutServer(sc, remoteaccess.Server{Address: "127.0.0.1", Port: 22, HostKeys: []string{string(ssh.MarshalAuthorizedKey(pk))}, TrustSource: "fixture", Enabled: true})
	must(err)
	identity, err := remote.PutIdentity(ctx, sc, remoteaccess.Identity{Username: "test", AuthType: "password", Enabled: true}, &remoteaccess.Secret{Password: uuid.NewString()})
	must(err)
	route, err := remote.PutRoute(sc, remoteaccess.Route{Hops: []remoteaccess.Hop{{ServerID: host.ID, IdentityID: identity.ID}}, Enabled: true})
	must(err)
	f.route = route.ID
	_, err = remote.PutGrant(sc, remoteaccess.Grant{CallerID: sc.CallerID, RouteID: route.ID, Capability: "exec", Enabled: true, ExpiresAt: time.Now().Add(time.Hour)})
	must(err)
	must(remote.SetEnabled(true))
	svc, err := mcpclient.New(mcpclient.Options{Repository: db, Vault: vault, Protocol: f, Enabled: true, AllowedOrigins: []string{"*"}, LockPath: filepath.Join(dir, "mcp.lock")})
	must(err)
	defer svc.Close()
	owner := mcpclient.Scope{OwnerID: u.ID, CallerID: "dashboard", Private: true}
	conn, err := svc.Create(ctx, owner, mcpclient.Draft{Label: "Test", Domain: "personal", Endpoint: "https://test.example/mcp"})
	must(err)
	_, err = svc.Action(ctx, owner, conn.ID, "connect", conn.Revision)
	must(err)
	f.connection = conn.ID
	reg := skill.NewRegistry()
	reg.Register(mcp.New(svc, "call_tool"))
	for _, action := range []string{"status", "exec"} {
		reg.Register(sshskill.New(remote, action))
		reg.EnableSkill("remote_" + action)
	}
	profiles := models.CandidateProfiles()
	bindings := map[string]llm.ProfileBinding{}
	for _, p := range profiles {
		bindings[p.ID] = llm.ProfileBinding{Profile: p, Provider: f, Eligibility: "production_eligible"}
	}
	f.profiles, err = llm.NewProfileSnapshot(1, models.Settings{SchemaVersion: 1, Profiles: profiles, Policy: models.Policy{Everyday: "ds-flash"}}, bindings)
	must(err)
	ws, err := Open(ctx, filepath.Join(dir, "workspace.db"), db, f, reg, "fixture")
	must(err)
	defer ws.Close()
	must(ws.Repo.SyncBrowserOwner(ctx, u.ID, u.SecurityEpoch))
	c, err := ws.Repo.CreateBrowserDraft(ctx, u.ID, "chat", conversations.Settings{ProfileID: "ds-flash", MemoryMode: "isolated"})
	must(err)
	c, err = ws.Repo.SetBrowserFullAccess(ctx, u.ID, c.ID, c.Version, true)
	must(err)
	session := uuid.NewString()
	turn, _, err := ws.Admit(ctx, u, time.Now().Add(time.Hour), session, c.ID, "", conversations.Input{ClientMessageID: uuid.NewString(), Generation: c.Generation, Text: "run"})
	must(err)
	done := make(chan error, 1)
	go func() { done <- ws.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for {
		current, err := ws.Repo.GetTurn(ctx, u.ID, c.ID, turn.ID)
		must(err)
		switch current.State {
		case "queued", "accepted", "running":
			time.Sleep(25 * time.Millisecond)
		case "completed":
			_, messages, _, prompts, readErr := ws.Repo.BrowserState(ctx, u.ID, c.ID, 0, 10)
			must(readErr)
			if f.sshCalls.Load() != 1 || f.mcpCalls.Load() != 1 || len(prompts) != 0 || len(messages) != 2 || messages[1].Text != "finished" {
				t.Fatal("remote task incomplete", f.sshCalls.Load(), f.mcpCalls.Load(), messages)
			}
			return
		default:
			t.Fatal(current.State, f.sshCalls.Load(), f.mcpCalls.Load())
		}
	}
}
