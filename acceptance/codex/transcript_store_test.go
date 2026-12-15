package codex_test

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/transcripts"
	"github.com/Shiftuia/faro/worker"
)

// rollouts reads every file under the account's sessions directory, by path.
func rollouts(t *testing.T, a account) map[string][]byte {
	t.Helper()
	files := map[string][]byte{}
	must(t, filepath.WalkDir(filepath.Join(a.home, "sessions"), func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		files[path] = data
		return err
	}))
	return files
}

// Task 60599 AC-1: a Codex thread's rollout lives in the account's shared CODEX_HOME, where a
// later resume reads it (ADR 0033): collection copies it into the transcript store and leaves it
// as it was, while the invocation's stdout, the run's own, moves into the store.
func TestCodexCollectionCopiesTheRolloutIntoTheStore(t *testing.T) {
	f := newFakeCodex(t)
	a := newAccount(t, f.root)
	job := codexJob(t, f.root, a)
	f.plan(t, succeed(t, researchBody(t)))
	store := transcripts.New(filepath.Join(f.root, "state", "transcripts"))
	end := runCodexStage(t, f, job, func(d *worker.Dependencies) { d.Transcripts = store })

	if end.State != contract.TerminalStageRunStateSucceeded || end.Transcript == nil || len(end.Invocations) != 1 {
		t.Fatalf("end %s, transcript %+v, %d invocations; want succeeded with its rollout and one invocation",
			end.State, end.Transcript, len(end.Invocations))
	}
	files := rollouts(t, a)
	if len(files) != 1 {
		t.Fatalf("sessions hold %d files after collection, want the thread's one rollout kept", len(files))
	}
	var rollout []byte
	for _, data := range files {
		rollout = data
	}
	ref := *end.Transcript
	if ref.Path != store.Path(ref.SHA256) {
		t.Errorf("transcript points at %s, want its object %s", ref.Path, store.Path(ref.SHA256))
	}
	stored, err := transcripts.Read(string(ref.Path), ref.SHA256, ref.Bytes)
	must(t, err)
	if !bytes.Equal(stored, rollout) || ref.OffsetEnd != len(rollout) {
		t.Errorf("stored transcript %d bytes (offset_end %d), want the rollout's %d bytes", len(stored), ref.OffsetEnd, len(rollout))
	}

	inv := end.Invocations[0]
	raw := filepath.Join(string(job.Paths.RunDir), filepath.Base(string(inv.Stdout.Path)))
	if _, err := os.Lstat(raw); err == nil {
		t.Errorf("the run's raw stdout %s is still there after collection", raw)
	}
	stdout, err := transcripts.Read(string(store.Path(inv.Stdout.SHA256)), inv.Stdout.SHA256, inv.Stdout.Bytes)
	must(t, err)
	if !strings.Contains(string(stdout), threadOf(1)) || len(stdout) != inv.Stdout.Bytes {
		t.Errorf("stored stdout %d bytes, want the %d recorded naming thread %s", len(stdout), inv.Stdout.Bytes, threadOf(1))
	}
}
