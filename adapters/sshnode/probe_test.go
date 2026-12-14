package sshnode

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
)

var mini = contract.NodeRow{ID: "mini", Ssh: "mini-lan", CPUTokens: 8, MemMiB: 18432}

func answering(out string, err error, seen *[]string) Runner {
	return func(_ context.Context, _ string, args ...string) ([]byte, error) {
		*seen = args
		return []byte(out), err
	}
}

func TestProbeReadsTheFactsOfOneAnswer(t *testing.T) {
	var args []string
	p := WithRunner(answering("runtime_ok=1\nloadavg_1m=1.25\nmem_available_kib=15360000\ndisk_free_kib=122880000\n", nil, &args))
	got, err := p.Probe(t.Context(), mini)
	if err != nil {
		t.Fatal(err)
	}
	want := node.Facts{RuntimeOK: true, Loadavg1M: "1.25", MemAvailableMiB: 15000, DiskFreeMiB: 120000}
	if got != want {
		t.Fatalf("facts %+v, want %+v", got, want)
	}
	if joined := strings.Join(args, " "); !strings.Contains(joined, "BatchMode=yes") || !strings.Contains(joined, "-- mini-lan sh -s") {
		t.Fatalf("ssh args %q do not end the options before the alias or run sh -s", joined)
	}
}

func TestProbeReportsARuntimeThatDidNotAnswerAsAFact(t *testing.T) {
	var args []string
	p := WithRunner(answering("runtime_ok=0\nloadavg_1m=0.1\nmem_available_kib=2048\ndisk_free_kib=2048\n", nil, &args))
	got, err := p.Probe(t.Context(), mini)
	if err != nil || got.RuntimeOK {
		t.Fatalf("facts %+v, error %v, want a node that answered with its runtime down", got, err)
	}
}

func TestProbeFailsForANodeThatDoesNotAnswerOrAnswersLess(t *testing.T) {
	for name, tc := range map[string]struct {
		out string
		err error
	}{
		"ssh failed":       {err: errors.New("no route")},
		"missing key":      {out: "runtime_ok=1\nloadavg_1m=1\nmem_available_kib=1\n"},
		"negative load":    {out: "runtime_ok=1\nloadavg_1m=-1\nmem_available_kib=1\ndisk_free_kib=1\n"},
		"unreadable load":  {out: "runtime_ok=1\nloadavg_1m=NaN\nmem_available_kib=1\ndisk_free_kib=1\n"},
		"unreadable disk":  {out: "runtime_ok=1\nloadavg_1m=1\nmem_available_kib=1\ndisk_free_kib=lots\n"},
		"unreadable state": {out: "runtime_ok=maybe\nloadavg_1m=1\nmem_available_kib=1\ndisk_free_kib=1\n"},
	} {
		t.Run(name, func(t *testing.T) {
			var args []string
			if _, err := WithRunner(answering(tc.out, tc.err, &args)).Probe(t.Context(), mini); err == nil {
				t.Fatal("probe succeeded")
			}
		})
	}
}
