package agycli

import (
	"bytes"
	"encoding/json"
	"io"
	"sync"
)

// agyErrorPrefix starts the one stderr line in which agy states why a turn failed: the prefix, then
// a JSON object.
const agyErrorPrefix = "AGY_ERROR: "

// maxErrorLineBytes bounds the line held to be read: a longer one is no AGY_ERROR line, as a line
// of that size is log noise.
const maxErrorLineBytes = 16 << 10

// agyError is the typed part of agy's AGY_ERROR line that faro reads.
type agyError struct {
	Status     string `json:"status"`
	ShortError string `json:"short_error"`
}

// errorTail passes agy's stderr on to keep, unchanged, and holds the last line that starts with
// the AGY_ERROR prefix, so that the run's own stderr is read once, in bounded memory, whatever
// size it grows to.
type errorTail struct {
	keep io.Writer

	mu      sync.Mutex
	partial []byte
	tooLong bool
	last    []byte
}

var _ io.Writer = (*errorTail)(nil)

func (e *errorTail) Write(p []byte) (int, error) {
	n, err := e.keep.Write(p)
	e.mu.Lock()
	defer e.mu.Unlock()
	for _, b := range p[:n] {
		if b == '\n' {
			if !e.tooLong && bytes.HasPrefix(e.partial, []byte(agyErrorPrefix)) {
				e.last = append(e.last[:0], e.partial[len(agyErrorPrefix):]...)
			}
			e.partial, e.tooLong = e.partial[:0], false
			continue
		}
		if len(e.partial) >= maxErrorLineBytes {
			e.tooLong = true
			continue
		}
		e.partial = append(e.partial, b)
	}
	return n, err
}

// explained is agy's last AGY_ERROR line read as an object with a status, nil when there is none
// or it is no such object.
func (e *errorTail) explained() *agyError {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.last == nil {
		return nil
	}
	var line agyError
	if json.Unmarshal(e.last, &line) != nil || line.Status == "" {
		return nil
	}
	return &line
}
