package diagnosticruntime

import (
	"context"
	"net/http"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	googleclient "github.com/iulita-ai/iulita/internal/skill/google"
	slackclient "github.com/iulita-ai/iulita/internal/skill/slack"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
	"go.uber.org/zap"
	"golang.org/x/oauth2"
)

type revokingRefreshStore struct {
	*sqlite.Store
	denied *atomic.Bool
}

func (s revokingRefreshStore) BeginOAuthRefresh(ctx context.Context, grant credential.OAuthGrant) (string, error) {
	run, err := s.Store.BeginOAuthRefresh(ctx, grant)
	if err == nil {
		s.denied.Store(true)
	}
	return run, err
}

func TestNativeRefreshRejectedBeforeTransportReleasesOnlyUnsentFence(t *testing.T) {
	for _, name := range []string{"google", "slack"} {
		t.Run(name, func(t *testing.T) {
			fixture := runtimeFixture(t, nil)
			var denied atomic.Bool
			store := revokingRefreshStore{Store: fixture.store, denied: &denied}
			transport := &tokenTransport{slack: name == "slack"}
			client := &http.Client{Transport: transport}
			ctx := context.WithValue(context.Background(), oauth2.HTTPClient, client)
			ctx = diagnostics.WithAuthority(ctx, func(context.Context) error {
				if denied.Load() {
					return diagnostics.ErrAuthorization
				}
				return nil
			})
			var refresh func(context.Context) error
			var accountID int64
			if name == "google" {
				account := &domain.GoogleAccount{UserID: fixture.scope.OwnerID, AccountEmail: "synthetic@example.test", EncryptedAccessToken: "expired", EncryptedRefreshToken: "synthetic-refresh", TokenExpiry: time.Now().Add(-time.Hour), Scopes: "read"}
				if err := store.SaveGoogleAccount(ctx, account); err != nil {
					t.Fatal(err)
				}
				accountID = account.ID
				native := googleclient.NewClient("fixture-client", "fixture-secret", "https://fixture.example", store, nil, zap.NewNop())
				refresh = func(ctx context.Context) error {
					return native.DiagnosticRefresh(ctx, fixture.scope.OwnerID, strconv.FormatInt(account.ID, 10))
				}
			} else {
				account := &domain.SlackAccount{UserID: fixture.scope.OwnerID, SlackUserID: "synthetic-user", TeamID: "synthetic-team", EncryptedAccessToken: "expired", EncryptedRefreshToken: "synthetic-refresh", TokenExpiry: time.Now().Add(-time.Hour), Scopes: "read"}
				if err := store.SaveSlackAccount(ctx, account); err != nil {
					t.Fatal(err)
				}
				accountID = account.ID
				native := slackclient.NewClient(slackclient.ClientOptions{ClientID: "fixture-client", ClientSecret: "fixture-secret", Store: store, HTTPClient: client}) // # gitleaks:allow -- synthetic local OAuth fixture, never a provider credential
				refresh = func(ctx context.Context) error {
					return native.DiagnosticRefresh(ctx, fixture.scope.OwnerID, strconv.FormatInt(account.ID, 10))
				}
			}
			registry := diagnostics.NewCheckRegistry()
			if err := registry.Register(diagnostics.CheckDefinition{ID: "native_token_check", Revision: "v1", Family: diagnostics.FamilyDiagnostic, External: true, MaxDispatches: 2, CostKnown: true, VerificationScope: diagnostics.VerifyResourceReadback, VerifierRef: "synthetic-token-v1", ResourceRevision: func(context.Context, diagnostics.Scope, string) (string, error) { return "grant-v1", nil }, Run: func(ctx context.Context, _ diagnostics.Scope, _ string, _ *diagnostics.DispatchBudget) (diagnostics.Result, error) {
				err := refresh(ctx)
				return diagnostics.DefaultResult(err), err
			}}); err != nil {
				t.Fatal(err)
			}
			control, ok := store.DiagnosticRepository().(diagnostics.ControlRepository)
			if !ok {
				t.Fatal("durable control unavailable")
			}
			plans, err := diagnostics.NewPlanService(control, fixture.deps.Cipher, registry, func(ctx context.Context, _ diagnostics.Scope, _ diagnostics.Plan, _ diagnostics.CheckDefinition) error {
				return diagnostics.CheckAuthority(ctx)
			}, diagnostics.PlanOptions{Active: true})
			if err != nil {
				t.Fatal(err)
			}
			defer plans.Close()
			plan, err := plans.Propose(ctx, fixture.scope, "synthetic-root", []diagnostics.StepRequest{{DefinitionID: "native_token_check"}}, 0)
			if err != nil {
				t.Fatal(err)
			}
			finished, err := plans.Execute(ctx, fixture.scope, plan.ID)
			if err != nil {
				t.Fatal(err)
			}
			blocked, readErr := store.OAuthRefreshBlocked(context.Background(), name, fixture.scope.OwnerID, accountID)
			if readErr != nil || blocked || transport.calls.Load() != 0 || finished.Dispatches != 0 {
				t.Fatalf("unsent refresh stranded fence=%t sends=%d dispatches=%d err=%v", blocked, transport.calls.Load(), finished.Dispatches, readErr)
			}
		})
	}
}
