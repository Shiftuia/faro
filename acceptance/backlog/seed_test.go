package backlog_test

import (
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// row is one task written directly, the way the writer stores it: its intake
// event, its tasks row, its labels and archive mark, and for a blocked task
// a failed run behind an open gate.
type row struct {
	n        int
	state    string // backlog, queued, running, blocked, done or cancelled
	kind     string // the work type name; "" is research
	repo     string // the primary repo; "" is hostres, "-" none
	labels   []string
	title    string
	brief    string
	priority string // "" is p2
	created  string // "" is epoch
	closed   string // a terminal task's closed_at; "" is minute
	archived string // archived_at; "" is not archived
	gate     string // a blocked task's gate kind; "" is failure
}

// outcomes are the outcome codes the seeded terminal states end with.
var outcomes = map[string]string{"done": "delivered", "cancelled": "cancelled"}

func (f *fixture) seed(t *testing.T, db sqlWriter, r row) {
	t.Helper()
	r = defaults(r)
	s := spec(t, id(r.n), func(s object) {
		s["title"], s["brief_md"], s["priority_class"], s["work_type"] = r.title, r.brief, r.priority, r.kind
		s["repos"] = []any{object{"repo_id": r.repo, "kind": "primary"}}
		if r.repo == "-" {
			s["repos"] = []any{}
		}
		if len(r.labels) > 0 {
			s["labels"] = r.labels
		}
		if r.state == "backlog" {
			s["release"] = false
		}
	})
	raw := encoded(t, s)
	ref := f.types[contract.Key(r.kind)].Ref
	payload := object{"spec": s, "work_type": ref, "submit_sha256": digest(raw)}
	res := write(t, db, `INSERT INTO events(id,ts,kind,task_id,actor_kind,actor_id,idempotency_key,payload_json)
 VALUES(?,?,'task.submitted',?,'human','reviewer',?,?)`, id(r.n+1000), r.created, id(r.n), id(r.n), encoded(t, payload))
	seq, err := res.LastInsertId()
	must(t, err)
	var stage, closed, code, outcome, repo any
	switch r.state {
	case "running", "blocked":
		stage = "execute"
	case "done", "cancelled":
		stage, closed, code = "deliver", r.closed, outcomes[r.state]
		outcome = encoded(t, object{"code": code, "delivery_ref": nil, "gate_id": nil})
	}
	if r.repo != "-" {
		repo = r.repo
	}
	write(t, db, `INSERT INTO tasks(id,seq,source_kind,source_id,idempotency_key,submit_sha256,spec_json,title,
 work_type_sha256,priority_class,tier,role,primary_repo,state,current_stage,enqueued_at,enqueue_seq,created_at,updated_at,
 closed_at,outcome_code,outcome_json)
 VALUES(?,?,'human','reviewer',?,?,?,?,?,?,'S',NULL,?,?,?,?,?,?,?,?,?,?)`,
		id(r.n), seq, id(r.n), digest(raw), raw, r.title, ref.SHA256, r.priority, repo, r.state, stage,
		r.created, seq, r.created, r.created, closed, code, outcome)
	for _, label := range r.labels {
		write(t, db, "INSERT INTO task_labels(task_id,label) VALUES(?,?)", id(r.n), label)
	}
	if r.archived != "" {
		write(t, db, "UPDATE tasks SET archived_at=? WHERE id=?", r.archived, id(r.n))
	}
	if r.state == "blocked" {
		f.gated(t, db, r)
	}
}

func defaults(r row) row {
	if r.kind == "" {
		r.kind = "research"
	}
	if r.repo == "" {
		r.repo = "hostres"
	}
	if r.title == "" {
		r.title = "Task " + id(r.n)[24:]
	}
	if r.brief == "" {
		r.brief = "Read the notes and report."
	}
	if r.priority == "" {
		r.priority = "p2"
	}
	if r.created == "" {
		r.created = epoch
	}
	if r.closed == "" {
		r.closed = minute
	}
	if r.gate == "" {
		r.gate = "failure"
	}
	return r
}

// gated gives blocked task r a failed execute run, id(n+100), and the shipped
// gate of its kind, id(n+300), open on it.
func (f *fixture) gated(t *testing.T, db sqlWriter, r row) {
	t.Helper()
	run := contract.UUID(id(r.n + 100))
	created := contract.EventPayloadStageRunCreated{Stage: "execute", Kind: "execute", Attempt: 1}
	res := write(t, db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
 VALUES(?,?,'stage_run.created',?,?,'system','engine','event',?,?)`, id(r.n+2000), r.created, id(r.n), run, id(r.n+1000), encoded(t, created))
	seq, err := res.LastInsertId()
	must(t, err)
	g := example[contract.GateRecord](t, "gate."+r.gate)
	g.ID, g.TaskID = contract.UUID(id(r.n+300)), contract.UUID(id(r.n))
	g.StageRunID, g.Context.StageRunID = &run, &run
	failure := "transient"
	if g.Context.FailureClass != nil {
		failure = string(*g.Context.FailureClass)
	}
	signature := strings.Repeat("b", 64)
	if g.Context.FailureSignature != nil {
		signature = string(*g.Context.FailureSignature)
	}
	write(t, db, `INSERT INTO stage_runs(id,task_id,stage,kind,attempt,created_seq,state,created_at,ended_at,failure_class,
 failure_signature,role,resolved_cli,resolved_model,resolved_effort,route_source,account_id)
 VALUES(?,?,'execute','execute',1,?,'failed',?,?,?,?,'research','subscription','pinned-model','high','routing_table','primary-account')`,
		run, id(r.n), seq, r.created, r.created, failure, signature)
	actors := []string{"reviewer"}
	payload := object{"gate_id": g.ID, "kind": g.Kind, "options": g.Options, "context": g.Context, "allowed_actors": actors,
		"deadline": nil, "default_option": g.DefaultOption, "question": g.Question}
	write(t, db, `INSERT INTO events(id,ts,kind,task_id,stage_run_id,actor_kind,actor_id,causation_kind,causation_id,payload_json)
 VALUES(?,?,'gate.opened',?,?,'system','engine','event',?,?)`, id(r.n+400), r.created, id(r.n), run, id(r.n+1000), encoded(t, payload))
	write(t, db, `INSERT INTO gates(id,task_id,stage_run_id,kind,state,question,options_json,default_option,deadline,allowed_actors_json,
 context_json,opened_event_id,opened_at) VALUES(?,?,?,?,'open',?,?,?,NULL,?,?,?,?)`, g.ID, id(r.n), run, string(g.Kind), g.Question,
		encoded(t, g.Options), g.DefaultOption, encoded(t, actors), encoded(t, g.Context), id(r.n+400), r.created)
}

// seq is a task's stored seq.
func (f *fixture) seq(t *testing.T, n int) int {
	t.Helper()
	return scalar[int](t, f.peer, "SELECT seq FROM tasks WHERE id=?", id(n))
}
