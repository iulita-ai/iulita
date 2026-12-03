package sqlite

import (
	"context"
	"errors"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

// diagnosticStorageError consumes driver details only at the storage boundary.
// The result contains no SQL, private identifiers, paths or driver text.
func diagnosticStorageError(ctx context.Context, err error) error {
	if err == nil {
		return diagnostics.ErrUnavailable
	}
	switch {
	case errors.Is(err, diagnostics.ErrNotFound):
		return diagnostics.ErrNotFound
	case errors.Is(err, diagnostics.ErrDisabled):
		return diagnostics.ErrDisabled
	case errors.Is(err, diagnostics.ErrStaleScope):
		return diagnostics.ErrStaleScope
	case errors.Is(err, diagnostics.ErrInvalid):
		return diagnostics.ErrInvalid
	case errors.Is(err, diagnostics.ErrCapacity):
		return diagnostics.ErrCapacity
	case errors.Is(err, context.Canceled):
		return diagnostics.NewProjectionWriteError(diagnostics.ProjectionCanceled)
	}
	// An adapter classification must survive outer bounded writer wrappers,
	// without allowing an unrelated expired context to turn it into a retry.
	if errors.Is(err, diagnostics.ErrUnavailable) {
		kind, _ := diagnostics.ProjectionFailureOf(err)
		return diagnostics.NewProjectionWriteError(kind)
	}
	var coded interface{ Code() int }
	if errors.As(err, &coded) {
		switch coded.Code() & 255 {
		case 5, 6:
			return diagnostics.NewProjectionWriteError(diagnostics.ProjectionSQLiteBusy)
		case 8:
			return diagnostics.NewProjectionWriteError(diagnostics.ProjectionStorageReadonly)
		case 13:
			return diagnostics.NewProjectionWriteError(diagnostics.ProjectionStorageFull)
		case 11, 26:
			return diagnostics.NewProjectionWriteError(diagnostics.ProjectionStorageCorrupt)
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return diagnostics.NewProjectionWriteError(diagnostics.ProjectionDeadline)
	}
	return diagnostics.NewProjectionWriteError(diagnostics.ProjectionUnavailable)
}
