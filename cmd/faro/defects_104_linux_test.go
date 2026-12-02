//go:build linux

package main

import (
	"bytes"
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
)

func TestLeaseOwnershipDoesNotDecodeStartJobs(t *testing.T) {
	const (
		child                = "FARO_TEST_COUNT_START_JOB_DECODES"
		decodePrefix         = "fixture decoded schema "
		positiveControlStart = "fixture beginning positive control\n"
		lookupStart          = "fixture beginning lease ownership checks\n"
	)
	if os.Getenv(child) == "1" {
		checkRetainedLeaseOwnership(t, positiveControlStart, lookupStart)
		return
	}

	// Observe every registered strict schema decoder, including calls through
	// the other strict decode entry points, so skipping only start_job while
	// still decoding broker_observation fails. The overlay keeps the probe
	// local to this test process.
	overlay := defectsTestOverlay(t, "../../contract/decode/registry.go",
		"return func(data []byte, maxBytes int) (any, error) {",
		fmt.Sprintf(`print(%q, schemaKey, "\n")`, decodePrefix))
	cmd := exec.CommandContext(t.Context(), "go", "test", "-count=1", "-v", "-overlay", overlay, "-run", t.Name(), ".")
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "CGO_ENABLED=0", child+"=1")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Errorf("run ownership checks with decoder probe: %v\n%s", err, out)
	}
	_, rest, ok := bytes.Cut(out, []byte(positiveControlStart))
	if !ok {
		t.Fatalf("missing positive control marker:\n%s", out)
	}
	control, after, ok := bytes.Cut(rest, []byte(lookupStart))
	if !ok {
		t.Fatalf("missing lookup marker:\n%s", out)
	}
	for _, schema := range []string{
		"faro/command.v1#/$defs/payload/start_job",
		"faro/common.v1#/$defs/broker_observation",
	} {
		want := decodePrefix + schema + "\n"
		if count := bytes.Count(control, []byte(want)); count != 1 {
			t.Fatalf("expected one %s decode from the probe's positive control, got %d:\n%s", schema, count, out)
		}
	}
	if count := bytes.Count(after, []byte(decodePrefix)); count != 0 {
		t.Errorf("lease ownership lookup triggered %d strict schema decode(s), want zero", count)
	}
}

func checkRetainedLeaseOwnership(t *testing.T, positiveControlStart, lookupStart string) {
	t.Helper()
	f := newServeFixture(t)
	task := seedPendingResearchJob(t, f, f.pin, nil)
	ctx := t.Context()
	dbPath := f.path("data/faro.db")
	db, err := store.OpenWriter(ctx, dbPath)
	round2Must(t, err)
	t.Cleanup(func() { round2Must(t, db.Close()) })
	const (
		generation = 2
		retained   = 64
		openRow    = 62
		newerDup   = 63
		priorRow   = 64
		corruptRow = 65
	)
	lease := func(n int) contract.UUID {
		return contract.UUID(fmt.Sprintf("0193a5d0-0001-7000-8000-%012x", n))
	}
	run := func(n int) contract.UUID {
		return contract.UUID(fmt.Sprintf("0193a5d0-0002-7000-8000-%012x", n))
	}
	commandID := func(n int) string {
		return fmt.Sprintf("0193a5d0-0004-7000-8000-%012x", n)
	}
	round2Must(t, store.WriteTx(ctx, db, func(tx store.DBTX) error {
		for n := 1; n <= corruptRow; n++ {
			taskID := fmt.Sprintf("0193a5d0-0003-7000-8000-%012x", n)
			command := commandID(n)
			gen := generation
			leaseID := lease(n)
			switch n {
			case newerDup:
				// Shares lease(2) at a higher created_seq to verify newest-wins.
				leaseID = lease(2)
			case priorRow:
				gen = generation - 1
			case corruptRow:
				gen = generation + 1
			}
			taskState := "escalated"
			var closedAt, outcomeCode, outcomeJSON any = "same", "escalated", `{"code":"escalated","delivery_ref":null,"gate_id":null}`
			if n == openRow {
				taskState = "running"
				closedAt, outcomeCode, outcomeJSON = nil, nil, nil
			}
			_, err := tx.ExecContext(ctx, `
				INSERT INTO tasks (
					id, seq, source_kind, source_id, idempotency_key, submit_sha256, spec_json, title,
					work_type_sha256, priority_class, tier, state, enqueued_at, enqueue_seq, created_at, updated_at,
					closed_at, outcome_code, outcome_json
				)
				SELECT ?, seq + ?, source_kind, source_id, ?, submit_sha256, spec_json, title,
					work_type_sha256, priority_class, tier, ?, enqueued_at, enqueue_seq + ?, created_at, updated_at,
					CASE WHEN ? IS NULL THEN NULL ELSE updated_at END, ?, ?
				FROM tasks WHERE id = ?`, taskID, n, taskID, taskState, n, closedAt, outcomeCode, outcomeJSON, task)
			if err != nil {
				return err
			}
			ref := string(round2JSON(t, map[string]any{
				"lease_id": leaseID, "session_id": testHostresSession, "request_id": command,
			}))
			switch n {
			case openRow:
				_, err = tx.ExecContext(ctx, `
					INSERT INTO stage_runs (
						id, task_id, stage, kind, attempt, state, created_seq, created_at,
						broker_ref, broker_status, broker_generation, broker_version, broker_settled
					)
					SELECT ?, ?, stage, kind, attempt, 'running', created_seq + ?, created_at,
						?, 'held', ?, 1, 0
					FROM stage_runs WHERE task_id = ? AND stage = 'execute'`, run(n), taskID, n, ref, gen, task)
			case corruptRow:
				// Valid JSON array, not a JSON object: storedRef must fail closed (INV-3).
				_, err = tx.ExecContext(ctx, `
					INSERT INTO stage_runs (
						id, task_id, stage, kind, attempt, state, created_seq, failure_class, created_at, ended_at,
						broker_ref, broker_generation, broker_settled
					)
					SELECT ?, ?, stage, kind, attempt, 'failed', created_seq + ?, 'transient', created_at, created_at,
						'[]', ?, 1
					FROM stage_runs WHERE task_id = ? AND stage = 'execute'`, run(n), taskID, n, gen, task)
			default:
				_, err = tx.ExecContext(ctx, `
					INSERT INTO stage_runs (
						id, task_id, stage, kind, attempt, state, created_seq, failure_class, created_at, ended_at,
						broker_ref, broker_status, broker_reason, broker_generation, broker_version, broker_settled
					)
					SELECT ?, ?, stage, kind, attempt, 'failed', created_seq + ?, 'transient', created_at, created_at,
						?, 'ended', 'released', ?, 1, 1
					FROM stage_runs WHERE task_id = ? AND stage = 'execute'`, run(n), taskID, n, ref, gen, task)
			}
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(ctx, `
				INSERT INTO outbox (id, kind, task_id, stage_run_id, caused_by_event, payload_json,
					state, attempts, created_at, done_at)
				SELECT ?, kind, ?, ?, caused_by_event,
					json_set(payload_json, '$.job.task_id', ?, '$.job.stage_run_id', ?),
					'done', 1, created_at, created_at
				FROM outbox WHERE task_id = ? AND kind = 'start_job'`, command, taskID, run(n), taskID, run(n), task)
			if err != nil {
				return err
			}
		}
		return nil
	}))
	var count int
	round2Must(t, db.QueryRowContext(ctx, `
		SELECT count(*) FROM stage_runs JOIN outbox ON outbox.stage_run_id = stage_runs.id
		WHERE broker_generation = ? AND outbox.kind = 'start_job'`, generation).Scan(&count))
	if count != retained-1 {
		t.Fatalf("fixture has %d retained runs in generation %d with a start_job, want %d", count, generation, retained-1)
	}

	var queries queryRecorder
	uri := url.URL{
		Scheme:   "file",
		Path:     dbPath,
		RawQuery: url.Values{"_pragma": {"query_only(1)", "foreign_keys(1)", "busy_timeout(5000)"}}.Encode(),
	}
	observedDB := sql.OpenDB(&recordingConnector{drv: db.Driver(), dsn: uri.String(), rec: &queries})
	t.Cleanup(func() { round2Must(t, observedDB.Close()) })

	writer := engine.New(observedDB, contract.Config{}, "", time.Now, nil)
	fmt.Print(positiveControlStart)
	queries.reset()
	fullRun, err := writer.BrokerRun(ctx, run(1))
	round2Must(t, err)
	if fullRun.Job == nil || fullRun.Job.StageRunID != run(1) {
		t.Fatal("positive control did not load the retained run's start_job")
	}
	controlQueries := queries.snapshot()
	if len(controlQueries) != 1 || !strings.Contains(controlQueries[0], "outbox") || !strings.Contains(controlQueries[0], "tasks") {
		t.Fatalf("positive control did not observe BrokerRun query over tasks/outbox: %v", controlQueries)
	}
	fmt.Print(lookupStart)

	state := hostres.StateFor(writer)
	for _, tc := range []struct {
		name        string
		gen         int
		lease       contract.UUID
		found       bool
		wantRun     contract.UUID
		wantCommand string
		wantErr     bool
	}{
		{"own-settled-lease", generation, lease(1), true, run(1), commandID(1), false},
		{"newest-wins-on-shared-lease", generation, lease(2), true, run(newerDup), commandID(newerDup), false},
		{"own-open-lease", generation, lease(openRow), true, run(openRow), commandID(openRow), false},
		{"lease-in-prior-generation", generation, lease(priorRow), false, "", "", false},
		{"foreign-lease", generation, lease(corruptRow + 10), false, "", "", false},
		{"corrupt-ref-fails-closed", generation + 1, lease(1), false, "", "", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			queries.reset()
			got, found, err := state.HostresRunRetained(t.Context(), tc.gen, tc.lease)
			ran := queries.snapshot()
			if len(ran) != 1 {
				t.Errorf("lookup ran %d SQL queries, want 1 single-table reference query", len(ran))
			}
			touched := map[string]bool{}
			for _, q := range ran {
				lower := strings.ToLower(q)
				if !strings.Contains(lower, "stage_runs") {
					t.Errorf("lookup query did not read stage_runs: %s", strings.Split(q, "\n")[0])
				}
				for _, forbidden := range []string{"outbox", "tasks", "events"} {
					if strings.Contains(lower, forbidden) {
						touched[forbidden] = true
					}
				}
			}
			for table := range touched {
				t.Errorf("lookup query must not touch %s", table)
			}
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected corrupt non-object broker_ref to fail closed, got nil error")
				}
				return
			}
			round2Must(t, err)
			if found != tc.found {
				t.Fatalf("lookup for %s returned found=%t, want %t", tc.lease, found, tc.found)
			}
			if !found {
				return
			}
			if got.StageRunID != tc.wantRun || got.LeaseID != tc.lease || got.SessionID != testHostresSession ||
				got.RequestID != tc.wantCommand || got.LeaseGen != tc.gen {
				t.Errorf("lookup for %s returned (run=%s lease=%s session=%s req=%s gen=%d), want (%s %s %s %s %d)",
					tc.lease, got.StageRunID, got.LeaseID, got.SessionID, got.RequestID, got.LeaseGen,
					tc.wantRun, tc.lease, testHostresSession, tc.wantCommand, tc.gen)
			}
			if (got.CommandID == "") != (got.Job == nil) {
				t.Errorf("returned run broke CommandID/Job pairing: CommandID=%q Job=%v", got.CommandID, got.Job)
			}
		})
	}
}

type queryRecorder struct {
	mu      sync.Mutex
	queries []string
}

func (r *queryRecorder) reset() {
	r.mu.Lock()
	r.queries = nil
	r.mu.Unlock()
}

func (r *queryRecorder) record(query string) {
	r.mu.Lock()
	r.queries = append(r.queries, query)
	r.mu.Unlock()
}

func (r *queryRecorder) snapshot() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, len(r.queries))
	copy(out, r.queries)
	return out
}

type recordingConnector struct {
	drv driver.Driver
	dsn string
	rec *queryRecorder
}

func (c *recordingConnector) Connect(context.Context) (driver.Conn, error) {
	raw, err := c.drv.Open(c.dsn)
	if err != nil {
		return nil, err
	}
	return &recordingConn{inner: raw, rec: c.rec}, nil
}

func (c *recordingConnector) Driver() driver.Driver { return c.drv }

type recordingConn struct {
	inner driver.Conn
	rec   *queryRecorder
}

func (c *recordingConn) Prepare(query string) (driver.Stmt, error) {
	c.rec.record(query)
	return c.inner.Prepare(query)
}

func (c *recordingConn) PrepareContext(ctx context.Context, query string) (driver.Stmt, error) {
	c.rec.record(query)
	if pc, ok := c.inner.(driver.ConnPrepareContext); ok {
		return pc.PrepareContext(ctx, query)
	}
	return c.inner.Prepare(query)
}

func (c *recordingConn) Close() error { return c.inner.Close() }

//nolint:staticcheck // driver.Conn requires Begin alongside BeginTx.
func (c *recordingConn) Begin() (driver.Tx, error) { return c.inner.Begin() }

func (c *recordingConn) BeginTx(ctx context.Context, opts driver.TxOptions) (driver.Tx, error) {
	if bt, ok := c.inner.(driver.ConnBeginTx); ok {
		return bt.BeginTx(ctx, opts)
	}
	//nolint:staticcheck // Fallback when the underlying driver does not implement ConnBeginTx.
	return c.inner.Begin()
}

func (c *recordingConn) QueryContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Rows, error) {
	c.rec.record(query)
	if qc, ok := c.inner.(driver.QueryerContext); ok {
		return qc.QueryContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func (c *recordingConn) ExecContext(ctx context.Context, query string, args []driver.NamedValue) (driver.Result, error) {
	if ec, ok := c.inner.(driver.ExecerContext); ok {
		return ec.ExecContext(ctx, query, args)
	}
	return nil, driver.ErrSkip
}

func TestServeRejectsInvalidExecutablePath(t *testing.T) {
	const probe = "fixture reached os.Executable"
	root, err := exec.CommandContext(t.Context(), "go", "env", "GOROOT").Output()
	round2Must(t, err)
	// Inject at the existing OS call so the test exercises the same serve
	// path as the built binary, regardless of where it validates the answer.
	overlay := defectsTestOverlay(t, filepath.Join(strings.TrimSpace(string(root)), "src", "os", "executable.go"),
		"func Executable() (string, error) {", fmt.Sprintf(`
		switch Getenv("FARO_TEST_EXECUTABLE_RESULT") {
		case "lookup-error":
			println(%q)
			return "/fixture/faro", NewSyscallError("fixture executable lookup", ErrNotExist)
		case "relative-path":
			println(%q)
			return "bin/faro", nil
		case "empty-path":
			println(%q)
			return "", nil
		}
	`, probe, probe, probe))
	bin := filepath.Join(t.TempDir(), "faro")
	build := exec.CommandContext(t.Context(), "go", "build", "-overlay", overlay, "-o", bin, ".")
	build.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build faro with executable lookup probe: %v\n%s", err, out)
	}
	for _, tc := range []struct{ result, diagnostic string }{
		{"lookup-error", "fixture executable lookup"},
		{"relative-path", "executable"},
		{"empty-path", "executable"},
	} {
		t.Run(tc.result, func(t *testing.T) {
			f := newServeFixture(t)
			f.changePilotConfig(t, func(cfg map[string]any) {
				cfg["broker"] = "none"
				delete(cfg, "hostres")
			})
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			cmd := exec.CommandContext(ctx, bin, "serve")
			cmd.Env = append(f.environment(), "FARO_TEST_EXECUTABLE_RESULT="+tc.result)
			out, err := cmd.CombinedOutput()
			var exit *exec.ExitError
			if ctx.Err() != nil || !errors.As(err, &exit) || exit.ExitCode() != 1 || !bytes.Contains(out, []byte(probe)) {
				t.Errorf("serve must refuse the injected executable result, got %v\n%s", err, out)
			}
			// Check the diagnostic on the failure record itself. The probe
			// also mentions Executable but says nothing about the refusal.
			_, failure, logged := bytes.Cut(out, []byte("serve_failed"))
			if !logged || !bytes.Contains(bytes.ToLower(failure), []byte(tc.diagnostic)) {
				t.Errorf("serve did not report the executable failure:\n%s", out)
			}
			for _, name := range []string{"data/faro.db", "api/faro.sock"} {
				if _, err := os.Lstat(f.path(name)); !errors.Is(err, os.ErrNotExist) {
					t.Errorf("startup reached %s before refusing executable result: %v", name, err)
				}
			}
		})
	}
}

func defectsTestOverlay(t *testing.T, path, seam, probe string) string {
	t.Helper()
	path, err := filepath.Abs(path)
	round2Must(t, err)
	source := string(round2Read(t, path))
	if strings.Count(source, seam) != 1 {
		t.Fatalf("expected one injection point in %s", path)
	}
	dir := t.TempDir()
	replacement := filepath.Join(dir, filepath.Base(path))
	round2Write(t, replacement, []byte(strings.Replace(source, seam, seam+"\n"+probe+"\n", 1)))
	overlay := filepath.Join(dir, "overlay.json")
	round2Write(t, overlay, round2JSON(t, map[string]map[string]string{"Replace": {path: replacement}}))
	return overlay
}
