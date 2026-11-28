package step4_test

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/core/queue"
)

// AC-3 / FR-23 / D-113. A read found a free slot before the operator write.
// Probe claim and admission independently after each capacity change.
func TestFR23AgentSlotsDrainDown(t *testing.T) {
	s := snapshot(t)
	s.Config.Limits.AgentSlots = 3
	s.Runs[id(1)], s.Runs[id(2)] = run(1, "execute", "starting"), run(2, "execute", "stopping")
	s.Runs[id(4)] = run(4, "deliver", "running")
	probe := func(eligible bool) {
		t.Helper()
		q := candidate(99, 99, "p1")
		s.Queued = []queue.Task{q}
		d, waits := evaluate(t, s)
		if eligible {
			decision(t, d, waits, "task.claimed", q.ID, nil)
		} else {
			if d != nil {
				t.Fatalf("claim at capacity: %+v", d)
			}
			waitFor(t, waits, q.ID, "agent_slots")
		}
		s.Queued = nil
		r := run(99, "execute", "waiting")
		s.Runs[id(99)] = r
		d, waits = evaluate(t, s)
		if eligible {
			decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(99)))
		} else {
			if d != nil {
				t.Fatalf("admission or preemption while draining: %+v", d)
			}
			waitFor(t, waits, id(99), "agent_slots")
		}
		delete(s.Runs, id(99))
	}
	probe(true)
	setSwitch(t, &s, switchSet(501, s.Now, "agent_slots", ptr(1), nil))
	probe(false) // 2 > 1
	delete(s.Runs, id(1))
	probe(false) // 1 == 1
	delete(s.Runs, id(2))
	probe(true) // 0 < 1
	setSwitch(t, &s, switchSet(502, s.Now, "agent_slots", ptr(0), nil))
	probe(false)
	delete(s.Runs, id(4)) // Release the vault lease for the next delivery.
	r := run(3, "deliver", "waiting")
	s.Runs[id(3)] = r
	d, waits := evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(3)))
	delete(s.Runs, id(3))
	setSwitch(t, &s, switchSet(503, s.Now, "agent_slots", nil, nil))
	probe(true)
}

// AC-3 / FR-23. Interleave committed override writes, completions, claims,
// and admissions. Track occupied slots independently from the evaluator.
func TestFR23RandomSlotSequences(t *testing.T) {
	for seed := range 8 {
		t.Run(fmt.Sprintf("seed=%d", seed), func(t *testing.T) {
			rng := rand.New(rand.NewPCG(uint64(seed), 23))
			s := snapshot(t)
			s.Config.Routing.Accounts[0].MaxConcurrent = 8
			limit := s.Config.Limits.AgentSlots
			var holders []contract.UUID
			for step := range 64 {
				s.Now = at(step + 1)
				switch rng.IntN(3) {
				case 0:
					limit = rng.IntN(5)
					setSwitch(t, &s, switchSet(4000+step, s.Now, "agent_slots", ptr(limit), nil))
				case 1:
					if len(holders) > 0 {
						j := rng.IntN(len(holders))
						delete(s.Runs, holders[j])
						holders = append(holders[:j], holders[j+1:]...)
					}
				}
				n := step + 10
				q := candidate(1000+n, n, "p2")
				s.Queued = []queue.Task{q}
				d, waits := evaluate(t, s)
				full := len(holders) >= limit
				if full {
					if d != nil {
						t.Fatalf("step %d: claim with %d active, limit %d", step, len(holders), limit)
					}
					waitFor(t, waits, q.ID, "agent_slots")
				} else {
					decision(t, d, waits, "task.claimed", q.ID, nil)
				}
				s.Queued = nil

				// A waiting run may already exist when the override is lowered.
				r := run(n, "execute", "waiting")
				s.Runs[id(n)] = r
				d, waits = evaluate(t, s)
				if full {
					if d != nil {
						t.Fatalf("step %d: admitted with %d active, limit %d", step, len(holders), limit)
					}
					waitFor(t, waits, id(n), "agent_slots")
					delete(s.Runs, id(n))
				} else {
					decision(t, d, waits, "stage_run.admitted", r.Task.ID, ptr(id(n)))
					r.State, r.Route = "starting", d.Payload.(contract.EventPayloadStageRunAdmitted).Route
					s.Runs[id(n)] = r
					holders = append(holders, id(n))
				}
			}
		})
	}
}

// AC-3 / AC-9 / FR-23 / FR-84. Expiring a zero override returns control to
// the configured capacity, even when two agent runs already occupy it.
func TestFR23SlotExpiryRestoresConfig(t *testing.T) {
	s := snapshot(t)
	s.Config.Limits.AgentSlots = 2
	s.Runs[id(1)], s.Runs[id(2)] = run(1, "execute", "running"), run(2, "execute", "starting")
	q := candidate(5, 5, "p2")
	s.Queued = []queue.Task{q}
	setSwitch(t, &s, switchSet(70, at(0), "agent_slots", ptr(0), ptr(s.Now)))
	in := expiry(t, s, 71, 70, "agent_slots", nil)
	out := applyOps(t, ops.State{Switches: s.Switches}, in, s.Config, &ids{40000})
	requireAccepted(t, out)
	s.Switches = out.State.Switches
	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("claim with both configured slots in use: %+v", d)
	}
	waitFor(t, waits, q.ID, "agent_slots")
	delete(s.Runs, id(2))
	d, waits = evaluate(t, s)
	decision(t, d, waits, "task.claimed", q.ID, nil)
}

// AC-3 / H-3. Check the switch-specific bounds against an existing override.
func TestFR23SwitchValueBounds(t *testing.T) {
	s := snapshot(t)
	setSwitch(t, &s, switchSet(90, s.Now, "agent_slots", ptr(64), nil))
	equal(t, "maximum accepted", s.Switches[0].Value, ptr(64))
	state := ops.State{Switches: s.Switches}
	before := encoded(t, state)
	for _, tc := range []struct {
		name  string
		kind  contract.SwitchKind
		value *int
	}{
		{"above maximum", "agent_slots", ptr(65)}, {"negative", "agent_slots", ptr(-1)},
		{"non-boolean pause", "pause", ptr(2)}, {"null pause", "pause", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := switchSet(91, s.Now, tc.kind, tc.value, nil)
			out, err := ops.Apply(state, in, nil, s.Config, &ids{40000})
			equal(t, "original state", encoded(t, state), before)
			requireSchemaInvalid(t, state, out, err)
		})
	}
}
