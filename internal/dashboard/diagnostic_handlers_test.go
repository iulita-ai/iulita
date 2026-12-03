package dashboard

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
	"github.com/iulita-ai/iulita/internal/auth"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

func TestDiagnosticAPIExactOwnerScopeAndClear(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	for _, owner := range []string{"019a0000-0000-7000-8000-000000000001", "019a0000-0000-7000-8000-000000000002"} {
		if err = store.CreateUser(ctx, &domain.User{ID: owner, Username: owner, PasswordHash: "synthetic"}); err != nil {
			t.Fatal(err)
		}
	}
	cipher, _ := config.NewEncryptor(bytes.Repeat([]byte{9}, 32))
	opts := diagnostics.DefaultOptions()
	opts.Observe, opts.Persist, opts.Explain = true, true, true
	opts.FlushInterval = time.Millisecond
	svc, err := diagnostics.NewService(store.DiagnosticRepository(), cipher, opts)
	if err != nil {
		t.Fatal(err)
	}
	svc.Start(ctx)
	defer svc.Close(ctx)
	bound, err := svc.BindScope(ctx, diagnostics.Scope{OwnerID: "019a0000-0000-7000-8000-000000000001", CallerID: "019a0000-0000-7000-8000-000000000001", ConversationID: "web:019a0000-0000-7000-8000-000000000001", Domain: diagnostics.DomainPersonal, Private: true})
	if err != nil {
		t.Fatal(err)
	}
	bound, o := diagnostics.Begin(bound, diagnostics.FamilySSH, "invoke")
	r := diagnostics.Result{Outcome: diagnostics.OutcomeFailed, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationUnverified, Cause: &diagnostics.Cause{Category: diagnostics.CategoryAuthentication, Code: "authentication_rejected", Hop: 2}}
	diagnostics.End(bound, o, r)
	scope, _ := diagnostics.ScopeFrom(bound)
	deadline := time.Now().Add(time.Second)
	for {
		record, e := svc.Read(ctx, scope, o.AttemptID)
		if e == nil && record.Result.Cause != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("journal did not flush")
		}
		time.Sleep(time.Millisecond)
	}
	s := &Server{diagnostics: svc}
	request := func(owner, role, path string, want int) []byte {
		t.Helper()
		app := fiber.New()
		app.Use(func(c *fiber.Ctx) error {
			if owner != "" {
				c.Locals(auth.ContextKeyUser, &auth.Claims{UserID: owner, Role: domain.UserRole(role)})
			}
			return c.Next()
		})
		app.Get("/api/diagnostics", s.handleDiagnostics)
		app.Get("/api/diagnostics/:id", s.handleDiagnostic)
		res, e := app.Test(httptest.NewRequest("GET", path, http.NoBody))
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		b, _ := io.ReadAll(res.Body)
		if res.StatusCode != want || res.Header.Get("Cache-Control") != "no-store" || res.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Fatalf("%d %s", res.StatusCode, b)
		}
		return b
	}
	body := request("019a0000-0000-7000-8000-000000000001", "user", "/api/diagnostics/"+o.AttemptID, 200)
	var got diagnostics.Observation
	if json.Unmarshal(body, &got) != nil || got.Result.Cause.Code != "authentication_rejected" {
		t.Fatal(string(body))
	}
	for _, identity := range []struct{ owner, role string }{{"019a0000-0000-7000-8000-000000000002", "user"}, {"019a0000-0000-7000-8000-000000000002", "admin"}, {"", ""}} {
		want := 404
		if identity.owner == "" {
			want = 401
		}
		body = request(identity.owner, identity.role, "/api/diagnostics/"+o.AttemptID+"?conversation_id=web:019a0000-0000-7000-8000-000000000001&owner=019a0000-0000-7000-8000-000000000001", want)
		if strings.Contains(string(body), "authentication_rejected") {
			t.Fatal("foreign diagnostic leaked")
		}
	}
	if err = store.ClearHistory(ctx, "web:019a0000-0000-7000-8000-000000000001"); err != nil {
		t.Fatal(err)
	}
	request("019a0000-0000-7000-8000-000000000001", "user", "/api/diagnostics/"+o.AttemptID, 404)
	body = request("019a0000-0000-7000-8000-000000000001", "user", "/api/diagnostics", 200)
	if strings.Contains(string(body), o.AttemptID) {
		t.Fatal("cleared diagnostic restored")
	}
}
