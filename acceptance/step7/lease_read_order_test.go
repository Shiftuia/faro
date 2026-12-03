package step7_test

import (
	"io"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// leaseRace is one run whose lease long poll is outstanding while event frames
// trigger further reads of the same lease. Every check follows a pump, so Faro
// has applied the reply it is about before it is asserted.
type leaseRace struct {
	*lab
	cmd    contract.CommandRecord
	poll   *call
	frames *io.PipeWriter
	before string
}

func newLeaseRace(t *testing.T, b *lab) *leaseRace {
	t.Helper()
	b.establish()
	// Zero makes the first failed read that counts raise broker_unreachable at
	// once, so whether a failure counted is visible without moving the clock.
	b.cfg.Hostres.AlertAfterS = 0
	r := &leaseRace{lab: b, cmd: b.prepare("lease-trigger")}
	b.seedView(r.cmd, 50, "queued", 0, 2)
	r.before = r.ref()
	b.start()
	r.poll = b.poll(50)
	equal(t, r.poll.req.URL.Query().Get("since_rev"), "2")
	reader, writer := io.Pipe()
	b.next(events).answer <- reply{code: 200, kind: "text/event-stream", stream: reader}
	r.frames = writer
	return r
}

func (r *leaseRace) ref() string {
	return value[string](r.t, r.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", *r.cmd.StageRunID)
}

// trigger streams one transition of the lease and returns the plain lease read
// it triggers. Frames go out one at a time, so a later trigger's read is sent
// after an earlier one's.
func (r *leaseRace) trigger(seq int) *call {
	r.t.Helper()
	frame := frames(r.t, transition(r.t, 50, seq))
	go func() { _, _ = io.WriteString(r.frames, frame) }()
	r.pump()
	for _, c := range r.calls {
		if !c.taken && c.req.Context().Err() == nil && c.req.URL.Path == leasePath(50) &&
			c.req.URL.Query().Get("wait_s") == "" {
			c.taken = true
			equal(r.t, c.req.Header.Get("Authorization"), "Bearer "+secret)
			return c
		}
	}
	r.t.Fatalf("transition %d did not trigger a lease read before the clock advanced", seq)
	return nil
}

func (r *leaseRace) answer(c *call, state string, rev int) {
	r.t.Helper()
	v := r.view(r.cmd, 50, old, state, rev)
	if state == "draining" {
		v["confirmed_at"] = stamp
	}
	c.json(r.t, 200, "lease", v)
	r.pump()
}

// fail cuts the read off before any answer.
func (r *leaseRace) fail(c *call) {
	r.t.Helper()
	c.answer <- reply{err: io.ErrUnexpectedEOF}
	r.pump()
}

func (r *leaseRace) unreachable() int {
	return r.activeAlert(contract.AlertKindBrokerUnreachable, r.cmd)
}

func (r *leaseRace) unchanged() {
	r.t.Helper()
	equal(r.t, r.ref(), r.before)
	equal(r.t, r.state(r.cmd), "starting/-")
}

// lostOnce is the draining view at rev 4 applied exactly once: one stop, one
// capacity event, the same history.
func (r *leaseRace) lostOnce() {
	t := r.t
	t.Helper()
	equal(t, r.projection(r.cmd), "lost/4")
	equal(t, value[int](t, r.peer, `SELECT count(*) FROM stage_runs WHERE id=? AND state='stopping' AND stop_cause='capacity_lost'
 AND broker_generation=0 AND json_extract(broker_ref,'$.view.end_reason')='session_expired' AND json_extract(broker_ref,'$.view.confirmed')=1
 AND json_type(broker_ref,'$.view.grant') IS NULL`, *r.cmd.StageRunID), 1)
	equal(t, value[int](t, r.peer, `SELECT count(*) FROM events e JOIN outbox o ON o.caused_by_event=e.id
 WHERE e.stage_run_id=? AND e.kind='stage_run.capacity_observed' AND e.idempotency_key=?
 AND o.kind='stop_job' AND json_extract(o.payload_json,'$.cause')='capacity_lost'`, *r.cmd.StageRunID, "capacity:0:"+id(50)+":4"), 1)
	equal(t, value[int](t, r.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job'", *r.cmd.StageRunID), 1)
	equal(t, value[int](t, r.peer, "SELECT history_gen FROM broker_cursor WHERE host_id=?", host), 0)
}

// livePoll is the precondition of a late poll reply: a draining lease is
// still watched, so its older poll is still outstanding.
func (r *leaseRace) livePoll() {
	r.t.Helper()
	if r.poll.req.Context().Err() != nil {
		r.t.Fatal("the watcher dropped the long poll of a draining lease")
	}
}

// L-8 and INV-22. An event only triggers a lease read, which races the long
// poll. Answers apply in revision order whatever order they land in, and a
// failed read counts toward broker_unreachable unless a read sent after it
// has been answered: an answer to an older read is no evidence about it.
func TestSSEFetchesLeaseView(t *testing.T) {
	orders := []struct {
		name string
		race func(*testing.T, *leaseRace)
	}{
		{"duplicate-poll-reply", func(t *testing.T, r *leaseRace) {
			r.answer(r.trigger(1), "draining", 4)
			r.lostOnce()
			r.livePoll()
			r.answer(r.poll, "draining", 4)
			r.lostOnce()
		}},
		{"older-poll-reply", func(t *testing.T, r *leaseRace) {
			r.answer(r.trigger(1), "draining", 4)
			r.lostOnce()
			r.livePoll()
			r.answer(r.poll, "granted", 3)
			r.lostOnce()
		}},
		{"failed-read", func(t *testing.T, r *leaseRace) {
			r.fail(r.trigger(1))
			r.unchanged()
			equal(t, r.unreachable(), 1)
			r.answer(r.poll, "draining", 4)
			r.lostOnce()
			equal(t, r.unreachable(), 0)
		}},
		{"older-answer-after-failed-read-sent", func(t *testing.T, r *leaseRace) {
			read := r.trigger(1)
			// The poll was sent before the read; its answer has nothing newer.
			r.answer(r.poll, "queued", 2)
			r.unchanged()
			r.fail(read)
			r.unchanged()
			equal(t, r.unreachable(), 1)
			r.answer(r.lab.poll(50), "draining", 4)
			r.lostOnce()
			equal(t, r.unreachable(), 0)
		}},
		{"newer-answer-before-failed-read", func(t *testing.T, r *leaseRace) {
			first := r.trigger(1)
			r.answer(r.trigger(2), "queued", 2)
			r.fail(first)
			r.unchanged()
			equal(t, r.unreachable(), 0)
			r.answer(r.poll, "draining", 4)
			r.lostOnce()
			equal(t, r.unreachable(), 0)
		}},
	}
	for _, order := range orders {
		t.Run(order.name, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				r := newLeaseRace(t, b)
				defer func() { _ = r.frames.Close() }()
				order.race(t, r)
			})
		})
	}
}
