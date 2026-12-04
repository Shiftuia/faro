package daemon_test

import (
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// newClass is a failure class of this build that the seeded database lacks, as
// one written by an older build would.
const newClass = "permission_violation"

// useFixtureHostres configures broker hostres against a fixture server, with a
// Podman that reports every image present and no container, and a user bus
// that does not exist.
func useFixtureHostres(t *testing.T, f *fixture) []string {
	t.Helper()
	socket := filepath.Join(f.dir, "hostres.sock")
	credential := filepath.Join(f.dir, "state", "broker-credential")
	put(t, credential, []byte(fixtureTenantToken+"\n"))
	f.cfg["broker"] = "hostres"
	f.cfg["hostres"] = document{
		"endpoint": (&url.URL{Scheme: "unix", Path: socket}).String(), "contract": "hostres.v1",
		"tenant_token_file": credential, "sessions_file": filepath.Join(f.dir, "state", "hostres-sessions.json"),
		"session_ttl_s": 300, "timeout_s": 2, "alert_after_s": 120,
	}
	f.writeConfig(t)
	must(t, os.WriteFile(filepath.Join(f.dir, "bin", "podman"), []byte("#!/bin/sh\n[ \"$1 $2\" = \"image exists\" ] && exit 0\n[ \"$1\" = ps ] || exit 125\nprintf '[]\\n'\n"), 0o700))
	must(t, os.WriteFile(filepath.Join(f.dir, "bin", "hostres"), []byte("#!/bin/sh\nexit 97\n"), 0o700))
	serveFixtureHostres(t, socket)
	return []string{"DBUS_SESSION_BUS_ADDRESS=unix:path=" + filepath.Join(f.dir, "no-user-bus.sock")}
}

// TestServeRegistersVocabularyBeforeRecovery: startup registers the build's
// reference rows before any recovery. A database lacking a failure class this
// build adds is served once recovery, which here needs that class to requeue an
// interrupted command, has run; a result schema registered with other bytes
// refuses startup before recovery has written anything.
func TestServeRegistersVocabularyBeforeRecovery(t *testing.T) {
	if !slices.Contains(shipped.BuildVocabulary(t).Values["ref_failure_classes"], newClass) {
		t.Fatalf("%s is no failure class of this build", newClass)
	}
	for _, broker := range []string{"none", "hostres"} {
		t.Run(broker+"/new_failure_class", func(t *testing.T) {
			f := newFixture(t)
			var env []string
			if broker == "hostres" {
				env = useFixtureHostres(t, f)
			}
			db, _ := f.seedDB(t)
			seedInterrupted(t, db)
			execSQL(t, db, "DELETE FROM ref_failure_classes WHERE value = ?", newClass)
			// Stands for any recovery that reads or writes a value this build adds.
			execSQL(t, db, `CREATE TRIGGER recovery_needs_new_class BEFORE UPDATE OF state ON outbox
				WHEN OLD.state = 'dispatched' AND NEW.state = 'pending'
				AND NOT EXISTS (SELECT 1 FROM ref_failure_classes WHERE value = '`+newClass+`')
				BEGIN SELECT RAISE(ABORT, 'recovery ran before the build vocabulary'); END`)
			p := start(t, faroBinary, f, env...)
			p.awaitUnix(t, f.socket)
			peer := f.openDB(t, "ro")
			checkInterrupted(t, peer, "pending")
			var registered int
			must(t, peer.QueryRowContext(t.Context(), "SELECT count(*) FROM ref_failure_classes WHERE value = ?", newClass).Scan(&registered))
			if registered != 1 {
				t.Errorf("%s registered %d times after startup, want once", newClass, registered)
			}
			p.terminate(t)
		})
		t.Run(broker+"/schema_conflict", func(t *testing.T) {
			f := newFixture(t)
			var env []string
			if broker == "hostres" {
				env = useFixtureHostres(t, f)
			}
			db, _ := f.seedDB(t)
			seedInterrupted(t, db)
			id := shipped.BuildVocabulary(t).Schemas[0].ID
			execSQL(t, db, "UPDATE result_schemas SET sha256 = ?, schema_json = '{}' WHERE id = ?", strings.Repeat("f", 64), id)
			eventsBefore := countEvents(t, db)
			got := start(t, faroBinary, f, env...).refuse(t, exitDeadline)
			if !strings.Contains(got, id) {
				t.Errorf("startup refusal should name %s, got:\n%s", id, got)
			}
			peer := f.openDB(t, "ro")
			checkInterrupted(t, peer, "dispatched")
			if countEvents(t, peer) != eventsBefore {
				t.Error("refused startup appended events")
			}
		})
	}
}
