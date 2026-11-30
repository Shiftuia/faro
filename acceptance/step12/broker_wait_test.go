package step12_test

import (
	"context"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/brokertest"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/contract"
)

// sampleSource is the live adapter wait samples the test offers the read API.
type sampleSource struct {
	samples map[contract.UUID]api.BrokerSample
}

func (s *sampleSource) use(d *api.ReadDeps) {
	d.BrokerSample = func(_ context.Context, run contract.UUID) (api.BrokerSample, bool) {
		sample, ok := s.samples[run]
		return sample, ok
	}
}

// waitingRun drives one run to `starting` while the broker keeps it waiting
// for capacity, and returns its id and stored reservation reference.
func waitingRun(t *testing.T, f *fixture, b *brokertest.Fake, key string) (contract.UUID, contract.UUID, contract.BrokerRef) {
	t.Helper()
	e := f.brokerEngine(at(epoch), b)
	task := submit(t, f.writes(e), key)
	must(t, e.Schedule(t.Context()))
	run, cmd, _ := claimedJob(t, f, task)
	n, err := e.ClaimCommandAttempt(t.Context(), string(cmd), 0, epoch)
	must(t, err)
	want(t, n, int64(1))
	must(t, e.ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "waiting")
	ref := contract.BrokerRef(scalar[string](t, f.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", run))
	return task, run, ref
}

func waitsOf(t *testing.T, doc object, key string) []object {
	t.Helper()
	var out []object
	for _, w := range list(t, doc[key]) {
		out = append(out, w.(object))
	}
	return out
}

// TestBrokerWaitMatchesReservation pins AC-9: the adapter's live
// wait sample is attached to `broker_waiting` only while it is the sample of
// that run's current reservation, and is null otherwise: no sample, a sample
// of another run, a sample of another reservation of the run, or a source
// with nothing to say. It is passed through unchanged, whatever it holds, and
// the wait itself never depends on it.
func TestBrokerWaitMatchesReservation(t *testing.T) {
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	f := setupWithDeclarations(t, cfg, map[string][]byte{"research.json": file(t, "../../config/work-types/research.json")})
	b := brokertest.NewFake("waiting")
	task, run, ref := waitingRun(t, f, b, "waits-matched")
	// A stored wait duration must not be mistaken for a live sample.
	write(t, f.db, "UPDATE stage_runs SET broker_waited_ms=4000 WHERE id=?", run)
	otherRun := contract.UUID(id(777))

	sample := map[string]any{"position": 2, "ahead": []any{"x"}, "eta_s": nil, "nested": object{"a": []any{1, "b", nil}}}
	equivalent := " \n" + strings.Replace(string(ref), `"reservation"`, `"\u0072eservation"`, 1) + "\t"
	cases := []struct {
		name    string
		samples map[contract.UUID]api.BrokerSample
		matches bool
	}{
		{"none", nil, false},
		{"matching", map[contract.UUID]api.BrokerSample{run: {Run: run, Ref: ref, Wait: sample}}, true},
		{"equivalent JSON", map[contract.UUID]api.BrokerSample{run: {Run: run, Ref: contract.BrokerRef(equivalent), Wait: sample}}, true},
		{"other run only", map[contract.UUID]api.BrokerSample{otherRun: {Run: otherRun, Ref: ref, Wait: sample}}, false},
		{"sample names another run", map[contract.UUID]api.BrokerSample{run: {Run: otherRun, Ref: ref, Wait: sample}}, false},
		{"stale reservation", map[contract.UUID]api.BrokerSample{run: {Run: run, Ref: contract.BrokerRef(`{"reservation":["ticket-0",false,{}]}`), Wait: sample}}, false},
		{"empty reference", map[contract.UUID]api.BrokerSample{run: {Run: run, Ref: nil, Wait: sample}}, false},
		{"malformed reference", map[contract.UUID]api.BrokerSample{run: {Run: run, Ref: ref[:len(ref)-1], Wait: sample}}, false},
		{"trailing garbage in reference", map[contract.UUID]api.BrokerSample{run: {Run: run, Ref: contract.BrokerRef(string(ref) + " garbage"), Wait: sample}}, false},
		{"second JSON value in reference", map[contract.UUID]api.BrokerSample{run: {Run: run, Ref: contract.BrokerRef(string(ref) + " {}"), Wait: sample}}, false},
		{"empty wait", map[contract.UUID]api.BrokerSample{run: {Run: run, Ref: ref, Wait: nil}}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			src := &sampleSource{samples: c.samples}
			h := f.reads(at(minute), src.use)
			detail := read(t, h, "/v1/tasks/"+string(task), schemaTask)
			queue := read(t, h, "/v1/queue", schemaQueue)
			queued := find(t, queue["stage_runs"], "stage_run_id", string(run))
			for _, ws := range [][]object{waitsOf(t, detail, "waits"), waitsOf(t, queued, "waits")} {
				want(t, len(ws), 1)
				w := ws[0]
				want(t, w["kind"], any("broker_waiting"))
				want(t, encoded(t, w["holders"]), "[]")
				want(t, w["until"], nil)
				want(t, w["position"], nil)
				want(t, w["switch_id"], nil)
				if c.matches {
					want(t, encoded(t, w["broker"]), encoded(t, sample))
				} else {
					want(t, w["broker"], nil)
				}
			}
			want(t, encoded(t, detail["waits"]), encoded(t, queued["waits"]))
		})
	}
}

// TestBrokerWaitEndsWithTheReservationWait pins AC-9: once the broker holds
// the capacity the run has no broker wait and a left-over sample shows
// nowhere; a lost reply (request pending, no reference yet) is
// `broker_unavailable`, which carries no sample.
func TestBrokerWaitEndsWithTheReservationWait(t *testing.T) {
	cfg := brokerConfig(t, example[contract.Config](t, "config.example"), "fake")
	f := setupWithDeclarations(t, cfg, map[string][]byte{"research.json": file(t, "../../config/work-types/research.json")})
	b := brokertest.NewFake("waiting")
	task, run, ref := waitingRun(t, f, b, "waits-ending")
	src := &sampleSource{samples: map[contract.UUID]api.BrokerSample{run: {Run: run, Ref: ref, Wait: map[string]any{"position": 1}}}}
	h := f.reads(at(minute), src.use)

	b.Transition(run, "held", "")
	must(t, f.brokerEngine(at(epoch), b).ReconcileCapacity(t.Context()))
	want(t, capacity(t, f, run), "held")
	d := read(t, h, "/v1/tasks/"+string(task), schemaTask)
	want(t, encoded(t, d["waits"]), "[]")
	want(t, encoded(t, find(t, read(t, h, "/v1/queue", schemaQueue)["stage_runs"], "stage_run_id", string(run))["waits"]), "[]")

	lost := brokertest.NewFake("held")
	lost.LoseFirstReply = true
	f2 := setupWithDeclarations(t, cfg, map[string][]byte{"research.json": file(t, "../../config/work-types/research.json")})
	e := f2.brokerEngine(at(epoch), lost)
	task2 := submit(t, f2.writes(e), "waits-unavailable")
	must(t, e.Schedule(t.Context()))
	run2, cmd2, _ := claimedJob(t, f2, task2)
	_, err := e.ClaimCommandAttempt(t.Context(), string(cmd2), 0, epoch)
	must(t, err)
	_ = e.ReconcileCapacity(t.Context())
	want(t, scalar[int](t, f2.peer, "SELECT broker_pending FROM stage_runs WHERE id=?", run2), 1)
	offered := &sampleSource{samples: map[contract.UUID]api.BrokerSample{run2: {Run: run2, Ref: ref, Wait: map[string]any{"position": 1}}}}
	ws := waitsOf(t, read(t, f2.reads(at(minute), offered.use), "/v1/tasks/"+string(task2), schemaTask), "waits")
	want(t, len(ws), 1)
	want(t, ws[0]["kind"], any("broker_unavailable"))
	want(t, ws[0]["broker"], nil)
}

// TestReadsUseOneSnapshot pins AC-1: each read of the API is one read
// transaction (one BEGIN on its connection), so the waits, the rows and the
// totals of one response are one state.
// INV-10
func TestReadsUseOneSnapshot(t *testing.T) {
	f := queueFixture(t)
	begins := countBegins(t, f.reader)
	h := f.reads(at(epoch))
	for _, p := range readPaths(contract.UUID(id(14)), contract.UUID(id(140))) {
		before := begins.Load()
		read(t, h, p.path, p.schema)
		if got := begins.Load() - before; got != 1 {
			t.Errorf("GET %s began %d transactions, want 1", p.path, got)
		}
	}
}
