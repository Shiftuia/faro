package claudecli

import (
	"encoding/json"
	"fmt"
	"math"
	"slices"

	"github.com/Shiftuia/faro/worker"
)

// wait is one tool call the CLI sent heartbeats for. It keeps the tool's name, never its input,
// which may hold a secret.
type wait struct {
	id, tool string
	seconds  int
	finished bool
}

// waits are the calls that ran long enough for a heartbeat, in the order each first sent one.
type waits []wait

func (w waits) find(id string) int {
	return slices.IndexFunc(w, func(c wait) bool { return c.id == id })
}

// beat keeps the longest elapsed time a call's heartbeats gave.
func (w *waits) beat(event map[string]json.RawMessage) {
	id, raw := text(event["tool_use_id"]), event["elapsed_time_seconds"]
	var elapsed float64
	if id == "" || absent(raw) || json.Unmarshal(raw, &elapsed) != nil || elapsed < 0 || elapsed > math.MaxInt32 {
		return
	}
	i := w.find(id)
	if i < 0 {
		i = len(*w)
		call := wait{id: id}
		if name := text(event["tool_name"]); worker.Printable(name, 64) {
			call.tool = name
		}
		*w = append(*w, call)
	}
	(*w)[i].seconds = max((*w)[i].seconds, int(math.Round(elapsed)))
}

// finish marks the calls a user message returns the results of.
func (w waits) finish(message map[string]json.RawMessage) {
	var blocks []struct {
		Type      string `json:"type"`
		ToolUseID string `json:"tool_use_id"`
	}
	if json.Unmarshal(message["content"], &blocks) != nil {
		return
	}
	for _, b := range blocks {
		if i := w.find(b.ToolUseID); b.Type == "tool_result" && i >= 0 {
			w[i].finished = true
		}
	}
}

// summary is what a watchdog's detail says the turn waited on, empty without a heartbeat. The
// total stands beside the running call because in a chain of waits the last one looks harmless.
func (w waits) summary() string {
	if len(w) == 0 {
		return ""
	}
	total, running := 0, -1
	for i, c := range w {
		total += c.seconds
		if !c.finished && (running < 0 || c.seconds > w[running].seconds) {
			running = i
		}
	}
	out := fmt.Sprintf(": long tool calls %d, %ds in all", len(w), total)
	if running < 0 {
		return out
	}
	tool := w[running].tool
	if tool == "" {
		tool = "a call"
	}
	return out + fmt.Sprintf(", %s still running after %ds", tool, w[running].seconds)
}
