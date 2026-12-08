package memory

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/iulita-ai/iulita/internal/diagnostics"

	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/storage"
)

// ForgetSkill deletes facts from long-term memory.
type ForgetSkill struct {
	store storage.Repository
}

func NewForget(store storage.Repository) *ForgetSkill {
	return &ForgetSkill{store: store}
}

func (s *ForgetSkill) Name() string { return "forget" }

func (s *ForgetSkill) Description() string {
	return "Delete facts from long-term memory by ID or search query."
}

func (s *ForgetSkill) InputSchema() json.RawMessage {
	return json.RawMessage(`{
		"type": "object",
		"properties": {
			"id": {
				"type": "integer",
				"description": "Specific fact ID to delete"
			},
			"query": {
				"type": "string",
				"description": "Search query to find and delete matching facts"
			}
		}
	}`)
}

func (s *ForgetSkill) RequiredCapabilities() []string {
	return []string{"memory"}
}

type forgetInput struct {
	ID    int64  `json:"id"`
	Query string `json:"query"`
}

// Execute validates and performs the native action with bounded diagnostic evidence.
func (s *ForgetSkill) Execute(ctx context.Context, raw json.RawMessage) (nativeText string, nativeErr error) {
	ctx, finishNative := skill.NativeAction(ctx, s.Name(), raw)
	defer func() { finishNative(nativeErr) }()
	var in forgetInput
	if err := json.Unmarshal(raw, &in); err != nil {
		skill.NativeBlocked(ctx, diagnostics.CategoryValidation, "invalid_input")
		return "", fmt.Errorf("invalid input: %w", err)
	}

	chatID := skill.ChatIDFrom(ctx)
	if chatID == "" {
		return "", fmt.Errorf("chat ID not available in context")
	}
	// Account memory is shared across sources, including manually saved native
	// facts whose source chat is intentionally empty. Never delete by global ID
	// or fall back to another chat after resolving an account owner.
	if owner := skill.UserIDFrom(ctx); owner != "" {
		if effective, scoped := storage.ModelHistoryOwner(ctx); scoped && effective != owner {
			return "", fmt.Errorf("account memory requires an owner")
		}
		if accountStore, ok := s.store.(storage.AccountFacts); ok {
			user, lookupErr := s.store.GetUser(ctx, owner)
			if lookupErr != nil {
				return "", lookupErr
			}
			if user != nil {
				if in.ID > 0 {
					deleted, deleteErr := accountStore.DeleteAccountFact(ctx, owner, in.ID)
					if deleteErr != nil {
						return "", deleteErr
					}
					if !deleted {
						skill.NativeBlocked(ctx, diagnostics.CategoryLocalResource, "resource_not_found")
						return "No matching account fact found.", nil
					}
					return fmt.Sprintf("Account fact #%d deleted.", in.ID), nil
				}
				if in.Query != "" {
					count, deleteErr := accountStore.DeleteAccountFactsByQuery(ctx, owner, in.Query)
					if deleteErr != nil {
						return "", deleteErr
					}
					if count == 0 {
						skill.NativeBlocked(ctx, diagnostics.CategoryLocalResource, "resource_not_found")
					}
					return fmt.Sprintf("Deleted %d matching account fact(s).", count), nil
				}
				return "", fmt.Errorf("provide either id or query to identify facts to delete")
			}
		}
	}
	return "", fmt.Errorf("account memory requires an owner")
}
