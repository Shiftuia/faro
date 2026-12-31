package step6_test

// Task 46658, AC-2: one conformance rule for every event the daemon emits. The writer appends every event, input or
// derived, through one path; that path appends only an event the published contract accepts, decoded by the same
// registry the CLI reads with (faro/event.v1, contract/decode): an event the contract refuses fails its transaction
// with an error naming its kind, and nothing of it is written. So a new kind or payload field without its schema fails
// the first test that emits it, and no per-kind check is kept beside the rule.
//
// TestEveryEventKindTheWriterAppendsReadsThroughTheCLIsContract drives every kind of the code's event registry
// (contract.KnownEventKindValues, no list kept here) through the writer's real inputs, then reads the whole log back
// with `faro events` and decodes each item against faro/event.v1: the kinds the writer appended are exactly the
// registry's, and the admissions cover each payload variant (an agent run's route, a repo lease, a check placed on a
// node, a check placed on the host).

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/cli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/core/quota"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worktype"
)

type conformUsageProber struct{}

func (conformUsageProber) Usage(context.Context, contract.Account) ([]contract.LimitWindow, error) {
	pool := "gemini"
	status := contract.LimitWindowStatusAllowed
	pct := contract.Decimal("10")
	return []contract.LimitWindow{{Pool: &pool, Window: "weekly", Status: &status, UsedPct: &pct}}, nil
}

// served carries the CLI's requests to a handler in this process.
type served struct{ h http.Handler }

func (s served) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	s.h.ServeHTTP(w, r)
	return w.Result(), nil
}

// bodies are the declarations of files as a reload takes them.
func bodies(t *testing.T, files map[string][]byte) []engine.WorkTypeBody {
	t.Helper()
	files = shipped.WithSchemas(t, files)
	decls, err := worktype.Load(files)
	must(t, err)
	out := make([]engine.WorkTypeBody, 0, len(decls))
	for _, d := range decls {
		raw, ok := files[string(d.Ref.Name)+".json"]
		if !ok {
			t.Fatalf("no file holds declaration %s", d.Ref.Name)
		}
		out = append(out, engine.WorkTypeBody{Ref: d.Ref, JSON: raw, Schemas: d.Schemas})
	}
	return out
}

// loggedEvents reads every event after since with `faro events`, a page of 500 at a time from the cursor each page
// names, requiring each call to answer in full (exit 0, nothing on stderr). It returns the items as sent.
func loggedEvents(t *testing.T, f *fixture, since int64) []json.RawMessage {
	t.Helper()
	env := cli.Env{Base: "http://faro.invalid:8740", Token: token, Transport: served{api.NewReadHandler(f.peer, f.cfg)}}
	var items []json.RawMessage
	cursor := strconv.FormatInt(since, 10)
	for range 100 {
		var out, errOut strings.Builder
		env.Stdout, env.Stderr = &out, &errOut
		if status := cli.Run(t.Context(), []string{"events", "--since", cursor, "--limit", "500"}, env); status != 0 || errOut.Len() > 0 {
			t.Fatalf("faro events --since %s: exit %d, stderr %q", cursor, status, errOut.String())
		}
		var page struct {
			Items   []json.RawMessage `json:"items"`
			LastSeq *json.Number      `json:"last_seq"`
		}
		must(t, json.Unmarshal([]byte(out.String()), &page))
		if len(page.Items) == 0 {
			return items
		}
		items = append(items, page.Items...)
		cursor = page.LastSeq.String()
	}
	t.Fatal("paging the log does not end")
	return nil
}

// emitEveryKind drives one rig through an input of every kind the writer appends, on its fake clock.
func emitEveryKind(t *testing.T, r *hostRig) {
	ctx := t.Context()
	h := r.f.handler(r.e)
	post := func(path string, body object, status int) object { return request(t, h, path, token, body, status, "") }
	task := func(spec object) contract.UUID {
		return contract.UUID(post("/v1/tasks", spec, 201)["task_id"].(string))
	}

	// config.applied, with the chat digest's slot already passed on the rig's day.
	next := r.f.cfg
	chat := *next.Notify.Discord
	chat.DigestAt, chat.Timezone = "00:00", "UTC"
	next.Notify.Discord = &chat
	_, err := r.e.Reload(ctx, next, pricing.Catalog{}, mcp.Registry{}, commitSHA(), bodies(t, shipped.AllWorkTypes(t)))
	must(t, err)

	// Agent admissions with a route and a repo lease; a check placed on the node, then one on the host: the first
	// check holds the node.
	must(t, r.e.ProbeNodes(ctx))
	onNode, onHost := r.submit("conform-node"), r.submit("conform-host")
	c1 := r.toCheck(onNode, commitOf("conform-node"))
	c2 := r.toCheck(onHost, commitOf("conform-host"))
	// Drive onNode into a running merged_check so the repo's landing runner is busy while onHost and a third task
	// queue behind it; once onNode lands, onHost and the third task form a batch, emitting stage_run.batched.
	r.passed(onNode, c1, commitOf("conform-node"))
	rev1 := r.start(onNode, "review")
	r.end(onNode, rev1, reviewDoneAs("faro/result.review.v3", "approve", nil)(rev1.run))
	del1 := r.start(onNode, "deliver")
	r.end(onNode, del1, delivered(commitOf("conform-node"))(del1.run))
	int1 := r.start(onNode, "integrate")
	merged1 := commitOf("merged-conform-node")
	r.end(onNode, int1, unchecked(onNode, commitOf("moved-main"), merged1)(int1.run))
	mc1 := r.start(onNode, "merged_check")

	r.passed(onHost, c2, commitOf("conform-host"))
	rev2 := r.start(onHost, "review")
	r.end(onHost, rev2, reviewDoneAs("faro/result.review.v3", "approve", nil)(rev2.run))
	del2 := r.start(onHost, "deliver")
	r.end(onHost, del2, delivered(commitOf("conform-host"))(del2.run))

	rider := r.submit("conform-rider")
	c3 := r.toCheck(rider, commitOf("conform-rider"))
	r.passed(rider, c3, commitOf("conform-rider"))
	rev3 := r.start(rider, "review")
	r.end(rider, rev3, reviewDoneAs("faro/result.review.v3", "approve", nil)(rev3.run))
	del3 := r.start(rider, "deliver")
	r.end(rider, del3, delivered(commitOf("conform-rider"))(del3.run))

	r.end(onNode, mc1, checkDone(t, "passed", merged1)(mc1.run))
	int1b := r.start(onNode, "integrate")
	r.end(onNode, int1b, landed(onNode, 1, merged1, mc1.run)(int1b.run))
	// Both onHost and rider are waiting at integrate: scheduling admits one batch carrying both (stage_run.batched).
	r.tick()

	// A research run that ends blocked opens a decision gate; its answer closes it.
	blocked := task(intake(t, "conform-gate"))
	run := r.start(blocked, "execute")
	result := endedReport(t, blocked, run.run, run.cmd, run.session.String, "blocked").Payload["result"].(object)
	r.end(blocked, run, result)
	gate := scalar[string](t, r.f.peer, "SELECT id FROM gates WHERE task_id=? AND state='open'", blocked)
	option := scalar[string](t, r.f.peer, "SELECT default_option FROM gates WHERE id=?", gate)
	post("/v1/gates/"+gate+"/answer", object{"schema": "faro.gate-answer.v1", "option": option, "idempotency_key": "conform-answer"}, 200)

	// A research run that ends done derives its delivery, admitted with the vault repo's lease.
	delivered := task(intake(t, "conform-deliver"))
	execute := r.start(delivered, "execute")
	r.end(delivered, execute, endedReport(t, delivered, execute.run, execute.cmd, execute.session.String, "done").Payload["result"].(object))
	r.tick()

	// A running research run cancelled: its stop quiesces the unit.
	stopped := task(intake(t, "conform-stop"))
	running := r.start(stopped, "execute")
	post("/v1/tasks/"+string(stopped)+"/cancel", cancelBody("conform-cancel-running"), 200)
	stop := claimStop(t, r.f, r.e, running.run, stamp(r.now))
	reportQuiesced(t, r.f, r.e, stopped, running.run, stop, stamp(r.now))

	// Backlog edits, a release, a cancel from the backlog and an archive.
	held, dropped := intake(t, "conform-backlog"), intake(t, "conform-dropped")
	held["release"], dropped["release"] = false, false
	backlog, gone := task(held), task(dropped)
	edit := func(id contract.UUID, op string, body object) { post("/v1/tasks/"+string(id)+"/"+op, body, 200) }
	edit(backlog, "labels", object{"schema": "faro.task-labels.v1", "add": []string{"area:events"}, "remove": []string{}, "idempotency_key": "conform-labels"})
	edit(backlog, "priority", object{"schema": "faro.task-priority.v1", "priority_class": "p1", "idempotency_key": "conform-priority"})
	edit(backlog, "release", object{"schema": "faro.task-release.v1", "idempotency_key": "conform-release"})
	edit(gone, "cancel", cancelBody("conform-cancel-backlog"))
	edit(gone, "archive", object{"schema": "faro.task-archive.v1", "idempotency_key": "conform-archive"})

	emitSystemInputs(t, r)
	post("/v1/switches", switchBody("conform-switch", "pause", 1), 200)
}

// emitSystemInputs drives the inputs no task owns: a finished maintenance command, an imported broker warning, an
// alert raised and cleared, the day's digest and an unreadable input.
func emitSystemInputs(t *testing.T, r *hostRig) {
	ctx := t.Context()
	gc, _, err := r.e.RequestMaintenance(ctx, r.f.cfg.Clients[0].Actor, contract.MaintenanceKindGC)
	must(t, err)
	_, err = r.e.ClaimCommandAttempt(ctx, string(gc.CommandID), 0, string(stamp(r.now)))
	must(t, err)
	finished := example[contract.EventRecord](t, "event.command-finished-gc")
	finished.CausationID, finished.Ts = &gc.CommandID, stamp(r.now)
	finished.Payload["command_id"] = gc.CommandID
	must(t, r.e.Submit(ctx, finished))

	var imported contract.BrokerEventRef
	must(t, json.Unmarshal([]byte(encoded(t, example[contract.EventRecord](t, "event.broker-event-imported").Payload["event"])), &imported))
	must(t, r.e.InitBrokerCursor(ctx, imported.HostID, imported.InstanceID, imported.Seq-1))
	cursor, ok, err := r.e.BrokerCursor(ctx, imported.HostID)
	must(t, err)
	want(t, ok, true)
	moved, err := r.e.AdvanceBrokerCursor(ctx, cursor, imported.InstanceID, imported.Seq, &imported)
	must(t, err)
	want(t, moved, true)

	must(t, r.e.RaiseAlert(ctx, contract.AlertKind("disk_low"), "workspace_root"))
	must(t, r.e.ClearAlert(ctx, contract.AlertKind("disk_low"), "workspace_root"))
	r.e.SetUsageProbers(map[contract.CLI]quota.Prober{r.f.cfg.Routing.Accounts[0].CLI: conformUsageProber{}})
	must(t, r.e.ProbeUsage(ctx))
	r.now = r.now.Add(time.Minute)
	must(t, r.e.WatchChatSignals(ctx))
	must(t, r.e.Submit(ctx, example[contract.EventRecord](t, "event.unknown-kind.invalid")))
}

// TestEveryEventKindTheWriterAppendsReadsThroughTheCLIsContract pins AC-2.
func TestEveryEventKindTheWriterAppendsReadsThroughTheCLIsContract(t *testing.T) {
	r := newHostRig(t, contract.NodeRow{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432})
	// What the fixture seeded is not the writer's: the read starts after it.
	seeded := scalar[int64](t, r.f.peer, "SELECT COALESCE(max(seq),0) FROM events")
	emitEveryKind(t, r)

	items := loggedEvents(t, r.f, seeded)
	want(t, len(items), scalar[int](t, r.f.peer, "SELECT count(*) FROM events WHERE seq>?", seeded))
	seen := map[contract.EventKind]bool{}
	variants := map[string]bool{}
	for _, raw := range items {
		decoded, err := decode.Decode("faro/event.v1", raw)
		if err != nil {
			t.Fatalf("an appended event does not decode as faro/event.v1: %v\n%s", err, raw)
		}
		ev := decoded.(*contract.EventRecord)
		seen[ev.Kind] = true
		if ev.Kind != contract.EventKindStageRunAdmitted {
			continue
		}
		route, lease := ev.Payload["route"] != nil, ev.Payload["repo_lease"] != nil
		placement, placed := ev.Payload["placement"]
		switch {
		case route:
			variants["route"] = true
		case placed && placement == "mini":
			variants["check on a node"] = true
		case placed && placement == "host":
			variants["check on the host"] = true
		}
		if lease {
			variants["repo lease"] = true
		}
	}
	var missing, unknown []string
	for _, k := range contract.KnownEventKindValues {
		if !seen[k] {
			missing = append(missing, string(k))
		}
		delete(seen, k)
	}
	for k := range seen {
		unknown = append(unknown, string(k))
	}
	if len(missing) > 0 || len(unknown) > 0 {
		t.Fatalf("the writer appended no %v and %v outside the registry", missing, unknown)
	}
	for _, v := range []string{"route", "repo lease", "check on a node", "check on the host"} {
		if !variants[v] {
			t.Errorf("no stage_run.admitted with %s was appended; got %v", v, slices.Sorted(func(yield func(string) bool) {
				for k := range variants {
					if !yield(k) {
						return
					}
				}
			}))
		}
	}
}

// TestTheWriterAppendsNoEventItsContractRefuses pins AC-2's rule on the emit path: an input whose event the contract
// refuses (a cancel with an empty reason from a caller that skipped the API's checks; a reload whose config breaks
// config.v1) is an error naming the kind, appends nothing and changes nothing.
func TestTheWriterAppendsNoEventItsContractRefuses(t *testing.T) {
	t.Run("task.cancelled", func(t *testing.T) {
		f := setup(t)
		e := f.engine(epoch, nil)
		task := contract.UUID(request(t, f.handler(e), "/v1/tasks", token, intake(t, "blank-reason"), 201, "")["task_id"].(string))
		before := total(t, f, "events")
		_, err := e.CancelTask(t.Context(), f.cfg.Clients[0].Actor, task, contract.CancelRequest{IdempotencyKey: "blank-reason-cancel"})
		if err == nil || !strings.Contains(err.Error(), "task.cancelled") {
			t.Fatalf("a cancel with an empty reason: error %v, want one naming task.cancelled", err)
		}
		want(t, total(t, f, "events"), before)
		want(t, scalar[string](t, f.peer, "SELECT state FROM tasks WHERE id=?", task), "queued")
	})
	t.Run("config.applied", func(t *testing.T) {
		f := setup(t)
		e := f.engine(epoch, nil)
		before := total(t, f, "events")
		next := f.cfg
		next.Notify.PerKindMinIntervalS = -1
		_, err := e.Reload(t.Context(), next, pricing.Catalog{}, mcp.Registry{}, commitSHA(), bodies(t, map[string][]byte{"research.json": shipped.WorkType(t, "research")}))
		if err == nil || !strings.Contains(err.Error(), "config.applied") {
			t.Fatalf("a reload breaking config.v1: error %v, want one naming config.applied", err)
		}
		want(t, total(t, f, "events"), before)
		want(t, e.Config().Notify.PerKindMinIntervalS, f.cfg.Notify.PerKindMinIntervalS)
	})
}
