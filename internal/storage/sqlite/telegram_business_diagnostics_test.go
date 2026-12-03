package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	business "github.com/iulita-ai/iulita/internal/telegrambusiness"
)

func TestBusinessDiagnosticIdentityAndCanonicalErasureFence(t *testing.T) {
	store, repo, key, owner := businessStoreFixture(t)
	ctx := context.Background()
	native := business.Scope{Key: key, OwnerID: owner, PeerID: 303}
	scope, err := repo.DiagnosticScope(ctx, native)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = uuid.Parse(scope.ConversationID); err != nil {
		t.Fatal("peer identity is not opaque")
	}
	if scope.Domain != diagnostics.DomainSecretary || scope.ConversationID == scope.ResourceID {
		t.Fatal("native peer/account identity collapsed")
	}
	account, err := repo.DiagnosticScope(ctx, business.Scope{Key: key, OwnerID: owner})
	if err != nil {
		t.Fatal(err)
	}
	if account.ConversationID != account.ResourceID || account.ResourceID != scope.ResourceID {
		t.Fatal("wrong native account mapping")
	}
	if err = repo.Update(ctx, key, func(state *business.State) error {
		// A service callback cannot install or reset projection authority.
		state.Connection.DiagnosticID = "forged-account"
		state.Connection.DiagnosticGeneration = 999
		peer := state.Peers[303]
		peer.DiagnosticID = "forged-peer"
		peer.DiagnosticGeneration = 999
		peer.Revision++
		peer.Messages = append(peer.Messages, business.Message{ID: 19, Text: "private source", Revision: 1})
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	unchanged, err := repo.DiagnosticScope(ctx, native)
	if err != nil || unchanged != scope {
		t.Fatal("normal content or callback changed opaque authority", err)
	}
	projection := store.DiagnosticRepository()
	record := diagnosticRecord(t, scope)
	if err = saveDiagnosticBatch(ctx, projection, []diagnostics.StoredRecord{record}); err != nil {
		t.Fatal(err)
	}
	if err = repo.Update(ctx, key, func(state *business.State) error {
		state.Peers[303].Messages = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	erased, err := repo.DiagnosticScope(ctx, native)
	if err != nil || erased.Generation != scope.Generation+1 {
		t.Fatal("source erasure did not advance native generation", err)
	}
	if _, err = projection.Get(ctx, scope, record.AttemptID); !errors.Is(err, diagnostics.ErrStaleScope) && !errors.Is(err, diagnostics.ErrNotFound) {
		t.Fatal("cleared peer projection remained readable", err)
	}
	// An already-enqueued old result cannot resurrect a cleared observation.
	if err = saveDiagnosticBatch(ctx, projection, []diagnostics.StoredRecord{record}); err != nil && !errors.Is(err, diagnostics.ErrStaleScope) {
		t.Fatal(err)
	}
	if _, err = projection.Get(ctx, erased, record.AttemptID); !errors.Is(err, diagnostics.ErrNotFound) {
		t.Fatal("stale queue result resurrected", err)
	}
}

func TestBusinessDeniedPeerUsesAccountMetadataAndRevocationIsCurrent(t *testing.T) {
	store, repo, key, owner := businessStoreFixture(t)
	ctx := context.Background()
	native := business.Scope{Key: key, OwnerID: owner, PeerID: 303}
	before, err := repo.DiagnosticScope(ctx, native)
	if err != nil {
		t.Fatal(err)
	}
	unknown, unknownErr := repo.DiagnosticScope(ctx, business.Scope{Key: key, OwnerID: owner, PeerID: 999})
	if unknownErr != nil || unknown.ConversationID != unknown.ResourceID {
		t.Fatal("unknown peer must expose account admission only", unknownErr)
	}
	if err = repo.Update(ctx, key, func(state *business.State) error { state.Peers[303].Policy.Consent = false; return nil }); err != nil {
		t.Fatal(err)
	}
	account, err := repo.DiagnosticScope(ctx, native)
	if err != nil {
		t.Fatal(err)
	}
	if account.ConversationID != account.ResourceID || account.ConversationID == before.ConversationID {
		t.Fatal("unconsented peer retained journal scope")
	}
	if _, err = store.DiagnosticRepository().Epoch(ctx, before); !errors.Is(err, diagnostics.ErrStaleScope) {
		t.Fatal("opted-out native peer remained readable", err)
	}
	if err = repo.Update(ctx, key, func(state *business.State) error {
		state.Connection.Paused = true
		state.Connection.Enabled = false
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.DiagnosticScope(ctx, business.Scope{Key: key, OwnerID: owner}); err != nil {
		t.Fatal("disabled account cannot explain its metadata", err)
	}
	if err = repo.Update(ctx, key, func(state *business.State) error { state.Connection.Quarantined = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.DiagnosticScope(ctx, native); !errors.Is(err, business.ErrDenied) {
		t.Fatal("quarantined account retained authority", err)
	}
}
