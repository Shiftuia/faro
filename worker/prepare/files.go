package prepare

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Shiftuia/faro/contract/decode"
)

// stagedPrefix starts the name of a file that is still being written.
const stagedPrefix = ".tmp-"

// errCorrupt marks a run file that exists and cannot be understood.
var errCorrupt = errors.New("corrupt run file")

func encode(v any) ([]byte, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return nil, fmt.Errorf("worker/prepare: encode: %w", err)
	}
	return raw, nil
}

// parse reads one JSON document of a run file, keeping numbers verbatim and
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
		return false, fmt.Errorf("worker/prepare: %w", err)
	}
	if err := parse(raw, v); err != nil {
		return true, fmt.Errorf("worker/prepare: %s: %w: %w", path, errCorrupt, err)
	}
	return true, nil
}

func exists(path string) (bool, error) {
	_, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("worker/prepare: %w", err)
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
		return errors.Join(fmt.Errorf("worker/prepare: %w", err), os.Remove(tmp))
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
		return fmt.Errorf("worker/prepare: %w", err)
	}
	return syncDir(filepath.Dir(path))
}

// stage writes data to a synced temp file beside path and returns its name.
func stage(path string, data []byte) (string, error) {
	tmp, err := os.CreateTemp(filepath.Dir(path), stagedPrefix+"*")
	if err != nil {
		return "", fmt.Errorf("worker/prepare: %w", err)
	}
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return "", errors.Join(fmt.Errorf("worker/prepare: %s: %w", path, err), os.Remove(tmp.Name()))
	}
	return tmp.Name(), nil
}

func syncDir(dir string) error {
	open, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("worker/prepare: %w", err)
	}
	return errors.Join(open.Sync(), open.Close())
}

func decodeAs[T any](schema string, raw []byte) (T, error) {
	var zero T
	decoded, err := decode.Decode(schema, raw)
	if err != nil {
		return zero, err
	}
	typed, ok := decoded.(*T)
	if !ok {
		return zero, errors.New("worker/prepare: " + schema + ": unexpected decoded type")
	}
	return *typed, nil
}
