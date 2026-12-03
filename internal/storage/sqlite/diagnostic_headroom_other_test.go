//go:build !linux && !darwin

package sqlite

import (
	"context"
	"errors"
	"testing"

	"github.com/iulita-ai/iulita/internal/diagnostics"
)

func TestDiagnosticHeadroomUnsupportedPlatformFailsClosed(t *testing.T) {
	if _, err := diagnosticFilesystemAvailable(context.Background(), "synthetic.db"); !errors.Is(err, diagnostics.ErrUnavailable) {
		t.Fatal("unsupported filesystem probe claimed capacity", err)
	}
}
