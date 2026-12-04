package assistant

import (
	"context"
	"testing"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
	"go.uber.org/zap"
)

func TestFormattedImmutableFinalizerExcludesHooksAndReviewWithoutTaint(t *testing.T) {
	store := newSynthTestStore(t)
	a := New(nil, store, skill.NewRegistry(), "test", "", 200000, zap.NewNop())
	a.SetSelfImprove(true, 1)
	hook := &modifyingHook{}
	a.AddPostHook(hook)
	ctx, presentation := channel.WithResponsePresentation(context.Background())
	const answer = "**Completed analysis**"
	out, err := a.finalizeResponse(ctx, "chat", "owner", answer, formattedImmutableResponse, 3, nil)
	if err != nil || out != answer || hook.calls != 0 || countReviewTasks(t, store) != 0 || !presentation.ImmutableFormatted() || presentation.Verbatim() {
		t.Fatal("immutability depended on taint or literal channel rendering")
	}
}

func TestSSHSuccessfulAnalysisKeepsFormattingWithoutHooksOrLearning(t *testing.T) {
	f := newSSHSynthesisFixture(t, true, "exec")
	ctx, presentation := channel.WithResponsePresentation(f.ctx)
	calls := 0
	const answer = "**Узлы кластера**\n\n`Ready`: три узла.\n\n```text\nNAME       STATUS\nfixture-1  Ready\n```"
	provider := &funcProvider{fn: func(work context.Context, request llm.Request) (llm.Response, error) {
		calls++
		if calls <= 2 {
			return sshSynthesisPlanningResponse(f, calls), nil
		}
		if calls != 3 || request.Operation != "ssh_synthesis" || len(request.Tools) != 0 || !skill.RemoteOutputUsedInTurn(work) {
			t.Fatal("successful native analysis lost its one-shot or taint boundary")
		}
		return llm.Response{Content: answer}, nil
	}}
	a := f.assistant(provider)
	a.SetSelfImprove(true, 1)
	hook := &modifyingHook{}
	a.AddPostHook(hook)
	out, err := a.HandleMessage(ctx, f.msg)
	if err != nil || out != answer || !presentation.ImmutableFormatted() || presentation.Verbatim() {
		t.Fatalf("analysis lost safe formatting: response=%q err=%v formatted=%t literal=%t", out, err, presentation.ImmutableFormatted(), presentation.Verbatim())
	}
	if hook.calls != 0 || countReviewTasks(t, f.store) != 0 || calls != 3 || f.transport.calls.Load() != 1 || f.confirmer.calls != 1 {
		t.Fatal("formatting mutated, learned from or replayed the SSH operation")
	}
	row := f.nativeObservation(t, "remote_exec")
	if row.Result.Outcome != diagnostics.OutcomeUnverified || row.Result.EffectState != diagnostics.EffectStateUnknown || row.Result.DispatchState != diagnostics.Dispatched {
		t.Fatal("formatting promoted native verification or effects")
	}
	history, err := f.store.GetHistory(context.Background(), f.msg.ChatID, 10)
	if err != nil {
		t.Fatal(err)
	}
	var saved int
	for _, message := range history {
		if message.Role == domain.RoleAssistant && message.Content == answer {
			saved++
		}
	}
	if saved != 1 {
		t.Fatal("formatted immutable answer was not persisted exactly once")
	}
}
