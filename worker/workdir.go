package worker

import (
	"fmt"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ownedfs"
)

// checkWorkdir judges the job's workdir again before any container: the folder may have been removed, swapped for a
// symlink or lost its root since intake, which ends the run spawn_error like a changed input. It is never claimed,
// so nothing Faro removes can reach it.
func checkWorkdir(job contract.Job) error {
	w := job.Paths.Workdir
	if w == nil {
		return nil
	}
	roots := make([]string, len(w.Roots))
	for i, r := range w.Roots {
		roots[i] = string(r)
	}
	if _, err := ownedfs.GrantedDir(roots, string(w.Path)); err != nil {
		return fmt.Errorf("worker: %w", err)
	}
	return nil
}
