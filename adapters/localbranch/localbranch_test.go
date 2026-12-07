package localbranch

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/delivertest"
)

func TestLocalBranchPassesTheDelivererSuite(t *testing.T) {
	delivertest.Run(t, func(t *testing.T) (worker.Deliverer, delivertest.Target) { return newHarness(t) })
}

// The checked commit lands as the task's own branch in the owner's clone, named from the task's seq and the tail of
// its id, and nothing else there moves: the branch the owner has checked out, their staged and unstaged edits and
// every other ref stay as they were. The detail names the sensitive paths the harvest recorded in the commit's
// trailers, so the owner sees them before the merge.
func TestFirstDeliveryCreatesTheTaskBranchAtTheCheckedCommit(t *testing.T) {
	a, h := newHarness(t)
	h.write(filepath.Join(h.live, "README.md"), "the owner's unstaged edit\n")
	h.write(filepath.Join(h.live, "notes.txt"), "the owner's staged file\n")
	h.git(h.live, "add", "notes.txt")
	h.write(filepath.Join(h.live, "scratch.txt"), "the owner's untracked file\n")
	before := h.liveState()

	commit := h.commit("Add the CI workflow\n\nOne workflow and its env.\n\nFaro-Task: 0193a1b2-c3d4-7e5f-8a9b-000000abc007\n" +
		"Faro-Run: 0193a1b2-c3d4-7e5f-8a9b-000000000002\nFaro-Code: rw-main/claude\n" +
		"Faro-Sensitive: .envrc\nFaro-Sensitive: .github/workflows/ci.yml\n")
	req := h.request(t, 7, commit)
	got := delivertest.Delivered(t, a, req, false)
	branch := "faro/7-" + tail(req.Spec.TaskID)
	if got.Ref != branch || string(got.Commit) != commit {
		t.Fatalf("delivered %s@%s, want %s@%s", got.Ref, got.Commit, branch, commit)
	}
	if held := h.git(h.live, "rev-parse", "--verify", "refs/heads/"+branch); held != commit {
		t.Fatalf("%s holds %s in the owner's clone, want %s", branch, held, commit)
	}
	if after := h.liveState(); !reflect.DeepEqual(after.without(branch), before) {
		t.Fatalf("the owner's clone changed beyond %s:\nbefore %+v\nafter  %+v", branch, before, after)
	}
	detail := map[string]any(got.Detail)
	want := map[string]any{"clone": h.live, "branch": branch, "sensitive": []any{".envrc", ".github/workflows/ci.yml"}}
	if !reflect.DeepEqual(roundTrip(t, detail), want) {
		t.Fatalf("detail %v, want %v", detail, want)
	}

	plain := delivertest.Delivered(t, a, h.request(t, 8, h.commit("A change touching nothing sensitive\n")), false)
	if sensitive := roundTrip(t, plain.Detail)["sensitive"]; !reflect.DeepEqual(sensitive, []any{}) {
		t.Fatalf("sensitive %v for a commit without trailers, want an empty list", sensitive)
	}
}

// A delivery finds its own branch already at its commit and reports it recovered without writing, whether the same
// delivery dir runs again or a new one does. A branch holding another commit is the one declared rejection,
// branch_exists, naming the commit it holds and leaving it there.
func TestReplayIsRecoveredAndABranchElsewhereIsRejected(t *testing.T) {
	a, h := newHarness(t)
	req := h.request(t, 3, h.commit("The checked change\n"))
	first := delivertest.Delivered(t, a, req, false)
	again := delivertest.Delivered(t, a, req, true)
	fresh := req
	fresh.Spec.DeliveryDir, fresh.Scratch = contract.AbsPath(t.TempDir()), t.TempDir()
	elsewhere := delivertest.Delivered(t, a, fresh, true)
	for _, d := range []worker.Delivered{again, elsewhere} {
		if d.Ref != first.Ref || d.Commit != first.Commit {
			t.Fatalf("replay delivered %s@%s, want %s@%s", d.Ref, d.Commit, first.Ref, first.Commit)
		}
	}
	if n := h.Writes(); n != 1 {
		t.Fatalf("%d branches written, want 1", n)
	}

	occupied := h.request(t, 4, h.commit("Another checked change\n"))
	branch := "refs/heads/faro/4-" + tail(occupied.Spec.TaskID)
	held := h.git(h.live, "rev-parse", "main")
	h.git(h.live, "update-ref", branch, held)
	rejected := delivertest.Rejected(t, a, occupied, "branch_exists")
	if got := roundTrip(t, rejected.Detail)["held"]; got != held {
		t.Fatalf("rejection detail held %v, want %s", got, held)
	}
	if now := h.git(h.live, "rev-parse", branch); now != held {
		t.Fatalf("%s moved to %s, want it left at %s", branch, now, held)
	}
	if got := a.Rejections(); !reflect.DeepEqual(got, []contract.Key{"branch_exists"}) {
		t.Fatalf("declared rejections %v, want [branch_exists]", got)
	}
}

// A task that came back from integrate delivers its reworked change again: its own branch, still at the commit its
// earlier delivery wrote, moves to the new commit (a replay of the new one is recovered). A branch that holds
// anything else stays rejected.
func TestARedeliveryMovesTheTasksOwnBranchAndNoOtherCommit(t *testing.T) {
	a, h := newHarness(t)
	req := h.request(t, 5, h.commit("The first change\n"))
	first := delivertest.Delivered(t, a, req, false)
	branch := "refs/heads/" + first.Ref

	again := req
	again.Spec.Result.Body = contract.DeliverSpecResultBody{}
	for k, v := range req.Spec.Result.Body {
		again.Spec.Result.Body[k] = v
	}
	reworked := h.commit("The reworked change\n")
	again.Spec.Result.Body["commit"] = reworked
	moved := delivertest.Delivered(t, a, again, false)
	if moved.Ref != first.Ref || string(moved.Commit) != reworked {
		t.Fatalf("redelivery %s@%s, want %s@%s", moved.Ref, moved.Commit, first.Ref, reworked)
	}
	if now := h.git(h.live, "rev-parse", branch); now != reworked {
		t.Fatalf("%s at %s, want the reworked commit %s", branch, now, reworked)
	}
	delivertest.Delivered(t, a, again, true)

	h.git(h.live, "update-ref", branch, h.git(h.live, "rev-parse", "main"))
	third := again
	third.Spec.Result.Body = contract.DeliverSpecResultBody{}
	for k, v := range again.Spec.Result.Body {
		third.Spec.Result.Body[k] = v
	}
	third.Spec.Result.Body["commit"] = h.commit("A third change\n")
	delivertest.Rejected(t, a, third, "branch_exists")
}

// Only a passed check carries a commit worth a branch, and only a repo with a local clone has somewhere to put it:
// anything else is a bug upstream, failed protocol_error with no branch written.
func TestOnlyAPassedCheckIsDelivered(t *testing.T) {
	for name, edit := range map[string]func(h *harness, req *worker.DeliverRequest){
		"failed check": func(_ *harness, req *worker.DeliverRequest) {
			req.Spec.Result.RoutingKey = contract.StageOutcomeFailed
			req.Spec.Result.Body["status"], req.Spec.Result.Body["exit_code"] = "failed", 3
		},
		"research result": func(h *harness, req *worker.DeliverRequest) {
			req.Spec.Result = delivertest.Request(h.t, &unaimed{}, 1, "A research note").Spec.Result
		},
		"no local clone": func(_ *harness, req *worker.DeliverRequest) { req.Repo.LivePath = nil },
	} {
		t.Run(name, func(t *testing.T) {
			a, h := newHarness(t)
			req := h.request(t, 5, h.commit("A change\n"))
			edit(h, &req)
			if class := delivertest.Deliver(t, a, req).Failure; class != contract.FailureClassProtocolError {
				t.Fatalf("failure %q, want protocol_error", class)
			}
			if n := h.Writes(); n != 0 {
				t.Fatalf("%d branches written, want none", n)
			}
		})
	}
}

// At startup the adapter takes a deliver stage with no params fed by a check alone, and a repo whose live path is a
// git checkout; it refuses what it could never deliver: params, any other source, a repo with no local clone, a path
// that does not exist and a directory that is no checkout.
func TestCheckStageAndRepoNeeds(t *testing.T) {
	a, h := newHarness(t)
	check := contract.OutputContractFaroResultCheckV1
	if err := a.CheckStage(contract.StageDeliverParams{}, []contract.OutputContract{check}); err != nil {
		t.Fatalf("CheckStage refused a check source with empty params: %v", err)
	}
	for name, tc := range map[string]struct {
		params  contract.StageDeliverParams
		sources []contract.OutputContract
	}{
		"params":                 {contract.StageDeliverParams{"branch_prefix": "faro/"}, []contract.OutputContract{check}},
		"no source":              {contract.StageDeliverParams{}, nil},
		"research":               {contract.StageDeliverParams{}, []contract.OutputContract{"faro/result.research.v2"}},
		"a check beside the dev": {contract.StageDeliverParams{}, []contract.OutputContract{"faro/result.dev.v1", check}},
	} {
		if err := a.CheckStage(tc.params, tc.sources); err == nil {
			t.Errorf("%s: CheckStage accepted a stage it cannot deliver", name)
		}
	}

	repo := func(live *string) contract.ConfigReposElem {
		r := contract.ConfigReposElem{ID: "doccheck", Path: contract.AbsPath(h.faro), Remote: h.origin, MainBranch: "main"}
		if live != nil {
			p := contract.AbsPath(*live)
			r.LivePath = &p
		}
		return r
	}
	for name, live := range map[string]*string{"local clone": &h.live, "no live path": nil} {
		if err := a.CheckRepo(repo(live)); err != nil {
			t.Fatalf("CheckRepo refused %s: %v", name, err)
		}
	}
	missing, plain := filepath.Join(t.TempDir(), "missing"), t.TempDir()
	for name, live := range map[string]*string{"missing path": &missing, "plain directory": &plain} {
		if err := a.CheckRepo(repo(live)); err == nil || !strings.Contains(err.Error(), "doccheck") {
			t.Errorf("%s: CheckRepo = %v, want a refusal naming the repo", name, err)
		}
	}
}

// harness is a bare origin, Faro's own clone of it, where checked commits live, and the owner's clone with main
// checked out, where branches land. It cuts the owner's clone by moving it away, and lands a push itself before
// cutting through beforePush.
type harness struct {
	t                  *testing.T
	origin, faro, live string
	own, commits       int
	branches           map[string]string // commit to the branch its last aimed request names
	down, cutAtWrite   bool
}

func newHarness(t *testing.T) (*Adapter, *harness) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	dir := t.TempDir()
	h := &harness{t: t, origin: filepath.Join(dir, "origin.git"), faro: filepath.Join(dir, "faro"),
		live: filepath.Join(dir, "live"), branches: map[string]string{}}
	seed := filepath.Join(dir, "seed")
	h.git(dir, "init", "-q", "-b", "main", seed)
	h.write(filepath.Join(seed, "README.md"), "doccheck\n")
	h.git(seed, "add", "README.md")
	h.git(seed, "commit", "-qm", "seed")
	h.git(dir, "clone", "-q", "--bare", seed, h.origin)
	h.git(dir, "clone", "-q", h.origin, h.faro)
	h.git(dir, "clone", "-q", h.origin, h.live)
	a := New(Settings{})
	a.beforePush = h.beforePush
	return a, h
}

// commit records a commit with message on main's tree in Faro's clone only, kept reachable as a harvest's out ref.
func (h *harness) commit(message string) string {
	h.commits++
	c := h.git(h.faro, "commit-tree", "-p", "main", "-m", message, "main^{tree}")
	h.git(h.faro, "update-ref", "refs/faro/out/run-"+strconv.Itoa(h.commits), c)
	return c
}

// request is a fresh delivery for task seq of a passed check of commit.
func (h *harness) request(t *testing.T, seq int64, commit string) worker.DeliverRequest {
	req := delivertest.Request(t, h, seq, "Checked change "+strconv.FormatInt(seq, 10))
	req.Spec.Result.Body["commit"] = commit
	h.branches[commit] = "faro/" + strconv.FormatInt(seq, 10) + "-" + tail(req.Spec.TaskID)
	return req
}

// Aim makes req a passed check of a fresh commit, delivered into the owner's clone.
func (h *harness) Aim(req worker.DeliverRequest) worker.DeliverRequest {
	live := contract.AbsPath(h.live)
	req.Spec.Target, req.Spec.RepoID, req.Spec.Remote = "local-branch", "doccheck", h.origin
	req.Repo = contract.JobReposElem{RepoID: "doccheck", Kind: contract.RepoKindPrimary, ClonePath: contract.AbsPath(h.faro),
		MainBranch: "main", LivePath: &live}
	commit := h.commit("Checked change for " + string(req.Spec.TaskID) + "\n")
	h.branches[commit] = "faro/" + strconv.FormatInt(int64(req.Spec.TaskSeq), 10) + "-" + tail(req.Spec.TaskID)
	req.Spec.Result = contract.DeliverSpecResult{Schema: contract.OutputContractFaroResultCheckV1, RoutingKey: contract.StageOutcomePassed,
		Body: contract.DeliverSpecResultBody{"status": "passed", "commit": commit,
			"image": "localhost/doccheck-toolchain@sha256:" + strings.Repeat("ab", 32), "argv": []any{"make", "check"},
			"exit_code": 0, "signal": nil, "timed_out": false, "output_bytes": 12, "truncated": false, "log_tail": "ok\n"}}
	return req
}

// Writes counts the faro/* branches in the owner's clone, reachable or cut, but those the harness put there itself.
func (h *harness) Writes() int {
	return len(strings.Fields(h.git(h.store(), "for-each-ref", "--format=%(refname)", "refs/heads/faro/"))) - h.own
}

func (h *harness) Holds(ref string) bool {
	return exec.CommandContext(h.t.Context(), "git", "-C", h.store(), "rev-parse", "--verify", "-q", "refs/heads/"+ref).Run() == nil
}

// Occupy puts the owner's main commit on req's branch, as if an earlier task under the same name had landed.
func (h *harness) Occupy(_ *testing.T, req worker.DeliverRequest) contract.Key {
	branch := "refs/heads/faro/" + strconv.FormatInt(int64(req.Spec.TaskSeq), 10) + "-" + tail(req.Spec.TaskID)
	h.git(h.live, "update-ref", branch, h.git(h.live, "rev-parse", "main"))
	h.own++
	return "branch_exists"
}

func (h *harness) CutAtWrite() { h.cutAtWrite = true }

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

// store is where the owner's clone is now, reachable or cut.
func (h *harness) store() string {
	if h.down {
		return h.live + ".cut"
	}
	return h.live
}

// beforePush lands commit on its branch itself and cuts the clone, so the adapter's own push is lost.
func (h *harness) beforePush(commit string) {
	if !h.cutAtWrite {
		return
	}
	h.cutAtWrite = false
	h.git(h.faro, "push", "-q", h.live, commit+":refs/heads/"+h.branches[commit])
	h.Cut(true)
}

// cloneState is what the owner sees of their clone: the checked-out branch and commit, the index and work tree, and
// every ref.
type cloneState struct {
	Head, Commit, Status string
	Refs                 map[string]string
}

func (h *harness) liveState() cloneState {
	refs := map[string]string{}
	for _, line := range strings.Split(h.git(h.live, "for-each-ref", "--format=%(refname) %(objectname)"), "\n") {
		if name, sha, ok := strings.Cut(line, " "); ok {
			refs[name] = sha
		}
	}
	return cloneState{Head: h.git(h.live, "symbolic-ref", "HEAD"), Commit: h.git(h.live, "rev-parse", "HEAD"),
		Status: h.git(h.live, "status", "--porcelain=v1", "--untracked-files=all"), Refs: refs}
}

// without is s less the delivered branch.
func (s cloneState) without(branch string) cloneState {
	refs := map[string]string{}
	for name, sha := range s.Refs {
		if name != "refs/heads/"+branch {
			refs[name] = sha
		}
	}
	s.Refs = refs
	return s
}

func (h *harness) write(path, content string) {
	h.t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func (h *harness) git(dir string, args ...string) string {
	h.t.Helper()
	cmd := exec.CommandContext(h.t.Context(), "git", append([]string{"-c", "user.name=Harness",
		"-c", "user.email=harness@localhost", "-c", "core.hooksPath=" + os.DevNull, "-c", "commit.gpgsign=false"}, args...)...)
	cmd.Dir = dir
	raw, err := cmd.CombinedOutput()
	if err != nil {
		h.t.Fatalf("git %v in %s: %v\n%s", args, dir, err, raw)
	}
	return strings.TrimSpace(string(raw))
}

// tail is the last 8 hex digits of a task id, which a branch name carries so it never repeats across databases.
func tail(id contract.UUID) string { return string(id)[len(id)-8:] }

// roundTrip is detail as the store keeps it: JSON, decoded generically.
func roundTrip(t *testing.T, detail contract.DeliveryResultDetail) map[string]any {
	t.Helper()
	raw, err := json.Marshal(detail)
	if err != nil {
		t.Fatalf("detail %v is no JSON: %v", detail, err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// unaimed is a Target that leaves a request as the suite builds it: a research result.
type unaimed struct{ delivertest.Target }

func (*unaimed) Aim(req worker.DeliverRequest) worker.DeliverRequest { return req }
