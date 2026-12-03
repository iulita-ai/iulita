package diagnose_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/diagnose"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

func TestTaintedDiagnoseOnlyOwnRootNativeSSHMetadata(t *testing.T) {
	ctx := context.Background()
	store, err := sqlite.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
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
	options := diagnostics.DefaultOptions()
	options.Observe = true
	options.Persist = true
	options.Explain = true
	options.FlushInterval = time.Millisecond
	service, err := diagnostics.NewService(store.DiagnosticRepository(), cipher, options)
	if err != nil {
		t.Fatal(err)
	}
	service.Start(ctx)
	defer service.Close(ctx)
	ctx, err = service.BindScope(skill.WithUserID(ctx, owner), diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: "web:" + owner, Domain: diagnostics.DomainPersonal, Private: true})
	if err != nil {
		t.Fatal(err)
	}
	root := uuid.NewString()
	ctx = diagnostics.WithTrace(ctx, diagnostics.Trace{RootID: root})
	write := func(source context.Context, family diagnostics.Family) string {
		t.Helper()
		bound, item := diagnostics.Begin(source, family, "invoke")
		result := diagnostics.DefaultResult(nil)
		result.NativeRef = &diagnostics.NativeRef{Kind: "ssh", ID: uuid.NewString()}
		diagnostics.End(bound, item, result)
		return item.AttemptID
	}
	own := write(ctx, diagnostics.FamilySSH)
	foreign := write(diagnostics.WithTrace(ctx, diagnostics.Trace{RootID: uuid.NewString()}), diagnostics.FamilySSH)
	wrongFamily := write(ctx, diagnostics.FamilyHTTP)
	scope, _ := diagnostics.ScopeFrom(ctx)
	deadline := time.Now().Add(time.Second)
	for {
		if _, readErr := service.Read(ctx, scope, wrongFamily); readErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("journal unavailable")
		}
		time.Sleep(time.Millisecond)
	}
	tool := diagnose.New(service)
	ctx = skill.WithTurnTaint(ctx)
	skill.MarkRemoteOutputUsed(ctx)
	for _, attempt := range []string{foreign, wrongFamily} {
		raw := json.RawMessage(`{"action":"operation","attempt_id":"` + attempt + `"}`)
		if tool.AllowRemoteAnalysis(ctx, raw) {
			t.Fatal("foreign root/family allowed")
		}
		if _, err = tool.Execute(ctx, raw); !errors.Is(err, diagnostics.ErrAuthorization) {
			t.Fatalf("taint boundary=%v", err)
		}
	}
	for _, action := range []string{"summary", "recent", "capabilities"} {
		if _, err = tool.Execute(ctx, json.RawMessage(`{"action":"`+action+`"}`)); !errors.Is(err, diagnostics.ErrAuthorization) {
			t.Fatalf("tainted %s=%v", action, err)
		}
	}
	raw := json.RawMessage(`{"action":"operation","attempt_id":"` + own + `"}`)
	if !tool.AllowRemoteAnalysis(ctx, raw) {
		t.Fatal("own typed SSH evidence unavailable")
	}
	if _, err = tool.Execute(ctx, raw); err != nil {
		t.Fatal(err)
	}
	if err = store.ClearHistory(ctx, scope.ConversationID); err != nil {
		t.Fatal(err)
	}
	if tool.AllowRemoteAnalysis(ctx, raw) {
		t.Fatal("cleared SSH evidence remained accessible")
	}
}
