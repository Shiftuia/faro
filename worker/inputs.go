package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// inputsDir is the workspace directory a client-result task's files are copied into.
const inputsDir = "inputs"

// copyTaskInputs puts each input file of the job's task, read-only, at inputs/<name> of its workspace, after
// checking the stored file against the manifest's size and sha256: a file missing or changed since intake fails the
// run before any container exists. Copies, never mounts, so no host directory of the client's reaches the turn.
// Intake keeps the files at <run_root>/inputs/<task hex>/, and the run dir is <run_root>/runs/<run hex>.
func copyTaskInputs(job contract.Job) error {
	if job.Spec.Agent == nil || len(job.Spec.Agent.Task.Inputs) == 0 {
		return nil
	}
	src := filepath.Join(filepath.Dir(filepath.Dir(string(job.Paths.RunDir))), inputsDir, strings.ReplaceAll(string(job.TaskID), "-", ""))
	dst := filepath.Join(string(job.Paths.Workspace), inputsDir)
	// A claim that died half-way left a read-only directory behind: start over.
	if err := os.Chmod(dst, 0o700); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("worker: inputs: %w", err)
	}
	if err := os.RemoveAll(dst); err != nil {
		return fmt.Errorf("worker: inputs: %w", err)
	}
	if err := os.Mkdir(dst, 0o700); err != nil {
		return fmt.Errorf("worker: inputs: %w", err)
	}
	for _, in := range job.Spec.Agent.Task.Inputs {
		if err := copyInput(filepath.Join(src, string(in.Name)), filepath.Join(dst, string(in.Name)), in); err != nil {
			return fmt.Errorf("worker: input %s: %w", in.Name, err)
		}
	}
	return os.Chmod(dst, 0o500)
}

func copyInput(src, dst string, in contract.TaskInput) (err error) {
	info, err := os.Lstat(src)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	from, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = from.Close() }()
	to, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o400)
	if err != nil {
		return err
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(to, sum), from)
	if cerr := to.Close(); err == nil {
		err = cerr
	}
	switch {
	case err != nil:
		return err
	case n != int64(in.SizeBytes) || hex.EncodeToString(sum.Sum(nil)) != string(in.SHA256):
		return errors.New("changed since intake")
	}
	return nil
}
