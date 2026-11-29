package leases

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
)

// grant is the reference of a granted view that was read in history gen and kept.
type grant struct {
	gen int
	ref contract.HostresLeaseRef
}

// accept records a view hostres answered for run in history gen, after the caller
// checked that it answers for the run. Only a view the engine keeps as the run's
// current one counts further: a grant becomes eligible for handoff, and
// lease.json is created if it does not name this lease yet. A late or outdated
// view changes neither.
func (m *Manager) accept(ctx context.Context, run contract.HostresRun, gen int, got answer) error {
	// observe wakes waiters at the write; they are woken again once the grant is
	// remembered.
	defer m.notify()
	if err := m.observe(ctx, run.StageRunID, gen, got.lease); err != nil {
		return err
	}
	stored, err := m.state.HostresRun(ctx, run.StageRunID)
	if err != nil {
		return err
	}
	cursor, err := m.cursor(ctx)
	if err != nil {
		return err
	}
	if cursor.HistoryGen != gen || stored.LeaseGen != gen || stored.Lease == nil ||
		stored.LeaseID != got.lease.LeaseID || stored.SessionID != got.lease.SessionID ||
		stored.Lease.Rev != got.lease.Rev || stored.Lease.State != got.lease.State {
		return nil
	}
	ref := contract.HostresLeaseRef{
		SessionID: stored.SessionID, RequestID: stored.RequestID,
		LeaseID: got.lease.LeaseID, Seq: got.seq, Slice: got.slice,
	}
	if got.lease.State == contract.HostresLeaseStateGranted {
		m.keepGrant(run.StageRunID, grant{gen: gen, ref: ref})
	}
	if run.Job == nil {
		return nil
	}
	return m.createReference(string(run.Job.Paths.RunDir), ref)
}

func (m *Manager) keepGrant(run contract.UUID, g grant) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.grants[run] = g
}

func (m *Manager) grantOf(run contract.UUID) (grant, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	g, ok := m.grants[run]
	return g, ok
}

// createReference writes lease.json unless it already names this lease: only a
// handoff replaces the reference of a lease.
func (m *Manager) createReference(runDir string, ref contract.HostresLeaseRef) error {
	m.files.Lock()
	defer m.files.Unlock()
	var old contract.HostresLeaseRef
	raw, err := os.ReadFile(filepath.Join(runDir, "lease.json"))
	if err == nil && json.Unmarshal(raw, &old) == nil &&
		old.SessionID == ref.SessionID && old.LeaseID == ref.LeaseID {
		return nil
	}
	return saveReference(runDir, ref)
}

// writeReference replaces lease.json with the reference of the grant being handed
// off, which precedes any unit start (G-2).
func (m *Manager) writeReference(runDir string, ref contract.HostresLeaseRef) error {
	m.files.Lock()
	defer m.files.Unlock()
	return saveReference(runDir, ref)
}

func saveReference(runDir string, ref contract.HostresLeaseRef) error {
	raw, err := json.Marshal(ref)
	if err != nil {
		return fmt.Errorf("leases: encode lease.json: %w", err)
	}
	if err := writeAtomic(filepath.Join(runDir, "lease.json"), raw); err != nil {
		return fmt.Errorf("leases: lease.json: %w", err)
	}
	return nil
}
