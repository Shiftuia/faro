package step7_test

import (
	"errors"
	"io"
	"testing"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

// Task 124767, AC-1: Room is the port's answer to what a request made now would find: the free capacity after every
// request already queued. Faro places a check on the host only where Room fits its whole need, so no check is ever a
// queued request.

func queuedLease(t *testing.T, n int, cpu, mem int) object {
	t.Helper()
	lease := wireFile(t, "queued")
	lease["lease_id"], lease["seq"] = id(n), n
	request := lease["request"].(object)
	request["cpu_tokens"], request["mem_mib"], request["request_id"] = cpu, mem, id(n)
	return lease
}

func setStatus(b *lab, freeCPU, freeMem int, leases ...any) {
	capacity := b.status["capacity"].(object)
	capacity["cpu"].(object)["free_tokens"], capacity["mem"].(object)["free_mib"] = freeCPU, freeMem
	b.status["leases"] = append([]any{}, leases...)
}

func pauseClass(b *lab, key string) {
	for _, s := range b.status["switches"].([]any) {
		if s := s.(object); s["key"] == key {
			s["source"], s["switch_seq"], s["value"], s["actor"] = "row", 4, 1, "dima"
			s["reason_code"], s["note"], s["at"] = "capacity_change", "test pause", stamp
		}
	}
}

func TestHostresRoomIsWhatEveryQueuedRequestLeavesFree(t *testing.T) {
	granted := func(t *testing.T) object { t.Helper(); return wireFile(t, "granted") }
	for _, tc := range []struct {
		name  string
		setup func(t *testing.T, b *lab)
		want  contract.CapacityRow
	}{
		{"nothing queued", func(_ *testing.T, b *lab) { setStatus(b, 7, 9000) }, contract.CapacityRow{CPUTokens: 7, MemMiB: 9000}},
		{"a held lease is already charged", func(t *testing.T, b *lab) { setStatus(b, 7, 9000, granted(t)) },
			contract.CapacityRow{CPUTokens: 7, MemMiB: 9000}},
		{"queued requests go first, whoever made them", func(t *testing.T, b *lab) {
			setStatus(b, 7, 9000, granted(t), queuedLease(t, 60, 2, 3000), queuedLease(t, 61, 1, 512))
		}, contract.CapacityRow{CPUTokens: 4, MemMiB: 5488}},
		{"more is queued than is free", func(t *testing.T, b *lab) { setStatus(b, 3, 9000, queuedLease(t, 60, 6, 1024)) },
			contract.CapacityRow{CPUTokens: 0, MemMiB: 7976}},
		{"charged beyond a lowered capacity", func(_ *testing.T, b *lab) { setStatus(b, -2, -512) }, contract.CapacityRow{}},
		{"faro's class is paused", func(_ *testing.T, b *lab) { setStatus(b, 7, 9000); pauseClass(b, "pause_work") }, contract.CapacityRow{}},
		{"another class is paused", func(_ *testing.T, b *lab) { setStatus(b, 7, 9000); pauseClass(b, "pause_bg") },
			contract.CapacityRow{CPUTokens: 7, MemMiB: 9000}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.start()
				tc.setup(t, b)
				got, err := b.service.Room(b.ctx)
				must(t, err)
				equal(t, got, tc.want)
			})
		})
	}
}

// A broker that does not say what is free leaves the room unknown, never empty or as it was. An outage raises
// broker_unreachable about the host, which no run stands for, once it has lasted alert_after_s, and the next answer
// clears it.
func TestHostresRoomIsUnknownWithoutAnAnswer(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.cfg.Hostres.AlertAfterS = 12
		b.start()
		unknown := func() {
			t.Helper()
			if room, err := b.service.Room(b.ctx); !errors.Is(err, broker.ErrUnavailable) {
				t.Fatalf("room %+v, %v, want it unavailable", room, err)
			}
		}
		alerts := func() int {
			t.Helper()
			return value[int](t, b.peer, `SELECT count(*) FROM alerts WHERE kind='broker_unreachable' AND subject=?
				AND cleared_event_id IS NULL`, host)
		}
		_, err := b.service.Room(b.ctx)
		must(t, err)

		b.statusErr = io.ErrUnexpectedEOF
		unknown()
		equal(t, alerts(), 0)
		advance(11 * time.Second)
		unknown()
		equal(t, alerts(), 0)
		advance(2 * time.Second)
		unknown()
		equal(t, alerts(), 1)

		b.statusErr, b.status["recovering"] = nil, true
		unknown()

		b.status["recovering"] = false
		_, err = b.service.Room(b.ctx)
		must(t, err)
		equal(t, alerts(), 0)
	})
}

// A broker without limits always has room for a check.
func TestAnUnlimitedBrokerHasRoomForAnyCheck(t *testing.T) {
	for _, kind := range []contract.ConfigBroker{contract.ConfigBrokerNone, contract.ConfigBrokerFake} {
		room, err := broker.Local(kind).Room(t.Context())
		must(t, err)
		if room.CPUTokens < 1<<20 || room.MemMiB < 1<<30 {
			t.Errorf("the %s broker has room for %+v, want any need to fit", kind, room)
		}
	}
}
