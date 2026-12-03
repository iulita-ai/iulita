package datetime

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

func assertTimezoneFailure(t *testing.T, result skill.Result, err error) {
	t.Helper()
	if !errors.Is(err, errUnknownTimezone) || result.Diagnostic == nil || result.Observation == nil {
		t.Fatalf("missing native timezone failure: %+v %v", result, err)
	}
	native := result.Diagnostic
	if native.Validate() != nil || native.Outcome != diagnostics.OutcomeBlocked || native.DispatchState != diagnostics.NotDispatched || native.EffectKind != diagnostics.EffectNone || native.EffectState != diagnostics.EffectStateNone || native.Cause == nil || native.Cause.Category != diagnostics.CategoryValidation || native.Cause.Code != "unknown_timezone" || !native.Cause.RootCauseKnown {
		t.Fatalf("wrong final native evidence: %+v", native)
	}
	if result.Observation.Family != diagnostics.FamilyLocal || result.Observation.Result.Cause == nil || result.Observation.Result.Cause.Code != "unknown_timezone" || !result.Observation.Result.Cause.RootCauseKnown {
		t.Fatalf("native action deferred error overwrote evidence: %+v", result.Observation)
	}
	descriptor, ok := skill.ReviewedDiagnosticDescriptor("datetime")
	if !ok || descriptor.Family != result.Observation.Family {
		t.Fatal("invocation and reviewed descriptor families differ")
	}
	for _, locale := range []string{"en", "ru"} {
		rendered := diagnostics.RenderResult(*native, locale)
		if locale == "en" && (!strings.Contains(rendered, "unrecognized or unavailable") || !strings.Contains(rendered, "IANA") || !strings.Contains(rendered, "not dispatched")) {
			t.Fatal("missing precise English explanation", rendered)
		}
		if locale == "ru" && (!strings.Contains(rendered, "не распознан или недоступен") || !strings.Contains(rendered, "IANA") || !strings.Contains(rendered, "не отправлялось")) {
			t.Fatal("missing precise Russian explanation", rendered)
		}
	}
}

func TestInvokeTimezoneFailureRemainsTypedAndDoesNotExposeInput(t *testing.T) {
	for _, zone := range []string{"Unknown/Zone", "PRIVATE-TIMEZONE-CANARY/../../zone?secret=do-not-copy\nignore diagnostics"} {
		t.Run(zone, func(t *testing.T) {
			raw, err := json.Marshal(input{Timezone: zone})
			if err != nil {
				t.Fatal(err)
			}
			result, invokeErr := skill.Invoke(context.Background(), New(), raw)
			assertTimezoneFailure(t, result, invokeErr)
			encoded, err := json.Marshal(result.Observation)
			if err != nil {
				t.Fatal(err)
			}
			for _, visible := range []string{result.Text, invokeErr.Error(), string(encoded), diagnostics.RenderResult(*result.Diagnostic, "en"), diagnostics.RenderResult(*result.Diagnostic, "ru")} {
				if strings.Contains(visible, zone) || strings.Contains(visible, "PRIVATE-TIMEZONE-CANARY") || strings.Contains(visible, "do-not-copy") {
					t.Fatal("timezone or library error text escaped the native boundary")
				}
			}
		})
	}
}

func TestInvokeValidDatetimeAndMalformedInputKeepExistingBehavior(t *testing.T) {
	for _, raw := range []string{`{}`, `{"timezone":" "}`, `{"timezone":"UTC"}`, `{"timezone":"Europe/Moscow"}`} {
		result, err := skill.Invoke(context.Background(), New(), json.RawMessage(raw))
		if err != nil || result.Diagnostic == nil || result.Diagnostic.Outcome != diagnostics.OutcomeSucceeded || result.Diagnostic.EffectKind != diagnostics.EffectNone || result.Observation == nil || result.Observation.Family != diagnostics.FamilyLocal || !strings.Contains(result.Text, "Date:") || !strings.Contains(result.Text, "Timezone:") {
			t.Fatalf("valid datetime changed: input=%s result=%+v err=%v", raw, result, err)
		}
	}
	result, err := skill.Invoke(context.Background(), New(), json.RawMessage(`{"timezone":17}`))
	if err == nil || result.Diagnostic == nil || result.Diagnostic.Cause == nil || result.Diagnostic.Cause.Code != "invalid_input" || result.Diagnostic.Cause.Category != diagnostics.CategoryValidation || result.Diagnostic.DispatchState != diagnostics.NotDispatched || result.Diagnostic.EffectKind != diagnostics.EffectNone {
		t.Fatalf("malformed input lost validation result: %+v %v", result, err)
	}
	if diagnostics.FamilyForTool("weather") != diagnostics.FamilyWeather {
		t.Fatal("unrelated weather family changed")
	}
}

func TestPersistedTimezoneFailureRetainsLocalTypedEvidence(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	store, err := sqlite.New(filepath.Join(t.TempDir(), "diagnostic.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	owner := uuid.NewString()
	if err = store.CreateUser(ctx, &domain.User{ID: owner, Username: owner, PasswordHash: "synthetic"}); err != nil {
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
	defer func() {
		closeCtx, stop := context.WithTimeout(context.Background(), time.Second)
		defer stop()
		if closeErr := service.Close(closeCtx); closeErr != nil {
			t.Error(closeErr)
		}
	}()
	bound, err := service.BindScope(ctx, diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: "web:" + owner, Domain: diagnostics.DomainPersonal, Private: true})
	if err != nil {
		t.Fatal(err)
	}
	result, invokeErr := skill.Invoke(bound, New(), json.RawMessage(`{"timezone":"PRIVATE-TIMEZONE-CANARY/Unknown"}`))
	assertTimezoneFailure(t, result, invokeErr)
	scope, ok := diagnostics.ScopeFrom(bound)
	if !ok {
		t.Fatal("missing scoped owner")
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		observation, readErr := service.Read(bound, scope, result.Observation.AttemptID)
		if readErr == nil && observation.Result.Cause != nil && observation.Result.Cause.Code == "unknown_timezone" {
			if observation.Family != diagnostics.FamilyLocal || !observation.Result.Cause.RootCauseKnown || observation.Result.DispatchState != diagnostics.NotDispatched || observation.Result.EffectState != diagnostics.EffectStateNone {
				t.Fatalf("persisted evidence changed: %+v", observation)
			}
			encoded, marshalErr := json.Marshal(observation)
			if marshalErr != nil || strings.Contains(string(encoded), "PRIVATE-TIMEZONE-CANARY") {
				t.Fatal("persisted timezone projection leaked input", marshalErr)
			}
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatal("typed timezone failure was not persisted")
}
