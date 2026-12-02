//go:build linux

package main

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
)

// A run stored before the job's account_home became token_file keeps a start_job that no longer strict-decodes
// (INV-4). A lease event naming that run's lease still resolves to the run, from its broker reference alone.
func TestLeaseEventResolvesRunWhoseStoredJobNoLongerDecodes(t *testing.T) {
	f := newServeFixture(t)
	task := seedPendingResearchJob(t, f, f.pin, nil)
	ctx := t.Context()
	db, err := store.OpenWriter(ctx, f.path("data/faro.db"))
	round2Must(t, err)
	t.Cleanup(func() { round2Must(t, db.Close()) })

	const gen = 1
	lease := contract.UUID("0193a5d0-0001-7000-8000-0000000000aa")
	var run contract.UUID
	var command string
	round2Must(t, db.QueryRowContext(ctx, `SELECT stage_run_id, id FROM outbox WHERE task_id = ? AND kind = 'start_job'`,
		task).Scan(&run, &command))
	ref := round2JSON(t, map[string]any{"lease_id": lease, "session_id": testHostresSession, "request_id": command})
	round2Must(t, store.WriteTx(ctx, db, func(tx store.DBTX) error {
		if _, err := tx.ExecContext(ctx, `UPDATE stage_runs SET broker_ref = ?, broker_status = 'ended',
			broker_reason = 'released', broker_generation = ?, broker_version = 1, broker_settled = 1 WHERE id = ?`,
			string(ref), gen, run); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `UPDATE outbox SET payload_json = json_set(
			json_remove(payload_json, '$.job.spec.agent.token_file'), '$.job.spec.agent.account_home', '/home/fixture/.claude')
			WHERE id = ?`, command)
		return err
	}))

	writer := engine.New(db, contract.Config{}, "", time.Now, nil)
	if _, err := writer.BrokerRun(ctx, run); err == nil {
		t.Fatal("the stored start_job with account_home still decodes, so this run proves nothing")
	}
	got, found, err := hostres.StateFor(writer).HostresRunRetained(ctx, gen, lease)
	round2Must(t, err)
	if !found || got.StageRunID != run || got.LeaseID != lease || got.SessionID != testHostresSession || got.RequestID != command {
		t.Errorf("lease %s resolved to (found=%t run=%s lease=%s session=%s request=%s), want run %s",
			lease, found, got.StageRunID, got.LeaseID, got.SessionID, got.RequestID, run)
	}
}
