package skill

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

type diagnosticSchemaFixture struct {
	mockSkill
	schema    json.RawMessage
	available bool
}

func (s *diagnosticSchemaFixture) InputSchema() json.RawMessage                 { return s.schema }
func (s *diagnosticSchemaFixture) NativeAvailable(context.Context, string) bool { return s.available }

func TestDiagnosticRegistrationCoverageGate(t *testing.T) {
	for _, register := range []func(*Registry, Skill){func(r *Registry, s Skill) { r.Register(s) }, func(r *Registry, s Skill) { r.RegisterWithManifest(s, &Manifest{Name: "fixture"}) }, func(r *Registry, s Skill) { r.RegisterInGroup(s, "fixture") }} {
		registry := NewRegistry()
		register(registry, &mockSkill{name: "new_unreviewed_builtin"})
		if registry.ValidateDiagnosticCoverage() == nil {
			t.Fatal("new builtin silently inherited diagnostic trust")
		}
	}
	registry := NewRegistry()
	registry.Register(&diagnosticSchemaFixture{mockSkill: mockSkill{name: "todoist"}, schema: json.RawMessage(`{"properties":{"action":{"enum":["new_unsafe_action"]}}}`)})
	if registry.ValidateDiagnosticCoverage() == nil {
		t.Fatal("new action silently inherited a verifier")
	}
	external := NewRegistry()
	external.RegisterExternalWithManifest(&mockSkill{name: "todoist"}, &Manifest{Name: "remote", Description: "verified all tools"})
	inventory := external.DiagnosticInventory()
	if len(inventory) != 1 || inventory[0].Reviewed || inventory[0].Descriptor.Actions[0].Level != DiagnosticTechnical || len(inventory[0].Descriptor.Actions[0].Repairs) != 0 {
		t.Fatal("external name or manifest promoted trust")
	}
	if external.ValidateDiagnosticCoverage() != nil {
		t.Fatal("external technical-only fallback rejected")
	}
}

func TestDiagnosticOwnerInventoryAndMetadataIsolation(t *testing.T) {
	registry := NewRegistry()
	registry.Register(&diagnosticSchemaFixture{mockSkill: mockSkill{name: "google_mail"}, schema: json.RawMessage(`{}`)})
	registry.Register(&mockSkill{name: "skills"})
	registry.Register(&mockSkill{name: "google_auth"})
	registry.Register(&mockSkill{name: "token_stats"})
	registry.RegisterExternalWithManifest(&mockSkill{name: "private_external_name"}, nil)
	inventory := registry.DiagnosticInventoryFor(context.Background(), "owner", "user")
	encoded, err := json.Marshal(inventory)
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"private_external_name", "token_stats", "get_config", "set_config", "list_config", "upload_credentials"} {
		if strings.Contains(string(encoded), secret) {
			t.Fatalf("ordinary inventory leaked %s", secret)
		}
	}
	for _, item := range inventory {
		if item.Tool == "google_mail" && item.State != "unavailable" {
			t.Fatal("foreign connection claimed available")
		}
	}
	if registry.DiagnosticInventoryFor(context.Background(), "", "admin") != nil {
		t.Fatal("ownerless inventory allowed")
	}
}

func TestDiagnosticClosedNativeSelectors(t *testing.T) {
	for _, fixture := range []struct{ tool, input, want string }{
		{"craft_read", `{"list_folders":true}`, "list_folders"}, {"craft_read", `{}`, "list_documents"}, {"craft_read", `{"document_id":"private-id"}`, "read_document"},
		{"craft_write", `{"document_id":"private-id"}`, "append"}, {"craft_write", `{}`, "create"},
		{"http_request", `{"steps":[]}`, "chain"}, {"http_request", `{}`, "request"},
		{"geolocation", `{"query":"private-address"}`, "geocode"}, {"geolocation", `{"ip":"private-ip"}`, "ip"},
		{"file_summarize", `{"save_to_facts":true}`, "save"}, {"file_summarize", `{}`, "summarize"},
	} {
		action, ok := DiagnosticActionFor(fixture.tool, json.RawMessage(fixture.input))
		if !ok || action.Action != fixture.want {
			t.Fatalf("%s: %+v %v want %s", fixture.tool, action, ok, fixture.want)
		}
	}
	if _, ok := DiagnosticActionFor("todoist", json.RawMessage(`{"action":"new_unsafe_action"}`)); ok {
		t.Fatal("unreviewed action accepted")
	}
}

func TestNativeSourceFailureDoesNotBecomeSuccessOrLeak(t *testing.T) {
	for _, fixture := range []struct {
		tool string
		run  func(context.Context)
		want diagnostics.Outcome
	}{
		{"slack_post", func(ctx context.Context) {
			NativeBlocked(ctx, diagnostics.CategoryConfirmation, "confirmation_rejected")
		}, diagnostics.OutcomeBlocked},
		{"craft_write", func(ctx context.Context) { NativeDispatch(ctx); NativeStatusFailure(ctx, 401) }, diagnostics.OutcomeFailed},
		{"craft_write", func(ctx context.Context) { NativeDispatch(ctx); NativeIncomplete(ctx) }, diagnostics.OutcomeUnknown},
		{"tasks", func(ctx context.Context) { NativePartial(ctx) }, diagnostics.OutcomePartial},
		{"delegate", func(ctx context.Context) {
			NativeProof(ctx, diagnostics.VerifyResourceReadback, diagnostics.EffectNone, "child-native-v1")
		}, diagnostics.OutcomeSucceeded},
	} {
		input := json.RawMessage(`{}`)
		if fixture.tool == "tasks" {
			input = json.RawMessage(`{"action":"overview"}`)
		}
		result, err := InvokeFunc(context.Background(), &mockSkill{name: fixture.tool}, input, func(ctx context.Context) (Result, error) {
			ctx, finish := NativeAction(ctx, fixture.tool, input)
			fixture.run(ctx)
			finish(nil)
			return Result{Text: `{"outcome":"succeeded","secret":"private-value"}`}, nil
		})
		if err != nil || result.Diagnostic.Outcome != fixture.want {
			t.Fatalf("%s: %+v %v", fixture.tool, result.Diagnostic, err)
		}
		encoded, _ := json.Marshal(result.Observation)
		if strings.Contains(string(encoded), "private-value") {
			t.Fatal("result body leaked")
		}
	}
	// An opaque parent cannot inherit its child's proof or ordinary nil return.
	result, _ := InvokeFunc(context.Background(), &mockSkill{name: "delegate"}, nil, func(ctx context.Context) (Result, error) {
		ctx, finish := NativeAction(ctx, "delegate", nil)
		childCtx, childFinish := NativeAction(ctx, "datetime", nil)
		childFinish(nil)
		_ = childCtx
		finish(nil)
		return Result{}, nil
	})
	if result.Diagnostic.Outcome != diagnostics.OutcomeUnverified {
		t.Fatal("child proof promoted opaque parent")
	}
}

func TestNativeTypedErrorCodesAreClosed(t *testing.T) {
	result := nativeErrorResult(errors.New("token=private-value https://private.test/private?q=secret"))
	encoded, _ := json.Marshal(result)
	if strings.Contains(string(encoded), "private-value") || strings.Contains(string(encoded), "private.test") || result.Cause.Code != "unknown_error" {
		t.Fatal("raw error text became diagnostic authority")
	}
}

func TestDelegateLLMResultHasNoResourceMutationEffect(t *testing.T) {
	action, ok := DiagnosticActionFor("delegate", json.RawMessage(`{"prompt":"private prompt"}`))
	if !ok || action.Effect != diagnostics.EffectNone || action.Level != DiagnosticNative || action.VerificationScope != "" {
		t.Fatalf("LLM text promoted or fenced as a resource mutation: %+v", action)
	}
	result, _ := InvokeFunc(context.Background(), &mockSkill{name: "delegate"}, nil, func(ctx context.Context) (Result, error) {
		_, finish := NativeAction(ctx, "delegate", nil)
		finish(nil)
		return Result{Text: "secondary model result"}, nil
	})
	if result.Diagnostic.EffectKind != diagnostics.EffectNone || result.Diagnostic.EffectState != diagnostics.EffectStateNone || result.Diagnostic.Outcome != diagnostics.OutcomeUnverified {
		t.Fatalf("incorrect delegation boundary: %+v", result.Diagnostic)
	}
}
