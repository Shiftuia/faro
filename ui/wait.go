package ui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// waitItem is a row's wait text: its first wait, relative to now, with
// every wait's absolute text kept in the title attribute (joined by "; "),
// so a row with several waits still answers "since when" on hover without
// crowding the row with one span per wait.
type waitItem struct{ Text, Title string }

// screenWait renders a row's wait: its first wait's text, relative to now,
// with every wait's absolute text in the title, so the row stays one line
// wide whatever its count of waits.
func screenWait(now time.Time, waits []contract.Wait) waitItem {
	if len(waits) == 0 {
		return waitItem{}
	}
	text, _ := renderWait(waits[0]).Relative(now)
	titles := make([]string, len(waits))
	for i, w := range waits {
		titles[i] = renderWait(w).Absolute()
	}
	return waitItem{Text: text, Title: strings.Join(titles, "; ")}
}

// waitLabel is one typed wait, split into the part of its line that never
// changes and the timestamp it names, if any.
type waitLabel struct {
	Prefix string
	At     contract.Timestamp
}

// renderWait is the one renderer for every typed wait. Its default case
// labels an unknown kind with the kind's own name rather than guessing at a
// line for it; the strict decoder should already have refused that kind
// upstream, so this is a fallback, not the normal path for one.
func renderWait(w contract.Wait) waitLabel {
	switch w.Kind {
	case contract.WaitKindPaused:
		at := timestampOrZero(w.Until)
		if at == "" {
			return waitLabel{Prefix: "paused"}
		}
		return waitLabel{Prefix: "paused until", At: at}
	case contract.WaitKindHalted:
		if at := timestampOrZero(w.Until); at != "" {
			return waitLabel{Prefix: "halted until", At: at}
		}
		return waitLabel{Prefix: "halted"}
	case contract.WaitKindAccountOff:
		return waitLabel{Prefix: "account off (" + strings.Join(keys(w.Accounts), ", ") + ")" + forModel(w)}
	case contract.WaitKindAccountSignedOut:
		return waitLabel{Prefix: "account signed out (" + strings.Join(keys(w.Accounts), ", ") + ")" + forModel(w)}
	case contract.WaitKindPriority:
		n := 0
		if w.Position != nil {
			n = *w.Position
		}
		return waitLabel{Prefix: "#" + strconv.Itoa(n) + " in queue"}
	case contract.WaitKindLanding:
		// No position: the run rides the batch in progress, behind the run that carries it.
		if w.Position == nil {
			return waitLabel{Prefix: "landing with a batch"}
		}
		return waitLabel{Prefix: "waiting to land (position " + strconv.Itoa(*w.Position) + ")"}
	case contract.WaitKindAgentSlots:
		return waitLabel{Prefix: "all slots busy (" + runsCount(len(w.Holders)) + ")"}
	case contract.WaitKindCheckCapacity:
		return waitLabel{Prefix: "no node or host capacity for the check (" + runsCount(len(w.Holders)) + ")"}
	case contract.WaitKindAccountBusy:
		return waitLabel{Prefix: "account busy (" + runsCount(len(w.Holders)) + ")" + forModel(w)}
	case contract.WaitKindModelUnroutable:
		return waitLabel{Prefix: "no enabled account serves the model" + forModel(w)}
	case contract.WaitKindRetryBackoff:
		return waitLabel{Prefix: "retry at", At: timestampOrZero(w.Until)}
	case contract.WaitKindRepoLease:
		return waitLabel{Prefix: "repo held (" + runsCount(len(w.Holders)) + ")"}
	case contract.WaitKindBrokerUnavailable:
		return waitLabel{Prefix: "no answer from host broker"}
	case contract.WaitKindBrokerWaiting:
		return waitLabel{Prefix: "waiting for host capacity"}
	default:
		return waitLabel{Prefix: string(w.Kind)}
	}
}

// forModel names the model a run that routes by a request waits for.
func forModel(w contract.Wait) string {
	if w.Model == nil {
		return ""
	}
	return " for " + string(*w.Model)
}

func runsCount(n int) string { return strconv.Itoa(n) + " runs" }

func timestampOrZero(ts *contract.Timestamp) contract.Timestamp {
	if ts == nil {
		return ""
	}
	return *ts
}

// Relative is the wait's text and title attribute on the screen: the time
// named, if any, relative to now, with the exact UTC value kept for the
// title so the owner can always see what it answers against.
func (w waitLabel) Relative(now time.Time) (text, title string) {
	if w.At == "" {
		return w.Prefix, ""
	}
	at, err := time.Parse(time.RFC3339Nano, string(w.At))
	if err != nil {
		return w.Prefix, ""
	}
	return w.Prefix + " " + relative(now, at), string(w.At)
}

// Absolute is the wait's text on the task page: the UTC value outright.
func (w waitLabel) Absolute() string {
	if w.At == "" {
		return w.Prefix
	}
	return w.Prefix + " " + string(w.At)
}

// relative is a coarse human distance between now and at: "in 2h" or "3m ago".
func relative(now, at time.Time) string {
	d := at.Sub(now)
	future := d > 0
	if !future {
		d = -d
	}
	label := roughDuration(d)
	if future {
		return "in " + label
	}
	if d < time.Minute {
		return "just now"
	}
	return label + " ago"
}

func roughDuration(d time.Duration) string {
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds", int(d/time.Second))
	case d < time.Hour:
		return fmt.Sprintf("%dm", int(d/time.Minute))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d/time.Hour))
	default:
		return fmt.Sprintf("%dd", int(d/(24*time.Hour)))
	}
}
