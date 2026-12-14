package daemon_test

import (
	"context"
	"database/sql"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

const unixTasks = "http://faro/v1/tasks"

// AC-1, INV-9 and the startup bullet. Keep the first writer alive
// while the second tries the same data directory. A readable but invalid
// contender config must lose on the lock before semantic validation or writes.
func TestServeExclusiveLock(t *testing.T) {
	f := newFixture(t)
	first := start(t, faroBinary, f)
	first.awaitUnix(t, f.socket)
	socket, err := os.Lstat(f.socket)
	must(t, err)
	lock, err := os.Lstat(f.lock)
	must(t, err)

	for _, mode := range []string{"same_config", "invalid_after_lock_selection"} {
		t.Run(mode, func(t *testing.T) {
			contender := *f
			if mode != "same_config" {
				contender.configPath = filepath.Join(f.dir, "contender.toml")
				data := append([]byte("unknown_daemon_setting = true\n"), readFile(t, f.configPath)...)
				put(t, contender.configPath, data)
			}
			before := snapshot(t, f.dir)
			diagnostic := start(t, faroBinary, &contender).refuse(t, exitDeadline)
			got := strings.ToLower(diagnostic)
			if !strings.Contains(got, "lock") ||
				!containsAny(got, "held", "already", "in use", "would block", "unavailable", "another", "contention", "locked", "busy") {
				t.Errorf("expected an exclusive-lock diagnostic, got:\n%s", diagnostic)
			}
			assertUnchanged(t, before, snapshot(t, f.dir))
			sameSocket(t, f.socket, socket)
			gotLock, err := os.Lstat(f.lock)
			must(t, err)
			if !os.SameFile(lock, gotLock) {
				t.Fatal("contender replaced the first writer's lock file")
			}
			resp, err := request(t, t.Context(), unixClient(t, f.socket), http.MethodGet, unixTasks, "", nil)
			response(t, resp, err, http.StatusOK)
		})
	}
	first.terminate(t)
}

// AC-2 and INV-3. Invalid input must be diagnosed
// before a new database is opened or a listener is published.
func TestServeRejectsInvalidConfiguration(t *testing.T) {
	for _, name := range []string{"unknown_key", "retired_role_bridge", "invalid_declaration"} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			var details []string
			switch name {
			case "unknown_key":
				f.cfg["unknown_daemon_setting"] = true
				f.writeConfig(t)
				details = []string{"unknown_daemon_setting", "additionalProperties"}
			case "retired_role_bridge":
				f.cfg["roles"].(document)["research"] = document{"permission_ceiling": []any{"ro"}, "work_types": []any{"research"}}
				f.writeConfig(t)
				details = []string{"role.yaml"}
			case "invalid_declaration":
				put(t, filepath.Join(f.dir, "types", "research.json"), []byte("{}"))
				details = []string{"research.json"}
			}
			before := snapshot(t, f.data)
			got := start(t, faroBinary, f).refuse(t, exitDeadline)
			requireDiagnosticCode(t, got, "schema_invalid")
			if !containsAny(got, details...) {
				t.Errorf("expected diagnostic to identify %q, got:\n%s", details, got)
			}
			assertUnchanged(t, before, snapshot(t, f.data))
			assertMissing(t, f.socket)
		})
	}
}

// AC-3 and the work_types ownership row. An API
// listener opens on a fresh database only after the pinned config is usable.
func TestServeAppliesConfiguration(t *testing.T) {
	f := newFixture(t)
	expected, err := config.Load(f.configPath)
	must(t, err)
	decls, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": f.declaration}))
	must(t, err)

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	db := f.openDB(t, "ro")
	var id, raw string
	must(t, db.QueryRowContext(t.Context(), `SELECT id,payload_json FROM events
		WHERE kind='config.applied' ORDER BY seq DESC LIMIT 1`).Scan(&id, &raw))
	event := decodeAs[*contract.EventPayloadConfigApplied](t, "faro/event.v1#/$defs/payload/config_applied", []byte(raw))
	if !reflect.DeepEqual(event.Config, expected) {
		t.Error("config.applied did not record the whole validated config")
	}
	if event.AgentSkillsCommit != contract.GitSHA(f.pin) {
		t.Errorf("config.applied pinned %s, want %s", event.AgentSkillsCommit, f.pin)
	}
	if !slices.Equal(event.WorkTypes, []contract.WorkTypeRef{decls[0].Ref}) {
		t.Fatalf("config.applied declarations = %+v, want %+v", event.WorkTypes, decls[0].Ref)
	}
	var storedID, body string
	must(t, db.QueryRowContext(t.Context(), `SELECT applied_event_id,declaration_json FROM work_types
		WHERE name=? AND version=? AND sha256=?`, decls[0].Ref.Name, decls[0].Ref.Version, decls[0].Ref.SHA256).Scan(&storedID, &body))
	if storedID != id {
		t.Errorf("declaration applied_event_id = %s, want %s", storedID, id)
	}
	stored, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": []byte(body)}))
	must(t, err)
	if stored[0].Ref != decls[0].Ref {
		t.Error("stored declaration does not match the loaded research declaration")
	}
	p.terminate(t)
}

// AC-4, the startup bullet and INV-23. Test a valid fingerprint with an
// incompatible task as well as a mismatched fingerprint. Either must stop
// startup before recovery mutates the dispatched row or replaces the socket.
func TestServeChecksStoreBeforeRequeue(t *testing.T) {
	for _, kind := range []string{"incompatible_task", "wrong_fingerprint"} {
		t.Run(kind, func(t *testing.T) {
			f := newFixture(t)
			db, cfg := f.seedDB(t)
			seedInterrupted(t, db)
			var conflict string
			if kind == "incompatible_task" {
				conflict = string(seedTask(t, db, cfg, f.pin))
				f.cfg["repos"] = f.cfg["repos"].([]any)[1:]
				f.writeConfig(t)
				_, err := config.Load(f.configPath)
				must(t, err)
			} else {
				execSQL(t, db, "PRAGMA user_version=0")
				conflict = "fingerprint"
			}
			seedSocket := staleSocket(t, f.socket)
			eventsBefore := countEvents(t, db)
			got := start(t, faroBinary, f).refuse(t, exitDeadline)
			if !strings.Contains(strings.ToLower(got), conflict) {
				t.Errorf("startup refusal should identify %q, got:\n%s", conflict, got)
			}
			if kind == "incompatible_task" && !strings.Contains(got, "hostres") {
				t.Errorf("startup refusal should identify the removed repo, got:\n%s", got)
			}
			peer := f.openDB(t, "ro")
			checkInterrupted(t, peer, "dispatched")
			if countEvents(t, peer) != eventsBefore {
				t.Error("refused startup appended events")
			}
			sameSocket(t, f.socket, seedSocket)
		})
	}
}

// AC-5, the startup bullet and INV-17. The first available read sees startup
// recovery committed. If the real recovery UPDATE aborts, serving never begins.
func TestServeRequeuesBeforeListening(t *testing.T) {
	t.Run("committed", func(t *testing.T) {
		f := newFixture(t)
		db, _ := f.seedDB(t)
		seedInterrupted(t, db)
		p := start(t, faroBinary, f)
		p.awaitUnix(t, f.socket)
		checkInterrupted(t, f.openDB(t, "ro"), "pending")
		p.terminate(t)
	})
	t.Run("aborted", func(t *testing.T) {
		f := newFixture(t)
		db, _ := f.seedDB(t)
		seedInterrupted(t, db)
		// Abort the actual outbox update so an implementation that binds before
		// recovery leaves evidence even if it closes the listener on error.
		const marker = "acceptance blocked startup requeue"
		execSQL(t, db, `CREATE TRIGGER fail_requeue BEFORE UPDATE OF state ON outbox
			WHEN OLD.state = 'dispatched' AND NEW.state = 'pending'
			BEGIN SELECT RAISE(ABORT, 'acceptance blocked startup requeue'); END`)
		seedSocket := staleSocket(t, f.socket)
		got := start(t, faroBinary, f).refuse(t, exitDeadline)
		if !strings.Contains(got, marker) {
			t.Errorf("expected the requeue failure, got:\n%s", got)
		}
		checkInterrupted(t, f.openDB(t, "ro"), "dispatched")
		sameSocket(t, f.socket, seedSocket)
	})
}

func checkInterrupted(t *testing.T, db *sql.DB, want string) {
	t.Helper()
	var state string
	var attempts int
	must(t, db.QueryRowContext(t.Context(), "SELECT state,attempts FROM outbox WHERE id=?", interruptedCommand).Scan(&state, &attempts))
	if state != want || attempts != 3 {
		t.Errorf("interrupted command state=%s attempts=%d, want %s and 3", state, attempts, want)
	}
}

func countEvents(t *testing.T, db *sql.DB) int {
	t.Helper()
	var count int
	must(t, db.QueryRowContext(t.Context(), "SELECT count(*) FROM events").Scan(&count))
	return count
}

func containsAny(s string, alternatives ...string) bool {
	return slices.ContainsFunc(alternatives, func(part string) bool { return strings.Contains(s, part) })
}

type fileState struct {
	fs.FileInfo
	hash string
}

func snapshot(t *testing.T, root string) map[string]fileState {
	t.Helper()
	files := make(map[string]fileState)
	must(t, filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		state := fileState{FileInfo: info}
		if info.Mode().IsRegular() {
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			state.hash = digest(data)
		}
		files[path] = state
		return nil
	}))
	return files
}

func assertUnchanged(t *testing.T, before, after map[string]fileState) {
	t.Helper()
	for path, old := range before {
		now, ok := after[path]
		if !ok || !os.SameFile(old.FileInfo, now.FileInfo) || now.hash != old.hash || now.Mode() != old.Mode() || !now.ModTime().Equal(old.ModTime()) {
			t.Errorf("refused startup changed %s", path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("refused startup created %s", path)
		}
	}
}

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s should be absent, stat error = %v", path, err)
	}
}

func (p *child) awaitUnix(t *testing.T, path string) {
	t.Helper()
	client := unixClient(t, path)
	p.await(t, "GET /v1/tasks over the configured Unix socket", func(ctx context.Context) bool {
		resp, err := request(t, ctx, client, http.MethodGet, unixTasks, "", nil)
		if err != nil {
			return false
		}
		response(t, resp, nil, http.StatusOK)
		return true
	})
}
