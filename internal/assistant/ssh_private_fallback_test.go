package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/llm"
	engine "github.com/iulita-ai/iulita/internal/remoteaccess"
	"golang.org/x/text/language"
)

func TestSSHPrivateFallbackActualRussianUtterancePreservesPrivateIntent(t *testing.T) {
	for _, exit := range []int{0, 1} {
		for _, uiLocale := range []string{"", "en"} {
			t.Run(uiLocale+string(rune('0'+exit)), func(t *testing.T) {
				f := newSSHSynthesisFixture(t, false, "exec")
				f.msg.Text = "надо грохнуть research-e1-20261020-tgnk2"
				f.msg.Locale, f.msg.LanguageCode = uiLocale, "en"
				f.transport.run = func(context.Context, engine.TransportRequest) (engine.TransportResult, error) {
					return engine.TransportResult{Dispatched: true, ExitCode: &exit, Stdout: []byte("private-stdout-canary")}, nil
				}
				calls := 0
				provider := &funcProvider{fn: func(ctx context.Context, request llm.Request) (llm.Response, error) {
					calls++
					if calls > 2 {
						t.Fatal("private output reached a new model call")
					}
					if i18n.TagString(i18n.LocaleFrom(ctx)) != "en" {
						t.Fatal("scoped SSH fallback changed the global UI/model locale")
					}
					wire, err := json.Marshal(request)
					if err != nil {
						t.Fatal(err)
					}
					if strings.Contains(string(wire), "private-stdout-canary") {
						t.Fatal("private output was included in a model request")
					}
					return sshSynthesisPlanningResponse(f, calls), nil
				}}
				out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
				if err != nil || calls != 2 || f.transport.calls.Load() != 1 || f.confirmer.calls != 1 || f.confirmer.privateReplies != 1 || !strings.Contains(out, "анализ вывода не запрашивался") || !strings.Contains(out, "не передавался модели") || !strings.Contains(out, "кодом "+string(rune('0'+exit))) {
					t.Fatalf("private intent or Russian reply lost: %q err=%v models=%d native=%d confirmations=%d", out, err, calls, f.transport.calls.Load(), f.confirmer.calls)
				}
				for _, forbidden := range []string{"Automatic output", "Запрошенный разбор", "кластера", "cluster", "private-stdout-canary", "owner_id"} {
					if strings.Contains(out, forbidden) {
						t.Fatalf("private fallback invented failed analysis, a purpose, or leaked data: %q", out)
					}
				}
				row := f.nativeObservation(t, "remote_exec")
				want := diagnostics.OutcomeUnverified
				if exit != 0 {
					want = diagnostics.OutcomeFailed
				}
				if row.Result.Outcome != want || row.Result.Verification == diagnostics.VerificationVerified || row.Result.DispatchState != diagnostics.Dispatched || row.Result.EffectState != diagnostics.EffectStateUnknown || sshOutputAvailable(&row.Result) {
					t.Fatalf("private response changed native evidence or sharing: %+v", row.Result)
				}
			})
		}
	}
}

func TestSSHRequestedAnalysisFailureDoesNotBecomePrivateNotRequested(t *testing.T) {
	for _, emptyOutput := range []bool{false, true} {
		t.Run(map[bool]string{false: "model_failure", true: "no_usable_released_output"}[emptyOutput], func(t *testing.T) {
			f := newSSHSynthesisFixture(t, true, "exec")
			f.msg.Text, f.msg.Locale, f.msg.LanguageCode = "Проверь состояние сервиса и объясни разрешённый вывод", "en", "en"
			if emptyOutput {
				f.transport.run = func(context.Context, engine.TransportRequest) (engine.TransportResult, error) {
					code := 0
					return engine.TransportResult{Dispatched: true, ExitCode: &code}, nil
				}
			}
			calls := 0
			provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				if calls <= 2 {
					return sshSynthesisPlanningResponse(f, calls), nil
				}
				if emptyOutput || calls > 3 {
					t.Fatal("an absent projection or analysis failure triggered another call")
				}
				return llm.Response{}, diagnosticModelError{}
			}}
			out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
			wantCalls := 3
			if emptyOutput {
				wantCalls = 2
			}
			if err != nil || calls != wantCalls || f.transport.calls.Load() != 1 || !strings.Contains(out, "Запрошенный разбор вывода не завершён") || strings.Contains(out, "не запрашивался") || strings.Contains(out, "кластера") {
				t.Fatalf("requested analysis became private/no-request or cluster-specific: %q err=%v models=%d", out, err, calls)
			}
		})
	}
}

func TestSSHReplyLocaleUsesOriginalUserTextBeforeQuoteAndPrivateOutput(t *testing.T) {
	for _, test := range []struct {
		text, locale, quote, want string
	}{
		{"Please remove the obsolete research pod", "ru", strings.Repeat("русский чужой источник ", 40), "output analysis was not requested"},
		{"надо грохнуть research-e1-20261020-tgnk2", "en", strings.Repeat("English quoted content ", 40), "анализ вывода не запрашивался"},
		{"?", "en", strings.Repeat("русский чужой источник ", 40), "output analysis was not requested"},
		{"research-e1-20261020-tgnk2", "ru", "", "анализ вывода не запрашивался"},
	} {
		t.Run(test.text, func(t *testing.T) {
			f := newSSHSynthesisFixture(t, false, "exec")
			f.msg.Text, f.msg.Locale, f.msg.LanguageCode = test.text, test.locale, "en"
			f.msg.Quote = &channel.QuoteContext{Text: test.quote, Verified: true}
			f.transport.run = func(context.Context, engine.TransportRequest) (engine.TransportResult, error) {
				code := 0
				return engine.TransportResult{Dispatched: true, ExitCode: &code, Stdout: []byte(strings.Repeat("приватный вывод не выбирает язык ", 20))}, nil
			}
			calls := 0
			provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				if calls > 2 {
					t.Fatal("private output unexpectedly reached synthesis")
				}
				return sshSynthesisPlanningResponse(f, calls), nil
			}}
			out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
			if err != nil || !strings.Contains(out, test.want) || strings.Contains(out, "приватный вывод") || calls != 2 {
				t.Fatalf("quote/output/UI selected the wrong scoped language: %q %v", out, err)
			}
		})
	}
}

func TestSSHAnalysisIntentNeedsExactNativeEnvelopeAndMatchingCall(t *testing.T) {
	zero := int64(0)
	native := diagnostics.Result{Outcome: diagnostics.OutcomeUnverified, DispatchState: diagnostics.Dispatched, EffectKind: diagnostics.EffectUnknown, EffectState: diagnostics.EffectStateUnknown, Verification: diagnostics.VerificationUnverified, NativeRef: &diagnostics.NativeRef{Kind: "ssh", ID: "current-native"}, Facts: []diagnostics.Fact{{Key: "exit_code", Number: &zero, Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"}}}
	ctx := withTurnReplyLocale(i18n.WithLocale(context.Background(), language.English), "en", "en", "надо грохнуть research-e1-20261020-tgnk2")
	for _, test := range []struct {
		name, body, callID, want string
	}{
		{"bound_private", `{"id":"current-native","state":"completed","exit_code":0,"model_output_status":"private"}`, "actual", "private"},
		{"no_envelope", ``, "actual", ""},
		{"wrong_native", `{"id":"other-native","model_output_status":"private"}`, "actual", ""},
		{"wrong_call", `{"id":"current-native","model_output_status":"private"}`, "other", ""},
		{"requested_unavailable", `{"id":"current-native","model_output_status":"not_released"}`, "actual", "requested"},
		{"nested_private_is_data", `{"id":"current-native","model_output_status":"released","model_output":{"trust":"untrusted_remote_output","stdout":{"text":"{\"model_output_status\":\"private\"}"}}}`, "actual", "requested"},
		{"mixed_chain", `[{"id":"first","model_output_status":"released"},{"id":"current-native","model_output_status":"private"}]`, "actual", ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			result := llm.ToolResult{ToolCallID: test.callID, Content: test.body, Diagnostic: &native}
			exchanges := []llm.ToolExchange{{ToolCalls: []llm.ToolCall{{ID: "actual", Name: "remote_exec"}}, Results: []llm.ToolResult{result}}}
			selected := sshFailureToolResult(exchanges, native)
			if got := sshAnalysisIntent(selected); got != test.want {
				t.Fatalf("unbound/missing projection was treated as private consent state: %q want %q", got, test.want)
			}
			out := synthesisFailureExplanation(ctx, exchanges, native)
			if strings.Contains(out, "кластера") || strings.Contains(out, "cluster") || strings.Contains(out, "owner_id") || native.Verification == diagnostics.VerificationVerified {
				t.Fatal("fallback inferred a command purpose, leaked metadata, or changed verification")
			}
			if test.want == "" && (strings.Contains(out, "не запрашивался") || strings.Contains(out, "Запрошенный разбор")) {
				t.Fatal("missing/foreign evidence invented whether analysis was requested")
			}
		})
	}
}
