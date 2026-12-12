package task

import (
	"reflect"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// costInvocations returns valid invocation rows numbered from 1, one per literal; "" is an unknown (null) cost.
func costInvocations(costs ...string) []contract.Invocation {
	sha := contract.SHA256(strings.Repeat("b", 64))
	var out []contract.Invocation
	for i, c := range costs {
		inv := contract.Invocation{
			N: i + 1, Kind: contract.InvocationKindInitial, StartedAt: "2026-11-26T10:00:05Z",
			Stdout: contract.FileRef{Path: "runs/r1/inv-1.stdout", SHA256: sha, Bytes: 1},
			Stderr: contract.FileRef{Path: "runs/r1/inv-1.stderr", SHA256: sha},
		}
		if c != "" {
			d := contract.Decimal(c)
			inv.Usage.CostUSD = &d
		}
		out = append(out, inv)
	}
	return out
}

func keptCosts(invs []contract.Invocation) []string {
	out := []string{}
	for _, inv := range invs {
		if inv.Usage.CostUSD == nil {
			out = append(out, "<nil>")
			continue
		}
		out = append(out, string(*inv.Usage.CostUSD))
	}
	return out
}

// A typed -0 is kept as "0", since the cost columns refuse a leading '-'; every canonical literal and a null cost
// stay verbatim, and the caller's rows are not rewritten.
func TestTerminalMetadataStoresNegativeZeroCostAsZero(t *testing.T) {
	for _, tc := range []struct {
		in, want []string
	}{
		{[]string{"-0"}, []string{"0"}},
		{[]string{"-0.0"}, []string{"0"}},
		{[]string{"-0e3"}, []string{"0"}},
		{[]string{"0", "0.91", "0e3", "12.5E-2"}, []string{"0", "0.91", "0e3", "12.5E-2"}},
		{[]string{""}, []string{"<nil>"}},
		{[]string{"0.5", "-0", "", "2"}, []string{"0.5", "0", "<nil>", "2"}},
	} {
		in := costInvocations(tc.in...)
		kept, _, allValid := sanitizeTerminalMetadata(in, nil)
		if !allValid {
			t.Errorf("costs %q: metadata judged invalid", tc.in)
		}
		if got := keptCosts(kept); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("costs %q: kept %q, want %q", tc.in, got, tc.want)
		}
		if got := keptCosts(in); !reflect.DeepEqual(got, keptCosts(costInvocations(tc.in...))) {
			t.Errorf("costs %q: the caller's rows were rewritten to %q", tc.in, got)
		}
	}
}

// A negative cost or one longer than the 32-byte column is invalid invocation metadata: that row alone is dropped,
// the valid rows and the transcript are kept, and the run's metadata is judged invalid (a protocol_error).
func TestTerminalMetadataDropsANegativeOrOverLongCostRow(t *testing.T) {
	exact := "0." + strings.Repeat("1", 30)
	over := exact + "1"
	transcript := &contract.TranscriptRef{
		Path: "/home/faro/.claude/projects/r1/session.jsonl", SHA256: contract.SHA256(strings.Repeat("c", 64)), Bytes: 10,
	}
	for _, tc := range []struct {
		in       []string
		want     []string
		allValid bool
	}{
		{[]string{"0.1", "-0.5"}, []string{"0.1"}, false},
		{[]string{"0.1", "-1"}, []string{"0.1"}, false},
		{[]string{"0.1", "-0.000001"}, []string{"0.1"}, false},
		{[]string{"0.91", over, "0.5"}, []string{"0.91", "0.5"}, false},
		{[]string{over}, []string{}, false},
		{[]string{"0." + strings.Repeat("1", 398)}, []string{}, false},
		{[]string{exact}, []string{exact}, true},
	} {
		kept, keptTranscript, allValid := sanitizeTerminalMetadata(costInvocations(tc.in...), transcript)
		if allValid != tc.allValid {
			t.Errorf("costs %q: allValid = %v, want %v", tc.in, allValid, tc.allValid)
		}
		if got := keptCosts(kept); !reflect.DeepEqual(got, tc.want) {
			t.Errorf("costs %q: kept %q, want %q", tc.in, got, tc.want)
		}
		if keptTranscript == nil || *keptTranscript != *transcript {
			t.Errorf("costs %q: transcript = %+v, want it kept", tc.in, keptTranscript)
		}
	}
	kept, _, _ := sanitizeTerminalMetadata(costInvocations("0.91", over, "0.5"), nil)
	if len(kept) != 2 || kept[0].N != 1 || kept[1].N != 3 {
		t.Errorf("kept invocation numbers of %+v, want 1 and 3", kept)
	}
}
