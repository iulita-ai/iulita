package handlers

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"go.uber.org/zap"

	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/domain"
	"github.com/iulita-ai/iulita/internal/storage/sqlite"
)

func TestInsightGenerationStopsWithEmptyOwnerMemory(t *testing.T) {
	ctx := context.Background()
	db, err := sqlite.New(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	for i, text := range []string{"remote travel", "remote hotel", "fruit gardening", "fruit orchard"} {
		if err := db.SaveFact(ctx, &domain.Fact{UserID: "different-owner", Content: fmt.Sprintf("FOREIGN %d %s", i, text)}); err != nil {
			t.Fatal(err)
		}
	}
	provider := &captureProvider{}
	handler := NewInsightGenerateHandler(db, provider, config.InsightsConfig{MinFacts: 2}, zap.NewNop())
	for _, payload := range []string{`{"user_id":"empty-owner"}`, `{}`} {
		got, err := handler.Handle(ctx, payload)
		if err != nil || !strings.Contains(got, `"generated":0`) || len(provider.requests) != 0 {
			t.Fatalf("empty scope reached provider: %s %v (%d requests)", got, err, len(provider.requests))
		}
	}
}
