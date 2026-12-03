package channel_test

import (
	"context"
	"errors"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

func requestFixture(t *testing.T) (*sqlite.Store, *diagnostics.Service, context.Context, *channel.DiagnosticRequest, diagnostics.Scope) {
	t.Helper()
	store, err := sqlite.New(filepath.Join(t.TempDir(), "diagnostic.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	ctx := context.Background()
	if err = store.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	owner := uuid.NewString()
	if err = store.CreateUser(ctx, &domain.User{ID: owner, Username: owner}); err != nil {
		t.Fatal(err)
	}
	cipher, err := config.NewEncryptor(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	service, err := diagnostics.NewService(store.DiagnosticRepository(), cipher, diagnostics.Options{Observe: true, Persist: true, Explain: true, FlushInterval: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	service.Start(ctx)
	t.Cleanup(func() {
		closeCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		if closeErr := service.Close(closeCtx); closeErr != nil {
			t.Error(closeErr)
		}
	})
	ctx, request := channel.BeginDiagnosticRequest(ctx, service, channel.IncomingMessage{ChatID: "web:" + owner, ResolvedUserID: owner, ChannelType: "web", ProvenPrivateRoute: true})
	scope, ok := diagnostics.ScopeFrom(ctx)
	if !ok || scope.Generation == 0 {
		t.Fatal("uncaptured native scope")
	}
	return store, service, ctx, request, scope
}

func deliveryPage(t *testing.T, service *diagnostics.Service, scope diagnostics.Scope, want int) []diagnostics.Observation {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); {
		page, err := service.List(context.Background(), scope, diagnostics.Query{Limit: 30}, "")
		if err == nil {
			items := make([]diagnostics.Observation, 0, len(page.Items))
			for i := range page.Items {
				if page.Items[i].Family == diagnostics.FamilyDelivery && page.Items[i].Sequence > 1 {
					items = append(items, page.Items[i])
				}
			}
			if len(items) == want {
				return items
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("terminal delivery observations unavailable")
	return nil
}

func TestDeliveryProofRequiresNativeAcknowledgement(t *testing.T) {
	_, service, ctx, request, scope := requestFixture(t)
	defer request.Finish(nil)
	if err := channel.DiagnosticDelivery(ctx, "socket_write", func(context.Context) (bool, error) { return false, nil }); err != nil {
		t.Fatal(err)
	}
	if err := channel.DiagnosticDelivery(ctx, "provider_send", func(context.Context) (bool, error) { return true, nil }); err != nil {
		t.Fatal(err)
	}
	transportErr := errors.New("PRIVATE_TEXT_TOKEN_COORDINATES_55_37")
	if err := channel.DiagnosticDelivery(ctx, "provider_timeout", func(context.Context) (bool, error) { return false, transportErr }); !errors.Is(err, transportErr) {
		t.Fatal(err)
	}
	items := deliveryPage(t, service, scope, 3)
	for i := range items {
		item := &items[i]
		switch item.Action {
		case "socket_write":
			if item.Result.Outcome == diagnostics.OutcomeSucceeded || item.Result.Verification == diagnostics.VerificationVerified {
				t.Fatal("socket write claimed client receipt")
			}
		case "provider_send":
			if item.Result.Outcome != diagnostics.OutcomeSucceeded || item.Result.VerificationScope != diagnostics.VerifyProviderAck {
				t.Fatal("native receipt lost")
			}
		case "provider_timeout":
			if item.Result.Outcome != diagnostics.OutcomeUnknown || item.Result.Cause == nil || item.Result.Cause.Code != "delivery_unconfirmed" {
				t.Fatal("unknown effect misclassified")
			}
		default:
			t.Fatalf("unexpected invocation %q", item.Action)
		}
	}
}

func TestCapturedDeliveryRejectsClearAndRevocation(t *testing.T) {
	for _, mutation := range []string{"clear", "revoke"} {
		t.Run(mutation, func(t *testing.T) {
			store, _, ctx, request, scope := requestFixture(t)
			if mutation == "clear" {
				if err := store.ClearHistory(ctx, scope.ConversationID); err != nil {
					t.Fatal(err)
				}
			} else {
				user, err := store.GetUser(ctx, scope.OwnerID)
				if err != nil {
					t.Fatal(err)
				}
				user.Disabled = true
				if err = store.UpdateUser(ctx, user); err != nil {
					t.Fatal(err)
				}
			}
			called := false
			err := request.Delivery(ctx, "final_response", func(context.Context) (bool, error) { called = true; return true, nil })
			if err == nil || called {
				t.Fatal("stale plaintext was published")
			}
			// The processing layer may call Begin again after a queue; it must
			// retain this original generation rather than adopting the new one.
			_, reused := channel.BeginDiagnosticRequest(ctx, diagnostics.ServiceFrom(ctx), channel.IncomingMessage{ChatID: scope.ConversationID, ResolvedUserID: scope.OwnerID, Diagnostics: request})
			if reused != request || reused.Guard(ctx) == nil {
				t.Fatal("queued request rebound stale authority")
			}
		})
	}
}

func TestLocalPublicationAcknowledgesOnlyCommittedUI(t *testing.T) {
	_, service, ctx, request, scope := requestFixture(t)
	defer request.Finish(nil)
	committed := false
	if err := channel.DiagnosticLocalDelivery(ctx, "console_commit", func() error { committed = true; return nil }); err != nil {
		t.Fatal(err)
	}
	items := deliveryPage(t, service, scope, 1)
	if !committed || items[0].Result.EffectKind != diagnostics.EffectLocalWrite || items[0].Result.VerificationScope != diagnostics.VerifyAcceptancePredicate {
		t.Fatal("local UI mutation mislabeled as remote receipt")
	}
}

type diagnosticHTTPFixture func(*http.Request) (*http.Response, error)

func (f diagnosticHTTPFixture) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func TestHTTPAdmissionRevalidatesAfterSerialization(t *testing.T) {
	store, _, ctx, request, scope := requestFixture(t)
	nativeCalls := 0
	client := channel.DiagnosticHTTPClient(&http.Client{Transport: diagnosticHTTPFixture(func(*http.Request) (*http.Response, error) {
		nativeCalls++
		return nil, errors.New("unexpected native admission")
	})})
	err := request.Delivery(ctx, "late_send", func(work context.Context) (bool, error) {
		// Simulate a clear while the transport library serializes a body.
		if clearErr := store.ClearHistory(work, scope.ConversationID); clearErr != nil {
			return false, clearErr
		}
		req, buildErr := http.NewRequestWithContext(work, http.MethodPost, "https://synthetic.invalid/messages", http.NoBody)
		if buildErr != nil {
			return false, buildErr
		}
		response, sendErr := client.Do(req)
		if response != nil {
			response.Body.Close()
		}
		return false, sendErr
	})
	if err == nil || nativeCalls != 0 {
		t.Fatal("cleared plaintext reached HTTP admission")
	}
}
