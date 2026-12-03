package daemon_test

import (
	"bytes"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/roles"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worktype"
	_ "modernc.org/sqlite"
)

const (
	readCredential    = "daemon-fixture-read"
	writeCredential   = "daemon-fixture-submit"
	unknownCredential = "daemon-fixture-unknown"
	fixtureTime       = "2026-11-26T00:00:00.000000000Z"
)

type document = map[string]any

type fixture struct {
	dir, data, socket, lock, configPath string
	cfg                                 document
	pin, invalidPin                     string
	declaration                         []byte
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	// Avoid adding the test name to the short TMPDIR used by the merge gate.
	root, err := os.MkdirTemp("", "faro-d-")
	must(t, err)
	t.Cleanup(func() { must(t, os.RemoveAll(root)) })
	root, err = filepath.EvalSymlinks(root)
	must(t, err)

	f := &fixture{
		dir: root, data: filepath.Join(root, "data"),
		socket:     filepath.Join(root, "api", "faro.sock"),
		lock:       filepath.Join(root, "state", "faro.lock"),
		configPath: filepath.Join(root, "config.toml"), cfg: tomlIntegers(example[document](t, "config.example")).(document),
	}
	for _, dir := range []string{"api", "data", "state", "runs", "workspaces", "tmp", "skills", "types", "inputs", "notes", "account", "backup", "bin"} {
		must(t, os.Mkdir(filepath.Join(root, dir), 0700))
	}
	f.declaration = shipped.WorkType(t, "research")
	put(t, filepath.Join(root, "types", "research.json"), f.declaration)
	shipped.WriteWorkTypes(t, filepath.Join(root, "types"), shipped.Schemas(t))
	f.configureRoles(t)
	git, err := exec.LookPath("git")
	must(t, err)
	git, err = filepath.Abs(git)
	must(t, err)
	must(t, os.Symlink(git, filepath.Join(root, "bin", "git")))
	put(t, filepath.Join(root, "state", "account.token"), []byte("CLAUDE_CODE_OAUTH_TOKEN=daemon-fixture-token\n"))
	f.configurePaths()
	f.cfg["clients"] = []document{
		client("reader", readCredential, "read"),
		client("submitter", writeCredential, "read", "submit"),
	}
	f.writeConfig(t)
	cfg, err := config.Load(f.configPath)
	must(t, err)
	_, err = roles.Load(t.Context(), cfg, f.pin)
	must(t, err)
	return f
}

// The example has integer numbers. JSON decoded into a map represents them
// as float64, which the TOML encoder would otherwise write as TOML floats.
func tomlIntegers(value any) any {
	switch v := value.(type) {
	case document:
		for key, elem := range v {
			v[key] = tomlIntegers(elem)
		}
	case []any:
		for i, elem := range v {
			v[i] = tomlIntegers(elem)
		}
	case float64:
		return int64(v)
	}
	return value
}

func (f *fixture) configurePaths() {
	f.cfg["broker"] = "none"
	delete(f.cfg, "hostres")
	f.cfg["server"] = document{
		"data_dir": f.data, "state_dir": filepath.Dir(f.lock), "lock_file": f.lock,
		"unix_socket": f.socket, "run_root": filepath.Join(f.dir, "runs"),
		"workspace_root": filepath.Join(f.dir, "workspaces"), "temp_root": filepath.Join(f.dir, "tmp"),
	}
	f.cfg["agent_skills"] = document{"path": filepath.Join(f.dir, "skills"), "ref": f.pin}
	f.cfg["work_types_dir"] = filepath.Join(f.dir, "types")
	repos := f.cfg["repos"].([]any)
	for i, folder := range []string{"inputs", "notes"} {
		repo := repos[i].(document)
		repo["path"] = filepath.Join(f.dir, folder)
		repo["remote"] = repo["path"]
		delete(repo, "live_path")
	}
	f.cfg["routing"].(document)["accounts"].([]any)[0].(document)["token_file"] = filepath.Join(f.dir, "state", "account.token")
	delete(f.cfg["roles"].(document)["research"].(document), "default_model")
	delete(f.cfg["notify"].(document), "discord")
	delete(f.cfg["notify"].(document), "target")
	f.cfg["maintenance"].(document)["backup_dir"] = filepath.Join(f.dir, "backup")
}

func client(name, credential string, permissions ...string) document {
	return document{
		"name": name, "token_sha256": digest([]byte(credential)),
		"actor": document{"kind": "human", "id": name}, "may": permissions,
	}
}

func (f *fixture) configureRoles(t *testing.T) {
	t.Helper()
	repo := filepath.Join(f.dir, "skills")
	runGit(t, repo, "init", "--object-format=sha1")
	role := filepath.Join(repo, "roles", "research")
	must(t, os.MkdirAll(role, 0700))
	manifest := filepath.Join(role, "role.yaml")
	const valid = "version: '1'\nid: research\nstatus: active\ndescription: Fixture role\ninstructions: [instructions.md]\nskills: []\n"
	put(t, manifest, []byte(valid))
	put(t, filepath.Join(role, "instructions.md"), []byte("Read the fixture; it will never run.\n"))
	runGit(t, repo, "add", ".")
	runGit(t, repo, "commit", "-qm", "active role")
	f.pin = runGit(t, repo, "rev-parse", "HEAD")
	put(t, manifest, []byte(strings.Replace(valid, "status: active", "status: inactive", 1)))
	runGit(t, repo, "commit", "-qam", "inactive role")
	f.invalidPin = runGit(t, repo, "rev-parse", "HEAD")
	// Leave an active manifest in the checkout while HEAD has the inactive one.
	put(t, manifest, []byte(valid))
}

func runGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	flags := []string{"-c", "core.hooksPath=/dev/null", "-c", "user.name=Faro Acceptance", "-c", "user.email=faro@example.invalid", "-c", "commit.gpgsign=false"}
	cmd := exec.CommandContext(t.Context(), "git", append(flags, args...)...)
	cmd.Dir = dir
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (f *fixture) writeConfig(t *testing.T) {
	t.Helper()
	var buf bytes.Buffer
	must(t, toml.NewEncoder(&buf).Encode(f.cfg))
	put(t, f.configPath, buf.Bytes())
}

// The databases seeded below are offline fixtures. A separate read-only
// connection observes what the daemon commits after it starts.
func (f *fixture) openDB(t *testing.T, mode string) *sql.DB {
	t.Helper()
	uri := url.URL{Scheme: "file", Path: filepath.Join(f.data, "faro.db")}
	query := url.Values{"mode": {mode}, "_pragma": {"foreign_keys(1)", "busy_timeout(1000)"}}
	uri.RawQuery = query.Encode()
	db, err := sql.Open("sqlite", uri.String())
	must(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { must(t, db.Close()) })
	must(t, db.PingContext(t.Context()))
	return db
}

func (f *fixture) seedDB(t *testing.T) (*sql.DB, contract.Config) {
	t.Helper()
	cfg, err := config.Load(f.configPath)
	must(t, err)
	db := f.openDB(t, "rwc")
	execSQL(t, db, "PRAGMA journal_mode=WAL")
	must(t, store.MigrateUp(t.Context(), db))
	shipped.SeedVocabulary(t, db)
	decls, err := worktype.Load(shipped.WithSchemas(t, map[string][]byte{"research.json": f.declaration}))
	must(t, err)
	decl := decls[0]
	payload := contract.EventPayloadConfigApplied{
		Config: cfg, ConfigSHA256: contract.SHA256(digest(jsonBytes(t, cfg))),
		FaroRevision: contract.GitSHA(f.pin), AgentSkillsCommit: contract.GitSHA(f.pin),
		WorkTypes: []contract.WorkTypeRef{decl.Ref},
	}
	execSQL(t, db, `INSERT INTO events(id,ts,kind,actor_kind,actor_id,payload_json)
		VALUES(?,?,'config.applied','system','engine',?)`, appliedEvent, fixtureTime, string(jsonBytes(t, payload)))
	execSQL(t, db, `INSERT INTO work_types(sha256,name,version,declaration_json,applied_event_id)
		VALUES(?,?,?,?,?)`, decl.Ref.SHA256, decl.Ref.Name, decl.Ref.Version, string(f.declaration), appliedEvent)
	return db, cfg
}

const (
	appliedEvent       = "0193a1b2-0000-7000-8000-000000000001"
	interruptedCommand = "0193a1b2-0000-7000-8000-000000000002"
)

func seedInterrupted(t *testing.T, db *sql.DB) {
	t.Helper()
	// A future-dated command cannot be reclaimed by ordinary dispatch after startup; only a notification may
	// carry not_before.
	payload := `{"notification_id":"0193a1b2-0000-7000-8000-000000000003","target":"faro-gates",` +
		`"template":"gate_opened","about_event_id":"` + appliedEvent + `"}`
	execSQL(t, db, `INSERT INTO outbox(id,kind,state,attempts,caused_by_event,payload_json,created_at,not_before,dispatched_at)
		VALUES(?,'send_notification','dispatched',3,?,?,?,?,?)`,
		interruptedCommand, appliedEvent, payload, fixtureTime, "2099-01-01T00:00:00.000000000Z", fixtureTime)
}

func seedTask(t *testing.T, db *sql.DB, cfg contract.Config, pin string) contract.UUID {
	t.Helper()
	raw := jsonBytes(t, example[document](t, "task-spec.research"))
	spec := decodeAs[*contract.TaskSpec](t, "faro/task-spec.v1", raw)
	writer := fixtureEngine(db, cfg, pin)
	reply, err := writer.CreateTask(t.Context(), contract.Actor{Kind: "human", ID: "reviewer"}, *spec, contract.SHA256(digest(raw)))
	must(t, err)
	return reply.TaskID
}

func fixtureEngine(db *sql.DB, cfg contract.Config, pin string) *engine.Engine {
	return engine.New(db, cfg, contract.GitSHA(pin), func() time.Time {
		return time.Date(2026, 11, 26, 0, 0, 0, 0, time.UTC)
	}, nil)
}

func pauseBody(t *testing.T) []byte {
	t.Helper()
	pause := example[document](t, "api.switch-pause")
	pause["expires_at"] = nil
	return jsonBytes(t, pause)
}

func execSQL(t *testing.T, db *sql.DB, query string, args ...any) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), query, args...)
	must(t, err)
}

func example[T any](t *testing.T, name string) T { return shipped.Instance[T](t, name) }

func readFile(t *testing.T, path string) []byte {
	t.Helper()
	data, err := os.ReadFile(path)
	must(t, err)
	return data
}

func put(t *testing.T, path string, data []byte) {
	t.Helper()
	must(t, os.WriteFile(path, data, 0600))
}

func digest(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func jsonBytes(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	must(t, err)
	return data
}

func decodeAs[T any](t *testing.T, schema string, data []byte) T {
	t.Helper()
	v, err := decode.Decode(schema, data)
	must(t, err)
	out, ok := v.(T)
	if !ok {
		t.Fatalf("schema %s decoded as %T", schema, v)
	}
	return out
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
