package remoteaccess

import (
	"context"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
)

type diagnosticControls struct {
	mu      sync.Mutex
	records map[string]diagnostics.ControlRecord
}

func (c *diagnosticControls) CreateControl(_ context.Context, r diagnostics.ControlRecord) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.records[r.ID]; ok {
		return diagnostics.ErrInvalid
	}
	c.records[r.ID] = r
	return nil
}
func (c *diagnosticControls) GetControl(_ context.Context, s diagnostics.Scope, id string) (diagnostics.ControlRecord, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	r, ok := c.records[id]
	if !ok || r.Scope != s {
		return diagnostics.ControlRecord{}, diagnostics.ErrNotFound
	}
	return r, nil
}
func (c *diagnosticControls) CompareAndSwapControl(_ context.Context, s diagnostics.Scope, id string, version uint64, r diagnostics.ControlRecord) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	old, ok := c.records[id]
	if !ok || old.Scope != s {
		return false, diagnostics.ErrNotFound
	}
	if old.Revision != version {
		return false, nil
	}
	c.records[id] = r
	return true, nil
}

func TestDiagnosticConnectUsesWorkerAndNativeGrantWithoutRemoteCommand(t *testing.T) {
	for _, mode := range []string{"bounded", "local_native", "missing_grant", "revoked_confirmation", "insufficient_budget"} {
		t.Run(mode, func(t *testing.T) {
			service, scope, request, _ := setupService(t)
			endpoint, auths := testSSHServer(t)
			route := service.Snapshot(scope).Routes[request.RouteID]
			server := service.Snapshot(scope).Servers[route.Hops[0].ServerID]
			server.Address = endpoint.Address
			server.Port = endpoint.Port
			server.HostKeys = endpoint.HostKeys
			if _, err := service.PutServer(scope, server); err != nil {
				t.Fatal(err)
			}
			identity := service.Snapshot(scope).Identities[route.Hops[0].IdentityID]
			identity.Username = endpoint.Username
			if _, err := service.PutIdentity(context.Background(), scope, identity, &Secret{Password: endpoint.Password}); err != nil {
				t.Fatal(err)
			}
			if mode != "missing_grant" {
				if _, err := service.PutGrant(scope, Grant{CallerID: "remote_exec", RouteID: route.ID, Capability: "exec", Enabled: true, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
					t.Fatal(err)
				}
			}
			worker, key, _ := workerFixture(t)
			worker.transport = NativeTransport{}
			httpServer := httptest.NewTLSServer(worker)
			defer httpServer.Close()
			rpc, err := NewRPCTransport(httpServer.URL, key)
			if err != nil {
				t.Fatal(err)
			}
			rpc.client = httpServer.Client()
			service.transport = rpc
			if mode == "local_native" {
				service.transport = NativeTransport{}
			}
			if mode == "missing_grant" {
				if _, _, err = service.DiagnosticRouteRevision(context.Background(), scope.OwnerID, route.ID); err == nil {
					t.Fatal("missing remote_exec grant accepted")
				}
				if auths.Load() != 0 {
					t.Fatal("native grant check authenticated")
				}
				return
			}
			revision, maximum, err := service.DiagnosticRouteRevision(context.Background(), scope.OwnerID, route.ID)
			if err != nil || maximum != 5 {
				t.Fatal(revision, maximum, err)
			}
			crypt, err := config.NewEncryptor(make([]byte, 32))
			if err != nil {
				t.Fatal(err)
			}
			registry := diagnostics.NewCheckRegistry()
			maxDispatches := 5
			if mode == "insufficient_budget" {
				maxDispatches = 2
			}
			var execution Execution
			if err = registry.Register(diagnostics.CheckDefinition{ID: "ssh_fixture", Revision: "v1", Family: diagnostics.FamilySSH, External: true, MaxDispatches: maxDispatches, CostKnown: true, VerificationScope: diagnostics.VerifyProtocolResponse, VerifierRef: "ssh-fixture-v1", ResourceRevision: func(context.Context, diagnostics.Scope, string) (string, error) { return revision, nil }, Run: func(ctx context.Context, _ diagnostics.Scope, _ string, _ *diagnostics.DispatchBudget) (diagnostics.Result, error) {
				execution, err = service.DiagnosticConnect(ctx, scope.OwnerID, route.ID, func(context.Context, Approval) (bool, error) {
					if mode == "revoked_confirmation" {
						service.SetEnabled(false)
					}
					return true, nil
				})
				if err != nil {
					return diagnostics.DefaultResult(err), err
				}
				if !execution.ConnectionVerified {
					return diagnostics.DefaultResult(ErrDenied), ErrDenied
				}
				return diagnostics.Success(diagnostics.VerifyProtocolResponse, "ssh-fixture-v1", time.Now()), nil
			}}); err != nil {
				t.Fatal(err)
			}
			controls := &diagnosticControls{records: map[string]diagnostics.ControlRecord{}}
			plans, err := diagnostics.NewPlanService(controls, crypt, registry, func(context.Context, diagnostics.Scope, diagnostics.Plan, diagnostics.CheckDefinition) error {
				return nil
			}, diagnostics.PlanOptions{Active: true})
			if err != nil {
				t.Fatal(err)
			}
			diagnosticScope := diagnostics.Scope{OwnerID: scope.OwnerID, CallerID: scope.OwnerID, ConversationID: "fixture-conversation", Domain: diagnostics.DomainPersonal, Generation: 1, Private: true}
			plan, err := plans.Propose(context.Background(), diagnosticScope, "fixture-root", []diagnostics.StepRequest{{DefinitionID: "ssh_fixture"}}, 0)
			if err != nil {
				t.Fatal(err)
			}
			result, err := plans.Execute(context.Background(), diagnosticScope, plan.ID)
			if err != nil {
				t.Fatal(err)
			}
			if mode == "bounded" || mode == "local_native" {
				expected := 5
				if mode == "local_native" {
					expected = 2
				}
				if result.State != diagnostics.PlanCompleted || result.Dispatches != expected || auths.Load() != 1 || !execution.ConnectionVerified || execution.ExitCode != nil {
					t.Fatalf("worker connectivity result=%+v execution=%+v auths=%d", result, execution, auths.Load())
				}
			} else if result.State == diagnostics.PlanCompleted || auths.Load() != 0 {
				t.Fatalf("denied diagnostic authenticated: %+v auths=%d", result, auths.Load())
			}
			duplicate, err := plans.Execute(context.Background(), diagnosticScope, plan.ID)
			if err != nil || duplicate.RunID != result.RunID || auths.Load() > 1 {
				t.Fatal("connectivity probe replayed", err)
			}
		})
	}
}
