package h2_test

import (
	"database/sql"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/task"
	"github.com/Shiftuia/faro/worktype"
)

func ptr[T any](v T) *T { return &v }

type testIDs int

func (ids *testIDs) Next() contract.UUID {
	*ids = *ids + 1
	return contract.UUID(uuid(int(*ids)))
}

type taskFixture struct {
	t       *testing.T
	env     task.Env
	state   task.State
	seq     int
	ids     testIDs
	command contract.UUID
}

func newTaskFixture(t *testing.T) *taskFixture {
	t.Helper()
	decls, err := worktype.Load(map[string][]byte{"research.json": repoFile(t, "config/work-types/research.json")})
	if err != nil || len(decls) != 1 {
		t.Fatalf("load research declaration: %v", err)
	}
	cfg := readJSON[contract.Config](t, instance(t, "config.example"))
	f := &taskFixture{
		t: t, ids: 1000, seq: 100,
		env: task.Env{Graph: decls[0].Graph, Config: cfg, AgentSkillsCommit: contract.GitSHA(strings.Repeat("a", 40))},
	}
	example := readJSON[struct {
		Payload contract.EventPayloadTaskSubmitted
	}](t, instance(t, "event.task-submitted"))
	example.Payload.WorkType = decls[0].Ref
	f.apply(contract.EventKindTaskSubmitted, nil, example.Payload)
	return f
}

func (f *taskFixture) apply(kind contract.EventKind, run *contract.UUID, payload any) task.Output {
	f.t.Helper()
	return f.mustApply(f.input(kind, run, payload))
}

func (f *taskFixture) input(kind contract.EventKind, run *contract.UUID, payload any) task.Input {
	f.seq++
	ts := time.Date(2026, 11, 26, 10, 0, f.seq-101, 0, time.UTC).Format(time.RFC3339)
	event := contract.EventRecord{Schema: "faro.event.v1", ID: contract.UUID(uuid(f.seq)), Seq: contract.Seq(f.seq),
		Ts: contract.Timestamp(ts), Kind: kind, TaskID: ptr(contract.UUID(uuid(2))), StageRunID: run,
		Actor: contract.Actor{Kind: contract.ActorKindSystem, ID: "acceptance"}}
	if p, ok := payload.(contract.EventPayloadTaskSubmitted); ok {
		event.Actor = contract.Actor{Kind: contract.ActorKindRandy, ID: "randy"}
		event.IdempotencyKey = &p.Spec.IdempotencyKey
	}
	if kind == contract.EventKindStageRunStarted || kind == contract.EventKindStageRunEnded {
		event.CausationID = &f.command
		event.CausationKind = ptr(contract.EventRecordCausationKindCommand)
		event.CausationAttempt = ptr(1)
	}
	return task.Input{Event: event, Payload: payload}
}

func (f *taskFixture) mustApply(in task.Input) task.Output {
	f.t.Helper()
	out, err := task.Apply(f.state, in, f.env, &f.ids)
	if err != nil {
		f.t.Fatalf("Apply %s: %v", in.Event.Kind, err)
	}
	for _, derived := range out.Derived {
		if rejection, ok := derived.Payload.(contract.EventPayloadEventRejected); ok {
			f.t.Fatalf("Apply %s rejected: %+v", in.Event.Kind, rejection)
		}
	}
	f.state = out.State
	return out
}

func (f *taskFixture) admissionInput() task.Input {
	run := f.state.Runs[len(f.state.Runs)-1].Record
	payload := contract.EventPayloadStageRunAdmitted{}
	if run.Kind == contract.StageKindExecute {
		payload.Route = &contract.Route{CLI: contract.CLIClaude, Model: "claude-opus-5-5", Effort: contract.EffortHigh,
			AccountID: "claude-max", Source: contract.RouteSourceRoutingTable}
	} else {
		payload.RepoLease = &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: "second-brain"}
	}
	return f.input(contract.EventKindStageRunAdmitted, &run.ID, payload)
}

func (f *taskFixture) admit() contract.Job {
	f.t.Helper()
	out := f.mustApply(f.admissionInput())
	for _, command := range out.Commands {
		if p, ok := command.Payload.(contract.CommandPayloadStartJob); ok {
			f.command = command.Record.ID
			return p.Job
		}
	}
	f.t.Fatal("admission produced no start_job")
	return contract.Job{}
}

func (f *taskFixture) claim() task.Output {
	f.t.Helper()
	return f.apply(contract.EventKindTaskClaimed, nil, contract.EventPayloadTaskClaimed{Stage: "execute"})
}

func (f *taskFixture) start() (contract.Job, contract.EventPayloadStageRunStarted) {
	f.t.Helper()
	job := f.admit()
	example := readJSON[struct {
		Payload contract.EventPayloadStageRunStarted
	}](f.t, instance(f.t, "event.stage-run-started"))
	p := example.Payload
	hex := strings.ReplaceAll(string(job.StageRunID), "-", "")
	p.Unit = "faro-R" + hex + ".service"
	p.RunDir = contract.RelPath("runs/" + hex)
	p.WorkspacePath = ptr(contract.AbsPath("/tmp/faro-ws/" + hex))
	p.HostresLease.RequestID = string(f.command)
	f.apply(contract.EventKindStageRunStarted, &job.StageRunID, p)
	return job, p
}

func (f *taskFixture) ended(run contract.UUID, payload contract.EventPayloadStageRunEnded) task.Output {
	f.t.Helper()
	return f.apply(contract.EventKindStageRunEnded, &run, payload)
}

func endResult(t *testing.T, file string) contract.EventPayloadStageRunEnded {
	t.Helper()
	return readJSON[struct {
		Payload contract.EventPayloadStageRunEnded
	}](t, instance(t, file)).Payload
}

func checkCoreTimestamps(t *testing.T) {
	t.Run("created, started and ended", func(t *testing.T) {
		f := newTaskFixture(t)
		db := database(t)
		taskRow(t, db)
		rec := f.state.Task.Record
		execSQL(t, db, "UPDATE tasks SET enqueued_at = ?, created_at = ?, updated_at = ?", rec.CreatedAt, rec.CreatedAt, rec.UpdatedAt)
		equal(t, "submitted task created_at", string(rec.CreatedAt), at)

		claim := f.claim()
		for i, event := range claim.Derived {
			eventRow(t, db, 200+i, string(event.Event.Kind), string(event.Event.Ts), string(jsonBytes(t, event.Payload)))
			equal(t, string(event.Event.Kind)+" ts", string(event.Event.Ts), "2026-11-26T10:00:01.000000000Z")
		}
		f.start()
		run := f.state.Runs[0].Record.ID
		report := endResult(t, "event.stage-run-ended-succeeded")
		report.Invocations[0].StartedAt = "2026-11-26T10:00:03.5Z"
		report.Invocations[0].EndedAt = ptr(contract.Timestamp("2026-11-26T10:00:04Z"))
		ended := f.ended(run, report)
		projection := ended.State.Runs[0].Record
		equal(t, "run created_at", string(projection.CreatedAt), "2026-11-26T10:00:01.000000000Z")
		checkTime := func(name string, got *contract.Timestamp, want string) {
			t.Helper()
			if got == nil {
				t.Errorf("%s is missing", name)
				return
			}
			equal(t, name, string(*got), want)
		}
		checkTime("run started_at", projection.StartedAt, "2026-11-26T10:00:03.000000000Z")
		checkTime("run ended_at", projection.EndedAt, "2026-11-26T10:00:04.000000000Z")
		execSQL(t, db, `INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, created_at, started_at, ended_at,
			result_schema, result_json, routing_key) VALUES (?, ?, ?, ?, ?, ?, 2, ?, ?, ?, ?, ?, ?)`,
			projection.ID, projection.TaskID, projection.Stage, projection.Kind, projection.Attempt, projection.State,
			projection.CreatedAt, projection.StartedAt, projection.EndedAt, projection.ResultSchema, string(jsonBytes(t, projection.Result)), projection.RoutingKey)
		equal(t, "invocation count", len(projection.Invocations), 1)
		for _, invocation := range projection.Invocations {
			equal(t, "invocation started_at", string(invocation.StartedAt), "2026-11-26T10:00:03.500000000Z")
			checkTime("invocation ended_at", invocation.EndedAt, "2026-11-26T10:00:04.000000000Z")
			execSQL(t, db, insertInvocation, projection.ID, invocation.N, invocation.StartedAt, nil, hash, hash, uuid(1))
			execSQL(t, db, "UPDATE invocations SET ended_at = ? WHERE stage_run_id = ? AND n = ?", invocation.EndedAt, projection.ID, invocation.N)
		}
	})
	for _, class := range []contract.FailureClass{contract.FailureClassLimit, contract.FailureClassTransient, contract.FailureClassProtocolError} {
		t.Run("failure "+string(class), func(t *testing.T) {
			f := newTaskFixture(t)
			f.claim()
			f.start()
			p := endResult(t, "event.stage-run-ended-failed-limit")
			p.Invocations = []contract.Invocation{}
			p.Transcript = nil
			p.Failure.Class, p.Failure.ResetsAt = class, nil
			if class == contract.FailureClassLimit {
				p.Failure.ResetsAt = ptr(contract.Timestamp("2026-11-26T11:00:00Z"))
			}
			out := f.ended(f.state.Runs[0].Record.ID, p)
			db := database(t)
			taskID := taskRow(t, db)
			for i, event := range out.Derived {
				eventRow(t, db, 200+i, string(event.Event.Kind), string(event.Event.Ts), string(jsonBytes(t, event.Payload)))
				switch derived := event.Payload.(type) {
				case contract.EventPayloadStageRunCreated:
					if derived.RetryAfter == nil {
						t.Fatal("retry has no retry_after")
					}
					equal(t, "event retry_after matches projection", derived.RetryAfter, out.State.Runs[1].Record.RetryAfter)
				case contract.EventPayloadGateOpened:
					if derived.Deadline == nil {
						t.Fatal("gate has no deadline")
					}
					equal(t, "event deadline matches projection", derived.Deadline, out.State.Gates[0].Deadline)
				}
			}
			if class == contract.FailureClassProtocolError {
				if len(out.State.Gates) != 1 || out.State.Gates[0].Deadline == nil {
					t.Fatalf("expected a failure gate with a deadline, got %v", out.State.Gates)
				}
				gateRow(t, db, taskID)
				gate := out.State.Gates[0]
				execSQL(t, db, "UPDATE gates SET opened_at = ?, deadline = ?, question = ?", gate.OpenedAt, gate.Deadline, gate.Question)
				equal(t, "deadline", string(*gate.Deadline), "2026-11-27T10:00:04.000000000Z")
				return
			}
			if len(out.State.Runs) != 2 || out.State.Runs[1].Record.RetryAfter == nil {
				t.Fatal("expected a retry run with a backoff")
			}
			run := runRow(t, db, 3, taskID, "waiting", nil)
			retry := out.State.Runs[1].Record
			execSQL(t, db, "UPDATE stage_runs SET created_at = ?, retry_after = ? WHERE id = ?", retry.CreatedAt, retry.RetryAfter, run)
			var want string
			if class == contract.FailureClassLimit {
				want = "2026-11-26T11:00:00.000000000Z"
			} else {
				now := time.Date(2026, 11, 26, 10, 0, 4, 0, time.UTC)
				want = canonical(t, now.Add(time.Duration(f.env.Config.Retry.TransientBackoffS[0])*time.Second).Format(time.RFC3339))
			}
			equal(t, "retry_after", string(*retry.RetryAfter), want)
		})
	}
}

func TestH2_AC_3_ResourceProfilesAndCompleteJob(t *testing.T) {
	t.Run("contract and generated profiles", func(t *testing.T) {
		profiles, _ := field(schema(t, "work-type"), "x-faro-resource-profiles").(map[string]any)
		for _, profile := range []struct {
			name string
			mem  float64
		}{{"agent", 3072}, {"light", 512}} {
			equal(t, profile.name+" class", field(profiles, profile.name, "class"), "work")
			equal(t, profile.name+" CPU", field(profiles, profile.name, "cpu_tokens"), float64(1))
			equal(t, profile.name+" memory", field(profiles, profile.name, "mem_mib"), profile.mem)
			equal(t, profile.name+" GPU", field(profiles, profile.name, "gpu"), "none")
		}
		rel := "contract/resource_profiles_gen.go"
		src, err := os.ReadFile(filepath.Join("../..", rel))
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(src), "Code generated") {
			t.Errorf("%s is missing its generated marker", rel)
		}
		file, err := parser.ParseFile(token.NewFileSet(), rel, src, parser.ImportsOnly)
		if err != nil {
			t.Fatal(err)
		}
		for _, imp := range file.Imports {
			if !strings.Contains(strings.SplitN(strings.Trim(imp.Path.Value, `"`), "/", 2)[0], ".") {
				t.Errorf("resource profiles imported %s, want zero standard-library imports", imp.Path.Value)
			}
		}
	})
	t.Run("temp root ownership", func(t *testing.T) {
		desc, _ := field(schema(t, "job"), "properties", "paths", "properties", "temp_root", "description").(string)
		if !strings.Contains(desc, "config.server.temp_root") {
			t.Errorf("job schema must specify config.server.temp_root: %q", desc)
		}
	})
	t.Run("strict jobs from admission", func(t *testing.T) {
		f := newTaskFixture(t)
		f.env.Config.Server.TempRoot = "/tmp/faro-acceptance-root"
		f.claim()
		check := func(t *testing.T, job contract.Job, kind, specType string, mem int) {
			t.Helper()
			payload := jsonBytes(t, job)
			if _, err := decode.DecodeWithLimit("faro/job.v1", payload, 0); err != nil {
				t.Errorf("invalid %s job: %v\n%s", kind, err, payload)
			}
			wire := readJSON[map[string]any](t, payload)
			equal(t, "job kind", string(job.Kind), kind)
			equal(t, "job spec type", string(job.Spec.Type), specType)
			equal(t, "job temp root", job.Paths.TempRoot, f.env.Config.Server.TempRoot)
			equal(t, "lease request id", field(wire, "lease_request", "request_id"), string(f.command))
			equal(t, "lease class", field(wire, "lease_request", "class"), "work")
			equal(t, "lease CPU", field(wire, "lease_request", "cpu_tokens"), float64(1))
			equal(t, "lease memory", field(wire, "lease_request", "mem_mib"), float64(mem))
			equal(t, "lease GPU", field(wire, "lease_request", "gpu"), "none")
			if len(job.Repos) == 0 || job.Paths.RunDir == "" || job.Paths.Workspace == "" {
				t.Errorf("%s job has empty repo or path fields", kind)
			}
		}
		agent, _ := f.start()
		check(t, agent, "execute", "agent", 3072)
		f.ended(f.state.Runs[0].Record.ID, endResult(t, "event.stage-run-ended-succeeded"))
		check(t, f.admit(), "deliver", "deliver", 512)
	})
	t.Run("missing agent role", func(t *testing.T) {
		f := newTaskFixture(t)
		f.claim()
		role := f.state.Runs[0].Record.Role
		if role == nil {
			t.Fatal("execute run has no role")
		}
		if _, ok := f.env.Config.Roles[string(*role)]; !ok {
			t.Fatalf("fixture does not configure execute role %q", *role)
		}
		delete(f.env.Config.Roles, string(*role))

		out, err := task.Apply(f.state, f.admissionInput(), f.env, &f.ids)
		if err == nil || len(out.Commands) != 0 {
			t.Errorf("admission with unconfigured role %q returned %d commands and error %v, want an error and no commands",
				*role, len(out.Commands), err)
		}
	})
}

func TestH2_AC_8_LeaseProjectionBeforeStartedAndTerminalPreservation(t *testing.T) {
	f := newTaskFixture(t)
	f.claim()
	f.admit()
	active := f.state.Runs[0].Record
	view := readJSON[contract.HostresLease](t, instance(t, "hostres.lease.session-expired"))
	view.LeaseID, view.SessionID = contract.UUID(uuid(50)), contract.UUID(uuid(51))
	view.State, view.Usage, view.EndReason = contract.HostresLeaseStateQueued, nil, nil
	view.Confirmed, view.WaitedMs = false, nil
	view.WaitMsByReason = contract.HostresWaitMsByReason{}
	gen := 4
	out := f.apply(contract.EventKindStageRunLeaseObserved, &active.ID, contract.EventPayloadStageRunLeaseObserved{HistoryGen: gen, Lease: view})
	accepted := out.State.Runs[0]
	if accepted.Record.StartedAt != nil || accepted.Record.Lease == nil || accepted.Record.Lease.LeaseID != view.LeaseID {
		t.Fatalf("expected a pre-start lease view from Apply, got %+v", accepted)
	}

	t.Run("pre-start update", func(t *testing.T) {
		db := database(t)
		taskID := taskRow(t, db)
		execSQL(t, db, `INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, created_at)
			VALUES (?, ?, 'execute', 'execute', 1, 'starting', 1, ?)`, active.ID, taskID, at)
		execSQL(t, db, "UPDATE stage_runs SET hostres_session_id = ?, hostres_request_id = ? WHERE id = ?", view.SessionID, f.command, active.ID)
		row := oneRow(t, readRows(t, db, "SELECT hostres_session_id, hostres_request_id, hostres_lease_id FROM stage_runs"))
		equal(t, "submit intent", row, map[string]any{"hostres_session_id": string(view.SessionID), "hostres_request_id": string(f.command), "hostres_lease_id": nil})

		q, mode := namedLeaseUpdate(t)
		equal(t, "lease update sqlc mode", mode, ":execrows")
		lease := accepted.Record.Lease
		payload := string(jsonBytes(t, lease))
		count := execSQL(t, db, q, sql.Named("id", active.ID),
			sql.Named("lease_id", lease.LeaseID), sql.Named("session_id", lease.SessionID),
			sql.Named("hostres_lease_id", lease.LeaseID), sql.Named("hostres_session_id", lease.SessionID),
			sql.Named("lease_json", payload), sql.Named("gen", accepted.LeaseGen), sql.Named("rev", lease.Rev),
			sql.Named("lease_gen", accepted.LeaseGen), sql.Named("lease_rev", lease.Rev), sql.Named("stage_run_id", active.ID))
		equal(t, "pre-start lease update rows", count, int64(1))
		row = oneRow(t, readRows(t, db, `SELECT hostres_lease_id, hostres_lease_seq, hostres_session_id, hostres_request_id,
			lease_json, lease_gen, lease_rev FROM stage_runs`))
		equal(t, "stored lease and unchanged intent", row, map[string]any{
			"hostres_lease_id": string(lease.LeaseID), "hostres_lease_seq": nil,
			"hostres_session_id": string(lease.SessionID), "hostres_request_id": string(f.command),
			"lease_json": payload, "lease_gen": int64(gen), "lease_rev": int64(lease.Rev),
		})
	})
	t.Run("R-9c terminal view", func(t *testing.T) {
		f := newTaskFixture(t)
		f.claim()
		_, start := f.start()
		run := f.state.Runs[0].Record.ID
		f.ended(run, endResult(t, "event.stage-run-ended-succeeded"))
		terminal := readJSON[contract.HostresLease](t, instance(t, "hostres.lease.session-expired"))
		terminal.LeaseID, terminal.SessionID = start.HostresLease.LeaseID, start.HostresLease.SessionID
		recorded := f.apply(contract.EventKindStageRunLeaseObserved, &run, contract.EventPayloadStageRunLeaseObserved{HistoryGen: 4, Lease: terminal})
		late := terminal
		late.Rev++
		late.State = contract.HostresLeaseStateReleased
		late.EndReason = ptr(contract.HostresEndReasonClientRelease)
		out := f.apply(contract.EventKindStageRunLeaseObserved, &run, contract.EventPayloadStageRunLeaseObserved{HistoryGen: 5, Lease: late})
		equal(t, "R-9c aggregate view and generation", out.State.Runs[0], recorded.State.Runs[0])

		db := database(t)
		taskID := taskRow(t, db)
		row := string(run)
		rec := recorded.State.Runs[0].Record
		execSQL(t, db, `INSERT INTO stage_runs (id, task_id, stage, kind, attempt, state, created_seq, created_at, ended_at,
			result_schema, result_json, routing_key)
			VALUES (?, ?, 'execute', 'execute', 1, 'succeeded', 1, ?, ?, ?, ?, ?)`,
			row, taskID, at, nextNS, rec.ResultSchema, string(jsonBytes(t, rec.Result)), rec.RoutingKey)
		oldJSON := string(jsonBytes(t, recorded.State.Runs[0].Record.Lease))
		execSQL(t, db, `UPDATE stage_runs SET hostres_lease_id = ?, hostres_lease_seq = 1, hostres_session_id = ?,
			lease_json = ?, lease_gen = ?, lease_rev = ? WHERE id = ?`, terminal.LeaseID, terminal.SessionID, oldJSON, 4, terminal.Rev, row)
		aggregate := out.State.Runs[0]
		q, _ := namedLeaseUpdate(t)
		execSQL(t, db, q, sql.Named("id", row), sql.Named("lease_id", aggregate.Record.Lease.LeaseID),
			sql.Named("session_id", aggregate.Record.Lease.SessionID), sql.Named("lease_json", string(jsonBytes(t, aggregate.Record.Lease))),
			sql.Named("gen", aggregate.LeaseGen), sql.Named("rev", aggregate.Record.Lease.Rev),
			sql.Named("hostres_lease_id", aggregate.Record.Lease.LeaseID), sql.Named("hostres_session_id", aggregate.Record.Lease.SessionID),
			sql.Named("lease_gen", aggregate.LeaseGen), sql.Named("lease_rev", aggregate.Record.Lease.Rev), sql.Named("stage_run_id", row))
		stored := oneRow(t, readRows(t, db, "SELECT lease_json, lease_gen, lease_rev FROM stage_runs WHERE id = ?", row))
		equal(t, "persisted R-9c view", stored, map[string]any{"lease_json": oldJSON, "lease_gen": int64(4), "lease_rev": int64(terminal.Rev)})
	})
}

func namedLeaseUpdate(t *testing.T) (string, string) {
	t.Helper()
	if !hasNamedSQL(t, "queue", "UpdateStageRunLease") {
		t.Error("missing aggregate-driven UpdateStageRunLease; running the pre-start reproduction against SettleLease")
		return namedSQL(t, "queue", "SettleLease")
	}
	return namedSQL(t, "queue", "UpdateStageRunLease")
}
