//go:build !linux && !darwin

package sqlite

import (
	"context"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

func diagnosticFilesystemAvailable(context.Context, string) (uint64, error) {
	return 0, diagnostics.ErrUnavailable
}
