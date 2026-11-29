package contract

// Rows and writes of the state port between leases and engine (D-128). They have
// no wire form, so they are written by hand: leases may not import engine, and
// engine may not import leases.

// HostresCursor is the durable hostres_cursor row of one host.
type HostresCursor struct {
	HostID       string
	InstanceID   UUID
	Seq          Seq
	HistoryGen   int
	RescanNeeded bool
}

// HostresRun is what the durable state knows about one stage run's hostres lease.
// An empty identifier is a NULL column.
type HostresRun struct {
	StageRunID    UUID
	State         StageRunState
	StopRequested bool
	SessionID     UUID
	RequestID     string
	LeaseID       UUID
	Lease         *HostresLease
	// LeaseGen is the history generation Lease was observed in.
	LeaseGen int
	// Job is the payload of the run's start_job, nil when it has none.
	Job *Job
}

// HostresIntentChange binds, rebinds or clears a run's submit intent. It applies
// only while the run still holds From (empty: no intent yet) and the history is
// still HistoryGen. An empty To clears the intent; otherwise the run must still
// accept a submit.
type HostresIntentChange struct {
	HostID     string
	StageRunID UUID
	RequestID  string
	From       UUID
	To         UUID
	HistoryGen int
}
