package worker

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Shiftuia/faro/contract"
)

// The files of a run directory.
const (
	jobFile      = "job.json"
	promptFile   = "prompt.md"
	launchFile   = "launch.json"
	execFile     = "exec.json"
	resultFile   = "result.json"
	exitFile     = "exit.json"
	manifestFile = "manifest.json"
	closedFile   = "closed.json"
	tempFile     = "temp.json"
	checkoutFile = "checkout.json"
)

// stagedPrefix starts the name of a file that is still being written.
const stagedPrefix = ".tmp-"

// closedRecord marks a run directory that no payload may enter any more.
type closedRecord struct {
	ClosedAt contract.Timestamp `json:"closed_at"`
}

// launchRecord keeps what the wrapper's exit statuses mean for this unit.
type launchRecord struct {
	Exits map[int]contract.FailureClass `json:"exits"`
}

// execRecord is the evidence that the payload was entered, written before the
// first CLI process.
type execRecord struct {
	Pid          int                `json:"pid"`
	PidStartTime int                `json:"pid_start_time"`
	BootID       string             `json:"boot_id"`
	StartedAt    contract.Timestamp `json:"started_at"`
}

// exitRecord is what the payload's CLI processes left: one invocation each, and
// the typed failure of the last one.
type exitRecord struct {
	Invocations []contract.Invocation                      `json:"invocations"`
	Failure     *contract.EventPayloadStageRunEndedFailure `json:"failure"`
	// Watchdog is why the payload ended a CLI process itself, if it did.
	Watchdog     Watchdog                `json:"watchdog,omitempty"`
	Warnings     []Warning               `json:"warnings,omitempty"`
	LimitWindows []contract.LimitWindow  `json:"limit_windows,omitempty"`
	Transcript   *contract.TranscriptRef `json:"transcript,omitempty"`
	// Interrupted marks the record of a payload that came to no outcome: one that
	// was stopped, or one still in a repair turn. Its run ends as a vanished
	// payload's does, with the usage here.
	Interrupted bool `json:"interrupted,omitempty"`
}

func encode(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("worker: encode: %w", err)
	}
	return raw, nil
}

// parse reads one JSON document of a worker file, keeping numbers verbatim and
// refusing members it does not know.
func parse(raw []byte, v any) error {
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return errors.New("trailing data")
	}
	return nil
}

// readJSON reads a run file into v. It reports false for a file that does not
// exist, and fails on one it cannot read as written.
func readJSON(path string, v any) (bool, error) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("worker: %w", err)
	}
	if err := parse(raw, v); err != nil {
		return true, fmt.Errorf("worker: %s: %w: %w", path, errCorrupt, err)
	}
	return true, nil
}

// errCorrupt marks a run file that exists and cannot be understood.
var errCorrupt = errors.New("corrupt run file")

func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("worker: %w", err)
	}
	return true, nil
}

func writeJSON(path string, v any) error {
	raw, err := encode(v)
	if err != nil {
		return err
	}
	return writeFile(path, raw)
}

// writeFile replaces path through a synced 0600 temp file and a rename.
func writeFile(path string, data []byte) error {
	tmp, err := stage(path, data)
	if err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return errors.Join(fmt.Errorf("worker: %w", err), os.Remove(tmp))
	}
	return syncDir(filepath.Dir(path))
}

// createFile writes path whole, failing if it already exists.
func createFile(path string, data []byte) (err error) {
	tmp, err := stage(path, data)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(tmp)) }()
	if err := os.Link(tmp, path); err != nil {
		return fmt.Errorf("worker: %w", err)
	}
	return syncDir(filepath.Dir(path))
}

// stage writes data to a synced temp file beside path and returns its name.
func stage(path string, data []byte) (string, error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), stagedPrefix+"*")
	if err != nil {
		return "", fmt.Errorf("worker: %w", err)
	}
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return "", errors.Join(fmt.Errorf("worker: %s: %w", path, err), os.Remove(tmp.Name()))
	}
	return tmp.Name(), nil
}

func syncDir(dir string) error {
	open, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("worker: %w", err)
	}
	return errors.Join(open.Sync(), open.Close())
}

func digest(data []byte) contract.SHA256 {
	sum := sha256.Sum256(data)
	return contract.SHA256(hex.EncodeToString(sum[:]))
}
