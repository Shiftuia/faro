package transcripts_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/transcripts"
)

// The transcript store keeps an ended run's agent transcripts for good: each
// one a zstd object named by the digest of its uncompressed bytes, so a record
// that keeps that digest finds its object whatever moved it there.

// zstdMagic opens every zstd frame (RFC 8878, section 3.1.1).
var zstdMagic = []byte{0x28, 0xb5, 0x2f, 0xfd}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func digest(data []byte) contract.SHA256 {
	sum := sha256.Sum256(data)
	return contract.SHA256(hex.EncodeToString(sum[:]))
}

// newStore is a store under a fresh directory that does not exist yet: the
// store makes it.
func newStore(t *testing.T) (*transcripts.Store, string) {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	dir := filepath.Join(root, "state", "transcripts")
	must(t, os.Mkdir(filepath.Dir(dir), 0o700))
	return transcripts.New(dir), dir
}

// source writes body as a run's raw file under a run dir of its own.
func source(t *testing.T, name string, body []byte) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	path := filepath.Join(root, "run", name)
	must(t, os.MkdirAll(filepath.Dir(path), 0o700))
	must(t, os.WriteFile(path, body, 0o600))
	return path
}

// transcript is a few kilobytes of the repetitive JSON lines a CLI writes.
func transcript(marker string) []byte {
	return []byte(strings.Repeat(`{"type":"assistant","message":{"content":[{"type":"text","text":"`+marker+`"}]}}`+"\n", 64))
}

// checkObject asserts the object at path is a zstd frame of the store's own
// mode, in directories of the store's own mode, and smaller than body.
func checkObject(t *testing.T, dir string, path contract.AbsPath, body []byte) {
	t.Helper()
	sha := string(digest(body))
	if want := filepath.Join(dir, sha[:2], sha+".zst"); string(path) != want {
		t.Fatalf("object path %s, want %s", path, want)
	}
	info, err := os.Lstat(string(path))
	must(t, err)
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Errorf("object %s mode %v, want a regular 0600 file", path, info.Mode())
	}
	if info.Size() >= int64(len(body)) {
		t.Errorf("object %s holds %d bytes for %d uncompressed, want it compressed", path, info.Size(), len(body))
	}
	data, err := os.ReadFile(string(path))
	must(t, err)
	if !bytes.HasPrefix(data, zstdMagic) {
		t.Errorf("object %s starts % x, want a zstd frame", path, data[:min(len(data), 4)])
	}
	for _, d := range []string{dir, filepath.Dir(string(path))} {
		info, err := os.Stat(d)
		must(t, err)
		if info.Mode().Perm() != 0o700 {
			t.Errorf("store directory %s mode %v, want 0700", d, info.Mode().Perm())
		}
	}
	got, err := transcripts.Read(string(path), digest(body), len(body))
	must(t, err)
	if !bytes.Equal(got, body) {
		t.Errorf("object %s reads back %d bytes that differ from the %d kept", path, len(got), len(body))
	}
}

// TestStoreMovesARunFileIntoAnObjectNamedByItsDigest (AC-1): Move compresses a
// run's file into <dir>/<sha256[:2]>/<sha256>.zst, the digest of its
// uncompressed bytes, which reads back whole; the run's file is gone.
func TestStoreMovesARunFileIntoAnObjectNamedByItsDigest(t *testing.T) {
	store, dir := newStore(t)
	body := transcript("moved")
	src := source(t, "inv-1.stdout", body)

	path, err := store.Move(src, digest(body), len(body))
	must(t, err)
	checkObject(t, dir, path, body)
	if path != store.Path(digest(body)) {
		t.Errorf("Move returned %s, Path names %s", path, store.Path(digest(body)))
	}
	if _, err := os.Lstat(src); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the moved file %s is still there: %v", src, err)
	}
}

// TestStoreCopiesAFileOutsideTheRunAndLeavesIt (AC-1): Copy keeps a transcript a
// CLI shares across runs (a rollout under its own home, ADR 0033) where it is,
// byte for byte, and stores the same object Move would.
func TestStoreCopiesAFileOutsideTheRunAndLeavesIt(t *testing.T) {
	store, dir := newStore(t)
	body := transcript("copied")
	src := source(t, "rollout.jsonl", body)

	path, err := store.Copy(src, digest(body), len(body))
	must(t, err)
	checkObject(t, dir, path, body)
	kept, err := os.ReadFile(src)
	must(t, err)
	if !bytes.Equal(kept, body) {
		t.Errorf("Copy changed its source %s", src)
	}
}

// TestStoreKeepsOnlyTheRecordedBytesOfAFileThatGrew (AC-1, AC-3): a record keeps
// the digest and length of what its run saw; a shared rollout appended to
// since is stored as those first bytes alone, under the recorded digest.
func TestStoreKeepsOnlyTheRecordedBytesOfAFileThatGrew(t *testing.T) {
	store, dir := newStore(t)
	recorded := transcript("recorded")
	src := source(t, "rollout.jsonl", append(append([]byte{}, recorded...), transcript("appended later")...))

	path, err := store.Copy(src, digest(recorded), len(recorded))
	must(t, err)
	checkObject(t, dir, path, recorded)
}

// TestStoreRefusesBytesThatDoNotMatchTheirDigest (AC-3): a file whose recorded
// bytes no longer hash to the recorded digest is refused with ErrDigest and
// stays where it was; no object is written.
func TestStoreRefusesBytesThatDoNotMatchTheirDigest(t *testing.T) {
	store, dir := newStore(t)
	body := transcript("recorded")
	src := source(t, "inv-1.stdout", transcript("rewritten"))

	if _, err := store.Move(src, digest(body), len(body)); !errors.Is(err, transcripts.ErrDigest) {
		t.Fatalf("Move of rewritten bytes: %v, want ErrDigest", err)
	}
	if _, err := os.Stat(src); err != nil {
		t.Errorf("the refused file %s is gone: %v", src, err)
	}
	if _, err := os.Lstat(string(store.Path(digest(body)))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused move left an object: %v", err)
	}
	if entries, err := os.ReadDir(dir); err == nil && len(entries) != 0 {
		t.Errorf("a refused move left %d entries in the store", len(entries))
	}
}

// TestStoreRefusesALink (AC-1): a link in a run file's place is never followed;
// the link and its target stay as they were and no object is written.
func TestStoreRefusesALink(t *testing.T) {
	store, _ := newStore(t)
	body := transcript("target")
	target := source(t, "elsewhere.txt", body)
	link := filepath.Join(filepath.Dir(source(t, "inv-1.stderr", nil)), "inv-1.stdout")
	must(t, os.Symlink(target, link))

	if _, err := store.Move(link, digest(body), len(body)); err == nil {
		t.Fatal("Move followed a link in a run file's place")
	}
	if info, err := os.Lstat(link); err != nil || info.Mode().Type() != os.ModeSymlink {
		t.Errorf("the link %s after a refused move: %v, %v", link, info, err)
	}
	if kept, err := os.ReadFile(target); err != nil || !bytes.Equal(kept, body) {
		t.Errorf("the link's target changed: %v", err)
	}
	if _, err := os.Lstat(string(store.Path(digest(body)))); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a refused link left an object: %v", err)
	}
}

// TestStoreMoveOfKnownBytesIsIdempotent (AC-2, AC-3): a second file with bytes
// the store already holds, or the same move after a crash left both the object
// and the run's file, ends with the one object unchanged and the run's file
// gone.
func TestStoreMoveOfKnownBytesIsIdempotent(t *testing.T) {
	store, dir := newStore(t)
	body := transcript("twice")
	first, err := store.Move(source(t, "inv-1.stdout", body), digest(body), len(body))
	must(t, err)
	before, err := os.ReadFile(string(first))
	must(t, err)
	info, err := os.Stat(string(first))
	must(t, err)

	again := source(t, "inv-2.stdout", body)
	second, err := store.Move(again, digest(body), len(body))
	must(t, err)
	if second != first {
		t.Errorf("the same bytes stored at %s and %s", first, second)
	}
	checkObject(t, dir, second, body)
	after, err := os.ReadFile(string(second))
	must(t, err)
	now, err := os.Stat(string(second))
	must(t, err)
	if !bytes.Equal(after, before) || !now.ModTime().Equal(info.ModTime()) {
		t.Error("a second move of known bytes rewrote their object")
	}
	if _, err := os.Lstat(again); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the second moved file %s is still there: %v", again, err)
	}
}

// TestReadServesRawFilesAndObjects (AC-2): Read takes a record's path, an object
// or a run's raw file not yet moved, and returns the recorded bytes only when
// they hash to the recorded digest; a damaged object or a rewritten raw file
// is ErrDigest, a missing one fs.ErrNotExist.
func TestReadServesRawFilesAndObjects(t *testing.T) {
	store, _ := newStore(t)
	body := transcript("read")
	raw := source(t, "cli/projects/-work/session.jsonl", append(append([]byte{}, body...), "appended\n"...))
	got, err := transcripts.Read(raw, digest(body), len(body))
	must(t, err)
	if !bytes.Equal(got, body) {
		t.Errorf("Read of a raw file gave %d bytes, want the %d recorded", len(got), len(body))
	}

	path, err := store.Copy(raw, digest(body), len(body))
	must(t, err)
	other := transcript("other")
	otherPath, err := store.Copy(source(t, "other.jsonl", other), digest(other), len(other))
	must(t, err)
	damaged, err := os.ReadFile(string(otherPath))
	must(t, err)
	must(t, os.WriteFile(string(path), damaged, 0o600))
	if _, err := transcripts.Read(string(path), digest(body), len(body)); !errors.Is(err, transcripts.ErrDigest) {
		t.Errorf("Read of an object holding other bytes: %v, want ErrDigest", err)
	}
	must(t, os.WriteFile(raw, transcript("rewritten"), 0o600))
	if _, err := transcripts.Read(raw, digest(body), len(body)); !errors.Is(err, transcripts.ErrDigest) {
		t.Errorf("Read of a rewritten raw file: %v, want ErrDigest", err)
	}
	if _, err := transcripts.Read(raw+".gone", digest(body), len(body)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("Read of a missing file: %v, want fs.ErrNotExist", err)
	}
}

// TestStorePutRoundTripAndIdempotence (AC-1, AC-2): Put writes in-memory bytes
// as a compressed 0600 zstd object named by their sha256, reading back intact;
// a repeated Put of the same bytes is a no-op that leaves the object unchanged.
func TestStorePutRoundTripAndIdempotence(t *testing.T) {
	store, dir := newStore(t)
	body := transcript("normalized")

	sha, path, err := store.Put(body)
	must(t, err)
	if sha != digest(body) {
		t.Fatalf("Put sha = %s, want %s", sha, digest(body))
	}
	checkObject(t, dir, path, body)

	before, err := os.ReadFile(string(path))
	must(t, err)
	info, err := os.Stat(string(path))
	must(t, err)

	sha2, path2, err := store.Put(body)
	must(t, err)
	if sha2 != sha || path2 != path {
		t.Fatalf("second Put = (%s, %s), want (%s, %s)", sha2, path2, sha, path)
	}
	after, err := os.ReadFile(string(path2))
	must(t, err)
	now, err := os.Stat(string(path2))
	must(t, err)
	if !bytes.Equal(after, before) || !now.ModTime().Equal(info.ModTime()) {
		t.Error("a second Put of known bytes rewrote their object")
	}
}

// TestStoreReadKeptFallsBackToObject (AC-1, AC-2): ReadKept reads the recorded
// raw file when present, falls back to the store object when the raw file is
// gone, returns ErrDigest on a mismatch and fs.ErrNotExist when neither exists.
func TestStoreReadKeptFallsBackToObject(t *testing.T) {
	store, _ := newStore(t)
	body := transcript("kept")
	sha := digest(body)
	raw := source(t, "inv-1.stdout", body)

	got, err := store.ReadKept(raw, sha, len(body))
	must(t, err)
	if !bytes.Equal(got, body) {
		t.Fatalf("ReadKept of raw file returned %d bytes, want %d", len(got), len(body))
	}

	_, err = store.Move(raw, sha, len(body))
	must(t, err)
	got, err = store.ReadKept(raw, sha, len(body))
	must(t, err)
	if !bytes.Equal(got, body) {
		t.Fatalf("ReadKept fallback to object returned %d bytes, want %d", len(got), len(body))
	}

	other := transcript("other-kept")
	if _, err := store.ReadKept(raw, digest(other), len(other)); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("ReadKept when neither raw nor object exists: %v, want fs.ErrNotExist", err)
	}
	bad := source(t, "inv-2.stdout", other)
	if _, err := store.ReadKept(bad, sha, len(body)); !errors.Is(err, transcripts.ErrDigest) {
		t.Errorf("ReadKept of rewritten raw file: %v, want ErrDigest", err)
	}
}
