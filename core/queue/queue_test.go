package queue

import (
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/ops"
)

func baseRoles() map[string]contract.RoleBridge {
	return map[string]contract.RoleBridge{
		"dev": {PermissionCeiling: []contract.Permission{contract.PermissionRo}, WorkTypes: []contract.Key{"research"}},
	}
}

func baseConfig() contract.Config {
	return contract.Config{
		Limits: contract.ConfigLimits{AgentSlots: 2, AgingS: 3600},
		Routing: contract.ConfigRouting{
			Accounts: []contract.Account{
				{ID: "primary-account", CLI: contract.CLISubscription, TokenFile: "/accounts/max.token", MaxConcurrent: 2, Enabled: true},
			},
			Table: []contract.ConfigRoutingTableElem{
				{WorkType: "*", Stage: "*", Tier: "*", Candidates: []contract.Candidate{
					{CLI: contract.CLISubscription, Model: "primary-model", Effort: contract.EffortHigh},
				}},
			},
		},
	}
}

func TestEvaluateFailClosedAndEdgeCases(t *testing.T) {
	t.Run("duplicate queued task fails closed", func(t *testing.T) {
		q := Task{
			ID: "0193a1b2-0000-7000-8000-000000000001", EnqueueSeq: 1,
			EnqueuedAt: "2026-11-26T00:00:00Z", PriorityClass: contract.PriorityClassP2,
			WorkType: "research", Stage: "execute", Role: "dev", Tier: contract.TierM,
		}
		s := Snapshot{Now: "2026-11-26T00:01:00Z", Config: baseConfig(), Roles: baseRoles(), Queued: []Task{q, q}}
		if d, _, err := Evaluate(s); err == nil || d != nil {
			t.Fatalf("expected error on duplicate queued task, got d=%+v err=%v", d, err)
		}
	})

	t.Run("multiple active switches of same kind fail closed", func(t *testing.T) {
		one := 1
		s := Snapshot{
			Now:    "2026-11-26T00:01:00Z",
			Config: baseConfig(), Roles: baseRoles(),
			Switches: []ops.Switch{
				{ID: "0193a1b2-0000-7000-8000-000000000010", Kind: contract.SwitchKindPause, Value: &one, SetSeq: 1, CreatedAt: "2026-11-26T00:00:00Z"},
				{ID: "0193a1b2-0000-7000-8000-000000000011", Kind: contract.SwitchKindPause, Value: &one, SetSeq: 2, CreatedAt: "2026-11-26T00:00:10Z"},
			},
		}
		if d, _, err := Evaluate(s); err == nil || d != nil {
			t.Fatalf("expected error on two active pause switches, got d=%+v err=%v", d, err)
		}
	})

	t.Run("overlapping pause intervals merged without double count", func(t *testing.T) {
		one := 1
		sup1 := contract.Timestamp("2026-11-26T00:00:30Z")
		sup2 := contract.Timestamp("2026-11-26T00:00:40Z")
		switches, err := parseSwitches([]ops.Switch{
			{ID: "0193a1b2-0000-7000-8000-000000000020", Kind: contract.SwitchKindPause, Value: &one, SetSeq: 1, CreatedAt: "2026-11-26T00:00:00Z", SupersededAt: &sup1},
			{ID: "0193a1b2-0000-7000-8000-000000000021", Kind: contract.SwitchKindPause, Value: &one, SetSeq: 2, CreatedAt: "2026-11-26T00:00:20Z", SupersededAt: &sup2},
		})
		if err != nil {
			t.Fatal(err)
		}
		start, _ := parseUTC("2026-11-26T00:00:10Z")
		end, _ := parseUTC("2026-11-26T00:01:00Z")
		waitedS, split := claimWaitSplit(switches, start, end)
		if waitedS != 50 || split.PausedS != 30 || split.ContentionS != 20 {
			t.Fatalf("got waitedS=%d split=%+v, want 50 / {PausedS:30 ContentionS:20}", waitedS, split)
		}
	})

	t.Run("switch expiry precedes gate deadline and work", func(t *testing.T) {
		one := 1
		exp := contract.Timestamp("2026-11-26T00:01:00Z")
		dl := contract.Timestamp("2026-11-26T00:00:30Z")
		s := Snapshot{
			Now:    "2026-11-26T00:01:00Z",
			Config: baseConfig(), Roles: baseRoles(),
			Switches: []ops.Switch{{
				ID: "0193a1b2-0000-7000-8000-000000000030", Kind: contract.SwitchKindPause,
				Value: &one, SetSeq: 7, CreatedAt: "2026-11-26T00:00:00Z", ExpiresAt: &exp,
			}},
			OpenGates: []GateDeadline{{
				ID: "0193a1b2-0000-7000-8000-000000000031", TaskID: "0193a1b2-0000-7000-8000-000000000032",
				Kind: contract.GateKindFailure, DefaultOption: "cancel", Deadline: &dl, OpenedSeq: 3,
			}},
		}
		d, _, err := Evaluate(s)
		if err != nil {
			t.Fatal(err)
		}
		if d == nil || d.Event.Kind != contract.EventKindSwitchSet {
			t.Fatalf("expected switch.set expiry first, got %+v", d)
		}
	})

	t.Run("malformed runs return deterministic error by sorted run id", func(t *testing.T) {
		idA := contract.UUID("0193a1b2-0000-7000-8000-000000000041")
		idB := contract.UUID("0193a1b2-0000-7000-8000-000000000042")
		s := Snapshot{
			Now:    "2026-11-26T00:01:00Z",
			Config: baseConfig(), Roles: baseRoles(),
			Runs: map[contract.UUID]Run{
				idA: {Kind: contract.StageKind("bad_a"), State: contract.ActiveStageRunStateWaiting},
				idB: {Kind: contract.StageKind("bad_b"), State: contract.ActiveStageRunStateWaiting},
			},
		}
		for range 32 {
			d, _, err := Evaluate(s)
			if err == nil || d != nil {
				t.Fatalf("expected error, got d=%+v err=%v", d, err)
			}
			if err.Error() != "queue: unknown stage kind bad_a" {
				t.Fatalf("expected deterministic error for idA, got %q", err.Error())
			}
		}
	})
}
