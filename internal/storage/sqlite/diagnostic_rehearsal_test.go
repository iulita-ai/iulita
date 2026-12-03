package sqlite

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// TestDiagnosticPreviousBinaryRehearsal runs the actual pre-diagnostics storage
// binary on an additive-migration fixture and on its closed-database backup.
func TestDiagnosticPreviousBinaryRehearsal(t *testing.T) {
	previous := os.Getenv("IULITA_DIAGNOSTIC_PREVIOUS_BINARY")
	if previous == "" {
		t.Skip("isolated rehearsal requires a binary built from the recorded previous revision")
	}
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "compat.db")
	run := func(path, mode string) {
		t.Helper()
		cmd := exec.CommandContext(ctx, previous, path, mode)
		output, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("previous binary %s: %v %s", mode, err, output)
		}
		t.Logf("previous binary %s: %s", mode, output)
	}
	run(path, "seed")
	store, err := New(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.RunMigrations(ctx); err != nil {
		t.Fatal(err)
	}
	scope := diagnostics.Scope{OwnerID: "019a0000-0000-7000-8000-000000000057", CallerID: "019a0000-0000-7000-8000-000000000057", ConversationID: "web:019a0000-0000-7000-8000-000000000057", Domain: diagnostics.DomainPersonal, Generation: 1, Private: true}
	record := diagnosticRecord(t, scope)
	if err = store.DiagnosticRepository().SaveBatch(ctx, []diagnostics.StoredRecord{record}); err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	// All connections are closed before copying; no live WAL is omitted.
	backup := filepath.Join(t.TempDir(), "restored.db")
	for _, suffix := range []string{"", "-wal", "-shm"} {
		data, readErr := os.ReadFile(path + suffix)
		if os.IsNotExist(readErr) {
			continue
		}
		if readErr != nil {
			t.Fatal(readErr)
		}
		if err = os.WriteFile(backup+suffix, data, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	for _, fixture := range []string{path, backup} {
		run(fixture, "verify")
		current, openErr := New(fixture)
		if openErr != nil {
			t.Fatal(openErr)
		}
		if err = current.RunMigrations(ctx); err != nil {
			t.Fatal(err)
		}
		got, readErr := current.DiagnosticRepository().Get(ctx, scope, record.AttemptID)
		if closeErr := current.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		if readErr != nil || got.Ciphertext != record.Ciphertext {
			t.Fatalf("rollback or restore changed diagnostic ciphertext: %v", readErr)
		}
	}
}
