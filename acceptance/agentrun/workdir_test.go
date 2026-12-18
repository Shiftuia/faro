package agentrun_test

import (
	"bytes"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/ownedfs"
)

// clientRoots are the host folders of the workdir fixtures: one root per client service, a folder of client A's
// episode inside its root, a folder outside every root, and a file inside A's root.
type clientRoots struct {
	a, b, episode, outside, file string
}

// newClientRoots makes the folders under a canonical temp dir, so a root holds no symlink component of its own.
func newClientRoots(t *testing.T) clientRoots {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	r := clientRoots{a: filepath.Join(base, "clients", "a"), b: filepath.Join(base, "clients", "b"),
		outside: filepath.Join(base, "elsewhere")}
	r.episode, r.file = filepath.Join(r.a, "episode-1"), filepath.Join(r.a, "notes.txt")
	for _, dir := range []string{r.episode, r.b, filepath.Join(r.b, "episode-2"), r.outside} {
		must(t, os.MkdirAll(dir, 0o700))
	}
	must(t, os.WriteFile(r.file, []byte("notes\n"), 0o600))
	return r
}

// withRoots gives client A and client B one workdir_roots row each; the owner and writer-only have none.
func (r clientRoots) withRoots(cfg *contract.Config) {
	cfg.WorkdirRoots = []contract.ConfigWorkdirRootsElem{
		{Client: "client-a", Root: contract.AbsPath(r.a)},
		{Client: "client-b", Root: contract.AbsPath(r.b)},
	}
}

// withWorkdir is the agent.run spec of key naming path as its workdir.
func withWorkdir(key, path string) object {
	s := spec(key)
	s["workdir"] = path
	return s
}

// AC-2: a client's agent.run task naming a folder strictly under that client's root is taken: the stored spec keeps
// the workdir, and its job runs rw and web on a workdir workspace whose paths.workdir names the folder and the
// client's roots. A task naming none is taken too and its job names no workdir.
func TestAgentRunTakesAWorkdirUnderTheClientsRoot(t *testing.T) {
	r := newClientRoots(t)
	f := newFixtureWith(t, "held", r.withRoots)
	task := f.created(clientAToken, withWorkdir("workdir", r.episode))
	want(t, "stored workdir", scalar[string](t, f.peer, `SELECT json_extract(spec_json,'$.workdir') FROM tasks WHERE id=?`, task), r.episode)
	_, permissions, workspace, _ := f.startJob(task)
	want(t, "permissions", permissions, `["rw","web"]`)
	want(t, "workspace kind", workspace, "workdir")
	var raw string
	must(t, f.peer.QueryRowContext(t.Context(), `SELECT json_extract(o.payload_json,'$.job.paths.workdir') FROM outbox o
		JOIN stage_runs s ON s.id=o.stage_run_id WHERE s.task_id=? AND o.kind='start_job'`, task).Scan(&raw))
	var got contract.JobPathsWorkdir
	must(t, json.Unmarshal([]byte(raw), &got))
	want(t, "job workdir", string(got.Path), r.episode)
	want(t, "job roots", string(encoded(t, got.Roots)), string(encoded(t, []string{r.a})))

	g := newFixtureWith(t, "held", r.withRoots)
	plain := g.created(clientAToken, spec("plain"))
	must(t, g.e.Schedule(t.Context()))
	want(t, "job workdir of a task naming none", scalar[string](t, g.peer, `SELECT COALESCE(json_type(o.payload_json,'$.job.paths.workdir'),'absent')
		FROM outbox o JOIN stage_runs s ON s.id=o.stage_run_id WHERE s.task_id=? AND o.kind='start_job'`, plain), "absent")
}

// AC-2: a workdir that is not an existing directory, canonical, strictly under a root of the submitting client is
// refused at intake, 422 workdir_refused at /workdir, and nothing is recorded: a folder outside every root, a symlink
// out of the root, a symlink inside it, a missing folder, a file, the root itself, another client's root, and a
// client with no row.
func TestAgentRunIntakeRefusesAWorkdirOutsideTheClientsRoot(t *testing.T) {
	r := newClientRoots(t)
	must(t, os.Symlink(r.outside, filepath.Join(r.a, "escape")))
	must(t, os.Symlink(r.episode, filepath.Join(r.a, "alias")))
	must(t, os.MkdirAll(filepath.Join(r.outside, "deeper"), 0o700))
	for _, c := range []struct {
		name, token, path string
	}{
		{"outside every root", clientAToken, r.outside},
		{"a symlink out of the root", clientAToken, filepath.Join(r.a, "escape", "deeper")},
		{"a symlink inside the root", clientAToken, filepath.Join(r.a, "alias")},
		{"missing", clientAToken, filepath.Join(r.a, "episode-9")},
		{"a file", clientAToken, r.file},
		{"the root itself", clientAToken, r.a},
		{"another client's root", clientAToken, filepath.Join(r.b, "episode-2")},
		{"a client with no row", ownerToken, r.episode},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixtureWith(t, "held", r.withRoots)
			refused(t, f.submit(c.token, withWorkdir("refused", c.path), http.StatusUnprocessableEntity), "workdir_refused", "/workdir")
			f.nothingRecorded("refused")
		})
	}
}

// AC-2: a workdir belongs to a work type with a workdir stage; research refuses one option_not_allowed and keeps
// nothing.
func TestOtherWorkTypesRefuseAWorkdir(t *testing.T) {
	r := newClientRoots(t)
	f := newFixtureWith(t, "held", r.withRoots)
	research := example[object](t, "task-spec.research")
	research["idempotency_key"], research["repos"], research["workdir"] = "research-workdir", []any{}, r.episode
	refused(t, f.submit(clientAToken, research, http.StatusUnprocessableEntity), "option_not_allowed", "")
	f.nothingRecorded("research-workdir")
}

// AC-2: a backlog task's workdir is checked again on release against the roots of the client that submitted it,
// not the releasing actor's: the owner, who has no row, releases client A's task; a task whose folder is gone by
// then is refused workdir_refused and stays in backlog.
func TestReleaseChecksTheWorkdirAgainstTheSubmittersRoots(t *testing.T) {
	r := newClientRoots(t)
	f := newFixtureWith(t, "held", r.withRoots)
	held := withWorkdir("held", r.episode)
	held["release"] = false
	task := f.created(clientAToken, held)
	f.post("/v1/tasks/"+string(task)+"/release", ownerToken, "application/json",
		bytes.NewReader(encoded(t, object{"schema": "faro.task-release.v1", "idempotency_key": "release-held"})), http.StatusOK)
	want(t, "released task", f.state(task), "queued/-")

	gone := filepath.Join(r.a, "episode-gone")
	must(t, os.Mkdir(gone, 0o700))
	later := withWorkdir("gone", gone)
	later["release"] = false
	removed := f.created(clientAToken, later)
	must(t, os.Remove(gone))
	refused(t, f.post("/v1/tasks/"+string(removed)+"/release", ownerToken, "application/json",
		bytes.NewReader(encoded(t, object{"schema": "faro.task-release.v1", "idempotency_key": "release-gone"})),
		http.StatusUnprocessableEntity), "workdir_refused", "/workdir")
	want(t, "task whose folder is gone", f.state(removed), "backlog/-")
}

// AC-2: GrantedDir owns the path rule: an absolute, clean path to an existing directory with no symlink component,
// strictly under one of the roots, is granted under that root; anything else is refused with a reason.
func TestGrantedDirGrantsACanonicalDirStrictlyUnderARoot(t *testing.T) {
	r := newClientRoots(t)
	nested := filepath.Join(r.episode, "scenes", "one")
	must(t, os.MkdirAll(nested, 0o700))
	must(t, os.Symlink(r.outside, filepath.Join(r.a, "escape")))
	must(t, os.Symlink(r.episode, filepath.Join(r.a, "alias")))
	// A sibling whose name extends the root's is not under it.
	sibling := r.a + "-other"
	must(t, os.MkdirAll(sibling, 0o700))
	roots := []string{r.b, r.a}
	for _, c := range []struct {
		name, path, root string
	}{
		{"a folder under the root", r.episode, r.a},
		{"a deeper folder", nested, r.a},
		{"under the other root", filepath.Join(r.b, "episode-2"), r.b},
	} {
		root, err := ownedfs.GrantedDir(roots, c.path)
		if err != nil || root != c.root {
			t.Errorf("%s: GrantedDir(%s) = %q, %v; want %q", c.name, c.path, root, err, c.root)
		}
	}
	for _, c := range []struct{ name, path string }{
		{"relative", "clients/a/episode-1"},
		{"not clean", r.episode + "/../episode-1"},
		{"outside every root", r.outside},
		{"a sibling extending the root's name", sibling},
		{"through a symlink out of the root", filepath.Join(r.a, "escape")},
		{"a symlink inside the root", filepath.Join(r.a, "alias")},
		{"missing", filepath.Join(r.a, "episode-9")},
		{"a file", r.file},
		{"a root itself", r.a},
	} {
		if root, err := ownedfs.GrantedDir(roots, c.path); err == nil || err.Error() == "" {
			t.Errorf("%s: GrantedDir(%s) = %q, %v; want a refusal with its reason", c.name, c.path, root, err)
		}
	}
	if root, err := ownedfs.GrantedDir(nil, r.episode); err == nil {
		t.Errorf("GrantedDir with no roots = %q, want a refusal", root)
	}
}
