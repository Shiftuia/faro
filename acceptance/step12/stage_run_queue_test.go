package step12_test

import (
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// TestStageRunRead pins AC-3: the stage run read is the same document the
// task detail carries for that run, with usage summed over its invocations
// and null while it has none, and a transcript pointer that is a path only.
func TestStageRunRead(t *testing.T) {
	f := setup(t)
	f.task(t, f.db, 10, "running", "execute", "p2", nil, f.decl.Ref)
	f.seedRun(t, runSeed{n: 100, task: 10, attempt: 1, stage: "execute", state: "failed", failure: "transient", runningS: 40, ended: epoch,
		invs: []invSeed{{cost: "0.1", reasoning: 3}, {cost: "0.2", reasoning: 4, partial: true}}})
	write(t, f.db, `UPDATE stage_runs SET transcript_path='/var/lib/faro/t.jsonl',transcript_sha256=?,transcript_bytes=10,
		transcript_offset_start=0,transcript_offset_end=10 WHERE id=?`, digest("t"), id(100))
	due := contract.Timestamp(minute)
	f.seedRun(t, runSeed{n: 101, task: 10, attempt: 2, stage: "execute", state: "waiting", retry: &due})
	h := f.reads(at(epoch))

	run := read(t, h, "/v1/stage-runs/"+id(100), schemaStageRun)
	want(t, run["state"], any("failed"))
	usage := run["usage"].(object)
	want(t, integer(t, usage["input_tokens"]), 20)
	want(t, integer(t, usage["output_tokens"]), 10)
	want(t, integer(t, usage["reasoning_tokens"]), 7)
	want(t, usage["partial"], any(true))
	wantCost(t, usage["cost_usd"], "0.3")
	want(t, len(list(t, run["invocations"])), 2)
	want(t, run["transcript"].(object)["path"], any("/var/lib/faro/t.jsonl"))
	for key := range run["transcript"].(object) {
		if key == "content" || key == "text" || key == "body" {
			t.Fatalf("transcript pointer serves %q", key)
		}
	}
	detail := read(t, h, "/v1/tasks/"+id(10), schemaTask)
	want(t, canon(t, []byte(encoded(t, run))), canon(t, []byte(encoded(t, find(t, detail["stage_runs"], "id", id(100))))))

	waiting := read(t, h, "/v1/stage-runs/"+id(101), schemaStageRun)
	want(t, waiting["usage"], nil)
	want(t, len(list(t, waiting["invocations"])), 0)
	want(t, waiting["retry_after"], any(minute))
	want(t, waiting["resumed_from"], nil)
}

// queueFixture holds three queued tasks behind a pause, a waiting retry and a
// running run with two invocations.
func queueFixture(t *testing.T) *fixture {
	f := setup(t)
	f.cfg.Routing.Accounts[0].MaxConcurrent = 3
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	f.task(t, f.db, 11, "queued", "", "p1", nil, f.decl.Ref)
	f.task(t, f.db, 12, "queued", "", "p3", nil, f.decl.Ref)
	operatorSwitch(t, f.db, 50, "pause", 1, epoch, nil)
	f.waiting(t, f.db, 13, "retry", "p2")
	f.task(t, f.db, 14, "running", "execute", "p2", nil, f.decl.Ref)
	f.seedRun(t, runSeed{n: 140, task: 14, attempt: 1, stage: "execute", state: "running", routed: true, started: epoch, runningS: 12,
		invs: []invSeed{{cost: "0.25"}, {cost: "0.5", reasoning: 2}}})
	return f
}

// TestQueueRead pins AC-4: queued tasks in scheduling order with a
// 1-based position and their typed waits, then every active run in creation
// order (a waiting retry included) with its waits and the usage so far.
func TestQueueRead(t *testing.T) {
	f := queueFixture(t)
	h := f.reads(at(epoch))
	q := read(t, h, "/v1/queue", schemaQueue)
	want(t, q["schema"], any("faro.api.v1.queue"))
	want(t, q["computed_at"], any(epoch))

	tasks := list(t, q["tasks"])
	want(t, len(tasks), 3)
	for i, n := range []int{11, 10, 12} {
		row := tasks[i].(object)
		want(t, row["task"].(object)["id"], any(id(n)))
		want(t, integer(t, row["position"]), i+1)
		waits := list(t, row["waits"])
		want(t, len(waits), 1)
		w := waits[0].(object)
		want(t, w["kind"], any("paused"))
		want(t, w["switch_id"], any(id(50)))
		want(t, w["broker"], nil)
	}

	runs := list(t, q["stage_runs"])
	want(t, len(runs), 2)
	retry, running := runs[0].(object), runs[1].(object)
	want(t, retry["stage_run_id"], any(id(213)))
	want(t, retry["state"], any("waiting"))
	want(t, retry["usage_so_far"], nil)
	want(t, retry["route"], nil)
	var kinds []string
	for _, w := range list(t, retry["waits"]) {
		kinds = append(kinds, w.(object)["kind"].(string))
		if w.(object)["kind"] == "retry_backoff" {
			want(t, w.(object)["until"], any(minute))
		}
	}
	// Task 25576: pause 1 is the drain, which holds a running task's waiting run too, paused first.
	want(t, encoded(t, kinds), encoded(t, []string{"paused", "retry_backoff"}))

	want(t, running["stage_run_id"], any(id(140)))
	want(t, running["task_id"], any(id(14)))
	want(t, running["state"], any("running"))
	want(t, integer(t, running["running_s"]), 12)
	want(t, len(list(t, running["waits"])), 0)
	want(t, running["route"].(object)["account_id"], any("primary-account"))
	usage := running["usage_so_far"].(object)
	wantCost(t, usage["cost_usd"], "0.75")
	want(t, integer(t, usage["reasoning_tokens"]), 2)
	want(t, integer(t, usage["input_tokens"]), 20)
}

// TestQueueAgreesWithTaskDetail pins AC-4: both reads run the one evaluator
// on a snapshot, so a run's waits are equal in the queue and in its task.
func TestQueueAgreesWithTaskDetail(t *testing.T) {
	f := queueFixture(t)
	h := f.reads(at(epoch))
	q := read(t, h, "/v1/queue", schemaQueue)
	for _, row := range list(t, q["tasks"]) {
		task := row.(object)["task"].(object)["id"].(string)
		d := read(t, h, "/v1/tasks/"+task, schemaTask)
		want(t, encoded(t, d["waits"]), encoded(t, row.(object)["waits"]))
	}
	for _, row := range list(t, q["stage_runs"]) {
		task := row.(object)["task_id"].(string)
		d := read(t, h, "/v1/tasks/"+task, schemaTask)
		want(t, encoded(t, d["waits"]), encoded(t, row.(object)["waits"]))
	}
}

// TestQueueContentionWaits pins AC-4: agent slots, the resolved
// account and the vault lease report the runs that actually hold them.
func TestQueueContentionWaits(t *testing.T) {
	f := setup(t)
	f.cfg.Limits.AgentSlots = 3
	f.cfg.Routing.Accounts[0].MaxConcurrent = 2
	spare := f.cfg.Routing.Accounts[0]
	spare.ID, spare.TokenFile = "spare", "/accounts/spare.token"
	f.cfg.Routing.Accounts = append(f.cfg.Routing.Accounts, spare)
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	f.waiting(t, f.db, 11, "retry", "p2")
	for _, n := range []int{12, 13, 16} {
		f.task(t, f.db, n, "running", "execute", "p2", nil, f.decl.Ref)
		f.seedRun(t, runSeed{n: 100 + n, task: n, attempt: 1, stage: "execute", state: "running", routed: true, started: epoch})
	}
	write(t, f.db, "UPDATE stage_runs SET account_id=? WHERE id=?", spare.ID, id(116))
	f.waiting(t, f.db, 14, "vault", "p2")
	f.waiting(t, f.db, 15, "vault", "p2")
	admit := contract.EventPayloadStageRunAdmitted{
		RepoLease: &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: "second-brain"},
	}
	event := write(t, f.db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,payload_json)
		VALUES(?,?,'stage_run.admitted',?,?,'system','engine',?)`, id(3000), epoch, id(14), id(214), encoded(t, admit))
	seq, err := event.LastInsertId()
	must(t, err)
	write(t, f.db, `UPDATE stage_runs SET state='starting', repo_lease_repo_id='second-brain',
		repo_lease_fencing_token=? WHERE id=?`, seq, id(214))

	h := f.reads(at(minute))
	q := read(t, h, "/v1/queue", schemaQueue)
	agentHolders := []string{id(112), id(113), id(116)}
	accountHolders := []string{id(112), id(113)}
	queued := list(t, q["tasks"])
	want(t, len(queued), 1)
	taskRow := queued[0].(object)
	want(t, taskRow["task"].(object)["id"], any(id(10)))
	for _, c := range []struct {
		task int
		row  object
		want map[string][]string
	}{
		{10, taskRow, map[string][]string{"agent_slots": agentHolders}},
		{11, find(t, q["stage_runs"], "stage_run_id", id(211)), map[string][]string{"agent_slots": agentHolders, "account_busy": accountHolders}},
		{15, find(t, q["stage_runs"], "stage_run_id", id(215)), map[string][]string{"repo_lease": {id(214)}}},
	} {
		detail := read(t, h, "/v1/tasks/"+id(c.task), schemaTask)
		for _, doc := range []object{c.row, detail} {
			waitHolders(t, doc, c.want)
		}
	}
}

func waitHolders(t *testing.T, doc object, expected map[string][]string) {
	t.Helper()
	got := make(map[string][]string)
	for _, wait := range waitsOf(t, doc, "waits") {
		kind := wait["kind"].(string)
		if _, exists := got[kind]; exists {
			t.Fatalf("duplicate wait %q", kind)
		}
		holders := []string{}
		for _, holder := range list(t, wait["holders"]) {
			holders = append(holders, holder.(string))
		}
		slices.Sort(holders)
		got[kind] = holders
	}
	want(t, encoded(t, got), encoded(t, expected))
}

// TestQueueAgedFIFO pins AC-4: as the older p3 task ages to
// p2, its writer seq breaks the tie and the younger task waits for priority.
func TestQueueAgedFIFO(t *testing.T) {
	f := setup(t)
	f.cfg.Limits.AgentSlots, f.cfg.Limits.AgingS = 1, 120
	f.task(t, f.db, 20, "queued", "", "p3", nil, f.decl.Ref)
	f.task(t, f.db, 10, "queued", "", "p2", nil, f.decl.Ref)
	for _, c := range []struct {
		when         time.Duration
		first, later int
	}{
		{120*time.Second - time.Nanosecond, 10, 20},
		{120 * time.Second, 20, 10},
	} {
		t.Run(c.when.String(), func(t *testing.T) {
			h := f.reads(at(plus(c.when)))
			q := read(t, h, "/v1/queue", schemaQueue)
			rows := list(t, q["tasks"])
			want(t, len(rows), 2)
			for i, n := range []int{c.first, c.later} {
				row := rows[i].(object)
				want(t, row["task"].(object)["id"], any(id(n)))
				want(t, integer(t, row["position"]), i+1)
				detail := read(t, h, "/v1/tasks/"+id(n), schemaTask)
				for _, doc := range []object{row, detail} {
					waits := waitsOf(t, doc, "waits")
					want(t, len(waits), i)
					if i == 1 {
						want(t, waits[0]["kind"], any("priority"))
						want(t, integer(t, waits[0]["position"]), 2)
						want(t, encoded(t, waits[0]["holders"]), "[]")
					}
				}
			}
		})
	}
}

// TestQueueEmpty pins AC-4: an idle database serves empty lists, never null.
func TestQueueEmpty(t *testing.T) {
	q := read(t, setup(t).reads(at(epoch)), "/v1/queue", schemaQueue)
	want(t, encoded(t, q["tasks"]), "[]")
	want(t, encoded(t, q["stage_runs"]), "[]")
}
