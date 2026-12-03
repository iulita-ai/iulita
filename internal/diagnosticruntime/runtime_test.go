package diagnosticruntime

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/remoteaccess"
	googleclient "github.com/iulita-ai/iulita/internal/skill/google"
	slackclient "github.com/iulita-ai/iulita/internal/skill/slack"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
	sdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"go.uber.org/zap"
	"golang.org/x/oauth2"
)

type fixture struct {
	store   *sqlite.Store
	scope   diagnostics.Scope
	deps    Dependencies
	runtime *Runtime
}

func runtimeFixture(t *testing.T, providers map[string]NativeProvider) fixture {
	t.Helper()
	store, err := sqlite.New(filepath.Join(t.TempDir(), "runtime.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err = store.RunMigrations(context.Background()); err != nil {
		t.Fatal(err)
	}
	owner := uuid.NewString()
	if err = store.CreateUser(context.Background(), &domain.User{ID: owner, Username: owner, PasswordHash: "synthetic"}); err != nil {
		t.Fatal(err)
	}
	crypt, err := config.NewEncryptor(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	scope := diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: "web:" + owner, Domain: diagnostics.DomainPersonal, Generation: 1, Private: true}
	deps := Dependencies{Repository: store.DiagnosticRepository(), Cipher: crypt, Providers: providers, AuthorizeScope: func(_ context.Context, s diagnostics.Scope) error {
		if s != scope {
			return diagnostics.ErrNotFound
		}
		return nil
	}}
	runtime, err := New(deps, Options{Active: true, Recovery: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(runtime.Close)
	return fixture{store, scope, deps, runtime}
}
func propose(t *testing.T, f fixture, target Target, intent string) diagnostics.Plan {
	t.Helper()
	p, err := f.runtime.Propose(context.Background(), f.scope, Request{Target: target, Intent: intent, IdempotencyKey: uuid.NewString()})
	if err != nil {
		t.Fatal(err)
	}
	return p
}
func execute(t *testing.T, f fixture, p diagnostics.Plan, ctx context.Context) diagnostics.Plan {
	t.Helper()
	got, err := f.runtime.Execute(ctx, f.scope, p.ID, p.Hash, p.Revision, uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	return got
}

func TestLocalMetadataCurrentAuthorityConsentAndReplay(t *testing.T) {
	revision := "binding-v1"
	available := true
	f := runtimeFixture(t, map[string]NativeProvider{"tool_binding": {Family: diagnostics.FamilyLocal, State: func(_ context.Context, _ diagnostics.Scope, ref string) (NativeState, error) {
		if !available || ref != "registered-tool" {
			return NativeState{}, diagnostics.ErrNotFound
		}
		return NativeState{BindingRevision: revision, Configured: true, Authorized: true}, nil
	}}})
	target := Target{ResourceKind: "tool_binding", ResourceRef: "registered-tool"}
	p := propose(t, f, target, "inspect")
	if p.State != diagnostics.PlanReady || p.Steps[0].DefinitionID != "tool_configuration" || !p.Steps[0].CostKnown || p.Steps[0].MaxDispatches != 0 {
		t.Fatalf("metadata contract: %+v", p)
	}
	if _, err := f.runtime.Execute(context.Background(), f.scope, p.ID, "wrong-hash", p.Revision, uuid.NewString()); !errors.Is(err, diagnostics.ErrPlanConflict) {
		t.Fatal("hash not bound", err)
	}
	finished := execute(t, f, p, context.Background())
	if finished.State != diagnostics.PlanCompleted || finished.Dispatches != 0 {
		t.Fatalf("local result: %+v", finished)
	}
	duplicate := execute(t, f, p, context.Background())
	if duplicate.RunID != finished.RunID {
		t.Fatal("duplicate created run")
	}
	revision = "binding-v2"
	stale := propose(t, f, target, "inspect")
	revision = "binding-v3"
	if _, err := f.runtime.Execute(context.Background(), f.scope, stale.ID, stale.Hash, stale.Revision, uuid.NewString()); !errors.Is(err, diagnostics.ErrStalePlan) {
		t.Fatal("changed binding ran", err)
	}
	available = false
	if _, err := f.runtime.Get(context.Background(), f.scope, p.ID); !errors.Is(err, diagnostics.ErrNotFound) {
		t.Fatal("revoked native resource readable", err)
	}
	if _, err := f.runtime.Execute(context.Background(), f.scope, p.ID, p.Hash, p.Revision, uuid.NewString()); !errors.Is(err, diagnostics.ErrNotFound) {
		t.Fatal("duplicate revealed revoked resource", err)
	}
}

type fixtureProtocol struct {
	sends    atomic.Int32
	fail     bool
	overflow bool
}

func (p *fixtureProtocol) Discover(ctx context.Context, _ mcpclient.Connection) ([]mcpclient.Item, error) {
	if diagnostics.HasDispatchBudget(ctx) {
		count := 1
		if p.overflow {
			count = 7
		}
		for i := 0; i < count; i++ {
			if err := diagnostics.ReserveDispatch(ctx, 0); err != nil {
				return nil, err
			}
			p.sends.Add(1)
		}
	}
	if p.fail {
		return nil, mcpclient.ErrUnavailable
	}
	return nil, nil
}
func (*fixtureProtocol) Invoke(context.Context, mcpclient.Connection, mcpclient.Item, json.RawMessage, func() error) (result json.RawMessage, dispatched bool, err error) {
	return nil, false, mcpclient.ErrUnavailable
}
func addMCP(t *testing.T, f *fixture, p mcpclient.Protocol, known bool) mcpclient.Connection {
	t.Helper()
	vault := credential.NewStore(credential.NewStorageAdapter(f.store), f.deps.Cipher.(interface {
		Encrypt(string) (string, error)
		Decrypt(string) (string, error)
		EncryptionEnabled() bool
	}), zap.NewNop())
	service, err := mcpclient.New(mcpclient.Options{Repository: f.store, Vault: vault, Protocol: p, LockPath: filepath.Join(t.TempDir(), "mcp.lock"), Enabled: true, AllowedOrigins: []string{"https://fixture.example"}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = service.Close() })
	f.deps.MCP = service
	f.deps.NativeMCPScope = func(_ context.Context, s diagnostics.Scope) (mcpclient.Scope, error) {
		return mcpclient.Scope{OwnerID: s.OwnerID, CallerID: "dashboard", ConversationID: s.ConversationID, Private: true}, nil
	}
	if known {
		f.deps.MCPReadCostKnown = func(context.Context, diagnostics.Scope, string) bool { return true }
	}
	f.runtime.Close()
	f.runtime, err = New(f.deps, Options{Active: true, Recovery: true})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(f.runtime.Close)
	sc := f.runtime.nativeScope(context.Background(), f.scope)
	connection, err := service.Create(context.Background(), sc, mcpclient.Draft{Label: "fixture", Endpoint: "https://fixture.example/mcp", Domain: "personal", ResultMode: "private"})
	if err != nil {
		t.Fatal(err)
	}
	connection, err = service.Action(context.Background(), sc, connection.ID, "connect", connection.Revision)
	if err != nil {
		t.Fatal(err)
	}
	return connection
}
func TestMCPReviewedNativeCheckUnknownCostAndSharedBudget(t *testing.T) {
	for _, mode := range []string{"unknown_cost", "bounded", "overflow", "repair_failed_verifier"} {
		t.Run(mode, func(t *testing.T) {
			f := runtimeFixture(t, nil)
			protocol := &fixtureProtocol{}
			connection := addMCP(t, &f, protocol, mode != "unknown_cost")
			target := Target{ResourceKind: "mcp_connection", ResourceRef: connection.ID}
			if mode == "unknown_cost" {
				capabilities, err := f.runtime.Capabilities(context.Background(), f.scope, target)
				if err != nil {
					t.Fatal(err)
				}
				if capabilities.Checks[1].Supported || capabilities.Checks[1].CostKnown || capabilities.Checks[1].Reason != "unknown_cost" {
					t.Fatalf("unknown pricing admitted: %+v", capabilities)
				}
				if _, err = f.runtime.Propose(context.Background(), f.scope, Request{Target: target, Intent: "verify", IdempotencyKey: uuid.NewString()}); !errors.Is(err, diagnostics.ErrUnavailable) {
					t.Fatal(err)
				}
				return
			}
			if mode == "repair_failed_verifier" {
				protocol.fail = true
				_, err := f.deps.MCP.Action(context.Background(), f.runtime.nativeScope(context.Background(), f.scope), connection.ID, "check", connection.Revision)
				if err != nil {
					t.Fatal(err)
				}
			}
			p := propose(t, f, target, "verify")
			if p.State != diagnostics.PlanAwaiting {
				t.Fatalf("external action lacked consent: %+v", p)
			}
			if mode == "overflow" {
				protocol.overflow = true
			}
			result := execute(t, f, p, context.Background())
			if mode == "bounded" {
				if result.State != diagnostics.PlanCompleted || result.Dispatches != 1 || protocol.sends.Load() != 1 {
					t.Fatalf("wrong native check: %+v", result)
				}
			} else if result.State == diagnostics.PlanCompleted || protocol.sends.Load() > 6 {
				t.Fatalf("unsafe failure: %+v sends=%d", result, protocol.sends.Load())
			}
			again := execute(t, f, p, context.Background())
			if again.RunID != result.RunID {
				t.Fatal("native check replayed")
			}
		})
	}
}

type tokenTransport struct {
	calls atomic.Int32
	fail  bool
	slack bool
}

func (t *tokenTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.calls.Add(1)
	if t.fail {
		return nil, io.ErrUnexpectedEOF
	}
	body := `{"access_token":"synthetic-new-access","refresh_token":"synthetic-new-refresh","expires_in":3600,"token_type":"Bearer"}`
	if t.slack {
		body = `{"ok":true,"access_token":"synthetic-new-access","refresh_token":"synthetic-new-refresh","expires_in":3600,"token_type":"user"}`
	}
	return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
}
func TestGoogleAndSlackNativeRefreshPersistVerifyAndUnknownFence(t *testing.T) {
	for _, providerName := range []string{"google", "slack"} {
		for _, lost := range []bool{false, true} {
			t.Run(providerName+strconv.FormatBool(lost), func(t *testing.T) {
				f := runtimeFixture(t, nil)
				transport := &tokenTransport{fail: lost, slack: providerName == "slack"}
				httpClient := &http.Client{Transport: transport}
				ctx := context.WithValue(context.Background(), oauth2.HTTPClient, httpClient)
				var provider NativeProvider
				var ref string
				if providerName == "google" {
					account := &domain.GoogleAccount{UserID: f.scope.OwnerID, AccountEmail: "synthetic@example.test", EncryptedAccessToken: "expired", EncryptedRefreshToken: "synthetic-refresh", TokenExpiry: time.Now().Add(-time.Hour), Scopes: "read"}
					if err := f.store.SaveGoogleAccount(ctx, account); err != nil {
						t.Fatal(err)
					}
					ref = strconv.FormatInt(account.ID, 10)
					client := googleclient.NewClient("fixture-client", "fixture-secret", "https://fixture.example", f.store, nil, zap.NewNop())
					provider = NativeProvider{Family: diagnostics.FamilyGoogle, MaxRefreshDispatches: 1, State: func(ctx context.Context, s diagnostics.Scope, ref string) (NativeState, error) {
						state, err := client.DiagnosticState(ctx, s.OwnerID, ref)
						return NativeState{BindingRevision: state.BindingRevision, Configured: state.Configured, Authorized: state.Authorized, Healthy: state.Healthy, RefreshPossible: state.RefreshPossible}, err
					}, Refresh: func(ctx context.Context, s diagnostics.Scope, ref string) error {
						return client.DiagnosticRefresh(ctx, s.OwnerID, ref)
					}, VerifyRefresh: func(ctx context.Context, s diagnostics.Scope, ref string) (bool, error) {
						state, err := client.DiagnosticState(ctx, s.OwnerID, ref)
						return state.Healthy, err
					}}
				} else {
					account := &domain.SlackAccount{UserID: f.scope.OwnerID, SlackUserID: "synthetic-user", TeamID: "synthetic-team", EncryptedAccessToken: "expired", EncryptedRefreshToken: "synthetic-refresh", TokenExpiry: time.Now().Add(-time.Hour), Scopes: "search:read"}
					if err := f.store.SaveSlackAccount(ctx, account); err != nil {
						t.Fatal(err)
					}
					ref = strconv.FormatInt(account.ID, 10)
					client := slackclient.NewClient(slackclient.ClientOptions{ClientID: "fixture-client", ClientSecret: "fixture-secret", Store: f.store, HTTPClient: httpClient}) // # gitleaks:allow -- synthetic local OAuth fixture, never a provider credential
					provider = NativeProvider{Family: diagnostics.FamilySlack, MaxRefreshDispatches: 1, State: func(ctx context.Context, s diagnostics.Scope, ref string) (NativeState, error) {
						state, err := client.DiagnosticState(ctx, s.OwnerID, ref)
						return NativeState{BindingRevision: state.BindingRevision, Configured: state.Configured, Authorized: state.Authorized, Healthy: state.Healthy, RefreshPossible: state.RefreshPossible}, err
					}, Refresh: func(ctx context.Context, s diagnostics.Scope, ref string) error {
						return client.DiagnosticRefresh(ctx, s.OwnerID, ref)
					}, VerifyRefresh: func(ctx context.Context, s diagnostics.Scope, ref string) (bool, error) {
						state, err := client.DiagnosticState(ctx, s.OwnerID, ref)
						return state.Healthy, err
					}}
				}
				f.deps.Providers = map[string]NativeProvider{providerName + "_account": provider}
				f.runtime.Close()
				var err error
				f.runtime, err = New(f.deps, Options{Active: true, Recovery: true})
				if err != nil {
					t.Fatal(err)
				}
				t.Cleanup(f.runtime.Close)
				target := Target{ResourceKind: providerName + "_account", ResourceRef: ref}
				p := propose(t, f, target, "verify")
				if p.Steps[0].DefinitionID != "oauth_refresh" || p.State != diagnostics.PlanAwaiting {
					t.Fatalf("native refresh not selected: %+v", p)
				}
				finished := execute(t, f, p, ctx)
				if transport.calls.Load() != 1 || finished.Dispatches != 1 {
					t.Fatalf("unbounded token sends: calls=%d %+v", transport.calls.Load(), finished)
				}
				if !lost {
					if finished.State != diagnostics.PlanCompleted || finished.Steps[0].Result.EffectState != diagnostics.EffectConfirmed {
						t.Fatalf("unverified persistence: %+v", finished)
					}
				} else {
					if finished.State != diagnostics.PlanInterrupted || finished.Steps[0].Result.Outcome != diagnostics.OutcomeUnknown {
						t.Fatalf("lost token response became known: %+v", finished)
					}
					state, readErr := provider.State(ctx, f.scope, ref)
					if readErr != nil || state.RefreshPossible {
						t.Fatalf("unknown refresh replayable: %+v %v", state, readErr)
					}
					again := propose(t, f, target, "verify")
					if again.Steps[0].DefinitionID == "oauth_refresh" {
						t.Fatal("new plan replayed unknown rotation")
					}
				}
				duplicate := execute(t, f, p, ctx)
				if duplicate.RunID != finished.RunID || transport.calls.Load() != 1 {
					t.Fatal("token refresh replayed")
				}
			})
		}
	}
}

type sdkRouteTransport struct {
	target *url.URL
	base   http.RoundTripper
	sends  atomic.Int32
}

func (t *sdkRouteTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	t.sends.Add(1)
	copyRequest := req.Clone(req.Context())
	target := *req.URL
	target.Scheme = t.target.Scheme
	target.Host = t.target.Host
	copyRequest.URL = &target
	copyRequest.Host = target.Host
	return t.base.RoundTrip(copyRequest)
}
func TestMCPActualSDKNegotiationPaginationAndTeardownShareBudget(t *testing.T) {
	for _, overflow := range []bool{false, true} {
		t.Run(strconv.FormatBool(overflow), func(t *testing.T) {
			server := sdk.NewServer(&sdk.Implementation{Name: "fixture", Version: "1"}, nil)
			sdk.AddTool(server, &sdk.Tool{Name: "fixture"}, func(context.Context, *sdk.CallToolRequest, struct{}) (*sdk.CallToolResult, any, error) {
				return &sdk.CallToolResult{}, nil, nil
			})
			var paginate atomic.Bool
			var pages atomic.Int32
			server.AddReceivingMiddleware(func(next sdk.MethodHandler) sdk.MethodHandler {
				return func(ctx context.Context, method string, request sdk.Request) (sdk.Result, error) {
					if method == "tools/list" && paginate.Load() {
						return &sdk.ListToolsResult{Tools: []*sdk.Tool{}, NextCursor: strconv.Itoa(int(pages.Add(1)))}, nil
					}
					return next(ctx, method, request)
				}
			})
			httpServer := httptest.NewServer(sdk.NewStreamableHTTPHandler(func(*http.Request) *sdk.Server { return server }, &sdk.StreamableHTTPOptions{Stateless: true}))
			defer httpServer.Close()
			target, err := url.Parse(httpServer.URL)
			if err != nil {
				t.Fatal(err)
			}
			transport := &sdkRouteTransport{target: target, base: httpServer.Client().Transport}
			protocol := &mcpclient.SDKProtocol{Transport: transport}
			defer protocol.Close()
			f := runtimeFixture(t, nil)
			connection := addMCP(t, &f, protocol, true)
			before := transport.sends.Load()
			paginate.Store(overflow)
			p := propose(t, f, Target{ResourceKind: "mcp_connection", ResourceRef: connection.ID}, "verify")
			finished := execute(t, f, p, context.Background())
			actual := int(transport.sends.Load() - before)
			if actual > 6 || actual != finished.Dispatches {
				t.Fatalf("actual SDK sends bypassed durable counter: actual=%d %+v", actual, finished)
			}
			if !overflow && (finished.State != diagnostics.PlanCompleted || actual < 2) {
				t.Fatalf("native SDK failed: actual=%d %+v", actual, finished)
			}
			if overflow && (finished.State == diagnostics.PlanCompleted || actual != 6) {
				t.Fatalf("unbounded pagination: actual=%d %+v", actual, finished)
			}
		})
	}
}

type operationProtocol struct {
	unknown bool
	calls   atomic.Int32
}

func (p *operationProtocol) Discover(context.Context, mcpclient.Connection) ([]mcpclient.Item, error) {
	return []mcpclient.Item{{ID: "fixture-item", Kind: "tool", Name: "fixture", Revision: "v1", Descriptor: json.RawMessage(`{"name":"fixture","inputSchema":{"type":"object","properties":{},"additionalProperties":false}}`)}}, nil
}
func (p *operationProtocol) Invoke(_ context.Context, _ mcpclient.Connection, _ mcpclient.Item, _ json.RawMessage, dispatch func() error) (result json.RawMessage, businessError bool, err error) {
	if dispatchErr := dispatch(); dispatchErr != nil {
		return nil, false, dispatchErr
	}
	p.calls.Add(1)
	if p.unknown {
		return nil, false, io.ErrUnexpectedEOF
	}
	return json.RawMessage(`{"content":[{"type":"text","text":"synthetic"}]}`), false, nil
}
func TestReconciliationUsesCanonicalNativeOutcomeAndNeverReplays(t *testing.T) {
	for _, unknown := range []bool{false, true} {
		t.Run(strconv.FormatBool(unknown), func(t *testing.T) {
			f := runtimeFixture(t, nil)
			protocol := &operationProtocol{unknown: unknown}
			connection := addMCP(t, &f, protocol, true)
			ctx := context.Background()
			scope := f.runtime.nativeScope(ctx, f.scope)
			item := connection.Items[0]
			if err := f.deps.MCP.Review(ctx, scope, connection.ID, connection.Revision, mcpclient.Review{ItemID: item.ID, Revision: item.Revision, Effect: "write", Allowed: true}); err != nil {
				t.Fatal(err)
			}
			nativePlan, err := f.deps.MCP.Prepare(ctx, scope, mcpclient.Call{ConnectionID: connection.ID, ItemID: item.ID, DescriptorRevision: item.Revision, Arguments: json.RawMessage(`{}`)})
			if err != nil {
				t.Fatal(err)
			}
			if err = f.deps.MCP.Approve(ctx, scope, nativePlan.ID, nativePlan.Hash, true); err != nil {
				t.Fatal(err)
			}
			original, err := f.deps.MCP.Execute(ctx, scope, nativePlan.ID)
			if err != nil {
				t.Fatal(err)
			}
			p := propose(t, f, Target{ResourceKind: "mcp_execution", ResourceRef: original.ID}, "verify")
			if p.Steps[0].DefinitionID != "reconcile_operation" {
				t.Fatal("reconciliation absent", p)
			}
			result := execute(t, f, p, ctx)
			if result.Dispatches != 0 || protocol.calls.Load() != 1 {
				t.Fatal("reconciliation replayed business operation", result)
			}
			if !unknown && result.State != diagnostics.PlanCompleted {
				t.Fatal("known outcome not reconciled", result)
			}
			if unknown && result.State == diagnostics.PlanCompleted {
				t.Fatal("unknown native outcome became verified", result)
			}
			snapshot, err := f.deps.MCP.Snapshot(ctx, scope)
			if err != nil || len(snapshot.Executions) != 1 || snapshot.Executions[0].State != original.State || snapshot.Executions[0].SideEffectState != original.SideEffectState {
				t.Fatal("reconciliation changed native fence", err)
			}
		})
	}
}
func TestReconnectUsesExistingEnabledConnectionAfterRestart(t *testing.T) {
	f := runtimeFixture(t, nil)
	protocol := &fixtureProtocol{}
	connection := addMCP(t, &f, protocol, true)
	if err := f.deps.MCP.Close(); err != nil {
		t.Fatal(err)
	}
	crypt, ok := f.deps.Cipher.(credential.CryptoProvider)
	if !ok {
		t.Fatal("fixture encryption unavailable")
	}
	vault := credential.NewStore(credential.NewStorageAdapter(f.store), crypt, zap.NewNop())
	service, err := mcpclient.New(mcpclient.Options{Repository: f.store, Vault: vault, Protocol: protocol, LockPath: filepath.Join(t.TempDir(), "restart.lock"), Enabled: true, AllowedOrigins: []string{"https://fixture.example"}})
	if err != nil {
		t.Fatal(err)
	}
	defer service.Close()
	f.runtime.Close()
	f.deps.MCP = service
	f.runtime, err = New(f.deps, Options{Active: true, Recovery: true})
	if err != nil {
		t.Fatal(err)
	}
	defer f.runtime.Close()
	p := propose(t, f, Target{ResourceKind: "mcp_connection", ResourceRef: connection.ID}, "verify")
	if p.Steps[0].DefinitionID != "connection_reconnect" {
		t.Fatal("restart recovery did not choose reconnect", p)
	}
	result := execute(t, f, p, context.Background())
	if result.State != diagnostics.PlanCompleted || result.Dispatches != 1 || protocol.sends.Load() != 1 {
		t.Fatal("native reconnect did not verify", result)
	}
}

func TestOldConfirmationCannotExecuteAfterTerminalRetentionAndKeyReuse(t *testing.T) {
	f := runtimeFixture(t, nil)
	ctx := context.Background()
	request := Request{Intent: "inspect", IdempotencyKey: uuid.NewString()}
	old, err := f.runtime.Propose(ctx, f.scope, request)
	if err != nil {
		t.Fatal(err)
	}
	finished := execute(t, f, old, ctx)
	if finished.State != diagnostics.PlanCompleted {
		t.Fatal(finished)
	}
	if _, err = f.deps.Repository.Cleanup(ctx, time.Now().Add(15*24*time.Hour), 100); err != nil {
		t.Fatal(err)
	}
	replacement, err := f.runtime.Propose(ctx, f.scope, request)
	if err != nil {
		t.Fatal(err)
	}
	if replacement.Hash == old.Hash || replacement.RunID != "" {
		t.Fatal("retention recreated authorized run", replacement)
	}
	if _, err = f.runtime.Execute(ctx, f.scope, replacement.ID, old.Hash, replacement.Revision, uuid.NewString()); !errors.Is(err, diagnostics.ErrPlanConflict) {
		t.Fatal("old HTTP confirmation authorized replacement", err)
	}
	current, err := f.runtime.Get(ctx, f.scope, replacement.ID)
	if err != nil || current.RunID != "" {
		t.Fatal("old confirmation claimed run", err)
	}
}

func TestActiveSSHFailureRetainsTypedAuthenticationHopWithoutServerText(t *testing.T) {
	result := sshFailure(remoteaccess.Execution{ID: "native-ssh-attempt", State: "failed", ErrorCode: "authentication_rejected", ErrorStage: "handshake", ErrorHop: 2})
	if result.Validate() != nil || result.Cause == nil || result.Cause.Category != diagnostics.CategoryAuthentication || result.Cause.Code != "authentication_rejected" || result.Cause.Hop != 2 || result.Cause.RootCauseKnown || result.NativeRef == nil {
		t.Fatalf("active SSH lost native evidence: %+v", result)
	}
}

func TestInactiveRuntimeRestartKeepsOwnedPlanStatusAndCancellationAvailable(t *testing.T) {
	f := runtimeFixture(t, nil)
	ctx := context.Background()
	plan := propose(t, f, Target{}, "inspect")
	f.runtime.Close()
	inactive, err := New(f.deps, Options{Active: false, Recovery: false})
	if err != nil {
		t.Fatal(err)
	}
	defer inactive.Close()
	current, err := inactive.Get(ctx, f.scope, plan.ID)
	if err != nil || current.ID != plan.ID || current.RunID != "" {
		t.Fatal("inactive status unavailable", current, err)
	}
	capabilities, err := inactive.Capabilities(ctx, f.scope, Target{})
	if err != nil || capabilities.Active || capabilities.Recovery {
		t.Fatal("inactive capabilities unavailable", capabilities, err)
	}
	if _, err = inactive.Propose(ctx, f.scope, Request{Intent: "inspect", IdempotencyKey: uuid.NewString()}); !errors.Is(err, diagnostics.ErrDisabled) {
		t.Fatal("inactive runtime proposed actions", err)
	}
	if _, err = inactive.Execute(ctx, f.scope, plan.ID, plan.Hash, plan.Revision, uuid.NewString()); !errors.Is(err, diagnostics.ErrDisabled) {
		t.Fatal("inactive runtime executed", err)
	}
	canceled, err := inactive.Cancel(ctx, f.scope, plan.ID)
	if err != nil || canceled.State != diagnostics.PlanCancelled || canceled.RunID != "" {
		t.Fatal("inactive cancel unavailable", canceled, err)
	}
	foreign := f.scope
	foreign.OwnerID = uuid.NewString()
	if _, err = inactive.Get(ctx, foreign, plan.ID); !errors.Is(err, diagnostics.ErrNotFound) {
		t.Fatal("inactive mode bypassed owner authority", err)
	}
}
