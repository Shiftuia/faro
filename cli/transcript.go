package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"path/filepath"
	"strconv"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/transcripts"
)

// runTranscript prints a stage run's transcript, or with --inv N the stdout of its
// invocation N, read on this host: from the transcript store, or from the raw file
// of a run that ended before the store. Bytes that fail their recorded digest are
// never printed.
func runTranscript(ctx context.Context, args []string, env Env) int {
	id, inv, err := parseTranscript(args)
	if err != nil {
		var u errUsage
		if errors.As(err, &u) {
			_, _ = fmt.Fprintf(env.Stderr, "faro: %s\n%s", u.msg, env.Usage)
			return statusUsage
		}
		_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
		return statusFailure
	}
	raw, err := fetch(ctx, request{path: "/v1/stage-runs/" + url.PathEscape(id), schema: "faro/stage-run.v1"}, env)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
		return statusFailure
	}
	var run contract.StageRunRecord
	if err := json.Unmarshal(raw, &run); err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: decode stage run: %v\n", err)
		return statusFailure
	}
	data, err := readTranscript(run, inv, env)
	if err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: %v\n", err)
		return statusFailure
	}
	if _, err := env.Stdout.Write(data); err != nil {
		_, _ = fmt.Fprintf(env.Stderr, "faro: write output: %v\n", err)
		return statusFailure
	}
	return statusOK
}

// parseTranscript reads `stage-run transcript <id> [--inv N]`; inv is 0 for the run's
// own transcript.
func parseTranscript(args []string) (id string, inv int, err error) {
	if len(args) == 0 {
		return "", 0, usageErr("stage-run transcript takes one id")
	}
	if id, err = oneArgument(args[:1], "stage-run transcript"); err != nil {
		return "", 0, err
	}
	flags, err := parseFlags(args[1:], "inv")
	if err != nil {
		return "", 0, err
	}
	if value, ok := flags["inv"]; ok {
		if inv, err = strconv.Atoi(value); err != nil || inv < 1 {
			return "", 0, usageErr("--inv is a positive integer")
		}
	}
	return id, inv, nil
}

// readTranscript returns the bytes run's transcript (inv 0) or invocation inv's stdout
// recorded, where they are now. An invocation's stdout is in the store under the
// digest its record keeps, or still under its run dir.
func readTranscript(run contract.StageRunRecord, inv int, env Env) ([]byte, error) {
	store := transcripts.New(env.TranscriptsDir)
	if inv == 0 {
		if run.Transcript == nil {
			return nil, fmt.Errorf("not_found: stage run %s has no transcript", run.ID)
		}
		return readKept(store, string(run.Transcript.Path), run.Transcript.SHA256, run.Transcript.Bytes)
	}
	for _, i := range run.Invocations {
		if i.N != inv {
			continue
		}
		if !filepath.IsLocal(string(i.Stdout.Path)) {
			return nil, fmt.Errorf("stage run %s: invocation %d stdout is at %q", run.ID, inv, i.Stdout.Path)
		}
		return readKept(store, filepath.Join(env.RunRoot, string(i.Stdout.Path)), i.Stdout.SHA256, i.Stdout.Bytes)
	}
	return nil, fmt.Errorf("not_found: stage run %s has no invocation %d", run.ID, inv)
}

// readKept reads the file a record names, or when that is gone the object of its
// digest: a record is repointed at its object only after the object is written.
func readKept(store *transcripts.Store, path string, sha contract.SHA256, n int) ([]byte, error) {
	data, err := transcripts.Read(path, sha, n)
	if errors.Is(err, fs.ErrNotExist) {
		data, err = transcripts.Read(string(store.Path(sha)), sha, n)
	}
	if err != nil {
		return nil, fmt.Errorf("read transcript %s: %w", path, err)
	}
	return data, nil
}
