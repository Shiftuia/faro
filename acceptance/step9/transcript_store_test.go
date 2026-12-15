package step9_test

import (
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/transcripts"
	"github.com/Shiftuia/faro/worker"
)

// Task 60599 AC-1: when a run ends, collection moves its transcripts, the native
// one under <run dir>/cli and each invocation's stdout, into the transcript
// store, and the end report points at the stored object with the digest, size
// and offsets of the uncompressed transcript. stderr stays raw CLI noise.

// runWorkerWithStore runs job to its collection on a worker whose transcript
// store is under the fake's root.
func runWorkerWithStore(t *testing.T, f fakeCLI, cmd contract.CommandRecord, job contract.Job) (*stateFake, *transcripts.Store) {
	t.Helper()
	store := transcripts.New(filepath.Join(f.root, "state", "transcripts"))
	units := &unitFake{}
	b := bind()
	w, state, cmd := startWorkerWith(t, f, cmd, job, units, b.process, b.runners, func(d *worker.Dependencies) {
		d.Transcripts = store
	})
	must(t, w.Handle(f.testContext(t), cmd, 1))
	must(t, units.err)
	eq(t, "unit starts", units.starts, 1)
	return state, store
}

func gone(t *testing.T, what, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("%s %s is still there after collection: %v", what, path, err)
	}
}

// checkStoredStdout asserts each invocation's stdout left the run dir for its
// object, which reads back the captured bytes under the recorded digest, while
// its stderr stays in the run dir.
func checkStoredStdout(t *testing.T, store *transcripts.Store, job contract.Job, invocations []contract.Invocation, stdout []byte) {
	t.Helper()
	for _, inv := range invocations {
		eq(t, "recorded stdout digest", inv.Stdout.SHA256, hash(stdout))
		eq(t, "recorded stdout bytes", inv.Stdout.Bytes, len(stdout))
		gone(t, "raw stdout", runFile(job, filepath.Base(string(inv.Stdout.Path))))
		got, err := transcripts.Read(string(store.Path(inv.Stdout.SHA256)), inv.Stdout.SHA256, inv.Stdout.Bytes)
		must(t, err)
		eq(t, "stored stdout is the captured stream", bytes.Equal(got, stdout), true)
		eq(t, "raw stderr stays", string(read(t, runFile(job, filepath.Base(string(inv.Stderr.Path))))), "fake stderr\n")
	}
}

// TestCollectionMovesTheNativeTranscriptIntoTheStore: a resumed run whose native
// transcript held bytes before it and gained more ends with the transcript
// pointer at its object (the uncompressed digest, size and append offsets as
// they were), the native file gone from <run dir>/cli, and its stdout stored.
func TestCollectionMovesTheNativeTranscriptIntoTheStore(t *testing.T) {
	stdout := research(t, forSession(fixture(t, "resume-ok"), "a1"))
	const prefix = "{\"type\":\"previous\"}\n"
	const addition = "{\"type\":\"resumed\"}\n"
	f := fakeClaude(t, replay{stdout: stdout, stderr: []byte("fake stderr\n"), transcript: addition})
	cmd, job := jobFixture(t, f, 7)
	job.Attempt = 2
	sid := initialSession
	job.Spec.Agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeResume, SessionID: sid}
	mangled := strings.NewReplacer("/", "-", ".", "-").Replace(string(job.Paths.Workspace))
	native := filepath.Join(string(job.Paths.RunDir), "cli", "projects", mangled, sid+".jsonl")
	must(t, os.MkdirAll(filepath.Dir(native), 0o700))
	write(t, native, []byte(prefix))

	state, store := runWorkerWithStore(t, f, cmd, job)
	checkOutcome(t, job, state.end, "")
	got := state.end.Transcript
	eq(t, "transcript kept", got != nil, true)
	whole := prefix + addition
	eq(t, "transcript points at its object", got.Path, store.Path(hash([]byte(whole))))
	eq(t, "uncompressed digest kept", got.SHA256, hash([]byte(whole)))
	eq(t, "uncompressed size kept", got.Bytes, len(whole))
	eq(t, "offset starts after previous bytes", got.OffsetStart, len(prefix))
	eq(t, "offset ends after appended bytes", got.OffsetEnd, len(whole))
	stored, err := transcripts.Read(string(got.Path), got.SHA256, got.Bytes)
	must(t, err)
	eq(t, "stored transcript", string(stored), whole)
	gone(t, "native transcript", native)
	checkStoredStdout(t, store, job, state.end.Invocations, stdout)
	for _, kept := range []string{"manifest.json", "exit.json"} {
		if _, err := os.Stat(runFile(job, kept)); err != nil {
			t.Errorf("collection removed %s: %v", kept, err)
		}
	}
}

// TestCollectionStoresStdoutOfARunWithoutATranscript: a run whose CLI left no
// native transcript still has its stdout, the agent's own record of the turn,
// moved into the store; its transcript pointer stays null.
func TestCollectionStoresStdoutOfARunWithoutATranscript(t *testing.T) {
	stdout := research(t, forSession(fixture(t, "structured-ok"), "a1"))
	f := fakeClaude(t, replay{stdout: stdout, stderr: []byte("fake stderr\n")})
	cmd, job := jobFixture(t, f, 8)

	state, store := runWorkerWithStore(t, f, cmd, job)
	checkOutcome(t, job, state.end, "")
	eq(t, "missing transcript is null", state.end.Transcript == nil, true)
	eq(t, "one invocation", len(state.end.Invocations), 1)
	checkStoredStdout(t, store, job, state.end.Invocations, stdout)
}
