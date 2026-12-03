package diagnose_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/diagnose"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
	"golang.org/x/text/language"
)

type recentFixture struct {
	store   *sqlite.Store
	service *diagnostics.Service
	tool    *diagnose.Skill
	ctx     context.Context
	scope   diagnostics.Scope
	count   uint64
}

func newRecentFixture(t *testing.T) *recentFixture {
	t.Helper()
	ctx := context.Background()
	store, err := sqlite.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if e := store.Close(); e != nil {
			t.Error(e)
		}
	})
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
	options.Observe, options.Persist, options.Explain = true, true, true
	options.FlushInterval = time.Millisecond
	service, err := diagnostics.NewService(store.DiagnosticRepository(), cipher, options)
	if err != nil {
		t.Fatal(err)
	}
	service.Start(ctx)
	t.Cleanup(func() {
		closing, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if e := service.Close(closing); e != nil {
			t.Error(e)
		}
	})
	scope := diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: "web:" + owner, Domain: diagnostics.DomainPersonal, Private: true}
	ctx, err = service.BindScope(skill.WithUserID(ctx, owner), scope)
	if err != nil {
		t.Fatal(err)
	}
	scope, _ = diagnostics.ScopeFrom(ctx)
	ctx = i18n.WithLocale(ctx, language.Russian)
	return &recentFixture{store: store, service: service, tool: diagnose.New(service), ctx: ctx, scope: scope}
}

func (f *recentFixture) put(t *testing.T, root string, family diagnostics.Family, action string, at time.Time, result diagnostics.Result, terminal bool) string {
	t.Helper()
	item := diagnostics.Observation{SchemaVersion: diagnostics.SchemaVersion, Scope: f.scope, RootID: root, OperationID: uuid.NewString(), AttemptID: uuid.NewString(), ProcessID: "private-process-canary", Source: "channel", Family: family, Action: action, Lifecycle: diagnostics.LifecycleReturned, StartedAt: at, ObservedAt: at, Sequence: 2, Quality: diagnostics.QualityComplete, Result: result}
	if terminal {
		item.FinishedAt = at
	} else {
		item.Lifecycle = diagnostics.LifecycleRunning
	}
	if err := item.Validate(); err != nil {
		t.Fatalf("invalid real observation fixture %s: %v", action, err)
	}
	if !f.service.Observe(f.ctx, item) {
		t.Fatalf("observation rejected: %s", action)
	}
	f.count++
	return item.AttemptID
}

func (f *recentFixture) wait(t *testing.T) {
	t.Helper()
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if f.service.Stats().Persisted >= f.count && f.service.Stats().Queued == 0 {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("real encrypted observation fixture did not persist", f.service.Stats())
}

func recentNoDTO(t *testing.T, text string, private ...string) {
	t.Helper()
	if json.Valid([]byte(text)) {
		t.Fatal("terminal diagnosis is a JSON DTO", text)
	}
	for _, forbidden := range append([]string{"\"items\"", "owner_id", "process_id", "ciphertext", "next_cursor", "private-process-canary"}, private...) {
		if strings.Contains(text, forbidden) {
			t.Fatal("private DTO field or identifier leaked", forbidden, text)
		}
	}
}

func TestRecentExplainsPreviousToolFailurePastCurrentAndDiagnosticPlumbing(t *testing.T) {
	f := newRecentFixture(t)
	failedRoot, diagnoseRoot, currentRoot := uuid.NewString(), uuid.NewString(), uuid.NewString()
	now := time.Now().UTC()
	blocked := diagnostics.Blocked(diagnostics.CategoryPolicy, "policy_denied", "authorization")
	blocked.NativeRef = &diagnostics.NativeRef{Kind: "ssh", ID: "private-native-reference-canary"}
	f.put(t, failedRoot, diagnostics.FamilySSH, "remote_exec", now.Add(-3*time.Minute), blocked, true)
	// Captured production shape: the same failed request also completed a
	// verified tool and many storage helpers; their Source is channel too.
	f.put(t, failedRoot, diagnostics.FamilyLocal, "datetime", now.Add(-3*time.Minute-time.Second), diagnostics.Success(diagnostics.VerifyResourceReadback, "fixture-v1", now), true)
	for _, root := range []string{failedRoot, diagnoseRoot, currentRoot} {
		base := now.Add(-time.Minute)
		if root == failedRoot {
			base = now.Add(-3 * time.Minute)
		}
		if root == currentRoot {
			base = now.Add(-time.Second)
		}
		for i := 0; i < 15; i++ {
			f.put(t, root, diagnostics.FamilyStorage, []string{"save_user_message", "save_assistant_message", "read_history", "read_context", "derive_techfact", "reinforce_insight"}[i%6], base.Add(time.Duration(i)*time.Millisecond), diagnostics.Success(diagnostics.VerifyResourceReadback, "fixture-v1", now), true)
		}
		f.put(t, root, diagnostics.FamilyQueue, "admission", base, diagnostics.Success(diagnostics.VerifyAcceptancePredicate, "fixture-v1", now), true)
		f.put(t, root, diagnostics.FamilyDelivery, "send", base, diagnostics.Success(diagnostics.VerifyProviderAck, "fixture-v1", now), true)
		f.put(t, root, diagnostics.FamilyLLM, "provider", base, diagnostics.DefaultResult(nil), true)
		if root != failedRoot {
			f.put(t, root, diagnostics.FamilyDiagnostic, "diagnose.recent", base, diagnostics.DefaultResult(nil), true)
		}
	}
	f.wait(t)
	ctx := diagnostics.WithTrace(f.ctx, diagnostics.Trace{RootID: currentRoot})
	before := f.service.Stats().Outcomes
	result, err := f.tool.ExecuteResult(ctx, json.RawMessage(`{"action":"recent"}`))
	if err != nil || !result.Verbatim || !f.tool.TerminalResult() {
		t.Fatal("native terminal explanation changed", result, err)
	}
	recentNoDTO(t, result.Text, f.scope.OwnerID, f.scope.ConversationID, currentRoot, diagnoseRoot, failedRoot, "private-native-reference-canary")
	for _, wanted := range []string{"ssh/remote_exec", "не отправлялось", "local/datetime", "подтверждён", "История может быть неполной"} {
		if !strings.Contains(result.Text, wanted) {
			t.Fatal("missing human evidence", wanted, result.Text)
		}
	}
	for _, unwanted := range []string{"llm/provider", "storage/", "delivery/", "diagnostic/"} {
		if strings.Contains(result.Text, unwanted) {
			t.Fatal("plumbing displaced the actual tool failure", unwanted, result.Text)
		}
	}
	if fmt.Sprint(before) != fmt.Sprint(f.service.Stats().Outcomes) {
		t.Fatal("passive read executed another operation")
	}
}

func TestRecentDoesNotAttachOlderFailureToNewerVerifiedToolRequest(t *testing.T) {
	f := newRecentFixture(t)
	now := time.Now().UTC()
	current := uuid.NewString()
	f.put(t, uuid.NewString(), diagnostics.FamilySSH, "remote_exec", now.Add(-2*time.Minute), diagnostics.Blocked(diagnostics.CategoryPolicy, "policy_denied", "authorization"), true)
	f.put(t, uuid.NewString(), diagnostics.FamilyLocal, "datetime", now.Add(-time.Minute), diagnostics.Success(diagnostics.VerifyResourceReadback, "fixture-v1", now), true)
	f.wait(t)
	text, err := f.tool.Execute(diagnostics.WithTrace(f.ctx, diagnostics.Trace{RootID: current}), json.RawMessage(`{"action":"recent"}`))
	if err != nil || !strings.Contains(text, "local/datetime") || strings.Contains(text, "ssh/remote_exec") {
		t.Fatal("older failure was misattributed to latest tool request", text, err)
	}
}

func TestRecentUnverifiedProviderAndUnknownOutcomeRemainHonest(t *testing.T) {
	for _, mode := range []string{"unverified_provider", "unknown_ssh", "current_only"} {
		t.Run(mode, func(t *testing.T) {
			f := newRecentFixture(t)
			now := time.Now().UTC()
			current := uuid.NewString()
			previous := uuid.NewString()
			if mode == "unverified_provider" {
				f.put(t, previous, diagnostics.FamilyLLM, "provider", now.Add(-time.Minute), diagnostics.DefaultResult(nil), true)
			}
			if mode == "unknown_ssh" {
				r := diagnostics.DefaultResult(nil)
				r.Outcome = diagnostics.OutcomeUnknown
				f.put(t, previous, diagnostics.FamilySSH, "remote_exec", now.Add(-time.Minute), r, true)
			}
			f.put(t, current, diagnostics.FamilyLLM, "provider", now.Add(-time.Second), diagnostics.DefaultResult(nil), false)
			f.wait(t)
			text, err := f.tool.Execute(diagnostics.WithTrace(f.ctx, diagnostics.Trace{RootID: current}), json.RawMessage(`{"action":"recent"}`))
			if err != nil {
				t.Fatal(err)
			}
			recentNoDTO(t, text, f.scope.OwnerID, current, previous)
			if mode == "unverified_provider" && (!strings.Contains(text, "не удалось подтвердить") || strings.Contains(text, "Операция завершилась ошибкой")) {
				t.Fatal("unverified provider became a connection failure", text)
			}
			if mode == "unknown_ssh" && (!strings.Contains(text, "неизвестен") || !strings.Contains(text, "Перед повтором требуется сверить")) {
				t.Fatal("unknown effect lost its uncertainty/no-retry boundary", text)
			}
			if mode == "current_only" && (!strings.Contains(text, "В просмотренной части истории") || strings.Contains(text, "llm/provider")) {
				t.Fatal("current diagnostic turn was reported as prior failure", text)
			}
		})
	}
}

func TestRecentKeepsOwnerTaintAndDeletionGuards(t *testing.T) {
	f := newRecentFixture(t)
	current := uuid.NewString()
	f.put(t, uuid.NewString(), diagnostics.FamilySSH, "remote_exec", time.Now().UTC().Add(-time.Minute), diagnostics.Blocked(diagnostics.CategoryPolicy, "policy_denied", "authorization"), true)
	f.wait(t)
	ctx := diagnostics.WithTrace(f.ctx, diagnostics.Trace{RootID: current})
	if _, err := f.tool.Execute(skill.WithUserID(ctx, uuid.NewString()), json.RawMessage(`{"action":"recent"}`)); !errors.Is(err, diagnostics.ErrDisabled) {
		t.Fatal("owner guard bypassed", err)
	}
	tainted := skill.WithTurnTaint(ctx)
	skill.MarkRemoteOutputUsed(tainted)
	if _, err := f.tool.Execute(tainted, json.RawMessage(`{"action":"recent"}`)); !errors.Is(err, diagnostics.ErrAuthorization) {
		t.Fatal("remote text gained historical read authority", err)
	}
	if err := f.store.ClearHistory(context.Background(), f.scope.ConversationID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.tool.Execute(ctx, json.RawMessage(`{"action":"recent"}`)); err == nil {
		t.Fatal("cleared generation still readable")
	}
}

func TestRecentCurrentRootCanOccupyAnEntirePageAndSearchStaysBounded(t *testing.T) {
	for _, count := range []int{120, 310} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			f := newRecentFixture(t)
			current, previous := uuid.NewString(), uuid.NewString()
			now := time.Now().UTC()
			f.put(t, previous, diagnostics.FamilySSH, "remote_exec", now.Add(-time.Hour), diagnostics.Blocked(diagnostics.CategoryPolicy, "policy_denied", "authorization"), true)
			for i := 0; i < count; i++ {
				f.put(t, current, diagnostics.FamilyStorage, "read_context", now.Add(-time.Second+time.Duration(i)*time.Microsecond), diagnostics.Success(diagnostics.VerifyResourceReadback, "fixture-v1", now), true)
			}
			f.wait(t)
			text, err := f.tool.Execute(diagnostics.WithTrace(f.ctx, diagnostics.Trace{RootID: current}), json.RawMessage(`{"action":"recent"}`))
			if err != nil {
				t.Fatal(err)
			}
			recentNoDTO(t, text, current, previous, f.scope.OwnerID)
			if count == 120 && !strings.Contains(text, "ssh/remote_exec") {
				t.Fatal("first-page self records hid the prior failure", text)
			}
			if count == 310 && (!strings.Contains(text, "В просмотренной части истории") || strings.Contains(text, "ssh/remote_exec")) {
				t.Fatal("search was unbounded or falsely claimed complete absence", text)
			}
		})
	}
}

func TestRecentPlanControlDoesNotInheritAnOlderSSHFailureOrClaimRemoteStop(t *testing.T) {
	for _, action := range []string{"diagnostic_plan.execute", "diagnostic_plan.cancel"} {
		t.Run(action, func(t *testing.T) {
			f := newRecentFixture(t)
			now := time.Now().UTC()
			f.put(t, uuid.NewString(), diagnostics.FamilySSH, "remote_exec", now.Add(-2*time.Minute), diagnostics.Blocked(diagnostics.CategoryPolicy, "policy_denied", "authorization"), true)
			result := diagnostics.Success(diagnostics.VerifyAcceptancePredicate, "plan-control-v1", now)
			if strings.HasSuffix(action, ".cancel") {
				result = diagnostics.DefaultResult(nil)
				result.Outcome = diagnostics.OutcomeCancelled
			}
			f.put(t, uuid.NewString(), diagnostics.FamilyDiagnostic, action, now.Add(-time.Minute), result, true)
			f.wait(t)
			text, err := f.tool.Execute(diagnostics.WithTrace(f.ctx, diagnostics.Trace{RootID: uuid.NewString()}), json.RawMessage(`{"action":"recent"}`))
			if err != nil || !strings.Contains(text, action) || strings.Contains(text, "ssh/remote_exec") || !strings.Contains(text, "не доказывает результат исходной задачи или остановку удалённого процесса") {
				t.Fatal("plan control was skipped or overclaimed", text, err)
			}
		})
	}
}

func TestRecentKeepsTypedInfrastructureFailureWithoutAUserTool(t *testing.T) {
	f := newRecentFixture(t)
	f.put(t, uuid.NewString(), diagnostics.FamilyStorage, "read_history", time.Now().UTC().Add(-time.Minute), diagnostics.Failure(diagnostics.CategoryLocalResource, "storage_unavailable", "read"), true)
	f.wait(t)
	text, err := f.tool.Execute(diagnostics.WithTrace(f.ctx, diagnostics.Trace{RootID: uuid.NewString()}), json.RawMessage(`{"action":"recent"}`))
	if err != nil || !strings.Contains(text, "storage/read_history") || !strings.Contains(text, "Хранилище недоступно") {
		t.Fatal("typed source failure without a tool was lost", text, err)
	}
}

func TestRecentNewerPendingToolDoesNotAcquireAnOlderError(t *testing.T) {
	f := newRecentFixture(t)
	now := time.Now().UTC()
	f.put(t, uuid.NewString(), diagnostics.FamilySSH, "remote_exec", now.Add(-2*time.Minute), diagnostics.Blocked(diagnostics.CategoryPolicy, "policy_denied", "authorization"), true)
	// Real Begin supplies this service's process ID. A synthetic different
	// process ID would correctly decode as interrupted/unknown after restart.
	pendingCtx := diagnostics.WithTrace(f.ctx, diagnostics.Trace{RootID: uuid.NewString(), Source: "channel"})
	diagnostics.BeginAt(pendingCtx, diagnostics.FamilySSH, "remote_exec", now.Add(-time.Minute))
	f.count++
	f.wait(t)
	text, err := f.tool.Execute(diagnostics.WithTrace(f.ctx, diagnostics.Trace{RootID: uuid.NewString()}), json.RawMessage(`{"action":"recent"}`))
	if err != nil || !strings.Contains(text, "ожидает выполнения") || strings.Contains(text, "нет доступного разрешения") {
		t.Fatal("unfinished tool inherited an older denial", text, err)
	}
}
