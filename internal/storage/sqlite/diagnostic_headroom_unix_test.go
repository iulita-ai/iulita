//go:build linux || darwin

package sqlite

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"testing"
)

func TestDiagnosticHeadroomNativeFilesystemAndOverflow(t *testing.T) {
	_, _, _, path := diagnosticFixture(t)
	if available, err := diagnosticFilesystemAvailable(context.Background(), path); err != nil || available == 0 {
		t.Fatal("existing database filesystem unavailable", available, err)
	}
	if available, err := diagnosticFilesystemAvailable(context.Background(), filepath.Join(filepath.Dir(path), "not-created.db")); err != nil || available == 0 {
		t.Fatal("not-created database did not probe its existing parent", available, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := diagnosticFilesystemAvailable(ctx, path); !errors.Is(err, context.Canceled) {
		t.Fatal("native probe ignored prior cancellation", err)
	}
	for _, fixture := range []struct{ blocks, size, want uint64 }{
		{3, 4096, 12288}, {math.MaxUint64, 4096, math.MaxUint64}, {math.MaxUint64, 0, 0},
	} {
		if got := diagnosticHeadroomBytes(fixture.blocks, fixture.size); got != fixture.want {
			t.Fatal("available-byte arithmetic wrapped", fixture, got)
		}
	}
}
