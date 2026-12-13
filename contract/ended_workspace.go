package contract

// EndedWorkspace is what releasing an ended run's workspace needs: the run's own recorded paths, never its
// start_job or task read through today's schemas (a stored job is frozen evidence of its version). A path the
// record lacks is empty.
type EndedWorkspace struct {
	RunID     UUID
	Workspace AbsPath
	// TempDir is the run's temp dir as its start recorded it, nil when it never recorded one.
	TempDir *AbsPath
	// TempRoot is the root a temp dir may lie under, whatever repo temp_root override chose its parent.
	TempRoot AbsPath
}
