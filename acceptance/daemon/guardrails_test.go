package daemon_test

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"golang.org/x/sys/unix"
)

// K-57. An API-only daemon may take submissions and requeue interrupted
// commands at startup, but it must neither admit new work nor claim due jobs.
func TestServeNoneLeavesWorkQueued(t *testing.T) {
	f := newFixture(t)
	db, cfg := f.seedDB(t)
	old := seedTask(t, db, cfg, f.pin)
	must(t, fixtureEngine(db, cfg, f.pin).Schedule(t.Context()))

	var id, state string
	var attempts int
	must(t, db.QueryRowContext(t.Context(), "SELECT id,state,attempts FROM outbox WHERE kind='start_job' AND task_id=?", old).
		Scan(&id, &state, &attempts))
	if state != "pending" || attempts != 0 {
		t.Fatalf("fixture's due start_job = %s, attempt %d", state, attempts)
	}

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	spec := example[document](t, "task-spec.research")
	spec["idempotency_key"] = "daemon-none:queued"
	resp, err := request(t, t.Context(), unixClient(t, f.socket), http.MethodPost, unixTasks, "", jsonBytes(t, spec))
	task := decodeAs[*contract.IntakeResponse](t, "faro/api-write.v1#/$defs/intake_response", response(t, resp, err, http.StatusCreated))

	peer := f.openDB(t, "ro")
	var runs int
	check := func() {
		t.Helper()
		must(t, peer.QueryRowContext(t.Context(), "SELECT count(*) FROM stage_runs WHERE task_id=?", task.TaskID).Scan(&runs))
		must(t, peer.QueryRowContext(t.Context(), "SELECT state,attempts FROM outbox WHERE id=?", id).Scan(&state, &attempts))
	}
	// Give the daemon multiple opportunities to dispatch its due job. Poll
	// durable facts so the broken composition can fail as soon as both appear.
	window := time.NewTimer(2500 * time.Millisecond)
	defer window.Stop()
	poll := time.NewTicker(20 * time.Millisecond)
	defer poll.Stop()
observe:
	for {
		check()
		if runs > 0 && attempts > 0 {
			break
		}
		select {
		case <-p.done:
			t.Fatalf("API-only daemon exited while serving: %v\n%s", p.err, redact(p.output.String()))
		case <-window.C:
			break observe
		case <-poll.C:
		}
	}
	p.terminate(t)
	check()
	if runs != 0 {
		t.Errorf("API-only daemon scheduled %d stage runs for a newly submitted unpaused task", runs)
	}
	if state != "pending" || attempts != 0 {
		t.Errorf("API-only daemon changed a due start_job to %s, attempt %d; want pending, attempt 0", state, attempts)
	}
	must(t, peer.QueryRowContext(t.Context(), "SELECT state FROM tasks WHERE id=?", task.TaskID).Scan(&state))
	if state != "queued" {
		t.Errorf("new task state = %s, want queued", state)
	}
}

// K-58. Publish a new config atomically while the daemon is still reading the
// first one. Reading the pathname again would select the replacement's paths.
func TestServeUsesOneConfigSnapshot(t *testing.T) {
	original := newFixture(t)
	replacement := newFixture(t)
	cfg, err := config.Load(original.configPath)
	must(t, err)
	data := readFile(t, original.configPath)
	must(t, os.Remove(original.configPath))
	must(t, unix.Mkfifo(original.configPath, 0600))

	p := start(t, faroBinary, original)
	var feed *os.File
	p.await(t, "daemon opening the config FIFO", func(context.Context) bool {
		fd, err := unix.Open(original.configPath, unix.O_WRONLY|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
		if errors.Is(err, unix.ENXIO) {
			return false
		}
		must(t, err)
		feed = os.NewFile(uintptr(fd), original.configPath)
		return true
	})
	defer func() { _ = feed.Close() }()
	must(t, unix.SetNonblock(int(feed.Fd()), false))
	_, err = feed.Write(data)
	must(t, err)
	must(t, os.Rename(replacement.configPath, original.configPath))
	// The first read cannot finish until EOF, after the pathname has changed.
	must(t, feed.Close())

	var served *fixture
	p.await(t, "a listener from one of the two config snapshots", func(ctx context.Context) bool {
		for _, candidate := range []*fixture{original, replacement} {
			var dial net.Dialer
			c, err := dial.DialContext(ctx, "unix", candidate.socket)
			if err == nil {
				_ = c.Close()
				served = candidate
				return true
			}
		}
		return false
	})
	p.awaitUnix(t, served.socket)
	p.terminate(t)
	if served != original {
		t.Fatalf("daemon served the replacement config at %s after reading the original", served.socket)
	}
	assertMissing(t, filepath.Join(replacement.data, "faro.db"))
	db := original.openDB(t, "ro")
	var raw string
	must(t, db.QueryRowContext(t.Context(), "SELECT payload_json FROM events WHERE kind='config.applied' ORDER BY seq DESC LIMIT 1").Scan(&raw))
	event := decodeAs[*contract.EventPayloadConfigApplied](t, "faro/event.v1#/$defs/payload/config_applied", []byte(raw))
	if !reflect.DeepEqual(event.Config.Server, cfg.Server) {
		t.Error("config.applied did not use the original server paths")
	}
}

// K-58. Distinct configured locks and sockets must still exclude concurrent
// writers to the same database. Reject the contender before applying its config.
func TestServeLocksDataDirectoryAcrossConfigs(t *testing.T) {
	first := newFixture(t)
	second := newFixture(t)
	second.cfg["server"].(document)["data_dir"] = first.data
	second.writeConfig(t)

	p := start(t, faroBinary, first)
	p.awaitUnix(t, first.socket)
	db := first.openDB(t, "ro")
	before := countEvents(t, db)
	q := start(t, faroBinary, second)
	bound := awaitStartOutcome(t, q, second.socket)
	if bound {
		q.terminate(t)
		t.Error("different configured locks let two daemons serve the same data directory")
	} else {
		diagnostic := q.refuse(t, exitDeadline)
		if !strings.Contains(strings.ToLower(diagnostic), "lock") {
			t.Errorf("expected a data lock contention diagnostic, got:\n%s", diagnostic)
		}
	}
	if after := countEvents(t, db); after != before {
		t.Errorf("contender for locked data directory changed event count from %d to %d", before, after)
	}
	assertMissing(t, second.socket)
	p.awaitUnix(t, first.socket)
	p.terminate(t)
}

// awaitStartOutcome distinguishes refusing startup from publishing the socket.
func awaitStartOutcome(t *testing.T, p *child, path string) bool {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), startDeadline)
	defer cancel()
	tick := time.NewTicker(15 * time.Millisecond)
	defer tick.Stop()
	for {
		var dial net.Dialer
		c, err := dial.DialContext(ctx, "unix", path)
		if err == nil {
			_ = c.Close()
			return true
		}
		select {
		case <-p.done:
			return false
		case <-ctx.Done():
			t.Fatal("startup neither refused nor published its Unix socket")
		case <-tick.C:
		}
	}
}

// K-62. Configs failing before semantic validation still get a typed refusal,
// and neither SQLite nor a stale socket is touched. An omitted lock_file is no
// such config: it defaults under server.state_dir (deploy: TestServeRunsOnAMinimalConfig).
func TestServeTypesEarlyConfigRefusals(t *testing.T) {
	for _, name := range []string{"malformed_toml", "wrong_lock_type", "wrong_socket_type", "relative_lock", "relative_socket"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			server := f.cfg["server"].(document)
			switch name {
			case "malformed_toml":
				put(t, f.configPath, []byte("[server\n"))
			case "wrong_lock_type":
				server["lock_file"] = 1
			case "wrong_socket_type":
				server["unix_socket"] = 1
			case "relative_lock":
				server["lock_file"] = "relative.lock"
			case "relative_socket":
				server["unix_socket"] = "relative.sock"
			}
			if name != "malformed_toml" {
				f.writeConfig(t)
			}

			stale := staleSocket(t, f.socket)
			diagnostic := start(t, faroBinary, f).refuse(t, exitDeadline)
			requireDiagnosticCode(t, diagnostic, "schema_invalid")
			assertMissing(t, filepath.Join(f.data, "faro.db"))
			sameSocket(t, f.socket, stale)
		})
	}
}

// K-62 and INV-23. A SQLite file without the epoch-2 mark is evidence to
// preserve: an ordinary foreign file in rollback journal mode and the recorded
// epoch-1 database (WAL mode, cleanly closed) are refused naming the runbook,
// with no byte and no sidecar changed.
func TestServePreservesIncompatibleSQLiteFile(t *testing.T) {
	for name, seed := range map[string]func(t *testing.T, f *fixture){
		"foreign_schema": func(t *testing.T, f *fixture) {
			db := f.openDB(t, "rwc")
			execSQL(t, db, "CREATE TABLE sentinel (value TEXT NOT NULL)")
			execSQL(t, db, "INSERT INTO sentinel VALUES ('foreign schema')")
			var mode string
			must(t, db.QueryRowContext(t.Context(), "PRAGMA journal_mode=DELETE").Scan(&mode))
			if mode != "delete" {
				t.Fatalf("fixture journal mode = %s, want delete", mode)
			}
			must(t, db.Close())
		},
		"epoch_1": func(t *testing.T, f *fixture) {
			put(t, filepath.Join(f.data, "faro.db"), gunzip(t, readFile(t, "../epoch2/testdata/epoch1.db.gz")))
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			seed(t, f)
			path := filepath.Join(f.data, "faro.db")
			before := snapshot(t, f.data)
			stale := staleSocket(t, f.socket)
			p := start(t, faroBinary, f)
			if awaitStartOutcome(t, p, f.socket) {
				p.terminate(t)
				t.Error("daemon accepted a database without the epoch-2 mark")
			} else if diagnostic := p.refuse(t, exitDeadline); !strings.Contains(strings.ToLower(diagnostic), "runbook") {
				t.Errorf("expected a refusal naming the runbook, got:\n%s", diagnostic)
			}
			assertUnchanged(t, before, snapshot(t, f.data))
			for _, suffix := range []string{"-journal", "-wal", "-shm"} {
				assertMissing(t, path+suffix)
			}
			sameSocket(t, f.socket, stale)
		})
	}
}

func gunzip(t *testing.T, compressed []byte) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(compressed))
	must(t, err)
	raw, err := io.ReadAll(r)
	must(t, err)
	return raw
}
