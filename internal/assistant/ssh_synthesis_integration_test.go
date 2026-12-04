package assistant

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/credential"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/llm"
	engine "github.com/iulita-ai/iulita/internal/remoteaccess"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/skill/interact"
	remoteskill "github.com/iulita-ai/iulita/internal/skill/remoteaccess"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
	"go.uber.org/zap"
	"golang.org/x/crypto/ssh"
)

const sshSynthesisCommand = "sudo -n k3s kubectl get nodes -o wide"
const sshSynthesisOutput = "NAME STATUS ROLES\nfixture-1 Ready control-plane\nfixture-2 Ready worker\nfixture-3 Ready worker\npassword=SSH_SYNTHESIS_SECRET\n"

type sshSynthesisTransport struct {
	calls atomic.Int32
	run   func(context.Context, engine.TransportRequest) (engine.TransportResult, error)
}

func (s *sshSynthesisTransport) Run(ctx context.Context, request engine.TransportRequest) (engine.TransportResult, error) {
	s.calls.Add(1)
	if s.run != nil {
		return s.run(ctx, request)
	}
	code := 0
	return engine.TransportResult{Dispatched: true, ExitCode: &code, Stdout: []byte(sshSynthesisOutput)}, nil
}

type sshSynthesisConfirmer struct {
	t              *testing.T
	owner          string
	approved       bool
	wrongActor     bool
	err            error
	calls          int
	privateReplies int
	expectsSharing bool
	after          func()
}

func (s *sshSynthesisConfirmer) Confirm(_ context.Context, approval interact.Confirmation, actor interact.Actor) (interact.Decision, error) {
	s.calls++
	if actor.UserID != s.owner || approval.Nonce == "" || approval.Fingerprint == "" || approval.Reason != interact.ConfirmSSHCommand || !strings.Contains(approval.Preview, sshSynthesisCommand) {
		s.t.Fatal("native immutable owner confirmation was not preserved")
	}
	if strings.Contains(approval.Preview, "MODEL ANALYSIS ENABLED") != s.expectsSharing {
		s.t.Fatal("model-sharing consent differs from the native request")
	}
	if s.wrongActor {
		actor.UserID = "other-owner"
	}
	if s.after != nil {
		s.after()
	}
	return interact.Decision{Approved: s.approved, Actor: actor}, s.err
}

func (s *sshSynthesisConfirmer) DeliverPrivateResult(_ context.Context, actor interact.Actor, executionID, text string) error {
	if actor.UserID != s.owner || executionID == "" || text == "" {
		s.t.Fatal("private result lost its requesting owner or native identity")
	}
	s.privateReplies++
	return nil
}

type sshSynthesisStarts struct{ names []string }

func (s *sshSynthesisStarts) NotifyStatus(_ context.Context, _ string, event channel.StatusEvent) error {
	if event.Type == "skill_start" {
		s.names = append(s.names, event.SkillName)
	}
	return nil
}

type sshSynthesisFixture struct {
	store     *sqlite.Store
	service   *engine.Service
	journal   *diagnostics.Service
	registry  *skill.Registry
	transport *sshSynthesisTransport
	confirmer *sshSynthesisConfirmer
	starts    *sshSynthesisStarts
	msg       channel.IncomingMessage
	input     json.RawMessage
	ctx       context.Context
	scope     diagnostics.Scope
	owner     string
}

func newSSHSynthesisFixture(t *testing.T, modelOutput bool, action string) *sshSynthesisFixture {
	t.Helper()
	f := &sshSynthesisFixture{store: newSynthTestStore(t), owner: uuid.NewString(), registry: skill.NewRegistry(), transport: &sshSynthesisTransport{}, starts: &sshSynthesisStarts{}}
	if err := f.store.CreateUser(context.Background(), &domain.User{ID: f.owner, Username: "ssh-synthesis-fixture", Role: domain.RoleAdmin, PasswordHash: "synthetic-password-hash"}); err != nil {
		t.Fatal(err)
	}
	cipher, err := config.NewEncryptor(make([]byte, 32))
	if err != nil {
		t.Fatal(err)
	}
	vault := credential.NewStore(credential.NewStorageAdapter(f.store), cipher, zap.NewNop())
	f.service, err = engine.NewService(filepath.Join(t.TempDir(), "ssh-catalog.json"), vault, f.transport)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = f.service.Close() })
	f.service.SetPrincipalChecker(func(ctx context.Context, owner string) bool {
		user, readErr := f.store.GetUser(ctx, owner)
		return readErr == nil && user != nil && !user.Disabled && !user.MustChangePass
	})
	caller := engine.Scope{OwnerID: f.owner, CallerID: "remote_" + action}
	public, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := ssh.NewPublicKey(public)
	if err != nil {
		t.Fatal(err)
	}
	server, err := f.service.PutServer(caller, engine.Server{Address: "127.0.0.1", Port: 22, Enabled: true, HostKeys: []string{string(ssh.MarshalAuthorizedKey(key))}, TrustSource: "synthetic-fixture"})
	if err != nil {
		t.Fatal(err)
	}
	identity, err := f.service.PutIdentity(context.Background(), caller, engine.Identity{Username: "fixture", AuthType: "password", Enabled: true}, &engine.Secret{Password: "SSH_SYNTHESIS_SECRET"}) // gitleaks:allow -- Synthetic local-only fixture credential, never used with a real server.
	if err != nil {
		t.Fatal(err)
	}
	route, err := f.service.PutRoute(caller, engine.Route{Enabled: true, Hops: []engine.Hop{{ServerID: server.ID, IdentityID: identity.ID}}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.service.PutGrant(caller, engine.Grant{CallerID: caller.CallerID, RouteID: route.ID, Capability: "exec", Enabled: true, AllowModelOutput: modelOutput, ExpiresAt: time.Now().Add(time.Hour)}); err != nil {
		t.Fatal(err)
	}
	if err = f.service.SetEnabled(true); err != nil {
		t.Fatal(err)
	}
	f.registry.Register(remoteskill.New(f.service, "status"))
	f.registry.EnableSkill("remote_status")
	f.registry.Register(remoteskill.New(f.service, action))
	f.registry.EnableSkill("remote_" + action)
	f.journal, err = diagnostics.NewService(f.store.DiagnosticRepository(), cipher, diagnostics.Options{Observe: true, Persist: true, Explain: true, FlushInterval: 10 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	f.journal.Start(context.Background())
	t.Cleanup(func() { _ = f.journal.Close(context.Background()) })
	f.msg = newTestMsg("web:"+f.owner, "Проверь состояние k3s через remote_status и remote_exec с анализом разрешённого вывода")
	f.msg.ResolvedUserID, f.msg.UserID, f.msg.Locale = f.owner, f.owner, "en"
	f.confirmer = &sshSynthesisConfirmer{t: t, owner: f.owner, approved: true, expectsSharing: modelOutput}
	f.ctx = interact.WithConfirmer(context.Background(), f.confirmer)
	f.input, err = json.Marshal(engine.ExecuteRequest{RouteID: route.ID, Command: sshSynthesisCommand, TimeoutSeconds: 30, ModelOutput: modelOutput})
	if err != nil {
		t.Fatal(err)
	}
	bound, err := f.journal.BindScope(f.ctx, diagnostics.Scope{OwnerID: f.owner, CallerID: f.owner, ConversationID: f.msg.ChatID, Domain: diagnostics.DomainPersonal, Private: true})
	if err != nil {
		t.Fatal(err)
	}
	f.scope, _ = diagnostics.ScopeFrom(bound)
	return f
}

func (f *sshSynthesisFixture) assistant(provider llm.Provider) *Assistant {
	a := New(provider, f.store, f.registry, "test", "", 200000, zap.NewNop())
	a.SetDiagnostics(f.journal)
	a.SetStatusNotifier(f.starts)
	return a
}

func (f *sshSynthesisFixture) nativeObservation(t *testing.T, action string) diagnostics.Observation {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		page, err := f.journal.List(context.Background(), f.scope, diagnostics.Query{Limit: 100}, "")
		if err != nil {
			t.Fatal(err)
		}
		for i := range page.Items {
			row := &page.Items[i]
			if row.Action == action && !row.FinishedAt.IsZero() {
				return *row
			}
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("actual native SSH diagnostic was not retained")
	return diagnostics.Observation{}
}

func sshSynthesisPlanningResponse(f *sshSynthesisFixture, iteration int) llm.Response {
	if iteration == 1 {
		return llm.Response{ToolCalls: []llm.ToolCall{{ID: "catalog", Name: "remote_status", Input: json.RawMessage(`{}`)}}}
	}
	return llm.Response{ToolCalls: []llm.ToolCall{{ID: "native-exec", Name: "remote_exec", Input: f.input}}}
}

func TestSSHRealReleasedUnverifiedResultReceivesExactlyOneAnalysis(t *testing.T) {
	for _, locale := range []string{"en", "ru"} {
		t.Run(locale, func(t *testing.T) {
			f := newSSHSynthesisFixture(t, true, "exec")
			f.msg.Locale = locale
			calls, analyses := 0, 0
			answer := "The released table contains three Ready fixture nodes; this command alone does not establish full cluster health."
			if locale == "ru" {
				answer = "В разрешённом выводе три узла Ready. Этой команды недостаточно для проверки полного здоровья кластера."
			}
			provider := &funcProvider{fn: func(ctx context.Context, request llm.Request) (llm.Response, error) {
				calls++
				if calls <= 2 {
					return sshSynthesisPlanningResponse(f, calls), nil
				}
				analyses++
				if analyses != 1 || len(request.Tools) != 0 || request.ForceTool != "" || !request.SingleAttempt || request.Operation != "ssh_synthesis" || !skill.RemoteOutputUsedInTurn(ctx) {
					t.Fatal("analysis was not a single tool-free tainted model request")
				}
				scope, ok := diagnostics.ScopeFrom(ctx)
				if !ok || scope != f.scope || diagnostics.TraceFrom(ctx).RootID == "" {
					t.Fatal("analysis lost current owner scope or root")
				}
				wire, err := json.Marshal(request)
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(wire), "fixture-3 Ready") || strings.Contains(string(wire), "SSH_SYNTHESIS_SECRET") {
					t.Fatal("released projection was lost or a native secret reached the model")
				}
				for _, exchange := range request.ToolExchanges {
					for _, result := range exchange.Results {
						for _, privateField := range []string{`"owner_id"`, `"route_id"`, `"artifact_id"`, `"plan_hash"`, `"credential_versions"`} {
							if strings.Contains(result.Content, privateField) {
								t.Fatal("private native control DTO reached synthesis instead of released projection")
							}
						}
					}
				}
				return llm.Response{Content: answer}, nil
			}}
			a := f.assistant(provider)
			hook := &modifyingHook{}
			a.AddPostHook(hook)
			out, err := a.HandleMessage(f.ctx, f.msg)
			row := f.nativeObservation(t, "remote_exec")
			if row.Result.Outcome != diagnostics.OutcomeUnverified || row.Result.DispatchState != diagnostics.Dispatched || row.Result.EffectState != diagnostics.EffectStateUnknown || row.Result.Verification == diagnostics.VerificationVerified || !sshOutputAvailable(&row.Result) || row.RootID == "" || row.Scope != f.scope {
				t.Fatalf("test accidentally upgraded native evidence: %+v", row.Result)
			}
			t.Logf("actual native receipt: outcome=%s dispatch=%s effect=%s released=%t", row.Result.Outcome, row.Result.DispatchState, row.Result.EffectState, sshOutputAvailable(&row.Result))
			if err != nil || analyses != 1 || calls != 3 || out != answer || f.transport.calls.Load() != 1 || f.confirmer.calls != 1 || f.confirmer.privateReplies != 0 || hook.calls != 0 {
				t.Fatalf("real result was suppressed/replayed/duplicated: %q err=%v models=%d analyses=%d native=%d confirmations=%d privateReplies=%d hooks=%d", out, err, calls, analyses, f.transport.calls.Load(), f.confirmer.calls, f.confirmer.privateReplies, hook.calls)
			}
		})
	}
}

func TestSSHRealSynthesisCannotDispatchAnyProviderRequestedTool(t *testing.T) {
	f := newSSHSynthesisFixture(t, true, "exec")
	sentinel := &sshGroundingIntegrationSkill{name: "datetime", text: "must not run"}
	f.registry.Register(sentinel)
	calls := 0
	provider := &funcProvider{fn: func(_ context.Context, request llm.Request) (llm.Response, error) {
		calls++
		if calls <= 2 {
			return sshSynthesisPlanningResponse(f, calls), nil
		}
		if calls > 3 || len(request.Tools) != 0 {
			t.Fatal("synthesis escaped its one-shot tool-free request")
		}
		return llm.Response{Content: "UNSAFE_MODEL_TEXT", ToolCalls: []llm.ToolCall{{ID: "replay", Name: "remote_exec", Input: f.input}, {ID: "metadata", Name: "remote_status", Input: json.RawMessage(`{}`)}, {ID: "local", Name: "datetime", Input: json.RawMessage(`{}`)}}}, nil
	}}
	out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
	if err != nil || calls != 3 || f.transport.calls.Load() != 1 || f.confirmer.calls != 1 || sentinel.calls != 0 || len(f.starts.names) != 2 || strings.Contains(out, "UNSAFE_MODEL_TEXT") || out == "" {
		t.Fatalf("provider tool calls dispatched or text leaked: %q err=%v models=%d native=%d confirmations=%d local=%d starts=%v", out, err, calls, f.transport.calls.Load(), f.confirmer.calls, sentinel.calls, f.starts.names)
	}
}

func TestSSHRealNativeFencesNeverStartSynthesis(t *testing.T) {
	for _, mode := range []string{"private", "unknown", "failed", "denied", "wrong_actor", "confirmation_timeout", "empty_projection"} {
		t.Run(mode, func(t *testing.T) {
			f := newSSHSynthesisFixture(t, mode != "private", "exec")
			switch mode {
			case "unknown":
				f.transport.run = func(context.Context, engine.TransportRequest) (engine.TransportResult, error) {
					return engine.TransportResult{Dispatched: true, Stdout: []byte(sshSynthesisOutput)}, errors.New("synthetic lost transport acknowledgement")
				}
			case "failed":
				f.transport.run = func(context.Context, engine.TransportRequest) (engine.TransportResult, error) {
					return engine.TransportResult{Dispatched: false, ErrorCode: "connection_refused", ErrorStage: "connect"}, errors.New("synthetic connection failure")
				}
			case "denied":
				f.confirmer.approved = false
			case "wrong_actor":
				f.confirmer.wrongActor = true
			case "confirmation_timeout":
				f.confirmer.err = context.DeadlineExceeded
			case "empty_projection":
				f.transport.run = func(context.Context, engine.TransportRequest) (engine.TransportResult, error) {
					code := 0
					return engine.TransportResult{Dispatched: true, ExitCode: &code}, nil
				}
			}
			calls := 0
			provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				if calls > 2 {
					t.Fatal("a private/failed/ambiguous/unapproved result started model analysis or a retry")
				}
				return sshSynthesisPlanningResponse(f, calls), nil
			}}
			out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
			wantNative := int32(1)
			if mode == "denied" || mode == "wrong_actor" || mode == "confirmation_timeout" {
				wantNative = 0
			}
			if err != nil || calls != 2 || f.transport.calls.Load() != wantNative || f.confirmer.calls != 1 || out == "" || strings.Contains(out, "fixture-3 Ready") || strings.Contains(out, "SSH_SYNTHESIS_SECRET") {
				t.Fatalf("native fence changed: %q err=%v models=%d native=%d confirmations=%d", out, err, calls, f.transport.calls.Load(), f.confirmer.calls)
			}
			if (mode == "private" || mode == "unknown" || mode == "empty_projection") && (strings.Contains(out, "was not dispatched") || strings.Contains(out, "not performed")) {
				t.Fatalf("catalog metadata erased an actually dispatched command: %q", out)
			}
			wantPrivateReplies := 0
			if mode == "private" {
				wantPrivateReplies = 1
			}
			if f.confirmer.privateReplies != wantPrivateReplies {
				t.Fatalf("raw chat duplication/private-only delivery changed: got=%d want=%d", f.confirmer.privateReplies, wantPrivateReplies)
			}
		})
	}
}

func TestSSHRealSynthesisModelFailureNeverRetriesOrLosesCompletedInvocation(t *testing.T) {
	for _, modelError := range []error{diagnosticModelError{}, llm.ErrContextTooLarge} {
		t.Run(modelError.Error(), func(t *testing.T) {
			f := newSSHSynthesisFixture(t, true, "exec")
			calls := 0
			provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				if calls <= 2 {
					return sshSynthesisPlanningResponse(f, calls), nil
				}
				if calls > 3 {
					t.Fatal("synthesis failure was compressed, retried or replanned")
				}
				return llm.Response{}, modelError
			}}
			out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
			if err != nil || calls != 3 || f.transport.calls.Load() != 1 || f.confirmer.calls != 1 || out == "" || strings.Contains(out, "was not dispatched") || strings.Contains(out, "not performed") || strings.Contains(out, "fixture-3 Ready") {
				t.Fatalf("synthesis failure replayed/lost real invocation: %q err=%v models=%d native=%d", out, err, calls, f.transport.calls.Load())
			}
		})
	}
}

func TestSSHRealReleasedResultAfterScopeClearCannotReachSynthesis(t *testing.T) {
	f := newSSHSynthesisFixture(t, true, "exec")
	f.transport.run = func(ctx context.Context, _ engine.TransportRequest) (engine.TransportResult, error) {
		if err := f.store.ClearHistory(ctx, f.msg.ChatID); err != nil {
			t.Fatal(err)
		}
		code := 0
		return engine.TransportResult{Dispatched: true, ExitCode: &code, Stdout: []byte(sshSynthesisOutput)}, nil
	}
	calls := 0
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		calls++
		if calls > 2 {
			t.Fatal("stale captured generation sent remote output to model analysis")
		}
		return sshSynthesisPlanningResponse(f, calls), nil
	}}
	out, _ := f.assistant(provider).HandleMessage(f.ctx, f.msg)
	if calls != 2 || f.transport.calls.Load() != 1 || strings.Contains(out, "fixture-3 Ready") {
		t.Fatalf("stale scope escaped: %q models=%d native=%d", out, calls, f.transport.calls.Load())
	}
}

func TestSSHRealPartialChainNeverStartsSynthesisOrReplaysPriorStep(t *testing.T) {
	f := newSSHSynthesisFixture(t, true, "chain")
	f.input = json.RawMessage(`{"steps":[` + string(f.input) + `,` + string(f.input) + `]}`)
	f.transport.run = func(context.Context, engine.TransportRequest) (engine.TransportResult, error) {
		code := 0
		if f.transport.calls.Load() == 2 {
			code = 1
		}
		return engine.TransportResult{Dispatched: true, ExitCode: &code, Stdout: []byte(sshSynthesisOutput)}, nil
	}
	calls := 0
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		calls++
		if calls == 1 {
			return sshSynthesisPlanningResponse(f, calls), nil
		}
		if calls > 2 {
			t.Fatal("partial native chain started synthesis or another execution round")
		}
		return llm.Response{ToolCalls: []llm.ToolCall{{ID: "actual-chain", Name: "remote_chain", Input: f.input}}}, nil
	}}
	out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
	if err != nil || calls != 2 || f.transport.calls.Load() != 2 || f.confirmer.calls != 2 || out == "" || strings.Contains(out, "fixture-3 Ready") {
		t.Fatalf("partial chain boundary changed: %q err=%v models=%d native=%d confirmations=%d", out, err, calls, f.transport.calls.Load(), f.confirmer.calls)
	}
	row := f.nativeObservation(t, "remote_chain")
	if row.Result.Outcome != diagnostics.OutcomePartial || row.Result.DispatchState != diagnostics.Dispatched {
		t.Fatalf("fixture did not produce actual partial chain evidence: %+v", row.Result)
	}
}

func TestSSHRealSynthesisDoesNotRunRemainingPlannedBatchCalls(t *testing.T) {
	f := newSSHSynthesisFixture(t, true, "exec")
	sentinel := &sshGroundingIntegrationSkill{name: "datetime", text: "must not run"}
	f.registry.Register(sentinel)
	calls := 0
	provider := &funcProvider{fn: func(_ context.Context, request llm.Request) (llm.Response, error) {
		calls++
		if calls == 1 {
			return sshSynthesisPlanningResponse(f, calls), nil
		}
		if calls == 2 {
			return llm.Response{ToolCalls: []llm.ToolCall{{ID: "actual", Name: "remote_exec", Input: f.input}, {ID: "tail-local", Name: "datetime", Input: json.RawMessage(`{}`)}, {ID: "tail-replay", Name: "remote_exec", Input: f.input}}}, nil
		}
		if calls > 3 || request.Operation != "ssh_synthesis" || len(request.Tools) != 0 {
			t.Fatal("remaining planned actions escaped the synthesis boundary")
		}
		for _, exchange := range request.ToolExchanges {
			for _, call := range exchange.ToolCalls {
				matches := 0
				for _, result := range exchange.Results {
					if result.ToolCallID == call.ID {
						matches++
					}
				}
				if matches != 1 {
					t.Fatal("stopped batch left an unbalanced model exchange")
				}
			}
		}
		return llm.Response{Content: "Three Ready nodes are visible in the released output; no other commands were run."}, nil
	}}
	out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
	if err != nil || calls != 3 || f.transport.calls.Load() != 1 || sentinel.calls != 0 || f.confirmer.calls != 1 || len(f.starts.names) != 2 || !strings.Contains(out, "Three Ready nodes") {
		t.Fatalf("planned batch tail executed or analysis disappeared: %q err=%v models=%d native=%d local=%d confirmations=%d", out, err, calls, f.transport.calls.Load(), sentinel.calls, f.confirmer.calls)
	}
}

func TestSSHRealReleasedCommandOnLastIterationKeepsInvocationWithoutExtraAnalysis(t *testing.T) {
	f := newSSHSynthesisFixture(t, true, "exec")
	calls, analyses := 0, 0
	provider := &funcProvider{fn: func(_ context.Context, request llm.Request) (llm.Response, error) {
		calls++
		if request.Operation == "ssh_synthesis" {
			analyses++
			if analyses != 1 || len(request.Tools) != 0 || !request.SingleAttempt {
				t.Fatal("last-iteration synthesis was unbounded or allowed tools")
			}
			return llm.Response{Content: "Three Ready fixture nodes in the released last-iteration result."}, nil
		}
		if calls < maxIterations {
			return llm.Response{ToolCalls: []llm.ToolCall{{ID: uuid.NewString(), Name: "remote_status", Input: json.RawMessage(`{}`)}}}, nil
		}
		return sshSynthesisPlanningResponse(f, calls), nil
	}}
	out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
	if err != nil || calls != maxIterations || analyses != 0 || f.transport.calls.Load() != 1 || f.confirmer.calls != 1 || out == "" || !strings.Contains(out, "Команда SSH завершилась с кодом 0.") || strings.Contains(out, "not dispatched") || strings.Contains(out, "not performed") || strings.Contains(out, "fixture-3 Ready") || strings.Contains(out, "owner_id") {
		t.Fatalf("last tool iteration lost the real invocation or exceeded model budget: %q err=%v models=%d analyses=%d native=%d", out, err, calls, analyses, f.transport.calls.Load())
	}
}

func TestSSHRealNonzeroProcessExitAllowsOnlyOneAnalysisAndRetainsFailure(t *testing.T) {
	f := newSSHSynthesisFixture(t, true, "exec")
	f.transport.run = func(context.Context, engine.TransportRequest) (engine.TransportResult, error) {
		code := 1
		return engine.TransportResult{Dispatched: true, ExitCode: &code, Stderr: []byte("synthetic kubectl access denied; command exited without listing nodes")}, nil
	}
	calls := 0
	provider := &funcProvider{fn: func(_ context.Context, request llm.Request) (llm.Response, error) {
		calls++
		if calls <= 2 {
			return sshSynthesisPlanningResponse(f, calls), nil
		}
		if calls != 3 || len(request.Tools) != 0 || !request.SingleAttempt {
			t.Fatal("known process failure reopened the action loop")
		}
		return llm.Response{Content: "The command exited with an access error. It did not provide a node list, so cluster health remains unverified."}, nil
	}}
	out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
	if err != nil || calls != 3 || f.transport.calls.Load() != 1 || f.confirmer.calls != 1 || !strings.Contains(out, "access error") {
		t.Fatalf("known failed process could not be explained without replay: %q err=%v models=%d native=%d", out, err, calls, f.transport.calls.Load())
	}
	row := f.nativeObservation(t, "remote_exec")
	if row.Result.Outcome != diagnostics.OutcomeFailed || row.Result.Cause == nil || row.Result.Cause.Code != "native_failure" || row.Result.Cause.Stage != "process" || row.Result.Verification == diagnostics.VerificationVerified || row.Result.DispatchState != diagnostics.Dispatched {
		t.Fatalf("process failure was promoted to verified health: %+v", row.Result)
	}
}

func (f *sshSynthesisFixture) revokeGrant(t *testing.T) {
	t.Helper()
	scope := engine.Scope{OwnerID: f.owner, CallerID: "remote_exec"}
	grants := f.service.Snapshot(scope).Grants
	for id := range grants {
		grant := grants[id]
		grant.Enabled = false
		if _, err := f.service.PutGrant(scope, grant); err != nil {
			t.Fatal(err)
		}
	}
}

func TestSSHRealGrantRevocationDuringConfirmationPreventsDispatchAndAnalysis(t *testing.T) {
	f := newSSHSynthesisFixture(t, true, "exec")
	f.confirmer.after = func() { f.revokeGrant(t) }
	calls := 0
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		calls++
		if calls > 2 {
			t.Fatal("revoked native grant reached model analysis")
		}
		return sshSynthesisPlanningResponse(f, calls), nil
	}}
	out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
	if err != nil || calls != 2 || f.transport.calls.Load() != 0 || f.confirmer.calls != 1 || out == "" {
		t.Fatalf("revocation during native confirmation was bypassed: %q err=%v models=%d native=%d", out, err, calls, f.transport.calls.Load())
	}
}

func TestSSHRealReleasedOutputRevocationIsRecheckedBeforeModelAndDelivery(t *testing.T) {
	for _, phase := range []string{"before_transport", "before_delivery"} {
		t.Run(phase, func(t *testing.T) {
			f := newSSHSynthesisFixture(t, true, "exec")
			calls, modelTransports := 0, 0
			provider := &funcProvider{fn: func(ctx context.Context, request llm.Request) (llm.Response, error) {
				calls++
				if calls <= 2 {
					return sshSynthesisPlanningResponse(f, calls), nil
				}
				if calls > 3 || request.BeforeRequest == nil || !request.SingleAttempt {
					t.Fatal("synthesis lost its actual native revalidation callback")
				}
				if phase == "before_transport" {
					f.revokeGrant(t)
					if err := request.BeforeRequest(ctx); err != nil {
						return llm.Response{}, err
					}
					t.Fatal("revoked native release passed the provider transport boundary")
				}
				if err := request.BeforeRequest(ctx); err != nil {
					t.Fatal(err)
				}
				modelTransports++
				f.revokeGrant(t)
				return llm.Response{Content: "REVOKED_OUTPUT_MUST_NOT_BE_DELIVERED"}, nil
			}}
			out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
			wantTransports := 0
			if phase == "before_delivery" {
				wantTransports = 1
			}
			if err != nil || calls != 3 || modelTransports != wantTransports || f.transport.calls.Load() != 1 || f.confirmer.calls != 1 || out == "" || strings.Contains(out, "REVOKED_OUTPUT_MUST_NOT_BE_DELIVERED") {
				t.Fatalf("revoked release reached transport/delivery or replayed SSH: %q err=%v calls=%d modelTransports=%d native=%d", out, err, calls, modelTransports, f.transport.calls.Load())
			}
		})
	}
}

func TestSSHRealInvocationReceiptCannotBeReboundToAnotherRootOrScope(t *testing.T) {
	f := newSSHSynthesisFixture(t, true, "exec")
	ctx, err := f.journal.BindScope(f.ctx, f.scope)
	if err != nil {
		t.Fatal(err)
	}
	ctx = skill.WithUserRole(skill.WithUserID(skill.WithTurnTaint(ctx), f.owner), "admin")
	ctx, root := diagnostics.Begin(ctx, diagnostics.FamilyRequest, "fixture_request")
	defer diagnostics.End(ctx, root, diagnostics.DefaultResult(nil))
	call := llm.ToolCall{ID: "actual-rooted-ssh", Name: "remote_exec", Input: f.input}
	result := f.assistant(&funcProvider{}).executeSkill(ctx, f.msg.ChatID, call, 0)
	if result.IsError || result.ModelOutputRevalidate == nil || !sshSynthesisEligible(ctx, call, result) || f.transport.calls.Load() != 1 || f.confirmer.calls != 1 {
		t.Fatal("actual registered native invocation did not produce eligible host-owned evidence")
	}
	missingAuthority := result
	missingAuthority.ModelOutputRevalidate = nil
	if sshSynthesisRevalidate(ctx, call, missingAuthority) == nil {
		t.Fatal("a native fact without continuing output-sharing authority was accepted")
	}
	otherRoot := diagnostics.TraceFrom(ctx)
	otherRoot.RootID = uuid.NewString()
	otherScope := f.scope
	otherScope.OwnerID, otherScope.CallerID = uuid.NewString(), uuid.NewString()
	stale := f.scope
	stale.Generation++
	withoutTaint := diagnostics.WithTrace(diagnostics.WithScope(f.ctx, f.scope), diagnostics.TraceFrom(ctx))
	for _, candidate := range []context.Context{diagnostics.WithTrace(ctx, otherRoot), diagnostics.WithScope(ctx, otherScope), diagnostics.WithScope(ctx, stale), withoutTaint} {
		if sshSynthesisEligible(candidate, call, result) {
			t.Fatal("real receipt was reused across root/scope/generation or without turn taint")
		}
	}
	if f.transport.calls.Load() != 1 || f.confirmer.calls != 1 {
		t.Fatal("evidence validation replayed the native command or consent")
	}
}

func TestSSHRealSynthesisDoesNotPublishIncompleteOrUnknownFinishResponses(t *testing.T) {
	for _, reason := range []string{"empty_text", "length", "content_filter", "tool_use", "future_unknown_reason"} {
		t.Run(reason, func(t *testing.T) {
			f := newSSHSynthesisFixture(t, true, "exec")
			calls := 0
			provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
				calls++
				if calls <= 2 {
					return sshSynthesisPlanningResponse(f, calls), nil
				}
				if calls > 3 {
					t.Fatal("incomplete synthesis response triggered a retry")
				}
				if reason == "empty_text" {
					return llm.Response{Content: " \n\t", FinishReason: "stop"}, nil
				}
				return llm.Response{Content: "INCOMPLETE_MODEL_ANALYSIS_MUST_NOT_BE_DELIVERED", FinishReason: reason}, nil
			}}
			out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
			if err != nil || calls != 3 || f.transport.calls.Load() != 1 || f.confirmer.calls != 1 || out == "" || strings.Contains(out, "INCOMPLETE_MODEL_ANALYSIS") || strings.Contains(out, "not dispatched") || f.confirmer.privateReplies != 0 {
				t.Fatalf("unfinished synthesis leaked, replayed or erased invocation: %q err=%v models=%d native=%d", out, err, calls, f.transport.calls.Load())
			}
		})
	}
}

func TestSSHRealSynthesisDoesNotReplayUnattestedPrivateReasoning(t *testing.T) {
	f := newSSHSynthesisFixture(t, true, "exec")
	calls := 0
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		calls++
		if calls > 2 {
			t.Fatal("opaque private reasoning crossed an unattested model handoff")
		}
		response := sshSynthesisPlanningResponse(f, calls)
		if calls == 2 {
			response.ReasoningContent = "private-unattested-reasoning-canary"
		}
		return response, nil
	}}
	out, err := f.assistant(provider).HandleMessage(f.ctx, f.msg)
	if err != nil || calls != 2 || f.transport.calls.Load() != 1 || f.confirmer.calls != 1 || out == "" || strings.Contains(out, "private-unattested-reasoning-canary") || strings.Contains(out, "not dispatched") || f.confirmer.privateReplies != 0 {
		t.Fatalf("unattested reasoning leaked or real invocation was lost: %q err=%v models=%d native=%d", out, err, calls, f.transport.calls.Load())
	}
}
