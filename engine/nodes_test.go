package engine

import (
	"testing"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
)

func nodeEngine(now *time.Time) *Engine {
	cfg := contract.Config{Nodes: []contract.NodeRow{{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432}}}
	cfg.Limits.NodeMinFreeDiskMiB = 20480
	e := readEngine(cfg)
	e.now, e.wake = func() time.Time { return *now }, make(chan struct{}, 1)
	e.nodes = node.NewBook(cfg, *now)
	return e
}

func probedOK(e *Engine, at time.Time) {
	e.nodes = e.nodes.Probed("mini", at, node.Facts{RuntimeOK: true, Loadavg1M: "0", MemAvailableMiB: 9000, DiskFreeMiB: 99999}, nil)
}

// Only a check placed on a node that ends failed(spawn_error) says its node could not be reached.
func TestOnlyACheckThatFailedToStartOnItsNodeMarksTheNode(t *testing.T) {
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	node1, host := contract.Key("mini"), node.Host
	spawn := contract.EventPayloadStageRunEnded{State: contract.TerminalStageRunStateFailed,
		Failure: &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassSpawnError}}
	other := contract.EventPayloadStageRunEnded{State: contract.TerminalStageRunStateFailed,
		Failure: &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassLost}}
	check := func(placement *contract.Key) capacityRun {
		return capacityRun{Run: broker.Run{Job: &contract.Job{Kind: contract.StageKindCheck, Placement: placement}}}
	}
	for _, tc := range []struct {
		name  string
		run   capacityRun
		ended contract.EventPayloadStageRunEnded
		marks bool
	}{
		{"spawn_error on its node", check(&node1), spawn, true},
		{"another failure on its node", check(&node1), other, false},
		{"spawn_error on the host", check(&host), spawn, false},
		{"spawn_error without placement", check(nil), spawn, false},
	} {
		e := nodeEngine(&now)
		probedOK(e, now)
		e.noteStartFailure(tc.run, tc.ended)
		if got := len(e.nodes.Placeable(now)) == 0; got != tc.marks {
			t.Errorf("%s: node marked %v, want %v", tc.name, got, tc.marks)
		}
	}
}

// A declined host request keeps the host out of placement for hostBusyFor, and only that request does.
func TestADeclinedHostRequestKeepsTheHostBusyForAMinute(t *testing.T) {
	now := time.Date(2026, 12, 13, 9, 0, 0, 0, time.UTC)
	host := node.Host
	timedOut := contract.BrokerReasonTimeout
	declined := contract.BrokerObservation{Status: contract.BrokerStatusLost, Reason: &timedOut}
	job := func(kind contract.StageKind, placement *contract.Key) broker.Run {
		return broker.Run{Job: &contract.Job{Kind: kind, Placement: placement}}
	}
	if declinedHost(job(contract.StageKindCheck, nil), declined) || declinedHost(job(contract.StageKindIntegrate, &host), declined) ||
		declinedHost(job(contract.StageKindCheck, &host), contract.BrokerObservation{Status: contract.BrokerStatusHeld}) {
		t.Fatal("a request that is no declined host check counted as one")
	}
	if !declinedHost(job(contract.StageKindCheck, &host), declined) {
		t.Fatal("a declined host check was not recognised")
	}
	e := nodeEngine(&now)
	if e.hostBusyAt(now) {
		t.Fatal("the host is busy before any decline")
	}
	e.noteHostDeclined()
	if !e.hostBusyAt(now.Add(hostBusyFor-time.Second)) || e.hostBusyAt(now.Add(hostBusyFor)) {
		t.Fatal("the host is not busy for exactly hostBusyFor after a decline")
	}
	if got := e.hostBusyEnds(); !got.Equal(now.Add(hostBusyFor)) {
		t.Fatalf("hostBusyEnds %v, want %v", got, now.Add(hostBusyFor))
	}
}
