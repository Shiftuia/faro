package step12_test

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// budgetPlaceholder is what an answer line asks the owner to replace with the seconds to extend by.
const budgetPlaceholder = "<seconds>"

// copyLine is the answer line the task page offers for option of a gate of kind: the option's table entry decides
// whether it carries --extend-budget-s with the placeholder.
func copyLine(t *testing.T, kind contract.GateKind, gate contract.UUID, option contract.Key) string {
	t.Helper()
	spec, ok := contract.GateKindTable(kind)
	if !ok {
		t.Fatalf("no gate kind table entry for %s", kind)
	}
	line := answerLine(gate, option)
	for _, fo := range spec.FixedOptions {
		if fo.ID == option && fo.NeedsExtendBudgetS {
			line += " --extend-budget-s " + budgetPlaceholder
		}
	}
	return line
}

// Task 5559 AC-1. The task page's copyable line for an option whose gate kind table entry needs extend_budget_s
// (a failure gate's extend_budget) ends in `--extend-budget-s <seconds>`, every other option's line is the bare
// command, and each line, its placeholder filled, is a command `faro gate answer` accepts and sends.
func TestUITaskGateLineCarriesExtendBudgetSeconds(t *testing.T) {
	f := pipelineFixture(t)
	f.devTask(t, 74, "running", devRun{stage: "implement", attempt: 1, state: "failed", failure: "transient", end: time.Minute})
	gateID := f.openGate(t, 74, "failure", 740, gateTime)
	h := f.screen(at(plus(time.Hour)))

	failure := example[contract.GateRecord](t, "gate.failure")
	extends := false
	gate := byID(t, byID(t, page(t, h, "/ui/tasks/"+id(74), http.StatusOK), "live"), "gate")
	options := withClass(gate, "option")
	want(t, len(options), len(failure.Options))
	for i, o := range failure.Options {
		line := copyLine(t, failure.Kind, gateID, o.ID)
		extends = extends || strings.Contains(line, "--extend-budget-s")
		codes := named(options[i], "code")
		if len(codes) != 1 || visible(codes[0]) != line {
			t.Errorf("option %s: copyable lines %q, want exactly %q", o.ID, codes, line)
			continue
		}
		args := strings.Fields(strings.ReplaceAll(visible(codes[0]), budgetPlaceholder, "1800"))
		l := &loopback{h: &answerRecorder{}}
		if status, _, errOut := run(t, l, token, args[1:]...); status != 0 || len(l.seen) != 1 {
			t.Errorf("option %s: the copied line %q exits %d (stderr %q) after %d requests, want 0 after 1",
				o.ID, line, status, errOut, len(l.seen))
		}
	}
	if !extends {
		t.Fatal("the failure gate example offers no option that needs extend_budget_s")
	}
}
