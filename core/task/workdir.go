package task

import "github.com/Shiftuia/faro/contract"

// WorkdirRoots are the config workdir_roots rows of the client service whose actor is source: where a task's
// workdir may lie. A client with no row, or a source no client is (the owner), gets none, so it may name no
// workdir. Never nil, since job.v1 requires an array.
func WorkdirRoots(cfg contract.Config, source contract.Actor) []contract.AbsPath {
	roots := []contract.AbsPath{}
	for _, row := range cfg.WorkdirRoots {
		for _, c := range cfg.Clients {
			if c.Name == row.Client && c.Actor == source {
				roots = append(roots, row.Root)
			}
		}
	}
	return roots
}

// workdirOf is the job's view of the task's workdir for an agent stage whose workspace is workdir: nil when the
// task names none.
func workdirOf(cfg contract.Config, rec contract.TaskRecord, kind contract.WorkspaceKind) *contract.JobPathsWorkdir {
	if kind != contract.WorkspaceKindWorkdir || rec.Spec.Workdir == nil {
		return nil
	}
	return &contract.JobPathsWorkdir{Path: *rec.Spec.Workdir, Roots: WorkdirRoots(cfg, rec.Source)}
}
