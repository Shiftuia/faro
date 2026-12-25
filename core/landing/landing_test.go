package landing

import (
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func idsOf(runs []Run) []contract.UUID {
	out := []contract.UUID{}
	for _, r := range runs {
		out = append(out, r.ID)
	}
	return out
}

func TestPlanFormsCarriesAndQueues(t *testing.T) {
	run := func(id, batch string, seq int, waiting bool) Run {
		return Run{
			ID: contract.UUID(id), TaskID: contract.UUID("task-" + id), Repo: "r", Batch: contract.UUID(batch),
			Kind: contract.StageKindIntegrate, Waiting: waiting, CreatedSeq: contract.Seq(seq), EnqueueSeq: contract.Seq(seq),
		}
	}
	backingOff := run("b", "x", 2, true)
	backingOff.BackingOff = true
	for _, tc := range []struct {
		name            string
		runs            []Run
		current, queued []contract.UUID
		forming         bool
	}{
		{
			name: "an idle repo forms the oldest ready runs up to the cap", runs: []Run{
				run("c", "", 3, true), run("a", "", 1, true), run("b", "", 2, true),
			},
			current: []contract.UUID{"a", "b"}, queued: []contract.UUID{"c"}, forming: true,
		},
		{
			name: "a run landing outside a batch holds the repo", runs: []Run{
				run("a", "", 1, false), run("b", "", 2, true),
			},
			current: []contract.UUID{}, queued: []contract.UUID{"b"},
		},
		{
			name: "the admitted run carries its batch and other batches go before ready runs", runs: []Run{
				run("a", "", 1, true), run("c", "y", 3, true), run("d", "x", 4, false), run("b", "x", 2, true),
			},
			current: []contract.UUID{"d", "b"}, queued: []contract.UUID{"c", "a"},
		},
		{
			name: "a retry waiting out its backoff stays the carrier", runs: []Run{run("a", "x", 1, true), backingOff},
			current: []contract.UUID{"b", "a"}, queued: []contract.UUID{},
		},
	} {
		got := Plan(tc.runs, func(contract.Key) int { return 2 })
		if len(got) != 1 || got[0].Forming != tc.forming || !slices.Equal(idsOf(got[0].Current), tc.current) ||
			!slices.Equal(idsOf(got[0].Queued), tc.queued) {
			t.Errorf("%s: %+v", tc.name, got)
		}
	}
}

func TestSplitHalvesASharedTipAndBlamesASoleMember(t *testing.T) {
	tip := []contract.UUID{"a", "b", "c"}
	for task, half := range map[contract.UUID]contract.UUID{"a": "a", "b": "a", "c": "c"} {
		if got, ok := Split(tip, task); !ok || got != half {
			t.Errorf("Split(%s) = %s, %v; want %s", task, got, ok, half)
		}
	}
	if _, ok := Split(tip[:1], "a"); ok {
		t.Error("a tip of one task is not shared")
	}
}
