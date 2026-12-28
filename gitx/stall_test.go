package gitx

import (
	"strconv"
	"testing"
	"time"
)

// Every part of a sample counts alone, and only a whole window without a change stalls.
func TestAWindowWithoutAnyChangeStallsGit(t *testing.T) {
	const window = 10 * time.Second
	start := time.Unix(0, 0)
	base := sample{output: 1, io: "7\x00", cpuSeconds: 1}
	for name, next := range map[string]sample{
		"nothing":          base,
		"output":           {output: 2, io: "7\x00", cpuSeconds: 1},
		"a child":          {output: 1, io: "7\x008\x00", cpuSeconds: 1},
		"an I/O counter":   {output: 1, io: "7rchar: 9\x00", cpuSeconds: 1},
		"a CPU second":     {output: 1, io: "7\x00", cpuSeconds: 2},
		"a vanished child": {output: 1, cpuSeconds: 1},
	} {
		p := progress{window: window, since: start}
		if p.stalled(start.Add(time.Second), base) || p.stalled(start.Add(window), base) {
			t.Fatalf("%s: stalled within the window of its first sample", name)
		}
		if got, want := p.stalled(start.Add(window+time.Second), next), next == base; got != want {
			t.Errorf("%s after a window: stalled %t, want %t", name, got, want)
		}
	}
}

// The CPU time of the tree counts in whole seconds, and only the tree's.
func TestATreesCPUTimeCountsInWholeSeconds(t *testing.T) {
	stat := func(pid, parent, ticks int) process {
		raw := strconv.Itoa(pid) + " (a) git (x) S " + strconv.Itoa(parent) +
			" 1 1 0 -1 0 0 0 0 0 " + strconv.Itoa(ticks) + " 1 1 1 20 0"
		p, ok := parseStat(pid, []byte(raw))
		if !ok {
			t.Fatalf("unreadable stat %q", raw)
		}
		return p
	}
	// The grandchild's pid is below its parent's; 9 is no descendant.
	got := tree(5, []process{stat(3, 8, 10), stat(5, 1, 20), stat(8, 5, 30), stat(9, 1, 40)})
	var pids []int
	var ticks uint64
	for _, p := range got {
		pids, ticks = append(pids, p.pid), ticks+p.ticks
	}
	if len(got) != 3 || pids[0] != 3 || pids[1] != 5 || pids[2] != 8 || ticks != 69 {
		t.Fatalf("tree of 5: pids %v, ticks %d, want 3 5 8 and 69", pids, ticks)
	}
}
