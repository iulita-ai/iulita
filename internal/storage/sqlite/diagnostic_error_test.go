package sqlite

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

type diagnosticCodeError int

func (e diagnosticCodeError) Error() string { return "private SQL and token marker" }
func (e diagnosticCodeError) Code() int     { return int(e) }

func TestDiagnosticStorageFailureClassificationIsSafeAndFinite(t *testing.T) {
	for _, test := range []struct {
		code  int
		kind  diagnostics.ProjectionFailureKind
		retry bool
	}{
		{5, diagnostics.ProjectionSQLiteBusy, true}, {6, diagnostics.ProjectionSQLiteBusy, true}, {5 | 2<<8, diagnostics.ProjectionSQLiteBusy, true}, {6 | 1<<8, diagnostics.ProjectionSQLiteBusy, true},
		{8, diagnostics.ProjectionStorageReadonly, false}, {13, diagnostics.ProjectionStorageFull, false}, {11, diagnostics.ProjectionStorageCorrupt, false}, {26, diagnostics.ProjectionStorageCorrupt, false}, {1, diagnostics.ProjectionUnavailable, false},
	} {
		err := diagnosticStorageError(context.Background(), diagnosticCodeError(test.code))
		kind, retryable := diagnostics.ProjectionFailureOf(err)
		if !errors.Is(err, diagnostics.ErrUnavailable) || kind != test.kind || retryable != test.retry || strings.Contains(err.Error(), "private") {
			t.Fatal("driver details leaked or wrong retry authority", err, kind, retryable)
		}
	}
	ctx, cancel := context.WithDeadline(context.Background(), time.Now().Add(-time.Second))
	defer cancel()
	deadline := diagnosticStorageError(ctx, context.DeadlineExceeded)
	if kind, retry := diagnostics.ProjectionFailureOf(deadline); kind != diagnostics.ProjectionDeadline || !retry {
		t.Fatal("attempt deadline lost", deadline)
	}
	for _, permanent := range []error{diagnostics.ErrUnavailable, diagnostics.ErrInvalid, diagnostics.ErrStaleScope, diagnostics.ErrCapacity, diagnostics.ErrNotFound, diagnostics.ErrDisabled, diagnosticCodeError(8)} {
		err := diagnosticStorageError(ctx, permanent)
		if _, retry := diagnostics.ProjectionFailureOf(err); retry {
			t.Fatal("permanent denial became retryable due to expired attempt", err)
		}
	}
	for _, wrapped := range []error{errors.Join(diagnostics.ErrNotFound, errors.New("private-canary")), errors.Join(diagnostics.NewProjectionWriteError(diagnostics.ProjectionWriterBusy), errors.New("private-canary"))} {
		safe := diagnosticStorageError(ctx, wrapped)
		if strings.Contains(safe.Error(), "private-canary") {
			t.Fatal("classified wrapper retained private error text", safe)
		}
		if errors.Is(wrapped, diagnostics.ErrNotFound) && !errors.Is(safe, diagnostics.ErrNotFound) {
			t.Fatal("not-found identity lost", safe)
		}
		if !errors.Is(wrapped, diagnostics.ErrNotFound) {
			if kind, retry := diagnostics.ProjectionFailureOf(safe); kind != diagnostics.ProjectionWriterBusy || !retry {
				t.Fatal("typed classification lost", safe)
			}
		}
	}
	wrapped := errors.Join(diagnostics.ErrInvalid, errors.New("private SQL marker"))
	if err := diagnosticStorageError(ctx, wrapped); !errors.Is(err, diagnostics.ErrInvalid) || strings.Contains(err.Error(), "private") {
		t.Fatal("semantic callback leaked raw cause", err)
	}
}

func TestDiagnosticMissingControlCASRetainsNotFound(t *testing.T) {
	_, projection, scope, _ := diagnosticFixture(t)
	repo := projection.(diagnostics.ControlRepository)
	missing := diagnosticControl(t, scope)
	missing.Revision = 2
	swapped, err := repo.CompareAndSwapControl(context.Background(), scope, missing.ID, 1, missing)
	if swapped || !errors.Is(err, diagnostics.ErrNotFound) || errors.Is(err, diagnostics.ErrUnavailable) {
		t.Fatal("projection classifier changed missing-control semantics", swapped, err)
	}
}

func TestDiagnosticExternalSQLiteWriterProducesRetryableClosedFailure(t *testing.T) {
	store, repo, scope, _ := diagnosticFixture(t)
	ctx := context.Background()
	conn, err := store.db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if _, err = conn.ExecContext(ctx, "BEGIN IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	defer conn.ExecContext(ctx, "ROLLBACK")
	err = repo.SaveBatch(ctx, []diagnostics.StoredRecord{diagnosticRecord(t, scope)})
	kind, retryable := diagnostics.ProjectionFailureOf(err)
	if !retryable || kind != diagnostics.ProjectionSQLiteBusy && kind != diagnostics.ProjectionDeadline || !errors.Is(err, diagnostics.ErrUnavailable) {
		t.Fatal("real external SQLite lock was not typed as bounded contention", kind, retryable, err)
	}
}
