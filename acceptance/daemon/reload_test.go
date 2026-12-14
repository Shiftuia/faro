package daemon_test

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/db"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
)

// Task 16739: `systemctl reload faro` is SIGHUP to the serving process. These tests send it to the real
// `faro serve` and observe the result through the API, the durable config.applied record and the daemon log.
// The suite README is at its line budget, so the defaults for what the brief leaves open are stated here:
//   - config_reloaded, config_reload_failed and config_reload_needs_restart are daemon log messages (released
//     event kinds are frozen); each is one line carrying its detail: the validation error, the restart-only
//     fields by dotted TOML path (server.unix_socket), or the config_sha256 of the config now in force.
//   - An applied reload records one config.applied holding the config now in force: the new reloadable parts
//     beside the restart-only fields as they were at start. A rejected file records nothing.
//   - The queue read's waits come from the evaluator that schedules, so a waiting run no longer held by
//     account_busy is one the next dispatch can route.

const (
	primaryAccount = "primary-account"
	spareAccount   = "spare-account"
	unixQueue      = "http://faro/v1/queue"
)

// startLogged runs faro serve with its output in a file, so the log can be read while the daemon runs.
func startLogged(t *testing.T, f *fixture) (*child, string) {
	t.Helper()
	path := filepath.Join(f.dir, "serve.log")
	out, err := os.Create(path)
	must(t, err)
	p := &child{cmd: command(t.Context(), faroBinary, f, nil, "serve"), done: make(chan struct{})}
	p.cmd.Stdout, p.cmd.Stderr = out, out
	err = p.cmd.Start()
	must(t, out.Close())
	must(t, err)
	go func() {
		p.err = p.cmd.Wait()
		close(p.done)
	}()
	t.Cleanup(func() {
		select {
		case <-p.done:
		default:
			_ = p.cmd.Process.Kill()
			<-p.done
		}
	})
	p.awaitUnix(t, f.socket)
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("daemon log:\n%s", redact(string(readFile(t, path))))
		}
	})
	return p, path
}

// reload sends the signal `systemctl reload` sends.
func (p *child) reload(t *testing.T) {
	t.Helper()
	must(t, p.cmd.Process.Signal(syscall.SIGHUP))
}

// logLine is the first daemon log line naming msg, or "".
func logLine(t *testing.T, path, msg string) string {
	t.Helper()
	for line := range strings.SplitSeq(string(readFile(t, path)), "\n") {
		if strings.Contains(line, msg) {
			return line
		}
	}
	return ""
}

func (p *child) awaitLog(t *testing.T, path, msg string) string {
	t.Helper()
	var line string
	p.await(t, "the daemon log line "+msg, func(context.Context) bool {
		line = logLine(t, path, msg)
		return line != ""
	})
	return line
}

func readQueue(t *testing.T, f *fixture) contract.Queue {
	t.Helper()
	resp, err := request(t, t.Context(), unixClient(t, f.socket), http.MethodGet, unixQueue, "", nil)
	var q contract.Queue
	must(t, json.Unmarshal(response(t, resp, err, http.StatusOK), &q))
	return q
}

// tryQueue is readQueue for a probe: a daemon that stopped answering leaves the wait to report its exit.
func tryQueue(t *testing.T, ctx context.Context, f *fixture) (contract.Queue, bool) {
	t.Helper()
	var q contract.Queue
	resp, err := request(t, ctx, unixClient(t, f.socket), http.MethodGet, unixQueue, "", nil)
	if err != nil {
		return q, false
	}
	defer func() { _ = resp.Body.Close() }()
	return q, resp.StatusCode == http.StatusOK && json.NewDecoder(resp.Body).Decode(&q) == nil
}

func accountIDs(q contract.Queue) []string {
	ids := make([]string, 0, len(q.Accounts))
	for _, a := range q.Accounts {
		ids = append(ids, string(a.AccountID))
	}
	return ids
}

func (p *child) awaitAccounts(t *testing.T, f *fixture, want ...string) contract.Queue {
	t.Helper()
	var q contract.Queue
	p.await(t, "the queue listing accounts "+strings.Join(want, ", "), func(ctx context.Context) bool {
		var ok bool
		q, ok = tryQueue(t, ctx, f)
		return ok && slices.Equal(accountIDs(q), want)
	})
	return q
}

func queueRun(t *testing.T, q contract.Queue, id contract.UUID) contract.QueueStageRunsElem {
	t.Helper()
	for _, r := range q.StageRuns {
		if r.StageRunID == id {
			return r
		}
	}
	t.Fatalf("stage run %s is no longer active in the queue: %+v", id, q.StageRuns)
	return contract.QueueStageRunsElem{}
}

func accountBusy(r contract.QueueStageRunsElem) (holders []contract.UUID, busy bool) {
	for _, w := range r.Waits {
		if w.Kind == contract.WaitKindAccountBusy {
			return w.Holders, true
		}
	}
	return nil, false
}

func accountDoc(id, tokenFile string, maxConcurrent int64) document {
	return document{"id": id, "cli": "subscription", "token_file": tokenFile, "max_concurrent": maxConcurrent, "enabled": true}
}

// spareAccountDoc writes the token file a second subscription account names and returns its config row.
func (f *fixture) spareAccountDoc(t *testing.T) document {
	t.Helper()
	token := filepath.Join(f.dir, "state", "spare.token")
	put(t, token, []byte("CLAUDE_CODE_OAUTH_TOKEN=daemon-fixture-spare-token\n"))
	return accountDoc(spareAccount, token, 1)
}

// setAccounts replaces the configured accounts and writes the file; the primary account runs one run at a time.
func (f *fixture) setAccounts(t *testing.T, extra ...document) {
	t.Helper()
	primary := accountDoc(primaryAccount, filepath.Join(f.dir, "state", "account.token"), 1)
	accounts := []any{primary}
	for _, a := range extra {
		accounts = append(accounts, a)
	}
	f.cfg["routing"].(document)["accounts"] = accounts
	f.writeConfig(t)
}

type appliedConfig struct {
	seq    int64
	Config contract.Config `json:"config"`
	SHA256 string          `json:"config_sha256"`
}

// latestApplied is the newest config.applied the daemon committed.
func latestApplied(t *testing.T, f *fixture) appliedConfig {
	t.Helper()
	var out appliedConfig
	var raw string
	must(t, f.openDB(t, "ro").QueryRowContext(t.Context(),
		"SELECT seq, payload_json FROM events WHERE kind = 'config.applied' ORDER BY seq DESC LIMIT 1").Scan(&out.seq, &raw))
	must(t, json.Unmarshal([]byte(raw), &out))
	return out
}

func configuredAccounts(cfg contract.Config) []string {
	ids := make([]string, 0, len(cfg.Routing.Accounts))
	for _, a := range cfg.Routing.Accounts {
		ids = append(ids, string(a.ID))
	}
	return ids
}

// seedRoutedRuns records n research tasks and schedules them offline with the shipped engine over the config on
// disk, as a daemon that ran before would have: each run an account could take is admitted on it (starting, its
// start_job pending), and the rest wait. Broker none then serves the API alone, so nothing moves these runs while
// the test watches; the queue read shows the waits of the evaluator that schedules.
func seedRoutedRuns(t *testing.T, f *fixture, n int) []contract.UUID {
	t.Helper()
	cfg, types, err := config.LoadDataWithTypes(f.configPath, readFile(t, f.configPath))
	must(t, err)
	conn, err := store.OpenWriter(t.Context(), filepath.Join(f.data, "faro.db"))
	must(t, err)
	defer func() { must(t, conn.Close()) }()
	must(t, store.Migrate(t.Context(), conn, db.Migrations(), filepath.Join(f.dir, "backup")))
	writer := fixtureEngine(conn, cfg, f.pin)
	must(t, writer.Startup(t.Context()))
	bodies := make([]engine.WorkTypeBody, 0, len(types))
	for _, wt := range types {
		bodies = append(bodies, engine.WorkTypeBody{Ref: wt.Ref, JSON: wt.JSON, Schemas: wt.Schemas})
	}
	must(t, writer.ApplyConfig(t.Context(), contract.GitSHA(strings.Repeat("0", 40)), bodies))
	runs := make([]contract.UUID, 0, n)
	for i := range n {
		doc := example[document](t, "task-spec.research")
		doc["idempotency_key"] = "reviewer:2026-11-26:reload-" + string(rune('a'+i))
		raw := jsonBytes(t, doc)
		spec := decodeAs[*contract.TaskSpec](t, "faro/task-spec.v1", raw)
		reply, err := writer.CreateTask(t.Context(), contract.Actor{Kind: "human", ID: "reviewer"}, *spec, contract.SHA256(digest(raw)))
		must(t, err)
		must(t, writer.Schedule(t.Context()))
		var run contract.UUID
		must(t, conn.QueryRowContext(t.Context(),
			"SELECT id FROM stage_runs WHERE task_id = ? AND stage = 'execute' AND attempt = 1", reply.TaskID).Scan(&run))
		runs = append(runs, run)
	}
	return runs
}

// routedTo is the account the run's admission chose, failing when it is not admitted.
func routedTo(t *testing.T, r contract.QueueStageRunsElem) string {
	t.Helper()
	if r.State != contract.ActiveStageRunStateStarting || r.Route == nil {
		t.Fatalf("run %s is %s with route %+v, want starting on an account", r.StageRunID, r.State, r.Route)
	}
	return string(r.Route.AccountID)
}

// Task 16739 AC-1: an account added to the file and reloaded with SIGHUP is routable at once, with no restart,
// and the run in flight on the old account is not disturbed. The waiting run, busy on the only account before,
// is no longer held by account_busy; the queue lists the new account in config order; one new config.applied
// records the config now in force, and `config_reloaded` names its config_sha256.
func TestReloadAddsARoutableAccountWithoutDisturbingARunningRun(t *testing.T) {
	f := newFixture(t)
	f.setAccounts(t)
	runs := seedRoutedRuns(t, f, 2)
	inFlight, waiting := runs[0], runs[1]
	p, log := startLogged(t, f)

	before := readQueue(t, f)
	want(t, "in-flight run account before the reload", routedTo(t, queueRun(t, before, inFlight)), primaryAccount)
	if holders, busy := accountBusy(queueRun(t, before, waiting)); !busy || !slices.Equal(holders, []contract.UUID{inFlight}) {
		t.Fatalf("precondition: the second run must wait account_busy on the first, got %+v", queueRun(t, before, waiting).Waits)
	}
	applied := latestApplied(t, f)

	f.setAccounts(t, f.spareAccountDoc(t))
	p.reload(t)
	after := p.awaitAccounts(t, f, primaryAccount, spareAccount)

	if _, busy := accountBusy(queueRun(t, after, waiting)); busy {
		t.Errorf("after the reload the waiting run still waits account_busy: %+v", queueRun(t, after, waiting).Waits)
	}
	running := queueRun(t, after, inFlight)
	want(t, "in-flight run account after the reload", routedTo(t, running), primaryAccount)
	want(t, "in-flight run state since", running.Since, queueRun(t, before, inFlight).Since)
	for _, a := range after.Accounts {
		wantActive := map[contract.Key]int{primaryAccount: 1, spareAccount: 0}[a.AccountID]
		if a.ActiveRuns != wantActive || !a.Enabled || a.MaxConcurrent != 1 || a.CLI != "subscription" {
			t.Errorf("queue account after the reload = %+v, want enabled subscription, max 1, %d active", a, wantActive)
		}
	}

	now := latestApplied(t, f)
	if now.seq <= applied.seq || !slices.Equal(configuredAccounts(now.Config), []string{primaryAccount, spareAccount}) {
		t.Errorf("the reload recorded no config.applied holding the new account: seq %d after %d, accounts %v",
			now.seq, applied.seq, configuredAccounts(now.Config))
	}
	if line := p.awaitLog(t, log, "config_reloaded"); !strings.Contains(line, now.SHA256) {
		t.Errorf("config_reloaded does not name the applied config_sha256 %s: %q", now.SHA256, line)
	}
	if line := logLine(t, log, "config_reload_failed"); line != "" {
		t.Errorf("a valid reload logged a failure: %q", line)
	}
	p.terminate(t)
}

// Task 16739 AC-1: an account removed from the file stops receiving new work while the run already on it keeps
// its account: the reload is applied, the removed account leaves the queue, the run routed to it is still
// starting there, and the run that waited on both accounts now waits on the remaining one alone.
func TestReloadRemovedAccountTakesNoNewWorkButKeepsItsRun(t *testing.T) {
	f := newFixture(t)
	f.setAccounts(t, f.spareAccountDoc(t))
	runs := seedRoutedRuns(t, f, 3)
	p, log := startLogged(t, f)

	before := readQueue(t, f)
	onAccount := map[string]contract.UUID{}
	for _, run := range runs[:2] {
		onAccount[routedTo(t, queueRun(t, before, run))] = run
	}
	onPrimary, onSpare, waiting := onAccount[primaryAccount], onAccount[spareAccount], runs[2]
	if onPrimary == "" || onSpare == "" {
		t.Fatalf("precondition: the first two runs must hold one account each, got %v", onAccount)
	}
	if holders, busy := accountBusy(queueRun(t, before, waiting)); !busy || len(holders) != 2 {
		t.Fatalf("precondition: the third run must wait account_busy on both, got %+v", queueRun(t, before, waiting).Waits)
	}

	f.setAccounts(t)
	p.reload(t)
	after := p.awaitAccounts(t, f, primaryAccount)
	p.awaitLog(t, log, "config_reloaded")

	kept := queueRun(t, after, onSpare)
	want(t, "run on the removed account", routedTo(t, kept), spareAccount)
	want(t, "run on the removed account state since", kept.Since, queueRun(t, before, onSpare).Since)
	want(t, "run on the kept account", routedTo(t, queueRun(t, after, onPrimary)), primaryAccount)
	if holders, busy := accountBusy(queueRun(t, after, waiting)); !busy || !slices.Equal(holders, []contract.UUID{onPrimary}) {
		t.Errorf("after removing %s the waiting run must wait on %s alone (holder %s), got %+v",
			spareAccount, primaryAccount, onPrimary, queueRun(t, after, waiting).Waits)
	}
	want(t, "accounts config.applied records", strings.Join(configuredAccounts(latestApplied(t, f).Config), ","), primaryAccount)
}

// Task 16739: a file that fails the validation serve starts with is rejected whole on reload: faro keeps serving
// on the old config, logs config_reload_failed with the validation error, records no config.applied, and a later
// valid file still reloads. One file fails at load (an unknown key), one holds a retired [roles.<id>] bridge table.
func TestReloadRejectsAnInvalidFileWholeAndKeepsServing(t *testing.T) {
	for _, tc := range []struct{ name, detail string }{
		{"unknown_key", "unknown_reload_setting"},
		{"retired_role_bridge", "role.yaml"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			p, log := startLogged(t, f)
			applied := latestApplied(t, f)

			switch tc.name {
			case "unknown_key":
				f.cfg["unknown_reload_setting"] = true
			case "retired_role_bridge":
				f.cfg["roles"].(document)["research"] = document{"permission_ceiling": []any{"ro"}, "work_types": []any{"research"}}
			}
			f.setAccounts(t, f.spareAccountDoc(t))
			p.reload(t)
			line := p.awaitLog(t, log, "config_reload_failed")
			if !strings.Contains(line, tc.detail) {
				t.Errorf("config_reload_failed does not carry the validation error naming %q: %q", tc.detail, line)
			}
			want(t, "queue accounts after a rejected reload", strings.Join(accountIDs(readQueue(t, f)), ","), primaryAccount)
			want(t, "newest config.applied after a rejected reload", latestApplied(t, f).seq, applied.seq)
			if line := logLine(t, log, "config_reloaded"); line != "" {
				t.Errorf("a rejected file was reported reloaded: %q", line)
			}

			delete(f.cfg, "unknown_reload_setting")
			delete(f.cfg["roles"].(document), "research")
			f.writeConfig(t)
			p.reload(t)
			p.awaitAccounts(t, f, primaryAccount, spareAccount)
			p.terminate(t)
		})
	}
}

// Task 16739: a field that cannot change while faro runs (here the Unix socket) is compared, not applied: faro
// logs config_reload_needs_restart naming it, keeps serving on the old socket, creates nothing at the new path,
// and applies the rest of the file; config.applied records the socket still in force beside the new account.
func TestReloadReportsARestartOnlyFieldAndAppliesTheRest(t *testing.T) {
	f := newFixture(t)
	p, log := startLogged(t, f)
	socket := latestApplied(t, f).Config.Server.UnixSocket
	moved := filepath.Join(f.dir, "api", "moved.sock")

	f.cfg["server"].(document)["unix_socket"] = moved
	f.setAccounts(t, f.spareAccountDoc(t))
	p.reload(t)
	if line := p.awaitLog(t, log, "config_reload_needs_restart"); !strings.Contains(line, "server.unix_socket") {
		t.Errorf("config_reload_needs_restart does not name server.unix_socket: %q", line)
	}
	p.awaitAccounts(t, f, primaryAccount, spareAccount)
	if _, err := os.Lstat(moved); !os.IsNotExist(err) {
		t.Errorf("the reload acted on the restart-only socket path %s: %v", moved, err)
	}
	now := latestApplied(t, f)
	want(t, "socket config.applied records", now.Config.Server.UnixSocket, socket)
	want(t, "accounts config.applied records", strings.Join(configuredAccounts(now.Config), ","), primaryAccount+","+spareAccount)
	p.terminate(t)
}

// awaitReloadOutcome waits for the reload to be applied or refused and fails, naming the error, when it was refused.
func (p *child) awaitReloadOutcome(t *testing.T, path string) {
	t.Helper()
	p.await(t, "config_reloaded or config_reload_failed", func(context.Context) bool {
		return logLine(t, path, "config_reloaded") != "" || logLine(t, path, "config_reload_failed") != ""
	})
	if line := logLine(t, path, "config_reload_failed"); line != "" {
		t.Fatalf("the reload was refused: %q", line)
	}
}

func countLogLines(t *testing.T, path, msg string) int {
	t.Helper()
	n := 0
	for line := range strings.SplitSeq(string(readFile(t, path)), "\n") {
		if strings.Contains(line, msg) {
			n++
		}
	}
	return n
}

// Task 20274 AC-1: `systemctl reload faro` applies routing (accounts, the routing table) and roles alone. A file
// that also changes images, notify, limits, timeouts, retry, gates and clients is applied for its routing, and
// each of those changes is named in the one config_reload_needs_restart line and not applied: config.applied
// keeps their running values beside the new routing.
func TestReloadAppliesOnlyRoutingAndRolesAndReportsTheRestForRestart(t *testing.T) {
	f := newFixture(t)
	p, log := startLogged(t, f)
	before := latestApplied(t, f).Config

	f.cfg["images"].(document)["agent"].(document)["ref"] = "localhost/faro-agent@sha256:" + strings.Repeat("d", 64)
	f.cfg["notify"].(document)["per_kind_min_interval_s"] = int64(60)
	f.cfg["limits"].(document)["agent_slots"] = int64(7)
	f.cfg["timeouts"].(document)["git_s"] = int64(61)
	f.cfg["retry"].(document)["resume_attempts"] = int64(0)
	f.cfg["gates"].(document)["deadline_s"] = document{"decision": int64(3600)}
	f.cfg["clients"] = append(f.cfg["clients"].([]document), client("third", "third-credential", "read"))
	table := f.cfg["routing"].(document)["table"].([]any)
	table[0].(document)["candidates"].([]any)[0].(document)["model"] = "spare-model"
	f.setAccounts(t, f.spareAccountDoc(t))
	p.reload(t)
	p.awaitReloadOutcome(t, log)
	p.awaitAccounts(t, f, primaryAccount, spareAccount)

	line := p.awaitLog(t, log, "config_reload_needs_restart")
	for _, field := range []string{
		"images.agent.ref", "notify.per_kind_min_interval_s", "limits.agent_slots", "timeouts.git_s",
		"retry.resume_attempts", "gates.deadline_s.decision", "clients",
	} {
		if !strings.Contains(line, field) {
			t.Errorf("config_reload_needs_restart does not name %s: %q", field, line)
		}
	}
	if strings.Contains(line, "routing") {
		t.Errorf("config_reload_needs_restart names the reloadable routing: %q", line)
	}
	want(t, "config_reload_needs_restart lines after one reload", countLogLines(t, log, "config_reload_needs_restart"), 1)

	now := latestApplied(t, f).Config
	want(t, "accounts config.applied records", strings.Join(configuredAccounts(now), ","), primaryAccount+","+spareAccount)
	want(t, "routing candidate config.applied records", string(now.Routing.Table[0].Candidates[0].Model), "spare-model")
	for _, kept := range []struct {
		name      string
		was, held any
	}{
		{"images", before.Images, now.Images},
		{"notify", before.Notify, now.Notify},
		{"limits", before.Limits, now.Limits},
		{"timeouts", before.Timeouts, now.Timeouts},
		{"retry", before.Retry, now.Retry},
		{"gates", before.Gates, now.Gates},
		{"clients", before.Clients, now.Clients},
	} {
		if was, held := string(jsonBytes(t, kept.was)), string(jsonBytes(t, kept.held)); was != held {
			t.Errorf("restart-only %s was applied: config.applied holds %s, ran with %s", kept.name, held, was)
		}
	}
	p.terminate(t)
}

// Task 20274 AC-3: a reload is validated on the configuration it would put in force (the running restart-only
// sections with the file's routing and roles), so a restart-only edit serve itself would refuse (broker fake,
// which serve does not build; an agent-skills path holding no checkout) neither fails the reload nor reaches what
// it rebuilds: the account is applied, both edits are named for a restart, and config.applied keeps broker none
// and the running agent-skills path.
func TestReloadValidatesTheMergedConfigSoARestartOnlyEditCannotFailIt(t *testing.T) {
	f := newFixture(t)
	p, log := startLogged(t, f)
	before := latestApplied(t, f).Config
	elsewhere := filepath.Join(f.dir, "elsewhere")
	must(t, os.Mkdir(elsewhere, 0700))

	f.cfg["broker"] = "fake"
	f.cfg["agent_skills"].(document)["path"] = elsewhere
	f.setAccounts(t, f.spareAccountDoc(t))
	p.reload(t)
	p.awaitReloadOutcome(t, log)
	p.awaitAccounts(t, f, primaryAccount, spareAccount)

	line := p.awaitLog(t, log, "config_reload_needs_restart")
	for _, field := range []string{"broker", "agent_skills.path"} {
		if !strings.Contains(line, field) {
			t.Errorf("config_reload_needs_restart does not name %s: %q", field, line)
		}
	}
	now := latestApplied(t, f).Config
	want(t, "broker config.applied records", now.Broker, before.Broker)
	want(t, "agent-skills path config.applied records", now.AgentSkills.Path, before.AgentSkills.Path)
	want(t, "accounts config.applied records", strings.Join(configuredAccounts(now), ","), primaryAccount+","+spareAccount)
	p.terminate(t)
}
