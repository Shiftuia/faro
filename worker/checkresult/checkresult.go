// Package checkresult holds the half of stage kind check that needs nothing beyond the standard
// library and contract, apart from worker itself: the capped combined-output writer, its
// sanitised tail, and the faro/result.check.v1 value and body a check run's exit builds.
package checkresult

import (
	"bytes"
	"encoding/json"
	"io"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

// TailBytes bounds log_tail (run-isolation: "Check output and time").
const TailBytes = 16384

const (
	// MaxFailLines and MaxFailLineChars bound the FAIL lines a check's output keeps for a result that carries them.
	MaxFailLines     = 200
	MaxFailLineChars = 1024
	// lineKeepBytes is what a line keeps while it is read: four bytes for each of the characters a fail line keeps.
	// shortcut: a line of more than 4096 bytes is judged on its first 4096, when a real one needs more.
	lineKeepBytes = 4 * MaxFailLineChars
)

// Writer caps what it writes to dst at limit bytes, reading and counting every byte past it so the
// command it drains from never blocks, and keeps the whole stream's last TailBytes bytes for Tail.
// Safe for concurrent writes, since a command's combined stdout and stderr each copy into it on
// their own goroutine.
type Writer struct {
	mu      sync.Mutex
	dst     io.Writer
	limit   int
	written int
	total   int
	ring    []byte
	// line is the unfinished line of the stream, kept to lineKeepBytes, and fails the finished FAIL lines.
	line  []byte
	fails []string
}

// NewWriter returns a Writer over dst, capped at limit bytes.
func NewWriter(dst io.Writer, limit int) *Writer {
	return &Writer{dst: dst, limit: limit}
}

func (w *Writer) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.total += len(p)
	w.appendRing(p)
	w.scanLines(p)
	var err error
	if w.written < w.limit {
		take := w.limit - w.written
		if take > len(p) {
			take = len(p)
		}
		var n int
		n, err = w.dst.Write(p[:take])
		w.written += n
	}
	return len(p), err
}

// appendRing keeps the stream's own last TailBytes bytes, whatever w.limit cuts off.
func (w *Writer) appendRing(p []byte) {
	if len(p) >= TailBytes {
		w.ring = append([]byte{}, p[len(p)-TailBytes:]...)
		return
	}
	w.ring = append(w.ring, p...)
	if len(w.ring) > TailBytes {
		w.ring = append([]byte{}, w.ring[len(w.ring)-TailBytes:]...)
	}
}

// scanLines reads every byte of the stream, past the cap included, for the lines a failing go test prints: they come
// before a long tail of other output, which log_tail alone would not show.
func (w *Writer) scanLines(p []byte) {
	for len(p) > 0 {
		i := bytes.IndexByte(p, '\n')
		if i < 0 {
			w.line = append(w.line, p[:min(len(p), lineKeepBytes-len(w.line))]...)
			return
		}
		w.line = append(w.line, p[:min(i, lineKeepBytes-len(w.line))]...)
		w.finishLine()
		p = p[i+1:]
	}
}

func (w *Writer) finishLine() {
	line := bytes.TrimSuffix(w.line, []byte{'\r'})
	if len(w.fails) < MaxFailLines && isFailLine(line) {
		w.fails = append(w.fails, cutChars(sanitise(line), MaxFailLineChars))
	}
	w.line = w.line[:0]
}

// isFailLine is whether line, past its leading spaces and tabs, starts with --- FAIL or FAIL.
func isFailLine(line []byte) bool {
	rest := bytes.TrimLeft(line, " \t")
	return bytes.HasPrefix(rest, []byte("--- FAIL")) || bytes.HasPrefix(rest, []byte("FAIL"))
}

// cutChars is s cut to its first n characters.
func cutChars(s string, n int) string {
	for i := range s {
		if n == 0 {
			return s[:i]
		}
		n--
	}
	return s
}

// FailLines are the stream's FAIL lines in order, the first MaxFailLines: a final line with no line ending counts.
// Never nil.
func (w *Writer) FailLines() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := append([]string{}, w.fails...)
	if last := bytes.TrimSuffix(w.line, []byte{'\r'}); len(out) < MaxFailLines && isFailLine(last) {
		out = append(out, cutChars(sanitise(last), MaxFailLineChars))
	}
	return out
}

// Len is every byte written to the stream, counted past the cap.
func (w *Writer) Len() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.total
}

// Truncated reports whether the stream passed the cap.
func (w *Writer) Truncated() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.total > w.limit
}

// Tail is the sanitised last bytes of the whole stream followed by note, which is no part of the stream: Len and
// Truncated count the stream alone.
func (w *Writer) Tail(note string) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return sanitise(append(slices.Clip(w.ring), note...))
}

// sanitise returns raw's valid, control-free UTF-8: every invalid byte sequence and every control
// rune but tab and newline (C0, DEL, C1) becomes one U+FFFD, cut to at most TailBytes bytes from
// its start so what remains ends on a character boundary and keeps raw's own tail.
func sanitise(raw []byte) string {
	var b strings.Builder
	for i := 0; i < len(raw); {
		r, size := utf8.DecodeRune(raw[i:])
		switch {
		case r == utf8.RuneError && size <= 1:
			b.WriteRune(utf8.RuneError)
			i++
		case r == '\t' || r == '\n':
			b.WriteRune(r)
			i += size
		case r < 0x20 || r == 0x7f || (r >= 0x80 && r <= 0x9f):
			b.WriteRune(utf8.RuneError)
			i += size
		default:
			b.WriteRune(r)
			i += size
		}
	}
	s := b.String()
	if len(s) <= TailBytes {
		return s
	}
	cut := len(s) - TailBytes
	for cut < len(s) && !utf8.RuneStart(s[cut]) {
		cut++
	}
	return s[cut:]
}

// Result builds a check run's faro/result.check.v1 value from job's published settings (argv,
// image, commit) and its command's own exit: passed exactly when exitCode is 0 and neither signal
// nor timedOut, else failed.
func Result(
	job contract.Job, exitCode *int64, signal *string, timedOut bool, outputBytes int, truncated bool, tail string,
) contract.CheckResult {
	status := contract.CheckStatusPassed
	if timedOut || signal != nil || exitCode == nil || *exitCode != 0 {
		status = contract.CheckStatusFailed
	}
	var code *contract.Int64
	if exitCode != nil {
		c := contract.Int64(*exitCode)
		code = &c
	}
	return contract.CheckResult{
		Argv:        append([]string{}, job.Dev.CheckArgv...),
		Commit:      job.Repos[0].Checkout.Commit,
		ExitCode:    code,
		Image:       job.Spec.Check.Image,
		LogTail:     tail,
		OutputBytes: outputBytes,
		Signal:      signal,
		Status:      status,
		TimedOut:    timedOut,
		Truncated:   truncated,
	}
}

// Body is result re-encoded as the generic map the event pipeline carries, its status the routing
// key an edge names.
func Body(result contract.CheckResult) (contract.EventPayloadStageRunEndedResultBody, error) {
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, err
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		return nil, err
	}
	return contract.EventPayloadStageRunEndedResultBody(body), nil
}
