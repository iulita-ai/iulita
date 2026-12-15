package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/mcpclient"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
)

func TestMCPConnectionDiagnosticsThroughChat(t *testing.T) {
	service, sc, _ := newConfirmationService(t)
	sc.CallerID, sc.ConversationID = "main", "private"
	ctx := interact.WithConfirmer(mcpclient.WithScope(context.Background(), sc), outcomeConfirmer{})

	invoke := func(name string, input json.RawMessage) mcpclient.Connection {
		t.Helper()
		result, err := skill.Invoke(ctx, New(service, name), input)
		if err != nil {
			t.Fatal(err)
		}
		d := result.Diagnostic
		if d == nil || !d.Confirmed(diagnostics.VerifyAcceptancePredicate) || d.EffectKind != diagnostics.EffectLocalWrite || d.EffectState != diagnostics.EffectConfirmed {
			t.Errorf("%s %s: missing verified local write: %+v", name, input, d)
		}
		var c mcpclient.Connection
		if err := json.Unmarshal([]byte(result.Text), &c); err != nil {
			t.Fatal(err)
		}
		if c.Endpoint != "" || c.CatalogIncluded || c.Items != nil {
			t.Fatal("private connection details returned to the model")
		}
		return c
	}

	draft := invoke("connection_draft", json.RawMessage(`{"label":"Chat","data_domain":"personal","endpoint":"https://fixture.example/chat"}`))
	if draft.ID == "" || draft.Desired != "draft" || draft.Health != "stopped" || !draft.CheckedAt.IsZero() {
		t.Fatal("expected a saved draft without discovery")
	}
	for _, step := range []struct{ action, desired, health string }{
		{"connect", "enabled", "ready"},
		{"reconnect", "enabled", "ready"},
		{"check", "enabled", "ready"},
		{"refresh_catalog", "enabled", "ready"},
		{"disconnect", "disabled", "stopped"},
	} {
		input, err := json.Marshal(map[string]string{"connection_id": draft.ID, "action": step.action})
		if err != nil {
			t.Fatal(err)
		}
		c := invoke("connection_action", input)
		if c.ID != draft.ID || c.Desired != step.desired || c.Health != step.health {
			t.Fatalf("%s: unexpected connection state %s/%s", step.action, c.Desired, c.Health)
		}
	}
}

func TestMCPConnectionRequiresMatchingEvidence(t *testing.T) {
	s := &Skill{Action: "connection_action"}
	input := json.RawMessage(`{"connection_id":"fixture","action":"connect"}`)
	checked := time.Now().UTC()
	for _, tc := range []struct {
		name, id, desired, health, code string
	}{
		{"wrong connection", "other", "enabled", "ready", ""},
		{"checked draft", "fixture", "draft", "ready", ""},
		{"discovery failed", "fixture", "enabled", "degraded", "discovery_failed"},
		{"authentication required", "fixture", "enabled", "degraded", "auth_required"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text, err := encode(mcpclient.Connection{ID: tc.id, Desired: tc.desired, Health: tc.health, ErrorCode: tc.code, Revision: 3, Generation: 2, CheckedAt: checked})
			if err != nil {
				t.Fatal(err)
			}
			d := s.DiagnosticResult(context.Background(), input, text, nil)
			if d == nil || d.Validate() != nil || d.Outcome == diagnostics.OutcomeSucceeded {
				t.Fatalf("invalid proof for connect: %+v", d)
			}
			if tc.code == "auth_required" && (d.Cause == nil || d.Cause.Category != diagnostics.CategoryAuthentication || d.Cause.Code != "authentication_rejected") {
				t.Fatalf("missing authentication failure: %+v", d)
			}
			if tc.code != "" && (d.Outcome != diagnostics.OutcomeFailed || d.EffectState != diagnostics.EffectConfirmed || d.EffectKind != diagnostics.EffectLocalWrite) {
				t.Fatalf("expected failed discovery with persisted local state: %+v", d)
			}
		})
	}
	for _, text := range []string{"{", "null", "{}"} {
		d := s.DiagnosticResult(context.Background(), input, text, nil)
		if d == nil || d.Validate() != nil || d.Outcome == diagnostics.OutcomeSucceeded {
			t.Errorf("malformed response %q: %+v", text, d)
		}
	}
}

func TestMCPConnectionRejectsBlockedOriginBeforeConfirmation(t *testing.T) {
	service, sc, allowed := newConfirmationService(t)
	sc.CallerID, sc.ConversationID = "main", "private"
	ctx := mcpclient.WithScope(context.Background(), sc)
	blocked, err := service.Create(ctx, sc, mcpclient.Draft{Label: "Mail", Domain: "personal", Endpoint: "https://other.example/mcp"})
	if err != nil || !blocked.OriginBlocked {
		t.Fatal("expected blocked draft", err)
	}
	for _, tc := range []struct {
		id, action string
		want       error
	}{
		{blocked.ID, "connect", mcpclient.ErrOriginDenied},
		{blocked.ID, "disconnect", mcpclient.ErrApproval},
		{allowed.ID, "connect", mcpclient.ErrApproval},
		{allowed.ID, "delete", mcpclient.ErrInvalid},
		{allowed.ID, "revoke_auth", mcpclient.ErrInvalid},
	} {
		input, err := json.Marshal(map[string]string{"connection_id": tc.id, "action": tc.action})
		if err != nil {
			t.Fatal(err)
		}
		if _, err = New(service, "connection_action").Execute(ctx, input); !errors.Is(err, tc.want) {
			t.Errorf("%s: got %v want %v", tc.action, err, tc.want)
		}
	}
}
