package step3_test

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// Task 17707 (remote check placement), AC-1: the queue's placement reaches the check's start job. The job's capacity
// stays the stage's check row, which still sizes the container; a check placed on a node also carries capacity.host,
// the [capacity.remote-check] row the broker is asked for instead; a check placed on the host carries placement host
// and no host share, with or without nodes configured.

// placedDevWorld is the shipped dev.repo with one node and the remote-check row configured.
func placedDevWorld(t *testing.T) *devWorld {
	t.Helper()
	d := newDevWorldV9(t)
	d.env.Config.Nodes = []contract.NodeRow{{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432}}
	d.env.Config.Capacity["check"] = contract.CapacityRow{CPUTokens: 6, MemMiB: 7168}
	d.env.Config.Capacity["remote-check"] = contract.CapacityRow{CPUTokens: 1, MemMiB: 512}
	return d
}

// toCheck drives a dev.repo task through write_tests and implement to its first check run.
func toCheck(t *testing.T, d *devWorld) contract.UUID {
	t.Helper()
	_, impl := v9Tests(t, d)
	return v9Implement(t, d, impl, sha("1"), sha("2"))
}

// admitPlaced admits run with placement and returns its start job.
func admitPlaced(t *testing.T, d *devWorld, run contract.UUID, placement contract.Key) contract.Job {
	t.Helper()
	in := d.admitted(run, false)
	p := in.Payload.(contract.EventPayloadStageRunAdmitted)
	if placement != "" {
		p.Placement = &placement
	}
	in.Payload = p
	return startJob(t, d.accept(in))
}

func TestACheckPlacedOnANodeCarriesItsNodeAndTheHostShare(t *testing.T) {
	d := placedDevWorld(t)
	check := toCheck(t, d)
	job := admitPlaced(t, d, check, "mini")
	equal(t, "kind", job.Kind, contract.StageKindCheck)
	if job.Placement == nil || *job.Placement != "mini" {
		t.Fatalf("placement %v, want mini", job.Placement)
	}
	sameJSON(t, "capacity", job.Capacity, contract.JobCapacity{Key: "check", CPUTokens: 6, MemMiB: 7168,
		Host: &contract.JobCapacityHost{CPUTokens: 1, MemMiB: 512}})
}

func TestACheckPlacedOnTheHostCarriesHostAndItsWholeNeed(t *testing.T) {
	for name, nodes := range map[string][]contract.NodeRow{
		"with a node": {{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432}}, "with none": nil,
	} {
		t.Run(name, func(t *testing.T) {
			d := placedDevWorld(t)
			d.env.Config.Nodes = nodes
			job := admitPlaced(t, d, toCheck(t, d), "host")
			if job.Placement == nil || *job.Placement != "host" {
				t.Fatalf("placement %v, want host", job.Placement)
			}
			sameJSON(t, "capacity", job.Capacity, contract.JobCapacity{Key: "check", CPUTokens: 6, MemMiB: 7168})
		})
	}
}

// Task 124767, AC-1: how long a run may wait in the broker for its grant. Only a check placed on the host asks to be
// granted at once or declined (0), so its whole need never holds a place in the broker's queue; a check on a node waits
// there for its small host share, and a deliver or integrate run for its own, without bound; an agent's run waits
// limits.grant_wait_s, without bound when that is 0.
func TestOnlyACheckOnTheHostAsksToBeGrantedAtOnce(t *testing.T) {
	bound := func(t *testing.T, what string, job contract.Job, want *int) {
		t.Helper()
		sameJSON(t, what+" grant_wait_s", job.Timeouts.GrantWaitS, want)
	}
	for _, limit := range []int{0, 86400} {
		d := placedDevWorld(t)
		d.env.Config.Limits.GrantWaitS = limit
		var agent *int
		if limit > 0 {
			agent = &limit
		}
		tests := d.submit()
		bound(t, "write_tests", d.admit(tests), agent)
		d.finish(tests, testsSchema, contract.StageOutcomeDone, testsBody("done"), output(tests, sha("b"), sha("1")))
		check := v9Implement(t, d, d.next(tests, "implement"), sha("1"), sha("2"))
		onHost := admitPlaced(t, d, check, "host")
		bound(t, "a check on the host", onHost, ptr(0))
		raw, err := json.Marshal(onHost)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decode.Decoders["faro/job.v1"](raw); err != nil {
			t.Fatalf("faro/job.v1 refused a wait of 0: %v", err)
		}

		d = placedDevWorld(t)
		d.env.Config.Limits.GrantWaitS = limit
		bound(t, "a check on a node", admitPlaced(t, d, toCheck(t, d), "mini"), nil)

		d = placedDevWorld(t)
		d.env.Config.Limits.GrantWaitS = limit
		_, integ := v9ToIntegrate(t, d)
		bound(t, "integrate", d.admit(integ), nil)
	}
}

// A placement names a configured node or the host, and only a check is placed: anything else is no admission.
func TestAnAdmissionWithAnUnusablePlacementIsRejected(t *testing.T) {
	d := placedDevWorld(t)
	check := toCheck(t, d)
	d.advance(time.Second)
	in := d.admitted(check, false)
	p := in.Payload.(contract.EventPayloadStageRunAdmitted)
	p.Placement = ptr(contract.Key("gone"))
	in.Payload = p
	d.reject(in, contract.RejectReasonSchemaInvalid, contract.RejectReasonInvalidTransition)

	d = placedDevWorld(t)
	tests := d.submit()
	d.advance(time.Second)
	in = d.admitted(tests, false)
	p = in.Payload.(contract.EventPayloadStageRunAdmitted)
	p.Placement = ptr(contract.Key("mini"))
	in.Payload = p
	d.reject(in, contract.RejectReasonSchemaInvalid, contract.RejectReasonInvalidTransition)
}

// AC-1, AC-2: a 0-token capacity row (both remote-check's host share and a stage's own capacity row)
// builds a start job that validates against faro/job.v1 with cpu_tokens = 0.
func TestZeroCPUTokenCapacityRowBuildsValidStartJob(t *testing.T) {
	decodeJob := func(t *testing.T, job contract.Job) {
		t.Helper()
		raw, err := json.Marshal(job)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := decode.Decoders["faro/job.v1"](raw); err != nil {
			t.Fatalf("faro/job.v1 rejected 0-token job: %v", err)
		}
	}

	d := placedDevWorld(t)
	d.env.Config.Capacity["remote-check"] = contract.CapacityRow{CPUTokens: 0, MemMiB: 512}
	job := admitPlaced(t, d, toCheck(t, d), "mini")
	sameJSON(t, "remote-check host share", job.Capacity, contract.JobCapacity{
		Key: "check", CPUTokens: 6, MemMiB: 7168,
		Host: &contract.JobCapacityHost{CPUTokens: 0, MemMiB: 512},
	})
	decodeJob(t, job)

	d = newDevWorldV9(t)
	d.env.Config.Capacity["check"] = contract.CapacityRow{CPUTokens: 0, MemMiB: 512}
	job = admitPlaced(t, d, toCheck(t, d), "host")
	sameJSON(t, "0-token stage capacity", job.Capacity, contract.JobCapacity{Key: "check", CPUTokens: 0, MemMiB: 512})
	decodeJob(t, job)
}
