package daemon_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// Task 60599 & 60583: Faro keeps its agent transcripts for good. An ended run's
// native transcript and each invocation's stdout live as zstd objects in one store,
// <server.transcripts_dir>/<sha256[:2]>/<sha256>.zst (default
// <state_dir>/transcripts), named by the digest the record keeps; GC never
// removes them; a one-time maintenance kind moves those of runs ended before
// the store; `faro transcript show --native` reads either kind of record on this
// host.

// zstdMagic opens every zstd frame (RFC 8878, section 3.1.1).
var zstdMagic = []byte{0x28, 0xb5, 0x2f, 0xfd}

// transcriptBody is a few kilobytes of the repetitive JSON lines a CLI writes.
func transcriptBody(marker string) []byte {
	return []byte(strings.Repeat(`{"type":"assistant","message":{"content":[{"type":"text","text":"`+marker+`"}]}}`+"\n", 64))
}

// storeDir is the fixture's default transcript store, under server.state_dir.
func (f *fixture) storeDir() string {
	return filepath.Join(filepath.Dir(f.lock), "transcripts")
}

// object is the store path of the bytes whose hex sha256 is sha.
func (f *fixture) object(sha string) string {
	return filepath.Join(f.storeDir(), sha[:2], sha+".zst")
}

// stageRun reads one stage run through `faro stage-run show`.
func stageRun(t *testing.T, f *fixture, id string) *contract.StageRunRecord {
	t.Helper()
	return decodeAs[*contract.StageRunRecord](t, "faro/stage-run.v1", f.cliOK(t, nil, nil, "stage-run", "show", id))
}

// migrateOutcome runs `faro maintenance migrate-transcripts` and returns whether
// its command finished ok and its result; a failed one must have failed
// unavailable and still carry the result.
func migrateOutcome(t *testing.T, f *fixture) (bool, contract.MaintenanceResultMigrateTranscripts) {
	t.Helper()
	out, stderr, err := f.cli(t, nil, nil, "maintenance", "migrate-transcripts")
	if len(out) == 0 {
		t.Fatalf("faro maintenance migrate-transcripts printed no finished command (%v):\n%s", err, stderr)
	}
	doc := decodeAs[*contract.MaintenanceCommand](t, schemaMaintenance, out)
	if doc.Kind != contract.MaintenanceKindMigrateTranscripts || doc.Finished == nil {
		t.Fatalf("faro maintenance migrate-transcripts printed:\n%s", out)
	}
	if doc.Finished.Ok {
		must(t, err)
	} else {
		requireCLIFailure(t, err, stderr, "unavailable")
	}
	var result contract.MaintenanceResult
	must(t, json.Unmarshal(jsonBytes(t, doc.Finished.Result), &result))
	if result.Kind != contract.MaintenanceKindMigrateTranscripts || result.MigrateTranscripts == nil {
		t.Fatalf("migrate-transcripts finished without its result:\n%s", out)
	}
	return doc.Finished.Ok, *result.MigrateTranscripts
}

// checkObject asserts sha's object is a compressed zstd frame of the store's
// own mode in directories of the store's own mode, and returns its size.
func checkObject(t *testing.T, f *fixture, sha string, uncompressed int) int {
	t.Helper()
	path := f.object(sha)
	info, err := os.Lstat(path)
	if err != nil {
		t.Errorf("no object %s: %v", path, err)
		return 0
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 || info.Size() >= int64(uncompressed) {
		t.Errorf("object %s: mode %v, %d bytes for %d uncompressed; want a compressed 0600 file", path, info.Mode(), info.Size(), uncompressed)
	}
	if data := readFile(t, path); !bytes.HasPrefix(data, zstdMagic) {
		t.Errorf("object %s is no zstd frame", path)
	}
	for _, dir := range []string{f.storeDir(), filepath.Dir(path)} {
		if mode := stateOf(t, dir).mode; mode.Perm() != 0o700 {
			t.Errorf("store directory %s mode %v, want 0700", dir, mode.Perm())
		}
	}
	return int(info.Size())
}

// readTranscript is what `faro transcript show <id> --native [--inv N]` prints for args.
func readTranscript(t *testing.T, f *fixture, id string, extra ...string) string {
	t.Helper()
	args := append([]string{"transcript", "show", id, "--native"}, extra...)
	return string(f.cliOK(t, nil, nil, args...))
}

// TestGCKeepsEveryTranscript (AC-1, AC-3): GC past cli_log_retention_days removes
// an expired run's raw stderr alone; its native transcript, its stdout and
// every object in the store stay byte for byte, whether the run was moved into
// the store or ended before it.
func TestGCKeepsEveryTranscript(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	old := &gcRun{id: "0193a1b2-0000-7000-8000-000000060501", created: "0193a1b2-0000-7000-8000-000000060511",
		attempt: 1, endedDaysAgo: 40, transcript: transcriptBody("old run")}
	f.seedGCRun(t, db, task, old)
	archived := &gcRun{id: "0193a1b2-0000-7000-8000-000000060502", created: "0193a1b2-0000-7000-8000-000000060512",
		attempt: 2, endedDaysAgo: 400}
	f.seedGCRun(t, db, task, archived)
	// The archived run's transcript is an object already: a store entry no run dir holds.
	stored := f.object(strings.Repeat("ab", 32))
	must(t, os.MkdirAll(filepath.Dir(stored), 0o700))
	put(t, stored, append(append([]byte{}, zstdMagic...), "an archived frame"...))
	execSQL(t, db, `UPDATE stage_runs SET transcript_path=?, transcript_sha256=?, transcript_bytes=4096,
		transcript_offset_start=0, transcript_offset_end=4096 WHERE id=?`, stored, strings.Repeat("ab", 32), archived.id)
	must(t, os.Remove(filepath.Join(archived.runDir, "inv-1.stdout")))
	kept := []string{old.transcriptPath, filepath.Join(old.runDir, "inv-1.stdout"), stored}
	before := map[string]pathState{}
	for _, path := range kept {
		before[path] = stateOf(t, path)
	}

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	if ok, gc := gcOutcome(t, f); !ok || gc.CLILogsRemoved != 2 || removalsFailed(gc) != 0 {
		t.Errorf("gc ok=%v result %+v, want both runs' stderr removed and nothing failed", ok, gc)
	}
	for path, was := range before {
		if !exists(t, path) {
			t.Errorf("gc removed the transcript %s", path)
		} else if got := stateOf(t, path); got != was {
			t.Errorf("gc changed the transcript %s", path)
		}
	}
	for _, r := range []*gcRun{old, archived} {
		if exists(t, filepath.Join(r.runDir, "inv-1.stderr")) {
			t.Errorf("gc kept %s's expired stderr", r.id)
		}
	}
}

// TestMigrateTranscriptsMovesEndedRunsIntoTheStore (AC-2, AC-3): runs that ended
// before the store keep their transcripts in their run dirs (and a Codex
// rollout in the account's shared home, ADR 0033) and read through `faro
// transcript show --native`. `faro maintenance migrate-transcripts` moves each
// recorded file into its object, the rollout copied and left as it is (grown
// since its run, only its recorded bytes stored), counts what it moved, found
// missing and saved, and repoints each run's transcript at its object with
// the uncompressed digest, size and offsets kept; reads give the same bytes.
// A second run finds everything in the store and changes nothing.
func TestMigrateTranscriptsMovesEndedRunsIntoTheStore(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	claude := &gcRun{id: "0193a1b2-0000-7000-8000-000000060521", created: "0193a1b2-0000-7000-8000-000000060531",
		attempt: 1, endedDaysAgo: 2, transcript: transcriptBody("claude session")}
	rollout := filepath.Join(f.dir, "account", "codex", "sessions", "2026", "12", "01", "rollout-thread.jsonl")
	codex := &gcRun{id: "0193a1b2-0000-7000-8000-000000060522", created: "0193a1b2-0000-7000-8000-000000060532",
		attempt: 2, endedDaysAgo: 40, invocations: 2, transcript: transcriptBody("codex thread"), transcriptPath: rollout}
	for _, r := range []*gcRun{claude, codex} {
		f.seedGCRun(t, db, task, r)
	}
	// The thread was resumed after its run, and an earlier GC took the second stdout.
	grown := append(append([]byte{}, codex.transcript...), transcriptBody("resumed later")...)
	put(t, rollout, grown)
	must(t, os.Remove(filepath.Join(codex.runDir, "inv-2.stdout")))

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	before := map[string]*contract.StageRunRecord{claude.id: stageRun(t, f, claude.id), codex.id: stageRun(t, f, codex.id)}
	if got := readTranscript(t, f, claude.id); got != string(claude.transcript) {
		t.Errorf("an unmigrated run's transcript reads %d bytes, want its %d", len(got), len(claude.transcript))
	}
	if got := readTranscript(t, f, codex.id); got != string(codex.transcript) {
		t.Errorf("an unmigrated rollout reads %d bytes, want the %d its run recorded", len(got), len(codex.transcript))
	}
	if got := readTranscript(t, f, claude.id, "--inv", "1"); got != string(claude.stdout(1)) {
		t.Error("an unmigrated invocation's stdout does not read back")
	}

	ok, got := migrateOutcome(t, f)
	moved := map[string][]byte{"claude transcript": claude.transcript, "claude stdout": claude.stdout(1),
		"codex rollout": codex.transcript, "codex stdout": codex.stdout(1)}
	var bytesBefore, bytesAfter int
	for name, body := range moved {
		bytesBefore += len(body)
		size := checkObject(t, f, digest(body), len(body))
		if size == 0 {
			t.Errorf("%s has no object", name)
		}
		bytesAfter += size
	}
	want := contract.MaintenanceResultMigrateTranscripts{Migrated: 4, Missing: 1, BytesBefore: bytesBefore,
		BytesAfter: bytesAfter, BytesSaved: bytesBefore - bytesAfter}
	if !ok || got != want {
		t.Errorf("migrate ok=%v result %+v, want %+v", ok, got, want)
	}
	for path, kept := range map[string]bool{
		claude.transcriptPath: false, filepath.Join(claude.runDir, "inv-1.stdout"): false,
		filepath.Join(codex.runDir, "inv-1.stdout"): false, filepath.Join(claude.runDir, "inv-1.stderr"): true,
		filepath.Join(claude.runDir, "manifest.json"): true, rollout: true,
	} {
		if exists(t, path) != kept {
			t.Errorf("%s exists=%v after the migration, want %v", path, !kept, kept)
		}
	}
	if !bytes.Equal(readFile(t, rollout), grown) {
		t.Error("the migration changed the account's rollout")
	}
	for _, r := range []*gcRun{claude, codex} {
		was, now := before[r.id].Transcript, stageRun(t, f, r.id).Transcript
		if was == nil || now == nil || string(now.Path) != f.object(string(was.SHA256)) ||
			now.SHA256 != was.SHA256 || now.Bytes != was.Bytes || now.OffsetStart != was.OffsetStart || now.OffsetEnd != was.OffsetEnd {
			t.Errorf("run %s transcript %+v after the migration, want %+v at its object", r.id, now, was)
		}
		if got := readTranscript(t, f, r.id); got != string(r.transcript) {
			t.Errorf("run %s's migrated transcript reads %d bytes, want %d", r.id, len(got), len(r.transcript))
		}
	}
	if got := readTranscript(t, f, codex.id, "--inv", "1"); got != string(codex.stdout(1)) {
		t.Error("a migrated invocation's stdout does not read back")
	}

	store := treeStates(t, f.storeDir())
	ok, got = migrateOutcome(t, f)
	if again := (contract.MaintenanceResultMigrateTranscripts{AlreadyInStore: 4, Missing: 1}); !ok || got != again {
		t.Errorf("second migrate ok=%v result %+v, want %+v", ok, got, again)
	}
	if now := treeStates(t, f.storeDir()); !maps.Equal(now, store) {
		t.Error("a second migration changed the store")
	}
}

// TestMigrateTranscriptsLeavesAFileThatNoLongerMatches (AC-2, AC-3): a run dir's
// transcript whose bytes no longer hash to the recorded digest stays where it
// is and its record unchanged, counted failed and named in the daemon log; the
// rest still moves and the command fails unavailable with its result. Reading
// that transcript fails and prints nothing.
func TestMigrateTranscriptsLeavesAFileThatNoLongerMatches(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	r := &gcRun{id: "0193a1b2-0000-7000-8000-000000060541", created: "0193a1b2-0000-7000-8000-000000060551",
		attempt: 1, endedDaysAgo: 5, transcript: transcriptBody("recorded")}
	f.seedGCRun(t, db, task, r)
	put(t, r.transcriptPath, transcriptBody("rewritten"))
	was := stateOf(t, r.transcriptPath)

	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	ok, got := migrateOutcome(t, f)
	if ok || got.Failed != 1 || got.Migrated != 1 || got.AlreadyInStore != 0 || got.Missing != 0 {
		t.Errorf("migrate ok=%v result %+v, want the stdout migrated, the rewritten transcript failed and the command failed", ok, got)
	}
	if now := stateOf(t, r.transcriptPath); now != was {
		t.Error("the migration changed a transcript it could not keep")
	}
	if rec := stageRun(t, f, r.id).Transcript; rec == nil || string(rec.Path) != r.transcriptPath {
		t.Errorf("transcript record %+v, want it still at %s", rec, r.transcriptPath)
	}
	out, stderr, err := f.cli(t, nil, nil, "transcript", "show", r.id, "--native")
	requireCLIFailure(t, err, stderr, "")
	if len(out) != 0 {
		t.Errorf("reading a transcript that fails its digest printed %d bytes", len(out))
	}
	p.terminate(t)
	if !strings.Contains(p.output.String(), r.transcriptPath) {
		t.Errorf("the daemon log does not name %s:\n%s", r.transcriptPath, redact(p.output.String()))
	}
}

// TestStageRunTranscriptRefusals (AC-2, AC-3): a run without a transcript, an
// invocation it never had and an unknown run are not_found on `faro transcript
// show --native`; a malformed command line and the deleted `faro stage-run
// transcript` command are usage errors that read nothing.
func TestStageRunTranscriptRefusals(t *testing.T) {
	f, db, task := expiredGCSetup(t)
	r := &gcRun{id: "0193a1b2-0000-7000-8000-000000060561", created: "0193a1b2-0000-7000-8000-000000060571",
		attempt: 1, endedDaysAgo: 1}
	f.seedGCRun(t, db, task, r)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)

	for _, args := range [][]string{{r.id, "--native"}, {r.id, "--native", "--inv", "2"}, {unknownRunID, "--native"}} {
		out, stderr, err := f.cli(t, nil, nil, append([]string{"transcript", "show"}, args...)...)
		requireCLIFailure(t, err, stderr, "not_found")
		if len(out) != 0 {
			t.Errorf("faro transcript show %v printed %q", args, out)
		}
	}
	for _, args := range [][]string{
		{"transcript", "show"},
		{"transcript", "show", r.id, "extra"},
		{"transcript", "show", r.id, "--native", "--inv"},
		{"transcript", "show", r.id, "--native", "--inv", "0"},
		{"transcript", "show", r.id, "--native", "--inv", "one"},
		{"stage-run", "transcript", r.id},
	} {
		_, _, err := f.cli(t, nil, nil, args...)
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 2 {
			t.Errorf("faro %v: %v, want usage status 2", args, err)
		}
	}
	if got := operatorRows(t, f.openDB(t, "ro")); len(got) != 0 {
		t.Errorf("reading transcripts queued maintenance: %v", got)
	}
}

// treeStates is every path under root with its state.
func treeStates(t *testing.T, root string) map[string]pathState {
	t.Helper()
	states := map[string]pathState{}
	must(t, filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		if err == nil {
			states[path] = stateOf(t, path)
		}
		return err
	}))
	return states
}
