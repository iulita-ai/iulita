package locale

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
	"github.com/iulita-ai/iulita/internal/skill"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

func TestLanguageChangeWithNoNativeChannelIsNotVerified(t *testing.T) {
	store, err := sqlite.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err = store.RunMigrations(context.Background()); err != nil {
		t.Fatal(err)
	}
	ctx := skill.WithUserID(skill.WithChatID(context.Background(), "missing-channel"), "owner")
	result, err := skill.Invoke(ctx, New(store), json.RawMessage(`{"language":"ru"}`))
	if err == nil || result.Diagnostic == nil || result.Diagnostic.Outcome == diagnostics.OutcomeSucceeded {
		t.Fatalf("zero-row locale update verified=%+v %v", result, err)
	}
}
