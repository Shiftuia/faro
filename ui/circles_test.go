package ui

import (
	"maps"
	"math"
	"os"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// TestCircleStateMapsEveryNode pins which circle class each pipeline node
// gets: the open gate's kind on its stage first, then the run state, then
// whether the task has ended. A run with no lease granted yet (waiting, or
// starting while the broker queues its request) waits for resources; only a
// waiting run that follows a failed attempt waits to retry.
func TestCircleStateMapsEveryNode(t *testing.T) {
	stage := contract.Key("check")
	other := contract.Key("implement")
	runState := func(s contract.StageRunState) *contract.StageRunState { return &s }
	transient := contract.FailureClass("transient")
	decision := &contract.TaskSummaryOpenGate{Kind: contract.GateKindDecision, Stage: &stage}
	failure := &contract.TaskSummaryOpenGate{Kind: contract.GateKindFailure, Stage: &stage}
	elsewhere := &contract.TaskSummaryOpenGate{Kind: contract.GateKindDecision, Stage: &other}
	for _, c := range []struct {
		name     string
		state    *contract.StageRunState
		attempt  int
		failed   *contract.FailureClass
		gate     *contract.TaskSummaryOpenGate
		terminal bool
		want     string
	}{
		{"decision gate on the stage", runState(contract.StageRunStateSucceeded), 1, nil, decision, false, "gate"},
		{"failure gate on the stage", runState(contract.StageRunStateFailed), 1, &transient, failure, false, "gatefail"},
		{"decision gate on a waiting stage", runState(contract.StageRunStateWaiting), 1, nil, decision, false, "gate"},
		{"gate on another stage", runState(contract.StageRunStateSucceeded), 1, nil, elsewhere, false, "done"},
		{"running", runState(contract.StageRunStateRunning), 1, nil, nil, false, "run"},
		{"stopping", runState(contract.StageRunStateStopping), 1, nil, nil, false, "run"},
		{"running a retry", runState(contract.StageRunStateRunning), 2, &transient, nil, false, "run"},
		{"waiting for its first lease", runState(contract.StageRunStateWaiting), 1, nil, nil, false, "wait"},
		{"waiting again after a declined placement", runState(contract.StageRunStateWaiting), 2, nil, nil, false, "wait"},
		{"starting while the broker queues its request", runState(contract.StageRunStateStarting), 1, nil, nil, false, "wait"},
		{"starting a retry past its backoff", runState(contract.StageRunStateStarting), 2, &transient, nil, false, "wait"},
		{"waiting after a failed attempt", runState(contract.StageRunStateWaiting), 2, &transient, nil, false, "retry"},
		{"succeeded", runState(contract.StageRunStateSucceeded), 1, nil, nil, false, "done"},
		{"succeeded after a failed attempt", runState(contract.StageRunStateSucceeded), 2, &transient, nil, false, "done"},
		{"failed", runState(contract.StageRunStateFailed), 1, &transient, nil, false, "fail"},
		{"stopped", runState(contract.StageRunStateStopped), 1, nil, nil, false, "skip"},
		{"unrun on a closed task", nil, 0, nil, nil, true, "skip"},
		{"unrun on an open task", nil, 0, nil, nil, false, "pending"},
	} {
		node := contract.PipelineNode{Stage: stage, Attempt: c.attempt, State: c.state, LastFailureClass: c.failed}
		var kind contract.GateKind
		if c.gate != nil {
			kind = c.gate.Kind
		}
		if got := circleState(node, c.gate, kind, c.terminal); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// TestWaitingCircleIsItsOwnLegendState pins the 'wait' circle: a legend
// state of its own, named as waiting for resources, apart from running,
// retry and pending.
func TestWaitingCircleIsItsOwnLegendState(t *testing.T) {
	var wait *circleView
	legend := legendCircles()
	for i := range legend {
		if legend[i].State == "wait" {
			wait = &legend[i]
		}
	}
	if wait == nil {
		t.Fatalf("the legend has no wait state: %v", legend)
	}
	if wait.Label != "waiting for resources" {
		t.Errorf("the wait state reads %q, want %q", wait.Label, "waiting for resources")
	}
	for _, s := range []string{"run", "retry", "pending"} {
		if stateWords[s] == wait.Label {
			t.Errorf("%s reads the same as wait: %q", s, wait.Label)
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

// TestRunCircleSpinsUnlessMotionIsReduced pins the running circle: a rule
// of .node-run (or its pseudo-element) animates it by a continuous, linear
// rotation that never changes its opacity, so it spins rather than blinks,
// and under prefers-reduced-motion the same selector stops animating.
func TestRunCircleSpinsUnlessMotionIsReduced(t *testing.T) {
	raw, err := os.ReadFile("static/faro.css")
	if err != nil {
		t.Fatal(err)
	}
	rules, keyframes := parseSheet(string(raw), "")
	spinning := ""
	for _, r := range rules {
		anim, ok := r.decls["animation"]
		if r.media != "" || !ok || !runSelector(r.selector) {
			continue
		}
		for _, word := range strings.Fields(anim) {
			frames, named := keyframes[word]
			if !named {
				continue
			}
			if !strings.Contains(frames, "rotate(") {
				t.Errorf("%s animates by %s, which does not rotate: %s", r.selector, word, frames)
			}
			if strings.Contains(frames, "opacity") {
				t.Errorf("%s animates the opacity of %s, so it blinks: %s", word, r.selector, frames)
			}
			spinning = r.selector
		}
		if spinning == r.selector && (!strings.Contains(anim, "infinite") || !strings.Contains(anim, "linear")) {
			t.Errorf("%s spins %q, not continuously at a constant speed", r.selector, anim)
		}
	}
	if spinning == "" {
		t.Fatal("no .node-run rule animates the running circle by a @keyframes rotation")
	}
	stilled := false
	for _, r := range rules {
		if r.selector == spinning && strings.Contains(r.media, "prefers-reduced-motion: reduce") &&
			(r.decls["animation"] == "none" || r.decls["animation-name"] == "none") {
			stilled = true
		}
	}
	if !stilled {
		t.Errorf("prefers-reduced-motion does not set %s's animation to none", spinning)
	}
}

// TestWaitCircleHasItsOwnShape pins that the wait circle differs from the
// run, retry and pending circles in shape, not only in colour: its rule's
// declarations, its --node colour aside, are not theirs.
func TestWaitCircleHasItsOwnShape(t *testing.T) {
	raw, err := os.ReadFile("static/faro.css")
	if err != nil {
		t.Fatal(err)
	}
	rules, _ := parseSheet(string(raw), "")
	shape := func(state string) string {
		var parts []string
		for _, r := range rules {
			if r.media != "" || r.selector != ".node-"+state {
				continue
			}
			for prop, value := range r.decls {
				if prop != "--node" {
					parts = append(parts, prop+":"+value)
				}
			}
		}
		slices.Sort(parts)
		return strings.Join(parts, ";")
	}
	wait := shape("wait")
	if wait == "" {
		t.Fatal(".node-wait declares no shape")
	}
	for _, other := range []string{"run", "retry", "pending"} {
		if shape(other) == wait {
			t.Errorf("wait and %s share one shape: %s", other, wait)
		}
	}
}

// sheetRule is one selector of a style rule with its declarations and the
// @media prelude around it ("" at top level).
type sheetRule struct {
	media, selector string
	decls           map[string]string
}

// parseSheet splits a stylesheet into its rules, one per selector, and its
// @keyframes bodies by name; comments are dropped.
func parseSheet(css, media string) ([]sheetRule, map[string]string) {
	for {
		open := strings.Index(css, "/*")
		end := strings.Index(css, "*/")
		if open < 0 || end < open {
			break
		}
		css = css[:open] + css[end+2:]
	}
	var rules []sheetRule
	frames := map[string]string{}
	for {
		open := strings.IndexByte(css, '{')
		if open < 0 {
			return rules, frames
		}
		end, depth := open, 0
		for ; end < len(css); end++ {
			if css[end] == '{' {
				depth++
			} else if css[end] == '}' {
				depth--
				if depth == 0 {
					break
				}
			}
		}
		prelude, body := strings.TrimSpace(css[:open]), css[open+1:min(end, len(css))]
		css = css[min(end+1, len(css)):]
		switch {
		case strings.HasPrefix(prelude, "@keyframes"):
			frames[strings.TrimSpace(strings.TrimPrefix(prelude, "@keyframes"))] = body
		case strings.HasPrefix(prelude, "@media"):
			inner, innerFrames := parseSheet(body, prelude)
			rules = append(rules, inner...)
			maps.Copy(frames, innerFrames)
		default:
			decls := map[string]string{}
			for decl := range strings.SplitSeq(body, ";") {
				if prop, value, ok := strings.Cut(decl, ":"); ok {
					decls[strings.TrimSpace(prop)] = strings.TrimSpace(value)
				}
			}
			for sel := range strings.SplitSeq(prelude, ",") {
				rules = append(rules, sheetRule{media: media, selector: strings.TrimSpace(sel), decls: decls})
			}
		}
	}
}

// runSelector reports a selector naming the running circle itself or one of
// its pseudo-elements.
func runSelector(selector string) bool {
	rest, ok := strings.CutPrefix(selector, ".node-run")
	return ok && (rest == "" || strings.HasPrefix(rest, ":"))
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
