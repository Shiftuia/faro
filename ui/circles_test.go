package ui

import (
	"math"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// TestCircleStateMapsEveryNode pins which circle class each pipeline node
// gets: the open gate's kind on its stage first, then the run state, then
// whether the task has ended.
func TestCircleStateMapsEveryNode(t *testing.T) {
	stage := contract.Key("check")
	other := contract.Key("implement")
	runState := func(s contract.StageRunState) *contract.StageRunState { return &s }
	decision := &contract.TaskSummaryOpenGate{Kind: contract.GateKindDecision, Stage: &stage}
	failure := &contract.TaskSummaryOpenGate{Kind: contract.GateKindFailure, Stage: &stage}
	elsewhere := &contract.TaskSummaryOpenGate{Kind: contract.GateKindDecision, Stage: &other}
	for _, c := range []struct {
		name     string
		state    *contract.StageRunState
		gate     *contract.TaskSummaryOpenGate
		terminal bool
		want     string
	}{
		{"decision gate on the stage", runState(contract.StageRunStateSucceeded), decision, false, "gate"},
		{"failure gate on the stage", runState(contract.StageRunStateFailed), failure, false, "gatefail"},
		{"gate on another stage", runState(contract.StageRunStateSucceeded), elsewhere, false, "done"},
		{"running", runState(contract.StageRunStateRunning), nil, false, "run"},
		{"starting", runState(contract.StageRunStateStarting), nil, false, "run"},
		{"stopping", runState(contract.StageRunStateStopping), nil, false, "run"},
		{"waiting", runState(contract.StageRunStateWaiting), nil, false, "retry"},
		{"succeeded", runState(contract.StageRunStateSucceeded), nil, false, "done"},
		{"failed", runState(contract.StageRunStateFailed), nil, false, "fail"},
		{"stopped", runState(contract.StageRunStateStopped), nil, false, "skip"},
		{"unrun on a closed task", nil, nil, true, "skip"},
		{"unrun on an open task", nil, nil, false, "pending"},
	} {
		node := contract.PipelineNode{Stage: stage, Attempt: 1, State: c.state}
		var kind contract.GateKind
		if c.gate != nil {
			kind = c.gate.Kind
		}
		if got := circleState(node, c.gate, kind, c.terminal); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestLegendLabelsAreUniquePerState pins the legend: every state once, each
// with its own label, the two gate states told apart.
func TestLegendLabelsAreUniquePerState(t *testing.T) {
	legend := legendCircles()
	if len(legend) != len(circleStates) {
		t.Fatalf("legend has %d entries, want %d", len(legend), len(circleStates))
	}
	seen := map[string]string{}
	for i, c := range legend {
		if c.State != circleStates[i] {
			t.Errorf("legend entry %d is %q, want %q", i, c.State, circleStates[i])
		}
		if c.Label == "" {
			t.Errorf("%s has no label", c.State)
		}
		if prev, ok := seen[c.Label]; ok {
			t.Errorf("%s and %s share the label %q", prev, c.State, c.Label)
		}
		seen[c.Label] = c.State
	}
	if !strings.Contains(stateWords["gate"], "decision") || !strings.Contains(stateWords["gatefail"], "failed") {
		t.Errorf("gate labels %q and %q do not say what the owner is asked", stateWords["gate"], stateWords["gatefail"])
	}
}

// minNodeDistance is the least RGB distance between two states' colours;
// the old teal gate and green done were 66 apart and read as one.
const minNodeDistance = 100

// TestStageColoursAreFarApart pins that each circle state's --node colour
// in the stylesheet is its own and far from every other state's.
func TestStageColoursAreFarApart(t *testing.T) {
	raw, err := os.ReadFile("static/faro.css")
	if err != nil {
		t.Fatal(err)
	}
	colours := map[string][3]float64{}
	for _, s := range circleStates {
		rgb, ok := nodeColour(string(raw), s)
		if !ok {
			t.Fatalf(".node-%s declares no --node #rrggbb colour", s)
		}
		colours[s] = rgb
	}
	for i, a := range circleStates {
		for _, b := range circleStates[i+1:] {
			ca, cb := colours[a], colours[b]
			d := math.Sqrt((ca[0]-cb[0])*(ca[0]-cb[0]) + (ca[1]-cb[1])*(ca[1]-cb[1]) + (ca[2]-cb[2])*(ca[2]-cb[2]))
			if d < minNodeDistance {
				t.Errorf("%s and %s colours are %.0f apart, want at least %d", a, b, d, minNodeDistance)
			}
		}
	}
}

// nodeColour is the --node colour of the rule ".node-<state> {...}".
func nodeColour(css, state string) ([3]float64, bool) {
	for rest := css; ; {
		at := strings.Index(rest, ".node-"+state+" {")
		if at < 0 {
			return [3]float64{}, false
		}
		rest = rest[at:]
		rule := rest[:strings.IndexByte(rest, '}')]
		rest = rest[len(rule):]
		_, value, ok := strings.Cut(rule, "--node:")
		if !ok {
			continue
		}
		value, _, _ = strings.Cut(value, ";")
		hex := strings.TrimPrefix(strings.TrimSpace(value), "#")
		n, err := strconv.ParseUint(hex, 16, 32)
		if len(hex) != 6 || err != nil {
			return [3]float64{}, false
		}
		return [3]float64{float64(n >> 16), float64(n >> 8 & 0xff), float64(n & 0xff)}, true
	}
}

// TestRunningPhraseShowsElapsedSinceStart pins Now's running time: the time
// from the run's since to the screen's now, not running_s, which is only
// settled when the run ends.
func TestRunningPhraseShowsElapsedSinceStart(t *testing.T) {
	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	ago := func(d time.Duration) contract.Timestamp {
		return contract.Timestamp(now.Add(-d).Format(time.RFC3339Nano))
	}
	for _, c := range []struct {
		since    contract.Timestamp
		runningS int
		want     string
	}{
		{ago(0), 0, "check running 0s"},
		{ago(42 * time.Second), 0, "check running 42s"},
		{ago(3*time.Minute + 59*time.Second), 0, "check running 3m"},
		{ago(5 * time.Hour), 0, "check running 5h"},
		{ago(-time.Minute), 0, "check running 0s"},
		{"not a time", 75, "check running 1m"},
	} {
		run := contract.QueueStageRunsElem{
			TaskID: "t", Stage: "check", Kind: contract.StageKindCheck,
			State: contract.ActiveStageRunStateRunning, Since: c.since, RunningS: c.runningS,
		}
		task := contract.TaskSummary{ID: "t", State: contract.TaskStateRunning}
		if got := nowItemOf(task, []contract.QueueStageRunsElem{run}, now).Phrase; got != c.want {
			t.Errorf("since %s: %q, want %q", c.since, got, c.want)
		}
	}
}
