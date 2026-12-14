package step6_test

// Found items (task 3791): work an agent finds outside its task reaches faro's backlog, never a work list in a repo's
// status file. The results of dev.repo v5's write_tests, implement and review and of dev.repo-lite v8's implement
// carry found items; a review's non-blocking findings are found items too. When the writer accepts such a run, it
// files every item as a backlog task in the transaction that records the run's end: unreleased, priority p3, the
// item's tier, title and repo, labelled found-by-<parent seq> and the item's kind, the parent named by its seq in the
// brief, each with one task.submitted that the run's stage_run.ended caused. The same item of the same parent is
// filed once, whichever run reports it again; an unfit result files nothing; a task pinned to dev.repo v4 runs as
// before and files nothing.

import (
	"database/sql"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/resultschema"
)

// devFlow is one development task on hostres driven through the writer: each stage's run is admitted, claimed,
// started and ended with the result a test gives it, on a clock two minutes further per run.
type devFlow struct {
	t    *testing.T
	f    *fixture
	e    *engine.Engine
	now  time.Time
	task contract.UUID
	seq  int64
	step int
}

// pendingRun is a claimed start job: its run, command, session (none for a check) and the run's start and end.
type pendingRun struct {
	run, cmd   contract.UUID
	session    sql.NullString
	start, end time.Time
}

// foundConfig is devConfig with the dev role also bound to dev.repo-lite.
func foundConfig(t *testing.T) contract.Config {
	cfg := devConfig(brokerConfig(t, example[contract.Config](t, "config.example"), "fake"))
	dev := cfg.Roles["dev"]
	dev.WorkTypes = append(slices.Clone(dev.WorkTypes), "dev.repo-lite")
	cfg.Roles["dev"] = dev
	return cfg
}

// newDevFlow applies files (declarations and result schemas, keyed as the loader takes them) and submits a task of
// workType through the write API. Tests of a found item's filing run on dev.repo v8 as released, whose filing v9
// keeps.
func newDevFlow(t *testing.T, files map[string][]byte, workType string) *devFlow {
	t.Helper()
	return newDevFlowSpec(t, files, workType, func(object) {})
}

// newDevFlowSpec is newDevFlow with edit applied to the task spec before it is submitted.
func newDevFlowSpec(t *testing.T, files map[string][]byte, workType string, edit func(spec object)) *devFlow {
	t.Helper()
	f := setupWithDeclarations(t, foundConfig(t), files)
	shipped.SeedAllResultSchemas(t, f.db)
	// A released declaration's schema no shipped one names any more (result.implement.v4) is registered as well.
	seedFrozenSchemas(t, f, files)
	d := &devFlow{t: t, f: f, now: instant(epoch)}
	d.e = f.brokerEngine(func() time.Time { return d.now }, brokertest.NewFake("held"))
	spec := intake(t, "found-parent")
	spec["work_type"] = workType
	edit(spec)
	d.task = contract.UUID(request(t, f.handler(d.e), "/v1/tasks", token, spec, 201, "")["task_id"].(string))
	d.seq = scalar[int64](t, f.peer, "SELECT seq FROM tasks WHERE id=?", d.task)
	return d
}

func stamp(at time.Time) contract.Timestamp {
	return contract.Timestamp(at.UTC().Format("2006-01-02T15:04:05.000000000Z"))
}

// claim schedules the task and claims the pending start job of its run at stage.
func (d *devFlow) claim(stage string) pendingRun {
	t := d.t
	t.Helper()
	d.step++
	p := pendingRun{start: instant(epoch).Add(time.Duration(d.step) * 2 * time.Minute)}
	p.end = p.start.Add(time.Minute)
	d.now = p.start
	must(t, d.e.Schedule(t.Context()))
	must(t, d.f.peer.QueryRowContext(t.Context(), `SELECT r.id, o.id, json_extract(o.payload_json,'$.job.spec.agent.session.session_id')
		FROM stage_runs r JOIN outbox o ON o.stage_run_id=r.id
		WHERE r.task_id=? AND r.stage=? AND o.kind='start_job' AND o.state='pending'`, d.task, stage).Scan(&p.run, &p.cmd, &p.session))
	_, err := d.e.ClaimCommandAttempt(t.Context(), string(p.cmd), 0, string(stamp(p.start)))
	must(t, err)
	must(t, d.e.ReconcileCapacity(t.Context()))
	if p.session.Valid {
		start := startedReport(t, d.f, d.task, p.run, p.cmd)
		start.Ts, start.Payload["session_id"] = stamp(p.start), p.session.String
		start.Payload["temp_dir"] = "/var/tmp/faro/t" + hexOf(p.run)
		must(t, d.e.Submit(t.Context(), start))
	}
	d.now = p.end
	return p
}

// ended is p's succeeded stage_run.ended reporting result; a run without a session (a check) reports no invocation.
func (d *devFlow) ended(p pendingRun, result object) contract.EventRecord {
	d.t.Helper()
	r := endedReport(d.t, d.task, p.run, p.cmd, p.session.String, "done")
	r.Ts = stamp(p.end)
	if p.session.Valid {
		i := r.Payload["invocations"].([]any)[0].(object)
		i["started_at"], i["ended_at"] = string(stamp(p.start)), string(stamp(p.end))
	} else {
		r.Payload["invocations"] = []object{}
	}
	r.Payload["result"] = result
	return r
}

// finish runs stage's next run to a succeeded end reporting result, returning the run and its stage_run.ended event.
func (d *devFlow) finish(stage string, result func(run contract.UUID) object) (run, ended contract.UUID) {
	d.t.Helper()
	p := d.claim(stage)
	must(d.t, d.e.Submit(d.t.Context(), d.ended(p, result(p.run))))
	return p.run, d.endOf(p.run)
}

// endOf is run's stage_run.ended event.
func (d *devFlow) endOf(run contract.UUID) contract.UUID {
	d.t.Helper()
	return scalar[contract.UUID](d.t, d.f.peer, "SELECT id FROM events WHERE kind='stage_run.ended' AND stage_run_id=?", run)
}

// runState is run's state and failure class.
func (d *devFlow) runState(run contract.UUID) string {
	d.t.Helper()
	return scalar[string](d.t, d.f.peer, "SELECT state||'/'||COALESCE(failure_class,'-') FROM stage_runs WHERE id=?", run)
}

// item is a found item as an agent reports it.
func item(title, brief, tier, kind, repo string) object {
	return object{"title": title, "brief": brief, "tier": tier, "kind": kind, "repo": repo}
}

func list(items ...object) []object {
	if items == nil {
		return []object{}
	}
	return items
}

// commitOf is the commit run n of a test records.
func commitOf(name string) string { return string(digest(name))[:40] }

// outputOf is run's recorded output from base to commit on hostres.
func outputOf(run contract.UUID, base, commit string) object {
	return object{"repo_id": "hostres", "base": base, "commit": commit, "ref": "refs/faro/out/" + hexOf(run)}
}

// devResult is a result of schema routed key whose body is the dev result members, members replacing them.
func devResult(schema, key string, members object, output object) object {
	body := object{"status": key, "title": "Fixture change", "summary": "Changed the fixture.", "changes_md": "One change.",
		"checks": []object{}, "question": nil}
	maps.Copy(body, members)
	res := object{"schema": schema, "routing_key": key, "body": body, "tree_sha": nil}
	if output != nil {
		res["output"] = output
	}
	return res
}

// testsDone is a faro/result.tests.v3 done result recording commit "tests" and reporting items.
func testsDone(items ...object) func(contract.UUID) object {
	return func(run contract.UUID) object {
		return devResult("faro/result.tests.v3", "done", object{"test_right": nil, "no_tests": nil, "found": list(items...)},
			outputOf(run, string(commitSHA()), commitOf("tests")))
	}
}

// implementDone is a faro/result.implement.v4 done result recording commit and reporting items.
func implementDone(commit string, items ...object) func(contract.UUID) object {
	return func(run contract.UUID) object {
		return devResult("faro/result.implement.v4", "done", object{"test_wrong": nil, "rerun": nil, "found": list(items...)},
			outputOf(run, commitOf("tests"), commit))
	}
}

// checkDone is faro's own faro/result.check.v1 verdict status on commit.
func checkDone(t *testing.T, status, commit string) func(contract.UUID) object {
	return func(contract.UUID) object {
		body := example[object](t, "result-check.passed")
		body["status"], body["commit"] = status, commit
		if status == "failed" {
			body["exit_code"] = 2
		}
		return object{"schema": "faro/result.check.v1", "routing_key": status, "body": body, "tree_sha": nil}
	}
}

// finding is a review finding.
func finding(path string, line int, severity, message string) object {
	return object{"path": path, "line": line, "severity": severity, "message": message}
}

// reviewDone is a faro/result.review.v2 result (dev.repo v5 to v11) of status with findings and items.
func reviewDone(status string, findings []object, items ...object) func(contract.UUID) object {
	return reviewDoneAs("faro/result.review.v2", status, findings, items...)
}

// reviewDoneAs is reviewDone on the review schema schema: faro/result.review.v3 from dev.repo v12.
func reviewDoneAs(schema, status string, findings []object, items ...object) func(contract.UUID) object {
	return func(contract.UUID) object {
		body := object{"status": status, "summary": "Reviewed against every criterion.", "findings": list(findings...),
			"question": nil, "found": list(items...)}
		return object{"schema": schema, "routing_key": status, "body": body, "tree_sha": nil}
	}
}

// filedTask is a backlog task as the read side sees it.
type filedTask struct {
	id, title, state, priority, tier, repo, workType, workTypeSHA, brief string
	labels                                                              []string
}

// filed lists every task but the parent, oldest first.
func (d *devFlow) filed() []filedTask {
	t := d.t
	t.Helper()
	rows, err := d.f.peer.QueryContext(t.Context(), `SELECT id, title, state, priority_class, tier, COALESCE(primary_repo,'-'),
		json_extract(spec_json,'$.work_type'), work_type_sha256, json_extract(spec_json,'$.brief_md')
		FROM tasks WHERE id<>? ORDER BY seq`, d.task)
	must(t, err)
	defer func() { must(t, rows.Close()) }()
	var out []filedTask
	for rows.Next() {
		var f filedTask
		must(t, rows.Scan(&f.id, &f.title, &f.state, &f.priority, &f.tier, &f.repo, &f.workType, &f.workTypeSHA, &f.brief))
		out = append(out, f)
	}
	must(t, rows.Err())
	for i := range out {
		labels, err := d.f.peer.QueryContext(t.Context(), "SELECT label FROM task_labels WHERE task_id=? ORDER BY label", out[i].id)
		must(t, err)
		for labels.Next() {
			var l string
			must(t, labels.Scan(&l))
			out[i].labels = append(out[i].labels, l)
		}
		must(t, labels.Err())
		must(t, labels.Close())
	}
	return out
}

// byTitle is the filed task titled title, failing when there is not exactly one.
func byTitle(t *testing.T, filed []filedTask, title string) filedTask {
	t.Helper()
	var hits []filedTask
	for _, f := range filed {
		if f.title == title {
			hits = append(hits, f)
		}
	}
	if len(hits) != 1 {
		t.Fatalf("%d tasks titled %q among %+v, want one", len(hits), title, filed)
	}
	return hits[0]
}

// wantFiled requires f to be the backlog task faro files for the parent: unreleased at p3 in repo with tier, pinned
// to the parent's work type as currently applied, its labels exactly labels when that is not nil and found-by-<seq>
// among them either way, its brief holding every part of brief and naming the parent by its seq, one task.submitted
// caused by cause, and no stage run.
func (d *devFlow) wantFiled(f filedTask, tier, repo string, labels []string, cause contract.UUID, brief ...string) {
	t := d.t
	t.Helper()
	if f.state != "backlog" || f.priority != "p3" || f.tier != tier || f.repo != repo {
		t.Errorf("filed %q: state %s priority %s tier %s repo %s, want backlog p3 %s %s", f.title, f.state, f.priority, f.tier, f.repo, tier, repo)
	}
	parentType := scalar[string](t, d.f.peer, "SELECT json_extract(spec_json,'$.work_type') FROM tasks WHERE id=?", d.task)
	parentSHA := scalar[string](t, d.f.peer, "SELECT work_type_sha256 FROM tasks WHERE id=?", d.task)
	if f.workType != parentType || f.workTypeSHA != parentSHA {
		t.Errorf("filed %q: work type %s %s, want the parent's %s %s", f.title, f.workType, f.workTypeSHA, parentType, parentSHA)
	}
	mark := "found-by-" + strconv.FormatInt(d.seq, 10)
	if labels != nil && !slices.Equal(f.labels, labels) {
		t.Errorf("filed %q: labels %v, want %v", f.title, f.labels, labels)
	}
	if !slices.Contains(f.labels, mark) {
		t.Errorf("filed %q: labels %v, want %s among them", f.title, f.labels, mark)
	}
	for _, part := range append(slices.Clone(brief), "#"+strconv.FormatInt(d.seq, 10)) {
		if !strings.Contains(f.brief, part) {
			t.Errorf("filed %q: brief %q, want it to hold %q", f.title, f.brief, part)
		}
	}
	if got := scalar[int](t, d.f.peer, "SELECT count(*) FROM events WHERE task_id=? AND kind='task.submitted'", f.id); got != 1 {
		t.Errorf("filed %q: %d task.submitted events, want 1", f.title, got)
	}
	if got := scalar[int](t, d.f.peer, `SELECT count(*) FROM events WHERE task_id=? AND kind='task.submitted'
		AND causation_kind='event' AND causation_id=?`, f.id, cause); got != 1 {
		t.Errorf("filed %q: its task.submitted was not caused by the accepted run's stage_run.ended %s", f.title, cause)
	}
	if got := scalar[int](t, d.f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", f.id); got != 0 {
		t.Errorf("filed %q: %d stage runs, want none while it waits in backlog", f.title, got)
	}
}

// labelsOf is the sorted label set of a filed item of kind.
func labelsOf(seq int64, kind string) []string {
	labels := []string{"found-by-" + strconv.FormatInt(seq, 10), kind}
	slices.Sort(labels)
	return labels
}

const (
	leakTitle = "hostres: the reclaim loop leaks a lease on a restart"
	leakBrief = "store/reclaim.go:88: a daemon restart between phase A and B (any operator restart) leaves the lease " +
		"granted; fix: release it in phase B's rollback."
	gapTitle = "second-brain: the vault spec leaves a moved note's link undecided"
	gapBrief = "openspec/specs/vault/spec.md:41: a note moved by its owner keeps old links; decide whether delivery " +
		"rewrites them."
)

// An accepted implement result with two found items files two backlog tasks in the transaction that records the
// run's end, each with its own repo, tier and kind, the found-by label and the parent named; the parent goes on to
// its check as before, and the filed tasks wait in backlog.
func TestAnAcceptedImplementFilesEachFoundItemAsABacklogTask(t *testing.T) {
	d := newDevFlow(t, shipped.AllWorkTypesReleased(t, "dev.repo", 8), "dev.repo")
	d.finish("write_tests", testsDone())
	if got := d.filed(); len(got) != 0 {
		t.Fatalf("write_tests reporting no item filed %+v", got)
	}

	p := d.claim("implement")
	commits := countWriteCommits(t, d.f.db)
	must(t, d.e.Submit(t.Context(), d.ended(p, implementDone(commitOf("impl"),
		item(leakTitle, leakBrief, "S", "defect", "hostres"),
		item(gapTitle, gapBrief, "M", "spec-gap", "second-brain"))(p.run))))
	want(t, commits.Load(), int32(1))
	want(t, d.runState(p.run), "succeeded/-")
	end := d.endOf(p.run)

	filed := d.filed()
	if len(filed) != 2 {
		t.Fatalf("filed %+v, want two tasks", filed)
	}
	d.wantFiled(byTitle(t, filed, leakTitle), "S", "hostres", labelsOf(d.seq, "defect"), end, leakBrief)
	d.wantFiled(byTitle(t, filed, gapTitle), "M", "second-brain", labelsOf(d.seq, "spec-gap"), end, gapBrief)

	must(t, d.e.Schedule(t.Context()))
	want(t, scalar[int](t, d.f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='check'", d.task), 1)
	for _, f := range d.filed() {
		want(t, f.state, "backlog")
		want(t, scalar[int](t, d.f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", f.id), 0)
	}
}

// A test author's accepted result files its items as well.
func TestAnAcceptedTestAuthorFilesItsFoundItems(t *testing.T) {
	d := newDevFlow(t, shipped.AllWorkTypesReleased(t, "dev.repo", 8), "dev.repo")
	run, end := d.finish("write_tests", testsDone(item(leakTitle, leakBrief, "L", "debt", "hostres")))
	want(t, d.runState(run), "succeeded/-")
	filed := d.filed()
	if len(filed) != 1 {
		t.Fatalf("filed %+v, want one task", filed)
	}
	d.wantFiled(filed[0], "L", "hostres", labelsOf(d.seq, "debt"), end, leakBrief)
}

// A retried stage never files an item twice: the same end reported again changes nothing, and a later implement
// run of the same task reporting the same items files only the one that is new.
func TestARetriedStageFilesNoItemTwice(t *testing.T) {
	d := newDevFlow(t, shipped.AllWorkTypesReleased(t, "dev.repo", 8), "dev.repo")
	d.finish("write_tests", testsDone())
	leak := item(leakTitle, leakBrief, "S", "defect", "hostres")
	gap := item(gapTitle, gapBrief, "M", "spec-gap", "second-brain")

	p := d.claim("implement")
	must(t, d.e.Submit(t.Context(), d.ended(p, implementDone(commitOf("impl-1"), leak, gap)(p.run))))
	first := d.endOf(p.run)
	want(t, len(d.filed()), 2)

	// The worker reports the same end again, as after a crash before it saw the writer's answer.
	must(t, d.e.Submit(t.Context(), d.ended(p, implementDone(commitOf("impl-1"), leak, gap)(p.run))))
	want(t, len(d.filed()), 2)
	want(t, scalar[int](t, d.f.peer, "SELECT count(*) FROM events WHERE kind='task.submitted'"), 3)

	// A failed check sends the task back to implement, whose fresh run reports both items again and one new one.
	d.finish("check", checkDone(t, "failed", commitOf("impl-1")))
	const lintTitle = "hostres: the reclaim test sleeps on the wall clock"
	lint := item(lintTitle, "store/reclaim_test.go:12: time.Sleep makes the test flaky under load; fix: the fake clock.",
		"S", "debt", "hostres")
	again, second := d.finish("implement", implementDone(commitOf("impl-2"), gap, leak, lint))
	want(t, d.runState(again), "succeeded/-")

	filed := d.filed()
	if len(filed) != 3 {
		t.Fatalf("filed %+v, want the two first items once each and the new one", filed)
	}
	d.wantFiled(byTitle(t, filed, leakTitle), "S", "hostres", labelsOf(d.seq, "defect"), first, leakBrief)
	d.wantFiled(byTitle(t, filed, gapTitle), "M", "second-brain", labelsOf(d.seq, "spec-gap"), first, gapBrief)
	d.wantFiled(byTitle(t, filed, lintTitle), "S", "hostres", labelsOf(d.seq, "debt"), second, "store/reclaim_test.go:12")
	want(t, scalar[int](t, d.f.peer, "SELECT count(*) FROM events WHERE kind='task.submitted'"), 4)
}

// An item repeated within one result is one task.
func TestAnItemReportedTwiceInOneResultIsFiledOnce(t *testing.T) {
	d := newDevFlow(t, shipped.AllWorkTypesReleased(t, "dev.repo", 8), "dev.repo")
	d.finish("write_tests", testsDone())
	leak := item(leakTitle, leakBrief, "S", "defect", "hostres")
	_, end := d.finish("implement", implementDone(commitOf("impl"), leak, leak))
	filed := d.filed()
	if len(filed) != 1 {
		t.Fatalf("filed %+v, want one task", filed)
	}
	d.wantFiled(filed[0], "S", "hostres", labelsOf(d.seq, "defect"), end, leakBrief)
}

// A run whose result is unfit fails invalid_output and files none of the items it reports: a done that also asks a
// question, and a test author's test_right that answers no return.
func TestAFailedStageFilesNothing(t *testing.T) {
	leak := item(leakTitle, leakBrief, "S", "defect", "hostres")
	t.Run("implement done with a question", func(t *testing.T) {
		d := newDevFlow(t, shipped.AllWorkTypesReleased(t, "dev.repo", 8), "dev.repo")
		d.finish("write_tests", testsDone())
		run, _ := d.finish("implement", func(run contract.UUID) object {
			res := implementDone(commitOf("impl"), leak)(run)
			res["body"].(object)["question"] = object{"text": "Which repo is meant?", "default_option": "ours",
				"options": []object{{"id": "ours", "label": "Ours"}}}
			return res
		})
		want(t, d.runState(run), "failed/invalid_output")
		if got := d.filed(); len(got) != 0 {
			t.Fatalf("an unfit implement result filed %+v", got)
		}
	})
	t.Run("test_right answering no return", func(t *testing.T) {
		d := newDevFlow(t, shipped.AllWorkTypesReleased(t, "dev.repo", 8), "dev.repo")
		run, _ := d.finish("write_tests", func(contract.UUID) object {
			return devResult("faro/result.tests.v3", "test_right", object{"test_right": object{"reason": "It stands."},
				"no_tests": nil, "found": list(leak)}, nil)
		})
		want(t, d.runState(run), "failed/invalid_output")
		if got := d.filed(); len(got) != 0 {
			t.Fatalf("an unfit test author result filed %+v", got)
		}
	})
}

// reviewWalk drives the task to its review: tests, an implement run recording commit, and a passed check.
func (d *devFlow) reviewWalk(commit string) {
	d.t.Helper()
	d.finish("write_tests", testsDone())
	d.finish("implement", implementDone(commit))
	d.finish("check", checkDone(d.t, "passed", commit))
}

// Every distinct non-blocking review finding is a found item, on changes and on approve alike: filed in the task's
// repo with the finding's path, line and message in its brief, once however often a review repeats it. A blocking
// finding is implement's input, never a backlog task; the review's own found items are filed beside them.
func TestNonBlockingReviewFindingsBecomeBacklogTasks(t *testing.T) {
	d := newDevFlow(t, shipped.AllWorkTypesReleased(t, "dev.repo", 8), "dev.repo")
	d.reviewWalk(commitOf("impl-1"))

	const (
		blockingMsg = "The reclaim loop drops the lease on a restart; a restarted daemon meets it."
		renameMsg   = "The helper name reclaimAll hides that it skips held leases; rename it reclaimReleased."
		commentMsg  = "The comment cites K-12, which production comments never cite; cite the scenario id."
	)
	rename := finding("store/reclaim.go", 40, "non_blocking", renameMsg)
	comment := finding("store/reclaim.go", 7, "non_blocking", commentMsg)
	reviewRun, changes := d.finish("review", reviewDone("changes",
		[]object{finding("store/reclaim.go", 88, "blocking", blockingMsg), rename, rename, comment},
		item(gapTitle, gapBrief, "M", "spec-gap", "second-brain")))
	want(t, d.runState(reviewRun), "succeeded/-")
	filed := d.filed()
	if len(filed) != 3 {
		t.Fatalf("filed %+v, want the two distinct non-blocking findings and the found item", filed)
	}
	var fromFindings []filedTask
	for _, f := range filed {
		if strings.Contains(f.brief, blockingMsg) {
			t.Fatalf("the blocking finding was filed as %+v", f)
		}
		if f.title != gapTitle {
			fromFindings = append(fromFindings, f)
		}
	}
	d.wantFiled(byTitle(t, filed, gapTitle), "M", "second-brain", labelsOf(d.seq, "spec-gap"), changes, gapBrief)
	for _, want := range []struct{ where, message string }{{"store/reclaim.go:40", renameMsg}, {"store/reclaim.go:7", commentMsg}} {
		var hit *filedTask
		for i := range fromFindings {
			if strings.Contains(fromFindings[i].brief, want.message) {
				hit = &fromFindings[i]
			}
		}
		if hit == nil {
			t.Fatalf("no filed task holds the finding %q among %+v", want.message, fromFindings)
		}
		if hit.title == "" || len([]rune(hit.title)) > 200 || strings.ContainsAny(hit.title, "\n\r\t") {
			t.Errorf("filed finding title %q, want one line of 1 to 200 characters", hit.title)
		}
		d.wantFiled(*hit, hit.tier, "hostres", nil, changes, want.where, want.message)
	}

	// The second round repeats one non-blocking finding and adds one; it approves.
	const nameMsg = "The test name says restart where it means reclaim; rename it after the behaviour."
	d.finish("implement", implementDone(commitOf("impl-2")))
	d.finish("check", checkDone(t, "passed", commitOf("impl-2")))
	approved, approve := d.finish("review", reviewDone("approve",
		[]object{rename, finding("store/reclaim_test.go", 3, "non_blocking", nameMsg)}))
	want(t, d.runState(approved), "succeeded/-")
	filed = d.filed()
	if len(filed) != 4 {
		t.Fatalf("filed %+v, want the repeated finding once and the new one", filed)
	}
	var added []filedTask
	for _, f := range filed {
		if strings.Contains(f.brief, nameMsg) {
			added = append(added, f)
		}
	}
	if len(added) != 1 {
		t.Fatalf("filed %+v, want one task holding the new finding", filed)
	}
	d.wantFiled(added[0], added[0].tier, "hostres", nil, approve, "store/reclaim_test.go:3", nameMsg)
	want(t, scalar[int](t, d.f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='deliver'", d.task), 1)
}

// dev.repo-lite v8's implement files its items under the parent's work type.
func TestDevRepoLiteImplementFilesItsFoundItems(t *testing.T) {
	d := newDevFlow(t, shipped.AllWorkTypes(t), "dev.repo-lite")
	run, end := d.finish("implement", func(run contract.UUID) object {
		return devResult("faro/result.dev.v2", "done", object{"found": list(item(leakTitle, leakBrief, "S", "defect", "hostres"))},
			outputOf(run, string(commitSHA()), commitOf("lite")))
	})
	want(t, d.runState(run), "succeeded/-")
	filed := d.filed()
	if len(filed) != 1 {
		t.Fatalf("filed %+v, want one task", filed)
	}
	want(t, filed[0].workType, "dev.repo-lite")
	d.wantFiled(filed[0], "S", "hostres", labelsOf(d.seq, "defect"), end, leakBrief)
}

// v4Files are dev.repo v4 as released, the result schemas it names (testdata) and research beside it.
func v4Files(t *testing.T) map[string][]byte {
	t.Helper()
	files := map[string][]byte{"research.json": shipped.WorkType(t, "research")}
	raw, err := os.ReadFile("testdata/dev.repo.v4.json")
	must(t, err)
	files["dev.repo.json"] = raw
	for _, name := range []string{"result.tests.v2.json", "result.implement.v1.json", "result.review.v1.json"} {
		raw, err := os.ReadFile("testdata/" + name)
		must(t, err)
		files["schemas/"+name] = raw
	}
	return files
}

// seedFrozenSchemas registers the testdata result schemas as a database that applied them holds them.
func seedFrozenSchemas(t *testing.T, f *fixture, files map[string][]byte) {
	t.Helper()
	for key, raw := range files {
		name, ok := strings.CutPrefix(key, "schemas/")
		if !ok {
			continue
		}
		s, err := resultschema.Parse(name, raw)
		must(t, err)
		write(t, f.db, `INSERT INTO result_schemas (id, sha256, schema_json, origin, added_seq) VALUES (?, ?, ?, 'fixture', 1)
			ON CONFLICT DO NOTHING`, s.ID(), s.SHA256(), string(s.JSON()))
		for _, k := range s.RoutingKeys() {
			write(t, f.db, "INSERT INTO result_routing_keys (schema_id, key) VALUES (?, ?) ON CONFLICT DO NOTHING", s.ID(), k)
		}
	}
}

// A task pinned to dev.repo v4, released before found items, runs as before: its results carry no found member, a
// review's non-blocking finding goes nowhere, and every stage routes as it did.
func TestTasksPinnedToDevRepoV4RouteAsBeforeAndFileNothing(t *testing.T) {
	files := v4Files(t)
	f := setupWithDeclarations(t, foundConfig(t), files)
	seedFrozenSchemas(t, f, files)
	d := &devFlow{t: t, f: f, now: instant(epoch)}
	d.e = f.brokerEngine(func() time.Time { return d.now }, brokertest.NewFake("held"))
	spec := intake(t, "v4-parent")
	spec["work_type"] = "dev.repo"
	d.task = contract.UUID(request(t, f.handler(d.e), "/v1/tasks", token, spec, 201, "")["task_id"].(string))
	want(t, scalar[int](t, f.peer, `SELECT w.version FROM tasks t JOIN work_types w ON w.sha256=t.work_type_sha256
		WHERE t.id=?`, d.task), 4)

	tests, _ := d.finish("write_tests", func(run contract.UUID) object {
		return devResult("faro/result.tests.v2", "done", object{"test_right": nil, "no_tests": nil},
			outputOf(run, string(commitSHA()), commitOf("tests")))
	})
	impl, _ := d.finish("implement", func(run contract.UUID) object {
		return devResult("faro/result.implement.v1", "done", object{"test_wrong": nil}, outputOf(run, commitOf("tests"), commitOf("impl")))
	})
	check, _ := d.finish("check", checkDone(t, "passed", commitOf("impl")))
	review, _ := d.finish("review", func(contract.UUID) object {
		body := object{"status": "approve", "summary": "Reviewed against every criterion.", "question": nil,
			"findings": []object{finding("store/reclaim.go", 40, "non_blocking", "Rename reclaimAll.")}}
		return object{"schema": "faro/result.review.v1", "routing_key": "approve", "body": body, "tree_sha": nil}
	})
	for _, run := range []contract.UUID{tests, impl, check, review} {
		want(t, d.runState(run), "succeeded/-")
	}
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM stage_runs WHERE task_id=? AND stage='deliver'", d.task), 1)
	if got := d.filed(); len(got) != 0 {
		t.Fatalf("a dev.repo v4 task filed %+v", got)
	}
	want(t, scalar[int](t, f.peer, "SELECT count(*) FROM events WHERE kind='task.submitted'"), 1)
}
