//go:build linux || darwin

package sqlite

import (
	"context"
	"errors"
	"math"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

func diagnosticFilesystemAvailable(ctx context.Context, path string) (uint64, error) {
	if err := ctx.Err(); err != nil {
		return 0, err
	}
	var stat unix.Statfs_t
	err := unix.Statfs(path, &stat)
	if errors.Is(err, syscall.ENOENT) {
		// Probe the actual database mount when it exists; its parent can live on
		// another filesystem when a single database file is bind mounted.
		err = unix.Statfs(filepath.Dir(path), &stat)
	}
	if err != nil {
		return 0, err
	}
	if cancelErr := ctx.Err(); cancelErr != nil {
		return 0, cancelErr
	}
	if stat.Bsize <= 0 || stat.Bavail > stat.Blocks {
		return 0, syscall.EINVAL
	}
	return diagnosticHeadroomBytes(stat.Bavail, uint64(stat.Bsize)), nil
}

func diagnosticHeadroomBytes(available, blockSize uint64) uint64 {
	if blockSize == 0 {
		return 0
	}
	if available > math.MaxUint64/blockSize {
		return math.MaxUint64
	}
	return available * blockSize
}
