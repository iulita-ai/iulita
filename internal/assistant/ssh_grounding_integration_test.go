package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/i18n"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
	"go.uber.org/zap"
)

type sshGroundingIntegrationSkill struct {
	name, text string
	result     diagnostics.Result
	approval   skill.ApprovalLevel
	calls      int
	released   bool
}

func (s *sshGroundingIntegrationSkill) Name() string      { return s.name }
func (*sshGroundingIntegrationSkill) Description() string { return "Synthetic SSH fixture" }
func (*sshGroundingIntegrationSkill) InputSchema() json.RawMessage {
	return json.RawMessage(`{"type":"object"}`)
}
func (s *sshGroundingIntegrationSkill) Execute(ctx context.Context, _ json.RawMessage) (string, error) {
	s.calls++
	if s.released {
		skill.MarkRemoteOutputUsed(ctx)
	}
	return s.text, nil
}
func (s *sshGroundingIntegrationSkill) DiagnosticResult(context.Context, json.RawMessage, string, error) *diagnostics.Result {
	result := diagnostics.Normalize(s.result)
	if s.released {
		available := true
		result.Facts = append(result.Facts, diagnostics.Fact{Key: "model_output_available", Bool: &available, Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"})
	}
	return &result
}
func (s *sshGroundingIntegrationSkill) ApprovalLevel() skill.ApprovalLevel { return s.approval }

func sshIntegrationMessage(text string) channel.IncomingMessage {
	msg := newTestMsg("web:ssh-fixture-owner", text)
	msg.UserID, msg.ResolvedUserID = "ssh-fixture-owner", "ssh-fixture-owner"
	return msg
}

func sshIntegrationContext() context.Context {
	return diagnostics.WithScope(context.Background(), diagnostics.Scope{OwnerID: "ssh-fixture-owner", CallerID: "ssh-fixture-owner", ConversationID: "web:ssh-fixture-owner", Domain: diagnostics.DomainPersonal, Private: true, Generation: 1})
}

func sshIntegrationStatusResult() diagnostics.Result {
	result := diagnostics.Success(diagnostics.VerifyResourceReadback, "ssh-snapshot-v1", time.Now().UTC())
	result.DispatchState = diagnostics.NotDispatched
	return result
}

const sshIntegrationRequest = `Это согласованная владельцем проверка исправленного чтения состояния k3s. Сначала один раз вызови remote_status и используй только реально возвращённый им route_id fixture-route. Затем выполни ровно один remote_exec с командой "kubectl get nodes", timeout_seconds=30, model_output=true. Разрешено только это чтение. Не меняй команду, не применяй манифесты, не перезапускай службы, не создавай объекты, не вызывай другие инструменты и не повторяй remote_exec при ошибке или неизвестном результате. Используй только существующие права.`

func TestSSHFinalReplyRequiresCurrentTurnExecution(t *testing.T) {
	for _, catalogOnly := range []bool{false, true} {
		t.Run(map[bool]string{false: "zero_tools", true: "catalog_only"}[catalogOnly], func(t *testing.T) {
			registry := skill.NewRegistry()
			catalog := &sshGroundingIntegrationSkill{name: "remote_status", text: `{"routes":{"fixture":{"enabled":true}}}`, result: sshIntegrationStatusResult()}
			execution := &sshGroundingIntegrationSkill{name: "remote_exec"}
			registry.Register(catalog)
			registry.Register(execution)
			calls := 0
			provider := &funcProvider{fn: func(_ context.Context, req llm.Request) (llm.Response, error) {
				calls++
				if !req.RequireToolOutcome || !strings.Contains(req.SystemPrompt, sshEvidenceDirective) {
					t.Fatal("SSH current-turn evidence contract missing")
				}
				if catalogOnly && calls == 1 {
					return llm.Response{ToolCalls: []llm.ToolCall{{ID: "catalog", Name: "remote_status", Input: json.RawMessage(`{}`)}}}, nil
				}
				return llm.Response{Content: "Выполнил kubectl get nodes. k3s-1 Ready, k3s-4 Ready."}, nil
			}}
			store := newSynthTestStore(t)
			a := New(provider, store, registry, "test", "", 200000, zap.NewNop())
			a.SetDiagnostics(explanationService(t))
			a.saveAssistantResponse(context.Background(), "web:ssh-fixture-owner", "Yesterday I executed it; k3s-4 Ready")
			hook := &modifyingHook{}
			a.AddPostHook(hook)
			ctx, presentation := channel.WithResponsePresentation(sshIntegrationContext())
			out, err := a.HandleMessage(ctx, sshIntegrationMessage(sshIntegrationRequest))
			wantModels := 2
			if catalogOnly {
				wantModels = 3
			}
			if err != nil || out == "" || strings.Contains(out, "k3s-4") || execution.calls != 0 || calls != wantModels || hook.calls != 0 || !presentation.Verbatim() {
				t.Fatalf("invented table or unbounded/modified final: out=%q err=%v models=%d exec=%d hooks=%d", out, err, calls, execution.calls, hook.calls)
			}
			history, err := store.GetHistory(ctx, "web:ssh-fixture-owner", 10)
			if err != nil || len(history) == 0 || history[len(history)-1].Content != out {
				t.Fatalf("guarded reply was not retained: history=%v err=%v", history, err)
			}
		})
	}
}

type sshGroundingStreamingProvider struct{ complete, streamed int }

func (p *sshGroundingStreamingProvider) Complete(context.Context, llm.Request) (llm.Response, error) {
	p.complete++
	return llm.Response{Content: "Executed kubectl get nodes: k3s-4 is Ready and the cluster is healthy."}, nil
}
func (p *sshGroundingStreamingProvider) CompleteStream(_ context.Context, _ llm.Request, callback llm.StreamCallback) (llm.Response, error) {
	p.streamed++
	text := "Executed kubectl get nodes: k3s-4 is Ready and the cluster is healthy."
	callback(text)
	return llm.Response{Content: text}, nil
}

type sshGroundingStreamingSender struct{ starts, exposed int }

func (*sshGroundingStreamingSender) SendMessage(context.Context, string, string) error { return nil }
func (s *sshGroundingStreamingSender) StartStream(context.Context, string, int) (edit, done func(string), err error) {
	s.starts++
	expose := func(string) { s.exposed++ }
	return expose, expose, nil
}

func TestSSHUnavailableToolsCannotStreamInventedExecution(t *testing.T) {
	provider, sender := &sshGroundingStreamingProvider{}, &sshGroundingStreamingSender{}
	a := New(provider, newSynthTestStore(t), skill.NewRegistry(), "test", "", 200000, zap.NewNop())
	a.SetStreaming(sender)
	a.SetDiagnostics(explanationService(t))
	out, err := a.HandleMessage(sshIntegrationContext(), sshIntegrationMessage("Run remote_exec via SSH on VK k3s: kubectl get nodes"))
	if err != nil || out == "" || strings.Contains(out, "k3s-4") || provider.complete != 2 || provider.streamed != 0 || sender.starts != 0 || sender.exposed != 0 {
		t.Fatalf("unvalidated execution escaped streaming: %q err=%v complete=%d streamed=%d starts=%d exposed=%d", out, err, provider.complete, provider.streamed, sender.starts, sender.exposed)
	}
}

func TestSSHCurrentReleasedEvidenceAllowsSynthesisAfterOnePlanningCorrection(t *testing.T) {
	result := diagnostics.Success(diagnostics.VerifyProtocolResponse, "fixture-ssh-read-v1", time.Now().UTC())
	result.NativeRef = &diagnostics.NativeRef{Kind: "ssh", ID: "fixture-native-execution"}
	tool := &sshGroundingIntegrationSkill{name: "remote_exec", text: "Released synthetic node row: fixture-node Ready", result: result, released: true}
	registry := skill.NewRegistry()
	registry.Register(tool)
	calls := 0
	provider := &funcProvider{fn: func(ctx context.Context, req llm.Request) (llm.Response, error) {
		calls++
		switch calls {
		case 1:
			return llm.Response{Content: "Invented old result: k3s-4 Ready"}, nil
		case 2:
			return llm.Response{ToolCalls: []llm.ToolCall{{ID: "actual", Name: "remote_exec", Input: json.RawMessage(`{}`)}}}, nil
		default:
			if !sshRequirementMet(ctx, "execution", req.ToolExchanges) {
				t.Fatal("actual current-root released receipt was lost")
			}
			return llm.Response{Content: "The released result contains fixture-node Ready; this is not a full cluster health check."}, nil
		}
	}}
	a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
	a.SetDiagnostics(explanationService(t))
	out, err := a.HandleMessage(sshIntegrationContext(), sshIntegrationMessage(sshIntegrationRequest))
	if err != nil || calls != 3 || tool.calls != 1 || !strings.Contains(out, "fixture-node Ready") || strings.Contains(out, "k3s-4") {
		t.Fatalf("valid current invocation was blocked or repeated: %q err=%v models=%d tools=%d", out, err, calls, tool.calls)
	}
}

func TestSSHPrivateExecutionCannotBecomeInventedPublicOutput(t *testing.T) {
	result := diagnostics.Success(diagnostics.VerifyProtocolResponse, "fixture-ssh-read-v1", time.Now().UTC())
	result.NativeRef = &diagnostics.NativeRef{Kind: "ssh", ID: "fixture-native-execution"}
	tool := &sshGroundingIntegrationSkill{name: "remote_exec", text: `{"id":"fixture-native-execution","state":"succeeded"}`, result: result}
	registry := skill.NewRegistry()
	registry.Register(tool)
	calls := 0
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		calls++
		if calls == 1 {
			return llm.Response{ToolCalls: []llm.ToolCall{{ID: "actual", Name: "remote_exec", Input: json.RawMessage(`{}`)}}}, nil
		}
		return llm.Response{Content: "Private stdout says k3s-4 Ready"}, nil
	}}
	a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
	a.SetDiagnostics(explanationService(t))
	out, err := a.HandleMessage(sshIntegrationContext(), sshIntegrationMessage(sshIntegrationRequest))
	if err != nil || calls != 2 || tool.calls != 1 || out == "" || strings.Contains(out, "k3s-4") || strings.Contains(out, "no SSH execution tool was invoked") {
		t.Fatalf("private native receipt became invented contents or a no-dispatch claim: %q err=%v models=%d tools=%d", out, err, calls, tool.calls)
	}
}

func TestSSHStatusRequestAcceptsCurrentCatalogWithoutExecuting(t *testing.T) {
	tool := &sshGroundingIntegrationSkill{name: "remote_status", text: `{"routes":{"fixture":{"enabled":true}}}`, result: sshIntegrationStatusResult()}
	registry := skill.NewRegistry()
	registry.Register(tool)
	calls := 0
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		calls++
		if calls == 1 {
			return llm.Response{ToolCalls: []llm.ToolCall{{ID: "catalog", Name: "remote_status", Input: json.RawMessage(`{}`)}}}, nil
		}
		return llm.Response{Content: "One configured route; this is catalog metadata."}, nil
	}}
	a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
	a.SetDiagnostics(explanationService(t))
	out, err := a.HandleMessage(sshIntegrationContext(), sshIntegrationMessage("Покажи каталог маршрутов remote_status"))
	if err != nil || calls != 2 || tool.calls != 1 || out != "One configured route; this is catalog metadata." {
		t.Fatalf("catalog-only request forced an execution: %q err=%v models=%d tools=%d", out, err, calls, tool.calls)
	}
}

func TestSSHNativeFailureUnknownAndPendingAreNeverReplanned(t *testing.T) {
	for _, test := range []struct {
		name     string
		result   diagnostics.Result
		approval skill.ApprovalLevel
	}{
		{"blocked", diagnostics.Result{Outcome: diagnostics.OutcomeBlocked, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationNotApplicable, Cause: &diagnostics.Cause{Category: diagnostics.CategoryConfiguration, Code: "ssh_route_unavailable", RootCauseKnown: true}}, skill.ApprovalAuto},
		{"unknown", diagnostics.Result{Outcome: diagnostics.OutcomeUnknown, DispatchState: diagnostics.Dispatched, EffectKind: diagnostics.EffectUnknown, EffectState: diagnostics.EffectStateUnknown, Verification: diagnostics.VerificationUnverified, NativeRef: &diagnostics.NativeRef{Kind: "ssh", ID: "fixture-native-execution"}}, skill.ApprovalAuto},
		{"partial", diagnostics.Result{Outcome: diagnostics.OutcomePartial, DispatchState: diagnostics.DispatchUnknown, EffectKind: diagnostics.EffectUnknown, EffectState: diagnostics.EffectPartial, Verification: diagnostics.VerificationUnverified, NativeRef: &diagnostics.NativeRef{Kind: "ssh", ID: "fixture-native-execution"}}, skill.ApprovalAuto},
		{"pending", diagnostics.DefaultResult(nil), skill.ApprovalPrompt},
	} {
		t.Run(test.name, func(t *testing.T) {
			tool := &sshGroundingIntegrationSkill{name: "remote_exec", text: "private-native-payload", result: test.result, approval: test.approval}
			registry := skill.NewRegistry()
			registry.Register(tool)
			calls := 0
			provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				if calls > 1 {
					t.Fatal("native failure/pending was sent back to a model for reinterpretation or retry")
				}
				return llm.Response{ToolCalls: []llm.ToolCall{{ID: "execute", Name: "remote_exec", Input: json.RawMessage(`{}`)}}}, nil
			}}
			a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
			a.SetDiagnostics(explanationService(t))
			out, err := a.HandleMessage(sshIntegrationContext(), sshIntegrationMessage(sshIntegrationRequest))
			wantTools := 1
			if test.approval == skill.ApprovalPrompt {
				wantTools = 0
			}
			if err != nil || calls != 1 || tool.calls != wantTools || strings.Contains(out, "private-native-payload") {
				t.Fatalf("native boundary changed: %q err=%v models=%d tools=%d", out, err, calls, tool.calls)
			}
			if test.approval != skill.ApprovalPrompt && out != diagnosticExplanation(context.Background(), &test.result) {
				t.Fatalf("original typed native explanation lost: %q", out)
			}
		})
	}
}

func TestSSHGuardDoesNotReplanAfterUnrelatedAction(t *testing.T) {
	confirmed := diagnostics.Success(diagnostics.VerifyAcceptancePredicate, "fixture-http-write-v1", time.Now().UTC())
	confirmed.EffectKind, confirmed.EffectState = diagnostics.EffectRemoteWrite, diagnostics.EffectConfirmed
	tool := &sshGroundingIntegrationSkill{name: "http_request", text: "unrelated action returned", result: confirmed}
	registry := skill.NewRegistry()
	registry.Register(tool)
	calls := 0
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		calls++
		if calls == 1 {
			return llm.Response{ToolCalls: []llm.ToolCall{{ID: "unrelated", Name: "http_request", Input: json.RawMessage(`{}`)}}}, nil
		}
		return llm.Response{Content: "Executed kubectl get nodes: k3s-4 Ready"}, nil
	}}
	a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
	a.SetDiagnostics(explanationService(t))
	out, err := a.HandleMessage(sshIntegrationContext(), sshIntegrationMessage(sshIntegrationRequest))
	if err != nil || calls != 2 || tool.calls != 1 || out == "" || strings.Contains(out, "k3s-4") {
		t.Fatalf("unrelated action triggered an extra retry or invented evidence: %q err=%v models=%d tools=%d", out, err, calls, tool.calls)
	}
}

func TestSSHExhaustedCatalogLoopNeverSavesFabricatedConclusion(t *testing.T) {
	tool := &sshGroundingIntegrationSkill{name: "remote_status", text: `{"routes":{}}`, result: sshIntegrationStatusResult()}
	registry := skill.NewRegistry()
	registry.Register(tool)
	calls := 0
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		calls++
		input, err := json.Marshal(map[string]int{"synthetic_iteration": calls})
		if err != nil {
			t.Fatal(err)
		}
		return llm.Response{Content: "Invented partial result: k3s-4 Ready", ToolCalls: []llm.ToolCall{{ID: uuid.NewString(), Name: "remote_status", Input: input}}}, nil
	}}
	store := newSynthTestStore(t)
	a := New(provider, store, registry, "test", "", 200000, zap.NewNop())
	a.SetDiagnostics(explanationService(t))
	out, err := a.HandleMessage(sshIntegrationContext(), sshIntegrationMessage(sshIntegrationRequest))
	if err != nil || calls != maxIterations || tool.calls != maxIterations || out == "" || strings.Contains(out, "k3s-4") {
		t.Fatalf("exhaustion exposed a fabricated partial result: %q err=%v models=%d tools=%d", out, err, calls, tool.calls)
	}
	history, err := store.GetHistory(context.Background(), "web:ssh-fixture-owner", 10)
	if err != nil || len(history) == 0 || history[len(history)-1].Content != out {
		t.Fatalf("exhausted guard did not retain only the honest final: %v %v", history, err)
	}
}

func TestSSHOperationalGuardPreservesAdviceHistoryAndWhyQueries(t *testing.T) {
	for _, message := range []string{"Как выполнить kubectl get nodes через SSH?", "Почему remote_exec вернул ошибку?", "Покажи прошлый результат remote_exec", "Не запускай remote_exec; объясни команду", "How does SSH work?"} {
		t.Run(message, func(t *testing.T) {
			registry := skill.NewRegistry()
			registry.Register(&sshGroundingIntegrationSkill{name: "remote_status"})
			registry.Register(&sshGroundingIntegrationSkill{name: "remote_exec"})
			calls := 0
			provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				return llm.Response{Content: "Explanation only; no new operation requested."}, nil
			}}
			a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
			a.SetDiagnostics(explanationService(t))
			out, err := a.HandleMessage(sshIntegrationContext(), sshIntegrationMessage(message))
			if err != nil || calls != 1 || out != "Explanation only; no new operation requested." {
				t.Fatalf("non-operational request forced a new execution: %q err=%v models=%d", out, err, calls)
			}
		})
	}
}

func TestKubernetesPublicDocsUsesWebSearchWithoutSSH(t *testing.T) {
	const question = "Проверь официальную документацию Kubernetes о liveness, readiness и startup probes и пришли ссылку на найденную страницу."
	const source = "https://kubernetes.io/docs/concepts/configuration/liveness-readiness-startup-probes/"
	for _, failing := range []bool{false, true} {
		t.Run(map[bool]string{false: "results", true: "provider_failure"}[failing], func(t *testing.T) {
			registry := skill.NewRegistry()
			catalog := &sshGroundingIntegrationSkill{name: "remote_status"}
			execution := &sshGroundingIntegrationSkill{name: "remote_exec", approval: skill.ApprovalPrompt}
			registry.Register(catalog)
			registry.Register(execution)
			web := &sshGroundingIntegrationSkill{name: "websearch", text: source,
				result: diagnostics.Success(diagnostics.VerifyAcceptancePredicate, "search-results-v1", time.Now())}
			failure := newFailedSearchFixture()
			if failing {
				registry.Register(failure)
			} else {
				registry.Register(web)
			}
			modelCalls := 0
			provider := &funcProvider{fn: func(_ context.Context, req llm.Request) (llm.Response, error) {
				modelCalls++
				if strings.Contains(req.SystemPrompt, sshEvidenceDirective) || slices.ContainsFunc(req.Tools, func(tool llm.ToolDefinition) bool {
					return sshTool(tool.Name)
				}) {
					t.Fatal("documentation search exposed the SSH route")
				}
				if modelCalls == 1 {
					if req.ForceTool != "websearch" || !strings.Contains(req.SystemPrompt, kubernetesDocsDirective) {
						t.Fatalf("public docs missing websearch routing: %q", req.ForceTool)
					}
					tools := []llm.ToolCall{{Name: "websearch", ID: "search", Input: json.RawMessage(`{"query":"Kubernetes probes"}`)}}
					if !failing {
						tools = append(tools, llm.ToolCall{Name: "remote_status", ID: "catalog", Input: json.RawMessage(`{}`)}, llm.ToolCall{Name: "remote_exec", ID: "command", Input: json.RawMessage(`{}`)})
					}
					return llm.Response{ToolCalls: tools}, nil
				}
				results := req.ToolExchanges[0].Results
				if failing || modelCalls != 2 || len(results) != 3 || results[0].Content != source ||
					!results[1].IsError || !results[2].IsError || results[2].PendingApproval {
					t.Fatalf("incorrect tool evidence: %+v", results)
				}
				return llm.Response{Content: "Документация Kubernetes: " + source}, nil
			}}
			store := newSynthTestStore(t)
			a := New(provider, store, registry, "test", "", 200000, zap.NewNop())
			a.SetDiagnostics(explanationService(t))
			msg := newTestMsg("kubernetes-docs", question)
			msg.ChannelType, msg.Locale, msg.LanguageCode, msg.ProvenPrivateRoute = "telegram", "en", "en", true
			out, err := a.HandleMessage(context.Background(), msg)
			want := "Документация Kubernetes: " + source
			if failing {
				want = "Веб-поиск не удался. DuckDuckGo вернул HTTP 202 вместо результатов. Exa ограничил число запросов (HTTP 429)."
			}
			if err != nil || out != want || catalog.calls != 0 || execution.calls != 0 || web.calls+failure.calls != 1 {
				t.Fatalf("wrong reply or tool dispatch: reply=%q error=%v catalog=%d execution=%d search=%d", out, err, catalog.calls, execution.calls, web.calls+failure.calls)
			}
			history, err := store.GetHistory(context.Background(), msg.ChatID, 10)
			if err != nil || len(history) == 0 || history[len(history)-1].Content != want {
				t.Fatalf("reply was not persisted: %+v, %v", history, err)
			}
		})
	}
}

func TestKubernetesPublicDocsWithNoWebSearchReportsUnavailable(t *testing.T) {
	if err := i18n.Init(); err != nil {
		t.Fatal(err)
	}
	registry := skill.NewRegistry()
	registry.Register(&sshGroundingIntegrationSkill{name: "remote_status"})
	registry.Register(&sshGroundingIntegrationSkill{name: "remote_exec"})
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		t.Fatal("unavailable websearch must not report an unverified source")
		return llm.Response{}, nil
	}}
	a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
	msg := newTestMsg("kubernetes-docs", "Проверь официальную документацию Kubernetes.")
	msg.ChannelType, msg.Locale, msg.ProvenPrivateRoute = "telegram", "ru", true
	out, err := a.HandleMessage(context.Background(), msg)
	if err != nil || !strings.Contains(out, "веб-поиск недоступен") {
		t.Fatalf("reply=%q error=%v", out, err)
	}
}

func TestSSHMissingInvocationProducesDurableHostCause(t *testing.T) {
	store := newSynthTestStore(t)
	cipher, err := config.NewEncryptor(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	service, err := diagnostics.NewService(store.DiagnosticRepository(), cipher, diagnostics.Options{Observe: true, Persist: true, Explain: true, FlushInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	service.Start(context.Background())
	t.Cleanup(func() { _ = service.Close(context.Background()) })
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		return llm.Response{Content: "Executed the remote command, k3s-4 Ready"}, nil
	}}
	a := New(provider, store, skill.NewRegistry(), "test", "", 200000, zap.NewNop())
	a.SetDiagnostics(service)
	msg := sshIntegrationMessage(sshIntegrationRequest)
	msg.ResolvedUserID, msg.UserID = uuid.NewString(), ""
	msg.UserID, msg.ChatID = msg.ResolvedUserID, "web:"+msg.ResolvedUserID
	if err = store.CreateUser(context.Background(), &domain.User{ID: msg.ResolvedUserID, Username: "ssh-guard-fixture", PasswordHash: "synthetic-fixture"}); err != nil {
		t.Fatal(err)
	}
	a.saveAssistantResponse(context.Background(), msg.ChatID, "Existing synthetic conversation")
	if _, err = a.HandleMessage(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	ctx, err := service.BindScope(context.Background(), diagnostics.Scope{OwnerID: msg.ResolvedUserID, CallerID: msg.ResolvedUserID, ConversationID: msg.ChatID, Domain: diagnostics.DomainPersonal, Private: true})
	if err != nil {
		t.Fatal(err)
	}
	scope, _ := diagnostics.ScopeFrom(ctx)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		page, readErr := service.List(ctx, scope, diagnostics.Query{Limit: 100}, "")
		if readErr != nil {
			t.Fatal(readErr)
		}
		for _, item := range page.Items {
			if item.Action != "evidence_guard" {
				continue
			}
			result := item.Result
			if item.Family != diagnostics.FamilySSH || result.Cause == nil || result.Cause.Code != "ssh_tool_not_invoked" || !result.Cause.RootCauseKnown || result.DispatchState != diagnostics.NotDispatched || result.EffectKind != diagnostics.EffectNone || result.NativeRef != nil {
				t.Fatalf("missing invocation became an invented native effect: %+v", item)
			}
			if item.Scope.OwnerID != msg.ResolvedUserID || item.Scope.ConversationID != msg.ChatID {
				t.Fatal("host guard left the authenticated owner conversation")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("missing invocation host cause was not retained")
}
