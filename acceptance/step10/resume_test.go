package step10_test

// Resume through the writer, the dispatcher, the container worker and its harvest on local Git (task 18370): a task
// that ended in a dead end (test_return_exhausted, check_exhausted) is continued by one call naming it. The new task
// carries the old spec, rerun_of_task_id and a resume record naming the old task's newest recorded output; its first
// run starts from that output's change put on main's current head, at the work type's entry stage (write_tests) or the
// stage the request names, and no branch is pushed anywhere. The old output's out ref outlives GC until the resumed
// task ends. The refusals and the CLI are acceptance/backlog's resume_test.go.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"maps"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/gitleaks"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/maintenance"
	"github.com/Shiftuia/faro/notify"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worktype"
)

// owner is the actor every write of these flows is made by.
var owner = contract.Actor{Kind: "human", ID: "reviewer"}

// sinkRecorder is the agent sink: it keeps every message the notifications sender sends. The chat takes no
// per-event notification (task 15686), so a task's end notice reaches the agent sink alone.
type sinkRecorder struct {
	mu   sync.Mutex
	sent []notify.Message
}

func (c *sinkRecorder) Send(_ context.Context, m notify.Message) (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.sent = append(c.sent, m)
	return "agent-message", nil
}

// resumeRig is one writer, dispatcher, container worker and notifications sender over one database and repo, on
// which several tasks run one after another: a script of agent steps and check exits is handed to drive.
type resumeRig struct {
	t      *testing.T
	ctx    context.Context
	f      runFixture
	repo   contract.ConfigReposElem
	cfg    contract.Config
	db     *sql.DB
	local  broker.Broker
	writer *engine.Engine
	notes  *dispatch.Notifications
	agent  *sinkRecorder
	stamp  string
	// steps and exits are the pending script: each agent run takes the next step, each check the next exit ("0" past
	// them).
	steps []agentStep
	exits []string
	// jobs, found and parents are, by run, the published job, the files of its checkout when its container starts and
	// the parents of that checkout's HEAD.
	jobs    map[contract.UUID]contract.Job
	found   map[contract.UUID]map[string]string
	parents map[contract.UUID]string
	handled map[contract.UUID]bool
}

// newResumeRig applies flow's declaration (named devProbe) and schemas on a fresh database; drive runs its tasks.
func newResumeRig(t *testing.T, f runFixture, flow returnFlow) *resumeRig {
	t.Helper()
	requireSandbox(t)
	r := &resumeRig{t: t, ctx: withTimeout(t), f: f, repo: flow.repo, db: migratedResearchDB(t), agent: &sinkRecorder{},
		jobs: map[contract.UUID]contract.Job{}, found: map[contract.UUID]map[string]string{},
		parents: map[contract.UUID]string{}, handled: map[contract.UUID]bool{}}
	r.cfg = example[contract.Config](t, "config.example")
	configureRunRoots(&r.cfg, f)
	withDev(t, &r.cfg, flow.repo, 4096)
	r.cfg.Capacity["check"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 4096}
	r.cfg.Notify.Agent = &contract.ConfigNotifyAgent{Target: "agent", URL: "https://hooks.invalid/faro",
		SecretFile: "/run/faro/webhook.secret", Templates: []contract.NotificationTemplate{"task_ended"}}
	rev := contract.GitSHA(strings.Repeat("a", 40))
	r.local = broker.NewNone()
	r.writer = engine.NewWithBroker(r.db, r.cfg, suiteRoles(), fixtureClock, nil, r.local)
	r.notes = dispatch.NewNotifications(r.db, r.writer, dispatch.Sinks{Agent: r.agent}, r.cfg, fixtureClock)
	files := map[string][]byte{devProbe + ".json": flow.declaration}
	maps.Copy(files, flow.schemas)
	decls, err := worktype.Load(files)
	must(t, err)
	must(t, r.writer.ApplyConfig(r.ctx, rev, []engine.WorkTypeBody{{Ref: decls[0].Ref, JSON: flow.declaration, Schemas: decls[0].Schemas}}))
	stamp, err := store.CanonicalTS(fixtureClock().Format(time.RFC3339Nano))
	must(t, err)
	r.stamp = stamp
	return r
}

// submit creates the task the flows end in a dead end: the research example's spec on devProbe and the repo, a
// notice asked for at its end.
func (r *resumeRig) submit() contract.IntakeResponse {
	r.t.Helper()
	return r.submitWith(nil)
}

// submitWith is submit with the spec edited by edit, when given, before it is created.
func (r *resumeRig) submitWith(edit func(*contract.TaskSpec)) contract.IntakeResponse {
	r.t.Helper()
	spec := example[contract.TaskSpec](r.t, "task-spec.research")
	spec.WorkType, spec.Role, spec.Options = devProbe, nil, nil
	spec.Title, spec.BriefMD = "Parse the fixture", "Make the fixture test pass; keep the code small."
	spec.Repos = []contract.TaskRepo{{RepoID: r.repo.ID, Kind: contract.RepoKindPrimary}}
	notifyOnEnd := true
	spec.NotifyOnEnd = &notifyOnEnd
	if edit != nil {
		edit(&spec)
	}
	reply, err := r.writer.CreateTask(r.ctx, owner, spec, contract.SHA256(strings.Repeat("b", 64)))
	must(r.t, err)
	must(r.t, r.writer.Schedule(r.ctx))
	return reply
}

// resume asks the writer to resume task under key, from stage and with note when given.
func (r *resumeRig) resume(task contract.UUID, key string, stage, note string) (contract.IntakeResponse, error) {
	req := contract.ResumeRequest{Schema: "faro.task-resume.v1", IdempotencyKey: contract.IdempotencyKey(key)}
	if stage != "" {
		s := contract.Key(stage)
		req.FromStage = &s
	}
	if note != "" {
		req.Note = &note
	}
	reply, err := r.writer.ResumeTask(r.ctx, owner, task, req)
	if err == nil {
		must(r.t, r.writer.Schedule(r.ctx))
	}
	return reply, err
}

// drive runs every start job the writer queues until none is left, the scripted steps and check exits in turn;
// before each dispatch pass the notifications sender sends what is due, so the dispatcher never claims a notice.
func (r *resumeRig) drive(steps []agentStep, exits []string) {
	r.t.Helper()
	r.steps, r.exits = slices.Clone(steps), slices.Clone(exits)
	units := &quietUnit{}
	deps := worker.Dependencies{
		State: r.writer, Systemd: units, Launcher: r.local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: fixtureClock, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: contract.GitSHA(strings.Repeat("a", 40))}, Executable: "/fixture/faro",
		Checkout: pinnedCheckout, Repos: shipped.Remotes(r.cfg),
		Instructions:   func(context.Context, contract.Job) (string, error) { return "Fixture role", nil },
		SensitivePaths: sensitive, SecretScanner: gitleaks.New(string(r.cfg.Harvest.Gitleaks)),
	}
	w := containerWorker(r.f.settings, deps)
	units.start = func(ctx context.Context, spec worker.UnitSpec) { r.start(ctx, w, spec) }
	for round := 0; round < 40; round++ {
		must(r.t, r.notes.Once(r.ctx))
		started := 0
		must(r.t, dispatch.Once(r.ctx, r.db, r.stamp, 20, r.writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
			if cmd.Kind != contract.CommandKindStartJob || r.handled[cmd.ID] {
				return nil
			}
			r.handled[cmd.ID] = true
			started++
			if err := r.writer.ReconcileCapacity(r.ctx); err != nil {
				return err
			}
			return w.Handle(r.ctx, cmd, attempt)
		}))
		must(r.t, r.writer.Schedule(r.ctx))
		if started == 0 {
			break
		}
	}
	must(r.t, r.notes.Once(r.ctx))
	if len(r.steps) != 0 {
		r.t.Fatalf("%d scripted steps never ran, the first at %s", len(r.steps), r.steps[0].stage)
	}
}

// start runs one start job's payload: an agent run takes the next step, a check exits with the next exit.
func (r *resumeRig) start(ctx context.Context, w *worker.Worker, spec worker.UnitSpec) {
	t := r.t
	var job contract.Job
	must(t, json.Unmarshal(read(t, filepath.Join(spec.Launch.Argv[len(spec.Launch.Argv)-1], "job.json")), &job))
	r.jobs[job.StageRunID] = job
	r.f.fake.put(t, "running", runName(job.StageRunID))
	ws := string(job.Paths.Workspace)
	r.found[job.StageRunID] = treeFiles(t, ws)
	r.parents[job.StageRunID] = git(t, ws, "log", "-1", "--format=%P", "HEAD")
	if job.Kind == contract.StageKindCheck {
		exit := "0"
		if len(r.exits) > 0 {
			exit, r.exits = r.exits[0], r.exits[1:]
		}
		r.f.fake.put(t, "check-exit", exit)
		must(t, w.Exec(ctx, string(job.Paths.RunDir)))
		return
	}
	if len(r.steps) == 0 {
		t.Fatalf("an unscripted %s run", job.Stage)
	}
	step := r.steps[0]
	r.steps = r.steps[1:]
	if job.Stage != step.stage {
		t.Fatalf("a %s run where the script has %s", job.Stage, step.stage)
	}
	result := nullMembers(t, job)
	maps.Copy(result, step.result)
	r.f.fake.put(t, "turn-false", string(devTurn(t, job, result)))
	r.f.fake.put(t, "turn-true", string(devTurn(t, job, result)))
	step.edit(t, ws)
	must(t, w.Exec(ctx, string(job.Paths.RunDir)))
}

func (r *resumeRig) detail(task contract.UUID) contract.TaskDetail {
	r.t.Helper()
	d, found, err := engine.TaskDetail(r.ctx, r.db, r.cfg, contract.Timestamp(r.stamp), task)
	must(r.t, err)
	if !found {
		r.t.Fatalf("task %s is missing", task)
	}
	return d
}

// gc runs one GC sweep days after the fixture's clock, past workspace_retention_days for every task that closed.
func (r *resumeRig) gc(days int) {
	r.t.Helper()
	if days <= r.cfg.Maintenance.WorkspaceRetentionDays {
		r.t.Fatalf("a sweep %d days on is within workspace_retention_days %d", days, r.cfg.Maintenance.WorkspaceRetentionDays)
	}
	now := fixtureClock().AddDate(0, 0, days)
	// A removal GC cannot make elsewhere in the fixture's roots is counted, not fatal: the out refs are what is read.
	if _, err := maintenance.New(r.db, r.cfg, func() time.Time { return now }, nil).Run(r.ctx,
		contract.CommandPayloadRunMaintenance{Kind: contract.MaintenanceKindGC, Trigger: contract.CommandPayloadRunMaintenanceTriggerOperator}); err != nil {
		r.t.Logf("gc: %v", err)
	}
}

// endNotices are the task_ended messages the agent sink got about task.
func (r *resumeRig) endNotices(task contract.UUID) []notify.Message {
	r.agent.mu.Lock()
	defer r.agent.mu.Unlock()
	var out []notify.Message
	for _, m := range r.agent.sent {
		if m.Kind == contract.NotificationTemplate("task_ended") && m.TaskID != nil && *m.TaskID == task {
			out = append(out, m)
		}
	}
	return out
}

// shippedFlow is the shipped dev.repo cut to write_tests, implement and check, as v9Flow cuts it.
func shippedFlow(t *testing.T, repo contract.ConfigReposElem) returnFlow {
	t.Helper()
	return v9Flow(t, repo, nil)
}

// checkBoundFlow is shippedFlow with dev.repo's own failed-check edge back in place of the cut's failure gate: a failed
// check returns to implement twice, and a third ends the task check_exhausted.
func checkBoundFlow(t *testing.T, repo contract.ConfigReposElem) returnFlow {
	t.Helper()
	flow := shippedFlow(t, repo)
	var d map[string]any
	must(t, json.Unmarshal(flow.declaration, &d))
	for _, e := range d["edges"].([]any) {
		if m := e.(map[string]any); m["from"] == "check" && m["on"] == "failed" {
			m["to"] = map[string]any{"stage": "implement", "gate": nil, "end": nil}
			m["max_traversals"] = 2
			m["exhausted"] = map[string]any{"gate": nil, "end": "check_exhausted"}
		}
	}
	if terminal := d["terminal_outcomes"].([]any); !slices.Contains(terminal, any("check_exhausted")) {
		d["terminal_outcomes"] = append(terminal, "check_exhausted")
	}
	raw, err := json.Marshal(d)
	must(t, err)
	flow.declaration = raw
	return flow
}

// The old task's files: its author's test as fixed after the return, and its implementer's last code.
const (
	oldTest = "want 1\n"
	oldCode = "package main // 2\n"
)

// exhaustTestReturn runs a task to test_return_exhausted: the implementer disputes the author's test, the returned
// author fixes it, and the implementer disputes it again. It returns the task's detail.
func exhaustTestReturn(t *testing.T, r *resumeRig) contract.TaskDetail {
	t.Helper()
	return exhaustTestReturnOf(t, r, nil)
}

// exhaustTestReturnOf is exhaustTestReturn for a task whose spec edit changes, when given.
func exhaustTestReturnOf(t *testing.T, r *resumeRig, edit func(*contract.TaskSpec)) contract.TaskDetail {
	t.Helper()
	old := r.submitWith(edit)
	r.drive([]agentStep{
		{"write_tests", editFiles(map[string]string{fixtureTest: "want 2\n"}), nil},
		{"implement", editFiles(map[string]string{"src/code.go": "package main // 1\n"}), testWrong()},
		{"write_tests", editFiles(map[string]string{fixtureTest: oldTest}), nil},
		{"implement", editFiles(map[string]string{"src/code.go": oldCode}), testWrong()},
	}, nil)
	d := r.detail(old.TaskID)
	runs := wantStages(t, d, "write_tests", "implement", "write_tests", "implement")
	wantDeadEnd(t, d, "test_return_exhausted", runs[3])
	return d
}

// wantDeadEnd requires the task done with code, its delivery_ref the out ref and commit of newest, its last output.
func wantDeadEnd(t *testing.T, d contract.TaskDetail, code contract.OutcomeCode, newest contract.StageRunRecord) {
	t.Helper()
	if newest.Output == nil {
		t.Fatalf("the last %s run recorded no output", newest.Stage)
	}
	ref := outRefOf(newest.ID) + "@" + string(newest.Output.Commit)
	if o := d.Task.Outcome; d.Task.State != contract.TaskStateDone || o == nil || o.Code != code || o.DeliveryRef == nil || *o.DeliveryRef != ref {
		t.Fatalf("task %s with outcome %+v, want done as %s naming %s", d.Task.State, o, code, ref)
	}
}

// landFix pushes a fix to origin's main while the task is ended and returns main's new head.
func landFix(t *testing.T, repo contract.ConfigReposElem) string {
	t.Helper()
	commitFiles(t, repo.Remote, map[string]string{mainFix: "fixed on main\n"}, "the fix lands on main")
	return mainHead(t, repo)
}

// wantResumed requires task, created by resuming old (#seq) after it ended as code, to carry old's spec with the
// note's line before its brief, rerun_of_task_id old and a resume record naming newest's output, entering at stage.
func wantResumed(t *testing.T, task, old contract.TaskDetail, code contract.OutcomeCode, note string,
	newest contract.StageRunRecord, stage contract.Key) {
	t.Helper()
	got, was := task.Task, old.Task
	if got.ID == was.ID {
		t.Fatalf("the resume reused task %s", got.ID)
	}
	if got.RerunOfTaskID == nil || *got.RerunOfTaskID != was.ID {
		t.Fatalf("rerun_of_task_id %v, want the resumed task %s", got.RerunOfTaskID, was.ID)
	}
	want := contract.TaskResume{RunID: newest.ID, Commit: newest.Output.Commit,
		DiffBase: old.StageRuns[0].Output.Base, FromStage: stage}
	if got.Resume == nil || *got.Resume != want {
		t.Fatalf("resume record %+v, want %+v: the old task's newest output, its change's base and the entry stage", got.Resume, want)
	}
	line := "Resumed from #" + strconv.FormatInt(int64(was.Seq), 10) + " (ended " + string(code) + "): " + note
	if !strings.HasPrefix(got.Spec.BriefMD, line) || !strings.Contains(got.Spec.BriefMD[len(line):], was.Spec.BriefMD) {
		t.Fatalf("brief %q, want %q first and the old brief %q after it", got.Spec.BriefMD, line, was.Spec.BriefMD)
	}
	equal(t, "title", got.Spec.Title, was.Spec.Title)
	equal(t, "tier", got.Spec.Tier, was.Spec.Tier)
	equal(t, "priority", got.Spec.PriorityClass, was.Spec.PriorityClass)
	equal(t, "work type", got.WorkType.Name, was.WorkType.Name)
	equal(t, "acceptance", encodedJSON(t, got.Spec.Acceptance), encodedJSON(t, was.Spec.Acceptance))
	equal(t, "repos", encodedJSON(t, got.Spec.Repos), encodedJSON(t, was.Spec.Repos))
}

// wantRebasedStart requires run, the resumed task's first, to have started on the old change put on main's head
// fixed: main's fix, the old test and code in its checkout, a HEAD whose one parent is fixed, and the output it
// recorded based on fixed.
func wantRebasedStart(t *testing.T, r *resumeRig, run contract.StageRunRecord, fixed string) {
	t.Helper()
	found := r.found[run.ID]
	equal(t, "main's fix in the first checkout", found[mainFix], "fixed on main\n")
	equal(t, "the old test in the first checkout", found[fixtureTest], oldTest)
	equal(t, "the old code in the first checkout", found["src/code.go"], oldCode)
	equal(t, "the parents of the first checkout's HEAD", r.parents[run.ID], fixed)
	if run.Output == nil || string(run.Output.Base) != fixed {
		t.Fatalf("%s output %+v, want one recorded on main's head %s", run.Stage, run.Output, fixed)
	}
	for path, content := range map[string]string{mainFix: "fixed on main", "src/code.go": strings.TrimSuffix(oldCode, "\n")} {
		equal(t, path+" in the first output", git(t, string(r.repo.Path), "show", string(run.Output.Commit)+":"+path), content)
	}
}

func encodedJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	must(t, err)
	return string(raw)
}

// refusalCode is err's typed refusal code, or "" when err is no refusal.
func refusalCode(err error) contract.ErrorCode {
	var refusal *engine.Refusal
	if errors.As(err, &refusal) {
		return refusal.Code
	}
	return ""
}

// The owner's story of 2026-12-13: an implementer disputed a right test twice and the task ended
// test_return_exhausted; its end notice names `faro task resume #<seq>` as the next action. Main moves on. One resume
// with a note creates a task with the old spec, the note's line before the brief, rerun_of_task_id and a resume
// record naming the last implement output; it enters at write_tests, whose checkout is the old test and code on main's
// new head (no branch pushed to origin). The same key and request again answers the same task; the same key with
// another note is an idempotency conflict, and a stage the work type lacks is refused; neither creates a task. The
// resumed task then runs through implement and the check to its end.
func TestResumeAfterTestReturnExhaustedStartsAtWriteTestsOnTheOldOutputRebasedOnMain(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		r := newResumeRig(t, f, shippedFlow(t, repo))
		old := exhaustTestReturn(t, r)
		newest := old.StageRuns[3]
		notices := r.endNotices(old.Task.ID)
		if len(notices) != 1 || !strings.Contains(notices[0].Title+"\n"+notices[0].Body, "faro task resume #"+strconv.FormatInt(int64(old.Task.Seq), 10)) {
			t.Fatalf("end notices %+v, want one naming faro task resume #%d", notices, old.Task.Seq)
		}
		branches := git(t, repo.Remote, "for-each-ref", "--format=%(refname)", "refs/heads/")
		fixed := landFix(t, repo)

		note := "the implementer disputed a right test twice"
		reply, err := r.resume(old.Task.ID, "resume-18370", "", note)
		must(t, err)
		if !reply.Created || reply.State != contract.TaskStateQueued || reply.WorkType.Name != devProbe {
			t.Fatalf("resume reply %+v, want a created queued %s task", reply, devProbe)
		}
		again, err := r.resume(old.Task.ID, "resume-18370", "", note)
		must(t, err)
		if again.TaskID != reply.TaskID || again.Created {
			t.Fatalf("the repeated resume answered %+v, want task %s again, not created", again, reply.TaskID)
		}
		if _, err := r.resume(old.Task.ID, "resume-18370", "", "another note"); refusalCode(err) != contract.ErrorCodeIdempotencyConflict {
			t.Fatalf("the same key with another note: %v, want idempotency_conflict", err)
		}
		if _, err := r.resume(old.Task.ID, "resume-18370-review", "review", note); refusalCode(err) != contract.ErrorCodeSchemaInvalid {
			t.Fatalf("a stage the cut work type lacks: %v, want schema_invalid", err)
		}
		wantResumed(t, r.detail(reply.TaskID), old, "test_return_exhausted", note, newest, "write_tests")

		r.drive([]agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: oldTest + "want 1 again\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 3\n"}), nil},
		}, nil)
		resumed := r.detail(reply.TaskID)
		runs := wantStages(t, resumed, "write_tests", "implement", "check")
		wantRebasedStart(t, r, runs[0], fixed)
		if o := resumed.Task.Outcome; o == nil || o.Code != "checked" {
			t.Fatalf("resumed task outcome %+v, want checked", o)
		}
		equal(t, "origin's branches", git(t, repo.Remote, "for-each-ref", "--format=%(refname)", "refs/heads/"), branches)
		equal(t, "the old task's state", r.detail(old.Task.ID).Task.State, contract.TaskStateDone)
		if n := len(r.endNotices(old.Task.ID)); n != 1 {
			t.Errorf("the old task got %d end notices, want its one", n)
		}
	})
}

// A task whose checks failed three times ends check_exhausted. Main then fixes what failed them, and a resume naming
// the check stage enters there: the check runs first, on the last implement output put on main's new head, recorded
// as its output, and passes; no agent runs. The resume record names the stage.
func TestResumeAfterCheckExhaustedFromCheckChecksTheOldOutputRebasedOnMain(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		r := newResumeRig(t, f, checkBoundFlow(t, repo))
		task := r.submit()
		r.drive([]agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: oldTest}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 0\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 1\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": oldCode}), nil},
		}, []string{"3", "3", "3"})
		old := r.detail(task.TaskID)
		runs := wantStages(t, old, "write_tests", "implement", "check", "implement", "check", "implement", "check")
		newest := runs[5]
		wantDeadEnd(t, old, "check_exhausted", newest)
		fixed := landFix(t, repo)

		note := "the check failed on main's own breakage"
		reply, err := r.resume(old.Task.ID, "resume-from-check", "check", note)
		must(t, err)
		wantResumed(t, r.detail(reply.TaskID), old, "check_exhausted", note, newest, "check")
		r.drive(nil, nil)
		resumed := r.detail(reply.TaskID)
		check := wantStages(t, resumed, "check")[0]
		wantRebasedStart(t, r, check, fixed)
		equal(t, "checked commit", checkVerdict(t, check, contract.CheckStatusPassed).Commit, check.Output.Commit)
		if o := resumed.Task.Outcome; o == nil || o.Code != "checked" {
			t.Fatalf("resumed task outcome %+v, want checked", o)
		}
	})
}

// GC deletes the out refs of runs whose task closed past workspace_retention_days, but not the one a resumed task
// still continues from: a sweep while the resumed task waits keeps the old output's out ref, so its first run can
// still check it out; once the resumed task has ended, the next sweep deletes it.
func TestTheResumedOutputsRefOutlivesGCUntilTheResumedTaskEnds(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		r := newResumeRig(t, f, shippedFlow(t, repo))
		old := exhaustTestReturn(t, r)
		newest := old.StageRuns[3]
		ref := outRefOf(newest.ID)
		fixed := landFix(t, repo)
		reply, err := r.resume(old.Task.ID, "resume-before-gc", "", "keep the out ref")
		must(t, err)

		days := r.cfg.Maintenance.WorkspaceRetentionDays + 1
		r.gc(days)
		equal(t, "the resumed output's out ref after a sweep", refIn(t, repo.Path, ref), string(newest.Output.Commit))

		r.drive([]agentStep{
			{"write_tests", editFiles(map[string]string{fixtureTest: oldTest + "want 1 again\n"}), nil},
			{"implement", editFiles(map[string]string{"src/code.go": "package main // 3\n"}), nil},
		}, nil)
		resumed := r.detail(reply.TaskID)
		wantRebasedStart(t, r, wantStages(t, resumed, "write_tests", "implement", "check")[0], fixed)
		if resumed.Task.ClosedAt == nil {
			t.Fatalf("the resumed task is %s, want it ended", resumed.Task.State)
		}
		r.gc(days)
		equal(t, "the resumed output's out ref once the resumed task ended", refIn(t, repo.Path, ref), "")
	})
}

// A resumed task's notify_ref (task 44566): the resume takes the ended task's spec, its notify_ref included, unless
// the request sets its own, which the new task then carries; the ended task keeps its own either way. Two resumes of
// one ended task each create their own task.
func TestAResumeKeepsTheEndedTasksNotifyRefUnlessItSetsItsOwn(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		r := newResumeRig(t, f, shippedFlow(t, repo))
		first := contract.NotifyRef("ref of the first filing")
		old := exhaustTestReturnOf(t, r, func(s *contract.TaskSpec) { s.NotifyRef = &first })
		refOf := func(task contract.UUID) string {
			if got := r.detail(task).Task.Spec.NotifyRef; got != nil {
				return string(*got)
			}
			return "<none>"
		}
		equal(t, "the ended task's notify_ref", refOf(old.Task.ID), string(first))

		kept, err := r.resume(old.Task.ID, "resume-keeps-ref", "", "")
		must(t, err)
		equal(t, "a resume without notify_ref", refOf(kept.TaskID), string(first))

		own := contract.NotifyRef("ref of the resume")
		req := contract.ResumeRequest{Schema: "faro.task-resume.v1", IdempotencyKey: "resume-sets-ref", NotifyRef: &own}
		set, err := r.writer.ResumeTask(r.ctx, owner, old.Task.ID, req)
		must(t, err)
		if set.TaskID == kept.TaskID || !set.Created {
			t.Fatalf("the second resume answered %+v, want a task of its own", set)
		}
		equal(t, "a resume setting its own notify_ref", refOf(set.TaskID), string(own))
		equal(t, "the ended task's notify_ref after both resumes", refOf(old.Task.ID), string(first))
	})
}
