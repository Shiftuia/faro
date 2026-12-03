package vault

import (
	"bytes"
	"cmp"
	"encoding/json"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/delivertest"
)

const declaration = `contract = "faro.repo-contract.v1"
repo_id = "second-brain"
env = []

[vault]
notes_dir = "inbox"
required_front_matter = ["title", "created", "updated", "type", "status", "review", "source"]
status_values = ["draft", "reviewed"]
`

func TestVaultPassesTheDelivererSuite(t *testing.T) {
	delivertest.Run(t, func(t *testing.T) (worker.Deliverer, delivertest.Target) { return newHarness(t, declaration) })
}

// Note names follow the zero-regex slug of the vault lane, and front matter is
// checked against the vault contract before anything is pushed: a problem is
// the declared rejection front_matter_invalid, naming each field in its detail.
func TestNoteNameAndFrontMatter(t *testing.T) {
	type problems = []any
	for _, tt := range []struct {
		title, declaration, ref, line string
		problems                      problems
	}{
		{title: "Как hostres освобождает аренду?", ref: "kak-hostres-osvobozhdaet-arendu"},
		{title: "Щука, ёж и хвойный цех: подъём соль", ref: "shchuka-ezh-i-khvoynyy-tsekh-podem-sol"},
		{title: "???", ref: "note"},
		{title: strings.Repeat("a", 70), ref: strings.Repeat("a", 64)},
		{title: `Say "hi" \ bye`, ref: "say-hi-bye", line: `title: "Say \"hi\" \\ bye"`},
		{title: "One\n---\nevil: x\tend", ref: "one-evil-x-end", line: `title: "One\n---\nevil: x\tend"`},
		{title: "Missing key", declaration: strings.Replace(declaration, `"source"]`, `"source", "direction"]`, 1),
			problems: problems{map[string]any{"field": "direction", "problem": "missing"}}},
		{title: "Unknown status", declaration: strings.Replace(declaration, `["draft", "reviewed"]`, `["reviewed"]`, 1),
			problems: problems{map[string]any{"field": "status", "problem": "invalid_value"}}},
	} {
		t.Run(tt.title, func(t *testing.T) {
			a, h := newHarness(t, cmp.Or(tt.declaration, declaration))
			req := delivertest.Request(t, h, 7, tt.title)
			if tt.problems != nil {
				r := delivertest.Rejected(t, a, req, "front_matter_invalid")
				if got := roundTrip(t, r.Detail)["front_matter_errors"]; !reflect.DeepEqual(got, tt.problems) || h.Writes() != 0 {
					t.Fatalf("detail %v after %d writes, want front_matter_errors %v and nothing written", r.Detail, h.Writes(), tt.problems)
				}
				return
			}
			ref := "inbox/2026-12-02-" + tt.ref + "-7.md"
			got := delivertest.Delivered(t, a, req, false)
			if note := h.out(h.store(), "cat-file", "blob", "main:"+ref); got.Ref != ref || !bytes.Contains(note, []byte("\n"+tt.line+"\n")) {
				t.Fatalf("ref %s, want %s with the line %q:\n%s", got.Ref, ref, tt.line, note)
			}
		})
	}
}

// The vault declares exactly the rejections it reported under delivery.v1, so a failure gate names the same
// cause as before.
func TestVaultDeclaresItsFormerRejections(t *testing.T) {
	got := slices.Sorted(slices.Values(New(Settings{}).Rejections()))
	want := []contract.Key{"front_matter_invalid", "path_exists", "push_raced", "push_refused"}
	if !slices.Equal(got, want) {
		t.Fatalf("Rejections() = %v, want %v", got, want)
	}
}

// roundTrip is detail as the worker stores it: encoded, then decoded as plain JSON.
func roundTrip(t *testing.T, detail contract.DeliveryResultDetail) map[string]any {
	t.Helper()
	raw, err := json.Marshal(detail)
	var out map[string]any
	if err := cmp.Or(err, json.Unmarshal(raw, &out)); err != nil {
		t.Fatal(err)
	}
	return out
}

// The pilot's real execute result (task 01a23482, captured read-only from the
// host database) renders the golden note byte for byte.
func TestPilotResultRendersTheGoldenNote(t *testing.T) {
	a, h := newHarness(t, declaration)
	req := delivertest.Request(t, h, 158, "How does a hostres lease go from request to release?")
	raw, err := os.ReadFile("testdata/pilot-01a23482.result.json")
	req.Spec.Result.Body = nil
	if err := cmp.Or(err, json.Unmarshal(raw, &req.Spec.Result.Body)); err != nil {
		t.Fatal(err)
	}
	got := delivertest.Delivered(t, a, req, false)
	const ref = "inbox/2026-12-02-how-does-a-hostres-lease-go-from-request-to-release-158.md"
	golden, err := os.ReadFile("testdata/pilot-01a23482.note")
	note := h.out(h.store(), "cat-file", "blob", "main:"+ref)
	if err != nil || got.Ref != ref || !bytes.Equal(note, golden) {
		t.Fatalf("delivered %s (%v):\n%s\nwant %s:\n%s", got.Ref, err, note, ref, golden)
	}
	// The blob moved from delivery.v1's own member into the adapter's detail, unchanged.
	if abs, err := filepath.Abs("testdata/pilot-01a23482.note"); err != nil || h.git(h.store(), "hash-object", "--", abs) != roundTrip(t, got.Detail)["blob"] {
		t.Fatalf("detail %v does not name the golden note's blob (%v)", got.Detail, err)
	}
}

// harness is a temporary bare remote with the vault contract on main and the
// adapter's clone of it. It moves or cuts the remote through beforePush.
type harness struct {
	t                *testing.T
	remote, clone    string
	own, advance     int // own counts the commits the harness landed itself
	down, cutAtWrite bool
}

func newHarness(t *testing.T, contractTOML string) (*Adapter, *harness) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	h := &harness{t: t, remote: filepath.Join(dir, "remote.git"), clone: filepath.Join(dir, "clone")}
	seed := filepath.Join(dir, "seed")
	h.git(dir, "init", "-q", "-b", "main", seed)
	if err := os.WriteFile(filepath.Join(seed, "faro-contract.toml"), []byte(contractTOML), 0o600); err != nil {
		t.Fatal(err)
	}
	h.git(seed, "add", "faro-contract.toml")
	h.git(seed, "commit", "-qm", "vault contract")
	h.git(dir, "clone", "-q", "--bare", seed, h.remote)
	h.git(dir, "clone", "-q", h.remote, h.clone)
	a := New(Settings{})
	a.beforePush = h.beforePush
	return a, h
}

func (h *harness) Aim(req worker.DeliverRequest) worker.DeliverRequest {
	req.Spec.Target, req.Spec.RepoID, req.Spec.Remote = "vault", "second-brain", h.remote
	req.Repo = contract.JobReposElem{RepoID: "second-brain", Kind: contract.RepoKindPrimary, ClonePath: contract.AbsPath(h.clone), MainBranch: "main"}
	return req
}

func (h *harness) Writes() int {
	n, _ := strconv.Atoi(h.git(h.store(), "rev-list", "--count", "main"))
	return n - 1 - h.own
}

func (h *harness) Holds(ref string) bool {
	return exec.CommandContext(h.t.Context(), "git", "-C", h.store(), "cat-file", "-e", "main:"+ref).Run() == nil
}

// Occupy lands another note at req's place through a second adapter.
func (h *harness) Occupy(t *testing.T, req worker.DeliverRequest) contract.Key {
	other := req
	other.Spec.DeliveryDir, other.Scratch = contract.AbsPath(t.TempDir()), t.TempDir()
	other.Spec.Result.Body = maps.Clone(req.Spec.Result.Body)
	other.Spec.Result.Body["document_md"] = "Another writer's note.\n"
	delivertest.Delivered(t, New(Settings{}), other, false)
	h.own++
	return "path_exists"
}

func (h *harness) Advance(n int)       { h.advance = n }
func (h *harness) Raced() contract.Key { return "push_raced" }
func (h *harness) CutAtWrite()         { h.cutAtWrite = true }

func (h *harness) Cut(down bool) {
	if down == h.down {
		return
	}
	from := h.store()
	h.down = down
	if err := os.Rename(from, h.store()); err != nil {
		h.t.Fatal(err)
	}
}

// store is where the remote's repository is now, reachable or cut.
func (h *harness) store() string {
	if h.down {
		return h.remote + ".cut"
	}
	return h.remote
}

func (h *harness) beforePush(commit string) {
	if h.advance > 0 {
		h.advance--
		h.git(h.remote, "update-ref", "refs/heads/main", h.git(h.remote, "commit-tree", "-p", "main", "-m", "another writer", "main^{tree}"))
		h.own++
	}
	if h.cutAtWrite {
		h.cutAtWrite = false
		h.git(h.clone, "push", "-q", h.remote, commit+":refs/heads/main")
		h.Cut(true)
	}
}

func (h *harness) git(dir string, args ...string) string {
	return strings.TrimSpace(string(h.out(dir, args...)))
}

func (h *harness) out(dir string, args ...string) []byte {
	h.t.Helper()
	cmd := exec.CommandContext(h.t.Context(), "git", append([]string{"-c", "user.name=Harness",
		"-c", "user.email=harness@localhost", "-c", "core.hooksPath=" + os.DevNull}, args...)...)
	cmd.Dir = dir
	raw, err := cmd.CombinedOutput()
	if err != nil {
		h.t.Fatalf("git %v in %s: %v\n%s", args, dir, err, raw)
	}
	return raw
}
