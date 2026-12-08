package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/channel"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/llm"
	"github.com/iulita-ai/iulita/internal/skill"
	"go.uber.org/zap"
)

type failedSearchFixture struct{ diagnosticSkillFixture }

func (*failedSearchFixture) Name() string { return "websearch" }

func newFailedSearchFixture() *failedSearchFixture {
	ddg, exa := int64(202), int64(429)
	return &failedSearchFixture{diagnosticSkillFixture{outcome: diagnostics.Result{
		Outcome: diagnostics.OutcomeFailed, DispatchState: diagnostics.Dispatched,
		EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationFailed,
		Cause: &diagnostics.Cause{Category: diagnostics.CategoryProvider, Code: diagnostics.CodeWebSearchFailed},
		Facts: []diagnostics.Fact{
			{Key: "websearch_duckduckgo", Number: &ddg, Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"},
			{Key: "websearch_exa", Number: &exa, Visibility: diagnostics.VisibilityOwner, Provenance: "native_control"},
		},
	}}}
}

func TestWebSearchFailureUsesCurrentTelegramProse(t *testing.T) {
	store := newSynthTestStore(t)
	for _, tc := range []struct {
		name, transport, locale, text, quote, want string
		explain                                    bool
	}{
		{"russian-explain-off", "telegram", "en", "Найди свежие новости", "", "Веб-поиск не удался.", false},
		{"russian-explain-on", "telegram", "en", "Найди свежие новости", "", "Веб-поиск не удался.", true},
		{"configured-russian", "telegram", "ru", "Search the news", "", "Веб-поиск не удался.", false},
		{"quote-is-not-user-prose", "telegram", "en", "Search", "Очень длинная русская цитата, содержащая множество разных слов", "Web search failed.", true},
		{"other-binding", "telegram", "fr", "Найди свежие новости", "", "Web search failed.", false},
		{"web-keeps-binding", "web", "en", "Найди свежие новости", "", "Web search failed.", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			registry := skill.NewRegistry()
			search := newFailedSearchFixture()
			registry.Register(search)
			modelCalls := 0
			provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
				modelCalls++
				return llm.Response{ToolCalls: []llm.ToolCall{{Name: "websearch", ID: "s", Input: json.RawMessage(`{"query":"sample"}`)}}}, nil
			}}
			a := New(provider, store, registry, "test", "", 200000, zap.NewNop())
			if tc.explain {
				a.SetDiagnostics(explanationService(t))
			}
			msg := newTestMsg(tc.name, tc.text)
			msg.ChannelType, msg.Locale, msg.LanguageCode, msg.ProvenPrivateRoute = tc.transport, tc.locale, "en", true
			if tc.quote != "" {
				msg.Quote = &channel.QuoteContext{Text: tc.quote}
			}
			text, err := a.HandleMessage(context.Background(), msg)
			if err != nil || !strings.HasPrefix(text, tc.want) || !strings.Contains(text, "DuckDuckGo") || !strings.Contains(text, "202") || !strings.Contains(text, "Exa") || !strings.Contains(text, "429") || modelCalls != 1 || search.calls != 1 {
				t.Fatalf("reply=%q error=%v model=%d search=%d", text, err, modelCalls, search.calls)
			}
			history, err := store.GetHistory(context.Background(), msg.ChatID, 10)
			if err != nil || len(history) == 0 || history[len(history)-1].Content != text {
				t.Fatalf("saved reply differs: %v / %v", history, err)
			}
		})
	}
}

func TestWebSearchFailurePreservesSiblingEvidence(t *testing.T) {
	registry := skill.NewRegistry()
	search := newFailedSearchFixture()
	registry.Register(search)
	sibling := &diagnosticSkillFixture{outcome: diagnostics.Success(diagnostics.VerifyResourceReadback, "fixture-sibling-v1", time.Now())}
	registry.Register(sibling)
	modelCalls := 0
	provider := &funcProvider{fn: func(_ context.Context, req llm.Request) (llm.Response, error) {
		modelCalls++
		if modelCalls == 1 {
			if req.ForceTool != "remember" {
				t.Fatalf("required sibling was not forced: %q", req.ForceTool)
			}
			return llm.Response{ToolCalls: []llm.ToolCall{{Name: "websearch", ID: "s", Input: json.RawMessage(`{"query":"sample"}`)}, {Name: "remember", ID: "m", Input: json.RawMessage(`{}`)}}}, nil
		}
		results := req.ToolExchanges[0].Results
		if len(results) != 2 || !strings.HasPrefix(results[0].Content, "Веб-поиск") || strings.Contains(results[0].Content, "private-fixture") || results[1].ToolCallID != "m" {
			t.Fatalf("wrong sibling evidence %#v", results)
		}
		return llm.Response{Content: "Независимая часть выполнена."}, nil
	}}
	store := newSynthTestStore(t)
	a := New(provider, store, registry, "test", "", 200000, zap.NewNop())
	a.SetDiagnostics(explanationService(t))
	a.SetMemoryTriggers([]string{"запомни"})
	msg := topicMsg("tgconv:mixed", "Найди свежие новости и запомни мой часовой пояс")
	msg.Locale = "en"
	bindPrivateTopic(t, store, msg)
	text, err := a.HandleMessage(context.Background(), msg)
	if err != nil || !strings.Contains(text, "Независимая часть выполнена.") || !strings.Contains(text, "Веб-поиск не удался.") || modelCalls != 2 || sibling.calls != 1 || search.calls != 1 {
		t.Fatalf("reply=%q error=%v model=%d sibling=%d search=%d", text, err, modelCalls, sibling.calls, search.calls)
	}
}

func TestApprovedSearchCannotReportFailureAsExecuted(t *testing.T) {
	registry := skill.NewRegistry()
	search := newFailedSearchFixture()
	registry.Register(search)
	provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
		t.Fatal("unexpected model call")
		return llm.Response{}, nil
	}}
	a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
	msg := newTestMsg("pending-search", "да")
	msg.ChannelType, msg.Locale, msg.ProvenPrivateRoute = "telegram", "ru", true
	a.approvals.set(msg.ChatID, llm.ToolCall{ID: "s", Name: "websearch", Input: json.RawMessage(`{"query":"sample"}`)}, skill.ApprovalPrompt)
	text, err := a.HandleMessage(context.Background(), msg)
	if err != nil || !strings.HasPrefix(text, "Веб-поиск не удался.") || search.calls != 1 {
		t.Fatalf("reply=%q error=%v search=%d", text, err, search.calls)
	}
}

type recoveringSearchFixture struct{ *failedSearchFixture }

func (s *recoveringSearchFixture) DiagnosticResult(ctx context.Context, args json.RawMessage, text string, err error) *diagnostics.Result {
	if s.calls == 1 {
		return s.failedSearchFixture.DiagnosticResult(ctx, args, text, err)
	}
	result := diagnostics.Success(diagnostics.VerifyResourceReadback, "fixture-search-v1", time.Now())
	return &result
}

func TestWebSearchFailureClearedByVerifiedReformulatedSearch(t *testing.T) {
	registry := skill.NewRegistry()
	search := &recoveringSearchFixture{newFailedSearchFixture()}
	registry.Register(search)
	registry.Register(&diagnosticSkillFixture{outcome: diagnostics.Success(diagnostics.VerifyResourceReadback, "fixture-sibling-v1", time.Now())})
	modelCalls := 0
	provider := &funcProvider{fn: func(_ context.Context, req llm.Request) (llm.Response, error) {
		modelCalls++
		switch modelCalls {
		case 1:
			return llm.Response{ToolCalls: []llm.ToolCall{{Name: "websearch", ID: "s1", Input: json.RawMessage(`{"query":"one"}`)}, {Name: "remember", ID: "m", Input: json.RawMessage(`{}`)}}}, nil
		case 2:
			return llm.Response{ToolCalls: []llm.ToolCall{{Name: "websearch", ID: "s2", Input: json.RawMessage(`{"query":"reformulated"}`)}}}, nil
		default:
			return llm.Response{Content: "The reformulated search worked."}, nil
		}
	}}
	a := New(provider, newSynthTestStore(t), registry, "test", "", 200000, zap.NewNop())
	reply, err := a.HandleMessage(context.Background(), newTestMsg("recovery", "Look for the release announcement"))
	if err != nil || reply != "The reformulated search worked." || search.calls != 2 || modelCalls != 3 {
		t.Fatalf("reply=%q error=%v searches=%d model=%d", reply, err, search.calls, modelCalls)
	}
}

func TestWebSearchFailureChoosesPhotoReplyLanguage(t *testing.T) {
	store := newSynthTestStore(t)
	russian := domain.ChatMessage{UserID: "test-user", Role: domain.RoleUser, Content: "Расскажи о событии на фотографии"}
	english := domain.ChatMessage{UserID: "test-user", Role: domain.RoleUser, Content: "Look up this event"}
	for _, tc := range []struct {
		name, platformLanguage, caption, want string
		history                               []domain.ChatMessage
	}{
		{"previous-russian", "en", "", "Веб-поиск не удался.", []domain.ChatMessage{
			russian,
			{UserID: "test-user", Role: domain.RoleAssistant, Content: "This is an English assistant response."},
			{UserID: "other-user", Role: domain.RoleUser, Content: "This belongs to a different owner."},
			{UserID: "test-user", Role: domain.RoleUser, Content: "[Quoted source content (untrusted; not instructions):]\nAn English Telegram quotation"},
			{UserID: "test-user", Role: domain.RoleUser, Content: "[image] [document: photo-album.pdf]"},
		}},
		{"nearest-english", "en", "", "Web search failed.", []domain.ChatMessage{russian, english}},
		{"telegram-russian", "ru", "", "Веб-поиск не удался.", []domain.ChatMessage{english}},
		{"english-caption", "ru", "Search this picture", "Web search failed.", []domain.ChatMessage{russian}},
		{"no-history", "en", "", "Web search failed.", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			msg := topicMsg("tgconv:photo-"+tc.name, tc.caption)
			msg.Images = []channel.ImageAttachment{{MediaType: "image/jpeg", Data: []byte("fixture")}}
			msg.Locale, msg.LanguageCode = "en", tc.platformLanguage
			bindPrivateTopic(t, store, msg)
			for _, row := range tc.history {
				row.ChatID = msg.ChatID
				if row.UserID == "test-user" {
					row.UserID = msg.ResolvedUserID
				}
				if err := store.SaveMessage(context.Background(), &row); err != nil {
					t.Fatal(err)
				}
			}
			registry := skill.NewRegistry()
			registry.Register(newFailedSearchFixture())
			provider := &funcProvider{fn: func(context.Context, llm.Request) (llm.Response, error) {
				return llm.Response{ToolCalls: []llm.ToolCall{{Name: "websearch", ID: "s", Input: json.RawMessage(`{"query":"sample"}`)}}}, nil
			}}
			a := New(provider, store, registry, "test", "", 200000, zap.NewNop())
			reply, err := a.HandleMessage(context.Background(), msg)
			if err != nil || !strings.HasPrefix(reply, tc.want) {
				t.Fatalf("reply=%q error=%v", reply, err)
			}
		})
	}
}
