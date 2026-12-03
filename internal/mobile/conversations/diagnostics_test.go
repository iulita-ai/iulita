package conversations

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/iulita-ai/iulita/internal/config"
	"github.com/iulita-ai/iulita/internal/diagnostics"
	legacy "github.com/iulita-ai/iulita/internal/storage/sqlite"
)

func TestDiagnosticMobileGenerationClearAndOwnerFence(t *testing.T) {
	r, path, owner, other, _ := fixture(t)
	conversation := create(t, r, owner)
	s, err := legacy.New(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if err = s.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	repo := s.DiagnosticRepository()
	scope := diagnostics.Scope{OwnerID: owner, CallerID: owner, ConversationID: conversation.ID, Domain: diagnostics.DomainMobile, Generation: 1, Private: true}
	cipher, err := config.NewEncryptor(bytes.Repeat([]byte{7}, 32))
	if err != nil {
		t.Fatal(err)
	}
	ciphertext, err := cipher.Encrypt(`{"code":"synthetic_failure"}`)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Microsecond)
	record := diagnostics.StoredRecord{AttemptID: uuid.NewString(), OperationID: uuid.NewString(), RootID: uuid.NewString(), Scope: scope, Sequence: 1, StartedAt: now, ObservedAt: now, ExpiresAt: now.Add(time.Hour), Ciphertext: ciphertext}
	if epoch, e := repo.Epoch(ctx, scope); e != nil || epoch != 1 {
		t.Fatalf("mobile native epoch %d: %v", epoch, e)
	}
	if err = repo.SaveBatch(ctx, []diagnostics.StoredRecord{record}); err != nil {
		t.Fatal(err)
	}
	foreign := scope
	foreign.OwnerID = other
	foreign.CallerID = other
	if _, err = repo.Get(ctx, foreign, record.AttemptID); !errors.Is(err, diagnostics.ErrStaleScope) {
		t.Fatal("foreign mobile scope read", err)
	}
	cleared, err := r.Clear(ctx, owner, conversation.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if err = repo.SaveBatch(ctx, []diagnostics.StoredRecord{record}); !errors.Is(err, diagnostics.ErrStaleScope) {
		t.Fatalf("native clear resurrected projection: %v", err)
	}
	var count int
	if err = r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM diagnostic_operations WHERE owner_id=? AND conversation_id=?`, owner, conversation.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("native clear did not erase projection %d: %v", count, err)
	}
	scope.Generation = cleared.Generation
	record.Scope = scope
	record.AttemptID = uuid.NewString()
	if err = repo.SaveBatch(ctx, []diagnostics.StoredRecord{record}); err != nil {
		t.Fatal(err)
	}
	if _, err = r.Archive(ctx, owner, conversation.ID, cleared.Version, true); err != nil {
		t.Fatal(err)
	}
	if _, err = repo.Get(ctx, scope, record.AttemptID); !errors.Is(err, diagnostics.ErrStaleScope) {
		t.Fatal("archived mobile scope remained available", err)
	}
	if err = s.DeleteUser(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if err = r.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM diagnostic_operations WHERE owner_id=?`, owner).Scan(&count); err != nil || count != 0 {
		t.Fatalf("deleted mobile owner retained projection %d: %v", count, err)
	}
}
