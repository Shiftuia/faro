package hostres

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
	wire "github.com/Shiftuia/hostres/contractv1"
)

// accept records a view hostres answered for run in history gen, after the caller
// checked that it answers for the run. Only a view the engine keeps as the run's
// current one counts further: a grant becomes eligible for handoff, and
// lease.json is created if it does not name this lease yet. A late or outdated
// view changes neither.
func (m *Manager) accept(ctx context.Context, run Run, gen int, got answer) error {
	if m.isHalted() {
		return nil
	}
	// observe wakes waiters at the write; they are woken again once the grant is
	// remembered.
	defer m.notify()
	if err := m.observe(ctx, run.StageRunID, gen, got); err != nil {
		return err
	}
	// The check below and the write share the owner, so no handoff comes between
	// them.
	release, err := m.own(ctx)
	if err != nil {
		return err
	}
	defer release()
	stored, err := m.state.HostresRun(ctx, run.StageRunID)
	if err != nil {
		return err
	}
	if stored.LeaseGen != gen || stored.Lease == nil ||
		stored.LeaseID != got.lease.LeaseID || stored.SessionID != got.lease.SessionID ||
		stored.Lease.Rev != got.lease.Rev || stored.Lease.State != got.lease.State {
		return nil
	}
	ref := LeaseRef{
		SessionID: stored.SessionID, RequestID: stored.RequestID,
		LeaseID: got.lease.LeaseID, Seq: got.seq, Slice: got.slice,
	}
	if got.lease.State == wire.LeaseStateGranted {
		m.keepGrant(run.StageRunID, grant{ref: ref, env: got.env, memMaxMiB: got.memMaxMiB})
	}
	if run.Job == nil {
		return nil
	}
	// Only a handoff replaces the reference of a lease.
	var old LeaseRef
	raw, err := os.ReadFile(filepath.Join(string(run.Job.Paths.RunDir), "lease.json"))
	if err == nil && json.Unmarshal(raw, &old) == nil &&
		old.SessionID == ref.SessionID && old.LeaseID == ref.LeaseID {
		return nil
	}
	return saveReference(string(run.Job.Paths.RunDir), ref)
}

// grant is a granted lease as read: what lease.json names, the environment its
// unit starts with, and its memory ceiling when bounded.
type grant struct {
	ref       LeaseRef
	env       map[string]string
	memMaxMiB *int
}

func (m *Manager) keepGrant(run contract.UUID, read grant) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.grants[run] = read
}

func (m *Manager) forgetGrant(run contract.UUID) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.grants, run)
}

// grantOf returns the last grant of a run that this process read and the engine
// kept. A grant that is only stored decides nothing.
func (m *Manager) grantOf(run contract.UUID) (grant, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	read, ok := m.grants[run]
	return read, ok
}

// handOff replaces lease.json with the reference of the grant being handed off,
// which precedes any unit start, if the run still accepts that grant. The
// check and the write share one engine writer turn, which every cancel needs too.
func (m *Manager) handOff(
	ctx context.Context,
	run contract.UUID,
	runDir string,
	ref LeaseRef,
) (bool, error) {
	if m.isHalted() {
		return false, nil
	}
	release, err := m.own(ctx)
	if err != nil {
		return false, err
	}
	defer release()
	return m.state.HandOffHostresGrant(ctx, run, ref.LeaseID, ref.SessionID, func() error {
		return saveReference(runDir, ref)
	})
}

func saveReference(runDir string, ref LeaseRef) error {
	raw, err := json.Marshal(ref)
	if err != nil {
		return fmt.Errorf("hostres: encode lease.json: %w", err)
	}
	if err := writeAtomic(filepath.Join(runDir, "lease.json"), raw); err != nil {
		return fmt.Errorf("hostres: lease.json: %w", err)
	}
	return nil
}
