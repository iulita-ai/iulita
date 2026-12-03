package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnosticruntime"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/metrics"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
	"go.uber.org/zap"
)

type diagnosticHTTPFixture struct {
	store   *sqlite.Store
	server  *Server
	app     *fiber.App
	service *diagnostics.Service
	owner   string
	scope   diagnostics.Scope
	attempt string
}

func newDiagnosticHTTPFixture(t *testing.T) *diagnosticHTTPFixture {
	t.Helper()
	ctx := context.Background()
	store, err := sqlite.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if closeErr := store.Close(); closeErr != nil {
			t.Error(closeErr)
		}
	})
	if err = store.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	owner := uuid.NewString()
	if err = store.CreateUser(ctx, &domain.User{ID: owner, Username: owner, Role: domain.RoleAdmin, SecurityEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	cipher, err := config.NewEncryptor(bytes.Repeat([]byte{27}, 32))
	if err != nil {
		t.Fatal(err)
	}
	options := diagnostics.DefaultOptions()
	options.Observe = true
	options.Persist = true
	options.Explain = true
	options.Active = true
	options.Recovery = true
	options.FlushInterval = time.Millisecond
	service, err := diagnostics.NewService(store.DiagnosticRepository(), cipher, options)
	if err != nil {
		t.Fatal(err)
	}
	service.Start(ctx)
	t.Cleanup(func() {
		if closeErr := service.Close(ctx); closeErr != nil {
			t.Error(closeErr)
		}
	})
	bound, err := service.BindScope(ctx, diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: "web:" + owner, Domain: diagnostics.DomainPersonal, Private: true})
	if err != nil {
		t.Fatal(err)
	}
	bound, observation := diagnostics.Begin(bound, diagnostics.FamilyStorage, "invoke")
	diagnostics.End(bound, observation, diagnostics.DefaultResult(nil))
	scope, _ := diagnostics.ScopeFrom(bound)
	deadline := time.Now().Add(time.Second)
	for {
		if _, readErr := service.Read(ctx, scope, observation.AttemptID); readErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("journal unavailable")
		}
		time.Sleep(time.Millisecond)
	}
	runtime, err := diagnosticruntime.New(diagnosticruntime.Dependencies{Repository: store.DiagnosticRepository(), Cipher: cipher, AuthorizeScope: func(ctx context.Context, s diagnostics.Scope) error {
		user, readErr := store.GetUser(ctx, s.OwnerID)
		if readErr != nil || user == nil || user.Disabled {
			return diagnostics.ErrNotFound
		}
		return nil
	}}, diagnosticruntime.Options{Active: true, Recovery: true})
	if err != nil {
		t.Fatal(err)
	}
	server := New(Config{Store: store, Diagnostics: service, DiagnosticRuntime: runtime, DiagnosticMetrics: metrics.NewDiagnosticMetrics(service), AuthService: auth.NewService(store, testJWTSecret, time.Hour, time.Hour), Logger: zap.NewNop()})
	return &diagnosticHTTPFixture{store: store, server: server, app: server.app, service: service, owner: owner, scope: scope, attempt: observation.AttemptID}
}

func (f *diagnosticHTTPFixture) request(t *testing.T, method, path, body string, epoch uint64, headers map[string]string) (status int, bodyBytes []byte) {
	t.Helper()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, auth.Claims{UserID: f.owner, Role: domain.RoleAdmin, SecurityEpoch: epoch, RegisteredClaims: jwt.RegisteredClaims{ExpiresAt: jwt.NewNumericDate(time.Now().Add(time.Hour))}}).SignedString([]byte(testJWTSecret))
	if err != nil {
		t.Fatal(err)
	}
	request := httptest.NewRequest(method, "http://localhost"+path, strings.NewReader(body))
	request.Header.Set("Authorization", "Bearer "+token)
	if method == http.MethodPost {
		request.Header.Set("Content-Type", "application/json")
	}
	for key, value := range headers {
		request.Header.Set(key, value)
	}
	response, err := f.app.Test(request, 10000)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	if response.Header.Get("Cache-Control") != "no-store" || response.Header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatal("private response cache boundary missing")
	}
	return response.StatusCode, data
}

func TestDiagnosticRegisteredSecurityBoundaries(t *testing.T) {
	f := newDiagnosticHTTPFixture(t)
	for _, tc := range []struct {
		name    string
		epoch   uint64
		headers map[string]string
		want    int
	}{
		{"cross origin", 1, map[string]string{"Origin": "https://elsewhere.invalid"}, 403},
		{"fetch cross site", 1, map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"cookie only", 1, map[string]string{"Authorization": "", "Cookie": "access_token=synthetic"}, 401},
		{"form", 1, map[string]string{"Content-Type": "application/x-www-form-urlencoded"}, 415},
		{"stale epoch", 2, nil, 401},
		{"legacy mutation", 0, nil, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			status, data := f.request(t, "POST", "/api/diagnostics/plans", `{}`, tc.epoch, tc.headers)
			if status != tc.want {
				t.Fatalf("status=%d body=%s", status, data)
			}
		})
	}
	status, data := f.request(t, "GET", "/api/diagnostics/metrics", "", 1, nil)
	if status != 200 || !bytes.Contains(data, []byte("iulita_diagnostics_")) {
		t.Fatalf("scrape=%d %s", status, data)
	}
	user, err := f.store.GetUser(context.Background(), f.owner)
	if err != nil {
		t.Fatal(err)
	}
	user.Role = domain.RoleRegular
	if err = f.store.UpdateUser(context.Background(), user); err != nil {
		t.Fatal(err)
	}
	status, data = f.request(t, "GET", "/api/diagnostics/metrics", "", 1, nil)
	if status != 403 {
		t.Fatalf("stale admin role accepted=%d %s", status, data)
	}
}

func TestDiagnosticPlanHTTPIdempotenceAndExportErasure(t *testing.T) {
	f := newDiagnosticHTTPFixture(t)
	body := `{"target":{},"intent":"inspect","idempotency_key":"` + uuid.NewString() + `"}`
	status, data := f.request(t, "POST", "/api/diagnostics/plans", body, 1, map[string]string{"Origin": "http://localhost"})
	if status != 201 {
		t.Fatalf("propose=%d %s", status, data)
	}
	var first diagnostics.Plan
	if err := json.Unmarshal(data, &first); err != nil {
		t.Fatal(err)
	}
	status, data = f.request(t, "POST", "/api/diagnostics/plans", body, 1, nil)
	var duplicate diagnostics.Plan
	if err := json.Unmarshal(data, &duplicate); err != nil {
		t.Fatal(err)
	}
	if status != 201 || duplicate.ID != first.ID || duplicate.Hash != first.Hash {
		t.Fatal("proposal replay created another plan")
	}
	execute := `{"expected_hash":"` + first.Hash + `","expected_revision":1,"idempotency_key":"` + uuid.NewString() + `"}`
	status, data = f.request(t, "POST", "/api/diagnostics/plans/"+first.ID+"/execute", execute, 1, nil)
	if status != 200 {
		t.Fatalf("execute=%d %s", status, data)
	}
	status, data = f.request(t, "POST", "/api/diagnostics/plans/"+first.ID+"/execute", execute, 1, nil)
	if status != 200 {
		t.Fatalf("execute replay=%d %s", status, data)
	}
	status, data = f.request(t, "POST", "/api/diagnostics/exports/preview", `{"operation_id":"`+f.attempt+`"}`, 1, nil)
	if status != 200 {
		t.Fatalf("preview=%d %s", status, data)
	}
	var preview struct {
		ExpectedHash    string `json:"expected_hash"`
		ScopeGeneration uint64 `json:"scope_generation"`
	}
	if err := json.Unmarshal(data, &preview); err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte(`"originals_included":true`)) || bytes.Contains(data, []byte(testJWTSecret)) {
		t.Fatal("export included originals")
	}
	if err := f.store.ClearHistory(context.Background(), f.scope.ConversationID); err != nil {
		t.Fatal(err)
	}
	export := `{"selection":{"operation_id":"` + f.attempt + `"},"expected_hash":"` + preview.ExpectedHash + `","expected_generation":1}`
	status, data = f.request(t, "POST", "/api/diagnostics/exports", export, 1, nil)
	if status != 404 && status != 409 {
		t.Fatalf("erased export accepted=%d %s", status, data)
	}
	status, data = f.request(t, "POST", "/api/diagnostics/plans/"+first.ID+"/execute", execute, 1, nil)
	if status != 404 {
		t.Fatalf("erased plan accepted=%d %s", status, data)
	}
}

type epochRevokingPlanner struct {
	DiagnosticPlanner
	revoke func()
}

func (p epochRevokingPlanner) Execute(ctx context.Context, scope diagnostics.Scope, id, hash string, revision uint64, key string) (diagnostics.Plan, error) {
	p.revoke()
	return diagnostics.Plan{ID: id, Hash: hash, Revision: revision}, nil
}

func TestDiagnosticResponseRechecksCapturedJWTEpoch(t *testing.T) {
	fixture := newDiagnosticHTTPFixture(t)
	fixture.server.diagnosticRuntime = epochRevokingPlanner{DiagnosticPlanner: fixture.server.diagnosticRuntime, revoke: func() {
		user, err := fixture.store.GetUser(context.Background(), fixture.owner)
		if err != nil {
			t.Fatal(err)
		}
		user.SecurityEpoch++
		if err = fixture.store.UpdateUser(context.Background(), user); err != nil {
			t.Fatal(err)
		}
	}}
	status, data := fixture.request(t, "POST", "/api/diagnostics/plans/"+uuid.NewString()+"/execute", `{"expected_hash":"server-hash","expected_revision":1,"idempotency_key":"`+uuid.NewString()+`"}`, 1, nil)
	if status != 404 || bytes.Contains(data, []byte("server-hash")) {
		t.Fatalf("revoked JWT released private control state=%d %s", status, data)
	}
}

func TestDiagnosticCapabilitiesExplainsOnlyClosedAvailabilityReasons(t *testing.T) {
	fixture := newDiagnosticHTTPFixture(t)
	fixture.server.diagnosticRuntime = nil
	options := diagnostics.DefaultOptions()
	options.Observe = true
	options.Explain = true
	transient, serviceErr := diagnostics.NewService(fixture.store.DiagnosticRepository(), nil, options)
	if serviceErr != nil {
		t.Fatal(serviceErr)
	}
	t.Cleanup(func() {
		if closeErr := transient.Close(context.Background()); closeErr != nil {
			t.Error(closeErr)
		}
	})
	fixture.server.diagnostics = transient

	base := config.DefaultConfig(&config.Paths{DataDir: t.TempDir()})
	fixture.server.configStore = config.NewStore(base, nil, nil, nil, zap.NewNop())
	for _, reason := range []string{"encryption_unavailable", "disabled_by_configuration", "PRIVATE-SOURCE-CANARY"} {
		base.Diagnostics.UnavailableReason = reason
		status, data := fixture.request(t, "GET", "/api/diagnostics/capabilities", "", 1, nil)
		if status != 200 || bytes.Contains(data, []byte("PRIVATE-SOURCE-CANARY")) {
			t.Fatalf("availability projection invalid=%d %s", status, data)
		}
		expected := reason
		if reason == "PRIVATE-SOURCE-CANARY" {
			expected = "runtime_unavailable"
		}
		if !bytes.Contains(data, []byte(`"unavailable_reason":"`+expected+`"`)) {
			t.Fatalf("availability reason missing=%s", data)
		}
	}
	if _, readErr := transient.Read(context.Background(), fixture.scope, fixture.attempt); !errors.Is(readErr, diagnostics.ErrUnavailable) {
		t.Fatalf("no-vault history became available: %v", readErr)
	}

}
