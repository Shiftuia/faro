package agycli

import (
	"bytes"
	"encoding/json"
)

// agyErrorPrefix starts the one stderr line in which agy states why a turn failed: the prefix, then
// a JSON object.
const agyErrorPrefix = "AGY_ERROR: "

// agyError is the typed part of agy's AGY_ERROR line that faro reads.
type agyError struct {
	Status     string `json:"status"`
	ShortError string `json:"short_error"`
}

func isErrorLine(line []byte) bool { return bytes.HasPrefix(line, []byte(agyErrorPrefix)) }

// said is what the line says went wrong: its short error, or its status without one.
func (e *agyError) said() string {
	if e.ShortError != "" {
		return e.ShortError
	}
	return e.Status
}

// readErrorLine is an AGY_ERROR line read as an object with a status, nil when line is no such line
// or holds no such object.
func readErrorLine(line []byte) *agyError {
	body, ok := bytes.CutPrefix(line, []byte(agyErrorPrefix))
	if !ok {
		return nil
	}
	var read agyError
	if json.Unmarshal(body, &read) != nil || read.Status == "" {
		return nil
	}
	return &read
}
