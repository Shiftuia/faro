package claudecli

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// transcriptProvenanceJob is an agent job whose run and workspace directories lie under a fresh
// root, with the CLI's own record of session holding raw.
func transcriptProvenanceJob(t *testing.T, session, raw string) (contract.Job, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	job := contract.Job{
		Spec: contract.JobSpec{Agent: &contract.AgentSpec{}},
		Paths: contract.JobPaths{
			RunDir:    contract.AbsPath(filepath.Join(root, "run")),
			Workspace: contract.AbsPath(filepath.Join(root, "work.space")),
		},
	}
	path := TranscriptPath(filepath.Join(root, "run", "cli"), filepath.Join(root, "work.space"), session)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	return job, path
}

func transcriptProvenanceHash(raw string) contract.SHA256 {
	sum := sha256.Sum256([]byte(raw))
	return contract.SHA256(hex.EncodeToString(sum[:]))
}

// Only the record of the session the stream confirmed, reached through the run's own CLI
// directory with no link on the way, is read: never another session's, none for an unconfirmed
// session, and none through a linked file, project or projects directory.
func TestOnlyTheConfirmedSessionsOwnTranscriptIsRead(t *testing.T) {
	const native = "{\"type\":\"native\"}\n"
	ref := func(path string) contract.TranscriptRef {
		return contract.TranscriptRef{Path: contract.AbsPath(path), Bytes: len(native), OffsetEnd: len(native)}
	}
	job, path := transcriptProvenanceJob(t, strictStreamSession, native)
	got := New().Transcript(job, ref(path), strictStreamSession)
	if got == nil || string(got.Path) != path || got.SHA256 != transcriptProvenanceHash(native) {
		t.Fatalf("the confirmed session's transcript = %+v, want %s", got, path)
	}
	other := filepath.Join(filepath.Dir(path), strictStreamForeign+transcriptExt)
	if err := os.WriteFile(other, []byte(native), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := New().Transcript(job, ref(other), strictStreamSession); got != nil {
		t.Errorf("another session's transcript was read: %s", got.Path)
	}
	if got := New().Transcript(job, ref(path), ""); got != nil {
		t.Errorf("an unconfirmed session's transcript was read: %s", got.Path)
	}
	for name, component := range map[string]func(string) string{
		"linked transcript":    func(p string) string { return p },
		"linked project":       filepath.Dir,
		"linked projects root": func(p string) string { return filepath.Dir(filepath.Dir(p)) },
	} {
		job, path := transcriptProvenanceJob(t, strictStreamSession, native)
		link := component(path)
		outside := filepath.Join(filepath.Dir(string(job.Paths.RunDir)), "outside")
		if err := os.Rename(link, outside); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(outside, link); err != nil {
			t.Fatal(err)
		}
		if got := New().Transcript(job, ref(path), strictStreamSession); got != nil {
			t.Errorf("%s: the transcript was read through a link", name)
		}
	}
}

// Collection hashes the record as it is then, with what was appended after the turn ended, and
// keeps the offsets of what the turn itself appended.
func TestTheTranscriptIsHashedAtCollectionKeepingTheTurnsOffsets(t *testing.T) {
	const prefix, turn, later = "{\"type\":\"old\"}\n", "{\"type\":\"invocation\"}\n", "{\"type\":\"after_exit\"}\n"
	job, path := transcriptProvenanceJob(t, strictStreamSession, prefix+turn+later)
	at := contract.TranscriptRef{
		Path: contract.AbsPath(path), SHA256: transcriptProvenanceHash(prefix + turn),
		Bytes: len(prefix + turn), OffsetStart: len(prefix), OffsetEnd: len(prefix + turn),
	}
	got := New().Transcript(job, at, strictStreamSession)
	full := prefix + turn + later
	if got == nil || got.SHA256 != transcriptProvenanceHash(full) || got.Bytes != len(full) {
		t.Fatalf("collected transcript %+v, want the hash and size of all %d bytes", got, len(full))
	}
	if got.OffsetStart != len(prefix) || got.OffsetEnd != len(prefix+turn) {
		t.Errorf("offsets %d..%d, want the turn's %d..%d", got.OffsetStart, got.OffsetEnd, len(prefix), len(prefix+turn))
	}
}
