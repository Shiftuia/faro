package prepare

import (
	"errors"
	"fmt"
	"syscall"
)

// ErrInsufficientSpace marks an rw-main Prepare whose workspace_root has less free space than
// [harvest].min_free_mib, checked before anything is cloned. The run ends failed(spawn_error).
var ErrInsufficientSpace = errors.New("worker/prepare: workspace_root free space is below min_free_mib")

// CheckFreeSpace refuses an rw-main Prepare whose filesystem of path has fewer free MiB than
// minFreeMiB, naming min_free_mib so the worker_prepare_failed warning does too.
func CheckFreeSpace(path string, minFreeMiB int) error {
	var stat syscall.Statfs_t
	if err := syscall.Statfs(path, &stat); err != nil {
		return fmt.Errorf("worker/prepare: %s: %w", path, err)
	}
	freeMiB := (stat.Bavail * uint64(stat.Bsize)) / (1024 * 1024)
	if freeMiB < uint64(minFreeMiB) {
		return fmt.Errorf("worker/prepare: %s has %d MiB free, below min_free_mib %d: %w",
			path, freeMiB, minFreeMiB, ErrInsufficientSpace)
	}
	return nil
}
