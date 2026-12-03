package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	business "github.com/iulita-ai/iulita/internal/telegrambusiness"
)

func TestDiagnosticSecretaryNativeGenerationAndConsent(t *testing.T) {
	store, repo, key, owner := businessStoreFixture(t)
	ctx := context.Background()
	account, err := repo.DiagnosticScope(ctx, business.Scope{Key: key, OwnerID: owner})
	if err != nil {
		t.Fatal(err)
	}
	peer, err := repo.DiagnosticScope(ctx, business.Scope{Key: key, OwnerID: owner, PeerID: 303})
	if err != nil {
		t.Fatal(err)
	}
	if account.ConversationID == peer.ConversationID || peer.ResourceID != account.ResourceID || peer.Generation == 0 {
		t.Fatal("native scopes not separated")
	}
	journal := store.DiagnosticRepository()
	if epoch, readErr := journal.Epoch(ctx, peer); readErr != nil || epoch != peer.Generation {
		t.Fatalf("peer authority=%d %v", epoch, readErr)
	}
	foreign := peer
	foreign.OwnerID = uuid.NewString()
	foreign.CallerID = foreign.OwnerID
	if _, readErr := journal.Epoch(ctx, foreign); readErr == nil {
		t.Fatal("foreign owner accepted")
	}
	if err = repo.Update(ctx, key, func(state *business.State) error { state.Peers[303].Policy.Consent = false; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, readErr := journal.Epoch(ctx, peer); !errors.Is(readErr, diagnostics.ErrStaleScope) {
		t.Fatalf("revoked peer=%v", readErr)
	}
	fallback, err := repo.DiagnosticScope(ctx, business.Scope{Key: key, OwnerID: owner, PeerID: 303})
	if err != nil || fallback.ConversationID != account.ConversationID {
		t.Fatalf("denial must use account only=%+v %v", fallback, err)
	}
	if epoch, readErr := journal.Epoch(ctx, account); readErr != nil || epoch != account.Generation {
		t.Fatalf("peer-only revoke invalidated account=%v", readErr)
	}
	if err = repo.Update(ctx, key, func(state *business.State) error { state.Peers[303].Policy.Consent = true; return nil }); err != nil {
		t.Fatal(err)
	}
	restored, err := repo.DiagnosticScope(ctx, business.Scope{Key: key, OwnerID: owner, PeerID: 303})
	if err != nil {
		t.Fatal(err)
	}
	if restored.Generation <= peer.Generation {
		t.Fatal("native consent restored old generation")
	}
	if err = repo.Update(ctx, key, func(state *business.State) error { state.Connection.Epoch++; return nil }); err != nil {
		t.Fatal(err)
	}
	if current, readErr := journal.Epoch(ctx, account); readErr == nil && current == account.Generation {
		t.Fatal("old account generation accepted")
	}
	if current, readErr := journal.Epoch(ctx, restored); readErr == nil && current == restored.Generation {
		t.Fatal("old peer generation accepted")
	}
}
