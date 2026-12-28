package gitx

import (
	"bytes"
	"os"
	"slices"
	"strconv"
	"strings"
	"time"
)

// samplesPerWindow is how often a running git is looked at within one stall window.
const samplesPerWindow = 10

// ticksPerSecond is the unit of the CPU times in /proc/<pid>/stat, the same on every Linux userspace.
const ticksPerSecond = 100

// sample is what is watched of a running git: any change in it is progress. A host without /proc leaves only output.
type sample struct {
	// output is the bytes git has written to stdout and stderr.
	output int64
	// io names git and its descendants, each with its I/O counters.
	io string
	// cpuSeconds is their total CPU time in whole seconds: an idle poll loop stays below one, a delta phase does not.
	cpuSeconds uint64
}

// progress remembers when a watched git last changed.
type progress struct {
	window time.Duration
	last   sample
	since  time.Time
}

// stalled takes the sample of now and reports a whole window without any change.
func (p *progress) stalled(now time.Time, s sample) bool {
	if s != p.last {
		p.last, p.since = s, now
		return false
	}
	return now.Sub(p.since) >= p.window
}

// process is one entry of /proc.
type process struct {
	pid, parent int
	ticks       uint64
}

// sampleTree reads root and its descendants. Descendants are found by parent pid, as task/*/children depends on a
// kernel option; what cannot be read is skipped.
func sampleTree(root int, output int64) sample {
	out := sample{output: output}
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return out
	}
	var all []process
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		if raw, err := os.ReadFile("/proc/" + e.Name() + "/stat"); err == nil {
			if p, ok := parseStat(pid, raw); ok {
				all = append(all, p)
			}
		}
	}
	var counters strings.Builder
	var ticks uint64
	for _, p := range tree(root, all) {
		counters.WriteString(strconv.Itoa(p.pid))
		raw, _ := os.ReadFile("/proc/" + strconv.Itoa(p.pid) + "/io")
		counters.Write(raw)
		counters.WriteByte(0)
		ticks += p.ticks
	}
	out.io, out.cpuSeconds = counters.String(), ticks/ticksPerSecond
	return out
}

// tree is root and every descendant of it among all, by pid.
func tree(root int, all []process) []process {
	in := map[int]bool{root: true}
	// A child's pid may be below its parent's, so pass until nothing joins.
	for grew := true; grew; {
		grew = false
		for _, p := range all {
			if !in[p.pid] && in[p.parent] {
				in[p.pid], grew = true, true
			}
		}
	}
	out := slices.DeleteFunc(slices.Clone(all), func(p process) bool { return !in[p.pid] })
	slices.SortFunc(out, func(a, b process) int { return a.pid - b.pid })
	return out
}

// parseStat reads the parent and the CPU ticks, reaped children's included, of one /proc/<pid>/stat. The command
// name may hold spaces and parentheses, so the fields are counted from its last closing one.
func parseStat(pid int, raw []byte) (process, bool) {
	end := bytes.LastIndexByte(raw, ')')
	if end < 0 {
		return process{}, false
	}
	// From the state on: state ppid ... utime(11) stime cutime cstime(14).
	fields := strings.Fields(string(raw[end+1:]))
	if len(fields) < 15 {
		return process{}, false
	}
	parent, err := strconv.Atoi(fields[1])
	if err != nil {
		return process{}, false
	}
	p := process{pid: pid, parent: parent}
	for _, f := range fields[11:15] {
		n, err := strconv.ParseUint(f, 10, 64)
		if err != nil {
			return process{}, false
		}
		p.ticks += n
	}
	return p, true
}
