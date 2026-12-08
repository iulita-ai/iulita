package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/security"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/storage"
)

// RememberSkill saves facts to long-term memory.
type RememberSkill struct {
	store storage.Repository
}

func NewRemember(store storage.Repository) *RememberSkill {
	return &RememberSkill{store: store}
}

func (s *RememberSkill) Name() string { return "remember" }

func (s *RememberSkill) Description() string {
	return "Save a fact or piece of information to long-term memory for this chat. You MUST call this tool whenever the user asks you to remember, save, note, or not forget something. Also use proactively for user preferences, important details, or anything worth recalling later. Never just acknowledge a memory request in text — always call this tool first."
}

func (s *RememberSkill) InputSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"content": {
				"type": "string",
				"description": "The fact or information to remember"
			}
		},
		"required": ["content"]
	}`)
}

func (s *RememberSkill) RequiredCapabilities() []string {
	return []string{"memory"}
}

type rememberInput struct {
	Content string `json:"content"`
}

func (s *RememberSkill) Execute(ctx context.Context, raw json.RawMessage) (string, error) {
	r, err := s.ExecuteResult(ctx, raw)
	return r.Text, err
}

// RequiredDiagnosticProof declares the verification scope required by this tool.
func (s *RememberSkill) RequiredDiagnosticProof(json.RawMessage) diagnostics.VerificationScope {
	return diagnostics.VerifyAcceptancePredicate
}

// ExecuteResult preserves native execution evidence alongside the existing response.
func (s *RememberSkill) ExecuteResult(ctx context.Context, raw json.RawMessage) (result skill.Result, resultErr error) {
	defer func() {
		if result.Diagnostic == nil {
			r := diagnostics.DefaultResult(resultErr)
			result.Diagnostic = &r
		}
	}()
	proof := func(written bool) *diagnostics.Result {
		r := diagnostics.Result{Outcome: diagnostics.OutcomeSucceeded, DispatchState: diagnostics.NotDispatched, EffectKind: diagnostics.EffectNone, EffectState: diagnostics.EffectStateNone, Verification: diagnostics.VerificationVerified, VerificationScope: diagnostics.VerifyAcceptancePredicate, VerifierRef: "memory-fact-persisted-v1", CheckedAt: time.Now().UTC()}
		if written {
			r.DispatchState, r.EffectKind, r.EffectState = diagnostics.Dispatched, diagnostics.EffectLocalWrite, diagnostics.EffectConfirmed
		}
		return &r
	}
	var in rememberInput
	if err := json.Unmarshal(raw, &in); err != nil {
		skill.NativeBlocked(ctx, diagnostics.CategoryValidation, "invalid_input")
		return result, fmt.Errorf("invalid input: %w", err)
	}

	chatID := skill.ChatIDFrom(ctx)
	if chatID == "" {
		skill.NativeBlocked(ctx, diagnostics.CategoryPolicy, "policy_denied")
		return result, fmt.Errorf("chat ID not available in context")
	}
	userID := skill.UserIDFrom(ctx)

	in.Content = security.RedactSensitiveText(in.Content)
	if in.Content == "" {
		skill.NativeBlocked(ctx, diagnostics.CategoryValidation, "invalid_input")
		return result, fmt.Errorf("content is required")
	}

	// Check for duplicates via FTS search — prefer user-scoped.
	words := strings.Fields(in.Content)
	if len(words) > 3 {
		words = words[:3]
	}
	query := strings.Join(words, " ")
	if owner, scoped := storage.ModelHistoryOwner(ctx); userID == "" || scoped && owner != userID {
		return skill.Result{}, fmt.Errorf("account memory requires an owner")
	}
	existing, err := s.store.SearchFactsByUser(ctx, userID, query, 5)
	if err != nil {
		return skill.Result{}, err
	}

	for _, f := range existing {
		if strings.EqualFold(strings.TrimSpace(f.Content), strings.TrimSpace(in.Content)) {
			return skill.Result{Text: fmt.Sprintf("Already remembered (fact #%d): %s", f.ID, f.Content), Diagnostic: proof(false)}, nil
		}
	}

	fact := &domain.Fact{
		ChatID:         chatID,
		UserID:         userID,
		Content:        in.Content,
		SourceType:     "user",
		CreatedAt:      time.Now(),
		LastAccessedAt: time.Now(),
		AccessCount:    0,
	}

	if err := s.store.SaveFact(ctx, fact); err != nil {
		skill.NativeCause(ctx, diagnostics.CategoryLocalResource, "storage_unavailable", true)
		return result, fmt.Errorf("saving fact: %w", err)
	}

	if fact.ID <= 0 {
		r := diagnostics.DefaultResult(nil)
		r.Outcome = diagnostics.OutcomeUnknown
		r.Cause = &diagnostics.Cause{Category: diagnostics.CategoryLocalResource, Code: "incomplete_response"}
		return skill.Result{Text: fmt.Sprintf("Remembered (fact #%d): %s", fact.ID, fact.Content), Diagnostic: &r}, nil
	}
	return skill.Result{Text: fmt.Sprintf("Remembered (fact #%d): %s", fact.ID, fact.Content), Diagnostic: proof(true)}, nil
}
