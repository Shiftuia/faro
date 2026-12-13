package codexcli

import (
	"bufio"
	"bytes"
	"encoding/json"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// The CLI's `exec --json` stream carries no rate limits; its token_count events, with the
// primary and secondary usage windows, are written to the thread's rollout only. The window
// lengths below are the plan windows the CLI reports them under, named as the Claude CLI names
// its own.
const (
	fiveHourMinutes = 300
	sevenDayMinutes = 10080
	// rolloutScanLimit bounds the bytes of one turn's rollout tail that are read for snapshots.
	rolloutScanLimit = 64 << 20
	// maxUsedPct is the largest share the contract's used_pct holds.
	maxUsedPct = 1000
)

// rolloutWindow is one window of a token_count event's rate_limits.
type rolloutWindow struct {
	UsedPercent   *float64 `json:"used_percent"`
	WindowMinutes int      `json:"window_minutes"`
	ResetsAt      int64    `json:"resets_at"`
}

// rolloutLimits reads the usage windows of the last token_count snapshot the turn appended to
// the rollout at path after the first before bytes. Nothing before that offset is read: an
// earlier turn's snapshot is never this turn's observation. nil when the turn recorded none.
func rolloutLimits(home, path string, before int64) []contract.LimitWindow {
	rel, err := filepath.Rel(home, path)
	if err != nil || !filepath.IsLocal(rel) {
		return nil
	}
	root, err := os.OpenRoot(home)
	if err != nil {
		return nil
	}
	defer func() { _ = root.Close() }()
	file, err := root.Open(rel)
	if err != nil {
		return nil
	}
	defer func() { _ = file.Close() }()
	if _, err := file.Seek(before, io.SeekStart); err != nil {
		return nil
	}
	var last []byte
	lines := bufio.NewReader(io.LimitReader(file, rolloutScanLimit))
	for {
		line, err := lines.ReadBytes('\n')
		if bytes.Contains(line, []byte(`"rate_limits":{`)) {
			last = line
		}
		if err != nil {
			break
		}
	}
	return snapshotWindows(last)
}

// snapshotWindows turns one rollout line into windows, nil for a line that is no usable
// snapshot.
func snapshotWindows(line []byte) []contract.LimitWindow {
	var event struct {
		Type    string `json:"type"`
		Payload struct {
			Type       string `json:"type"`
			RateLimits *struct {
				Primary   *rolloutWindow `json:"primary"`
				Secondary *rolloutWindow `json:"secondary"`
			} `json:"rate_limits"`
		} `json:"payload"`
	}
	if err := json.Unmarshal(line, &event); err != nil || event.Payload.Type != "token_count" || event.Payload.RateLimits == nil {
		return nil
	}
	var windows []contract.LimitWindow
	for _, w := range []*rolloutWindow{event.Payload.RateLimits.Primary, event.Payload.RateLimits.Secondary} {
		if entry, ok := w.entry(); ok {
			windows = append(windows, entry)
		}
	}
	return windows
}

// entry is the window as the contract names it; false for one of a length this build names no
// window for, or with no usable share.
func (w *rolloutWindow) entry() (contract.LimitWindow, bool) {
	if w == nil || w.UsedPercent == nil || *w.UsedPercent < 0 || *w.UsedPercent > maxUsedPct || math.IsNaN(*w.UsedPercent) {
		return contract.LimitWindow{}, false
	}
	name := ""
	switch w.WindowMinutes {
	case fiveHourMinutes:
		name = "five_hour"
	case sevenDayMinutes:
		name = "seven_day"
	default:
		return contract.LimitWindow{}, false
	}
	status := contract.LimitWindowStatusAllowed
	if *w.UsedPercent >= 100 {
		status = contract.LimitWindowStatusRejected
	}
	pct := contract.Decimal(strconv.FormatFloat(math.Round(*w.UsedPercent*10)/10, 'f', -1, 64))
	entry := contract.LimitWindow{Window: name, Status: &status, UsedPct: &pct}
	if w.ResetsAt > 0 {
		at := contract.Timestamp(time.Unix(w.ResetsAt, 0).UTC().Format(time.RFC3339))
		entry.ResetsAt = &at
	}
	return entry, true
}
