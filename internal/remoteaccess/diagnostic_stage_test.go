package remoteaccess

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

type diagnosticHookTransport struct {
	before func(context.Context, string)
	native NativeTransport
}

func (t diagnosticHookTransport) Run(ctx context.Context, request TransportRequest) (TransportResult, error) {
	guard, ok := ctx.Value(diagnosticStageKey{}).(diagnosticStageGuard)
	if !ok {
		return TransportResult{}, ErrDenied
	}
	wrapper := diagnosticStageGuard(func(check context.Context, stage string, hop int) error {
		t.before(check, stage)
		return guard(check, stage, hop)
	})
	return t.native.Run(context.WithValue(ctx, diagnosticStageKey{}, wrapper), request)
}

func TestDiagnosticStagesRevalidateEpochJWTGrantAndCancellationBeforeAuthentication(t *testing.T) {
	for _, mode := range []string{"clear", "jwt_epoch", "grant", "credential", "cancel", "no_renewal"} {
		t.Run(mode, func(t *testing.T) {
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			owner := uuid.NewString()
			store, err := sqlite.New(filepath.Join(t.TempDir(), "authority.db"))
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			if err = store.RunMigrations(ctx); err != nil {
				t.Fatal(err)
			}
			user := &domain.User{ID: owner, Username: owner, PasswordHash: "synthetic"}
			if err = store.CreateUser(ctx, user); err != nil {
				t.Fatal(err)
			}
			capturedSecurityEpoch := user.SecurityEpoch
			originalScope := diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: "web:" + owner, Domain: diagnostics.DomainPersonal, Generation: 1, Private: true}
			ctx = diagnostics.WithAuthority(ctx, func(check context.Context) error {
				current, e := store.GetUser(check, owner)
				if e != nil || current == nil || current.SecurityEpoch != capturedSecurityEpoch {
					return diagnostics.ErrAuthorization
				}
				return nil
			})
			service, scope, request, _ := setupServiceForOwner(t, owner)
			endpoint, auths := testSSHServer(t)
			snapshot := service.Snapshot(scope)
			route := snapshot.Routes[request.RouteID]
			server := snapshot.Servers[route.Hops[0].ServerID]
			server.Address = endpoint.Address
			server.Port = endpoint.Port
			server.HostKeys = endpoint.HostKeys
			if _, err = service.PutServer(scope, server); err != nil {
				t.Fatal(err)
			}
			identity := snapshot.Identities[route.Hops[0].IdentityID]
			identity.Username = endpoint.Username
			if _, err = service.PutIdentity(ctx, scope, identity, &Secret{Password: endpoint.Password}); err != nil {
				t.Fatal(err)
			}
			grant, err := service.PutGrant(scope, Grant{CallerID: "remote_exec", RouteID: route.ID, Capability: "exec", Enabled: true, ExpiresAt: time.Now().Add(time.Hour)})
			if err != nil {
				t.Fatal(err)
			}
			worker, key, _ := workerFixture(t)
			var authStage atomic.Bool
			var hookError atomic.Bool
			var renewals, requests atomic.Int32
			worker.transport = diagnosticHookTransport{before: func(_ context.Context, stage string) {
				if stage != "authenticate" {
					return
				}
				authStage.Store(true)
				switch mode {
				case "clear":
					if e := store.ClearHistory(context.Background(), originalScope.ConversationID); e != nil {
						hookError.Store(true)
					}
				case "jwt_epoch":
					current, e := store.GetUser(context.Background(), owner)
					if e != nil || current == nil {
						hookError.Store(true)
						return
					}
					current.PasswordHash = "new-synthetic"
					if e = store.UpdateUser(context.Background(), current); e != nil {
						hookError.Store(true)
					}
				case "grant":
					grant.Enabled = false
					if _, e := service.PutGrant(scope, grant); e != nil {
						hookError.Store(true)
					}
				case "credential":
					if _, e := service.vault.Set(context.Background(), credential.SetRequest{Name: identity.CredentialRef, Type: domain.CredentialType("ssh_identity"), Scope: domain.CredentialScopeUser, OwnerID: owner, Value: `{"password":"new-synthetic"}`}); e != nil {
						hookError.Store(true)
					}
				case "cancel":
					cancel()
				case "no_renewal":
					time.Sleep(1100 * time.Millisecond)
				}
			}}
			httpServer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				if r.URL.Path == "/renew" {
					renewals.Add(1)
				}
				worker.ServeHTTP(w, r)
			}))
			defer httpServer.Close()
			rpc, err := NewRPCTransport(httpServer.URL, key)
			if err != nil {
				t.Fatal(err)
			}
			rpc.client = httpServer.Client()
			service.transport = rpc
			revision, _, err := service.DiagnosticRouteRevision(ctx, owner, route.ID)
			if err != nil {
				t.Fatal(err)
			}
			crypt, err := config.NewEncryptor(make([]byte, 32))
			if err != nil {
				t.Fatal(err)
			}
			registry := diagnostics.NewCheckRegistry()
			if err = registry.Register(diagnostics.CheckDefinition{ID: "ssh_stage_fixture", Revision: "v2", Family: diagnostics.FamilySSH, External: true, MaxDispatches: 5, CostKnown: true, VerificationScope: diagnostics.VerifyProtocolResponse, VerifierRef: "ssh-stage-v2", ResourceRevision: func(check context.Context, _ diagnostics.Scope, _ string) (string, error) {
				current, _, e := service.DiagnosticRouteRevision(check, owner, route.ID)
				if e != nil {
					return "", e
				}
				return current, nil
			}, Run: func(check context.Context, _ diagnostics.Scope, _ string, _ *diagnostics.DispatchBudget) (diagnostics.Result, error) {
				execution, e := service.DiagnosticConnect(check, owner, route.ID, func(context.Context, Approval) (bool, error) { return true, nil })
				if e != nil {
					return diagnostics.DefaultResult(e), e
				}
				if !execution.ConnectionVerified {
					return diagnostics.DefaultResult(ErrDenied), ErrDenied
				}
				return diagnostics.Success(diagnostics.VerifyProtocolResponse, "ssh-stage-v2", time.Now()), nil
			}}); err != nil {
				t.Fatal(err)
			}
			controls, ok := store.DiagnosticRepository().(diagnostics.ControlRepository)
			if !ok {
				t.Fatal("durable controls unavailable")
			}
			plans, err := diagnostics.NewPlanService(controls, crypt, registry, func(check context.Context, s diagnostics.Scope, _ diagnostics.Plan, _ diagnostics.CheckDefinition) error {
				if e := diagnostics.CheckAuthority(check); e != nil {
					return e
				}
				generation, e := store.DiagnosticRepository().Epoch(check, s)
				if e != nil || generation != s.Generation {
					return diagnostics.ErrStaleScope
				}
				return nil
			}, diagnostics.PlanOptions{Active: true})
			if err != nil {
				t.Fatal(err)
			}
			// Race instrumentation can yield the optional 50ms local writer.
			// Retry only this pre-effect fixture admission with one stable key;
			// execution, native stages and permits are never retried.
			root, proposalKey := uuid.NewString(), uuid.NewString()
			var plan diagnostics.Plan
			for attempt := 0; attempt < 5; attempt++ {
				plan, err = plans.ProposeWithKey(ctx, originalScope, root, []diagnostics.StepRequest{{DefinitionID: "ssh_stage_fixture"}}, 0, proposalKey, strings.Repeat("a", 64))
				if !diagnosticRaceInstrumentation || !errors.Is(err, diagnostics.ErrUnavailable) {
					break
				}
				time.Sleep(5 * time.Millisecond)
			}
			if err != nil {
				t.Fatal(err)
			}
			if plan.Steps[0].ResourceRevision != revision {
				t.Fatal("native binding changed before run")
			}
			finished, runErr := plans.Execute(ctx, originalScope, plan.ID)
			if !authStage.Load() || hookError.Load() {
				t.Fatal("test did not reach post-TCP authentication boundary")
			}
			if mode == "no_renewal" {
				if runErr != nil || finished.State != diagnostics.PlanCompleted || auths.Load() != 1 || finished.Dispatches != 5 || requests.Load() != 3 {
					t.Fatalf("bounded stage protocol: %+v %v auth=%d requests=%d", finished, runErr, auths.Load(), requests.Load())
				}
			} else if auths.Load() != 0 || finished.State == diagnostics.PlanCompleted {
				t.Fatalf("revoked source sent credentials: %+v %v auth=%d", finished, runErr, auths.Load())
			}
			if renewals.Load() != 0 || requests.Load() > 3 {
				t.Fatalf("unbudgeted diagnostic control requests: total=%d renewals=%d", requests.Load(), renewals.Load())
			}
			deadline := time.Now().Add(time.Second)
			for time.Now().Before(deadline) {
				worker.mu.Lock()
				pending := len(worker.diagnosticPending)
				worker.mu.Unlock()
				if pending == 0 {
					return
				}
				time.Sleep(time.Millisecond)
			}
			t.Fatal("canceled worker retained pending stage")
		})
	}
}

func TestDiagnosticPermitsRejectForeignBindingNonceStageExpiryAndReplay(t *testing.T) {
	worker, key, _ := workerFixture(t)
	original := diagnosticChallenge{ID: uuid.NewString(), Binding: strings.Repeat("a", 64), Index: 1, Stage: "root_connect", Hop: 1, Nonce: uuid.NewString(), ExpiresAt: time.Now().UTC().Add(time.Second)}
	worker.diagnosticPending = map[string]*diagnosticPending{original.ID: {challenge: original, allowed: make(chan struct{})}}
	for _, mode := range []string{"foreign_execution", "foreign_binding", "nonce", "stage", "hop", "expired", "unsigned", "valid", "replay"} {
		t.Run(mode, func(t *testing.T) {
			challenge := original
			signingKey := key
			switch mode {
			case "foreign_execution":
				challenge.ID = uuid.NewString()
			case "foreign_binding":
				challenge.Binding = "foreign"
			case "nonce":
				challenge.Nonce = uuid.NewString()
			case "stage":
				challenge.Index = 2
				challenge.Stage = "authenticate"
			case "hop":
				challenge.Hop = 2
			case "expired":
				challenge.ExpiresAt = time.Now().Add(-time.Second)
			case "unsigned":
				signingKey = []byte("wrong")
			}
			body, err := json.Marshal(challenge)
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodPost, "/diagnostic-permit", io.NopCloser(bytes.NewReader(body)))
			request.Header.Set("X-Iulita-Signature", signature(signingKey, body))
			response := httptest.NewRecorder()
			worker.ServeHTTP(response, request)
			if mode == "valid" {
				if response.Code != http.StatusNoContent {
					t.Fatal("valid exact permit denied", response.Code)
				}
			} else if response.Code == http.StatusNoContent {
				t.Fatal("foreign/replayed permit accepted", mode)
			}
		})
	}
}

func TestDiagnosticProbeExplicitlyRejectsHostnamesAndMultipleHops(t *testing.T) {
	for _, mode := range []string{"hostname", "multiple_hops"} {
		t.Run(mode, func(t *testing.T) {
			service, scope, request, _ := setupService(t)
			snapshot := service.Snapshot(scope)
			route := snapshot.Routes[request.RouteID]
			if mode == "hostname" {
				server := snapshot.Servers[route.Hops[0].ServerID]
				server.Address = "fixture.example"
				if _, err := service.PutServer(scope, server); err != nil {
					t.Fatal(err)
				}
			} else {
				server := snapshot.Servers[route.Hops[0].ServerID]
				server.ID = ""
				server.Address = "127.0.0.2"
				added, err := service.PutServer(scope, server)
				if err != nil {
					t.Fatal(err)
				}
				route.Hops = append(route.Hops, Hop{ServerID: added.ID, IdentityID: route.Hops[0].IdentityID})
				route, err = service.PutRoute(scope, route)
				if err != nil {
					t.Fatal(err)
				}
			}
			if _, err := service.PutGrant(scope, Grant{CallerID: "remote_exec", RouteID: route.ID, Capability: "exec", Enabled: true, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
				t.Fatal(err)
			}
			if _, _, err := service.DiagnosticRouteRevision(context.Background(), scope.OwnerID, route.ID); !errors.Is(err, ErrDiagnosticRouteUnsupported) {
				t.Fatal("unsupported active route admitted", err)
			}
			if _, ok := service.Snapshot(scope).Routes[route.ID]; !ok {
				t.Fatal("passive route metadata unavailable")
			}
		})
	}
}
