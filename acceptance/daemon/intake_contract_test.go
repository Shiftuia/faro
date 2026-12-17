package daemon_test

// Each repo's remote main holds a `faro-contract.toml` whose `[dev.check] timeout_s` is 0, 1000000 or 3600, faro's
// clone and the live path cloning it; an S dev.repo-lite task on the first two is refused with a 4xx naming the repo
// and `timeout_s`, storing no task, and on the third is created (task 7548).

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
)

// repoContractUnusable is api-write.v1's typed refusal of a task whose repo contract cannot serve its work type.
const repoContractUnusable = "repo_contract_unusable"

// devContract is a faro-contract.toml for repo id with a [dev] table whose toolchain is the fixture's "build" image
// and whose check takes timeoutS; withoutDev leaves the [dev] table out and keeps the rest valid.
func devContract(id string, timeoutS int, withoutDev bool) string {
	head := "contract = \"faro.repo-contract.v1\"\nrepo_id = \"" + id + "\"\nenv = []\n"
	if withoutDev {
		return head
	}
	return head + "\n[dev]\ntoolchain = \"build\"\nprotected_paths = [\"acceptance/\"]\nscratch_mib = 1024\n\n" +
		"[dev.check]\nargv = [\"make\", \"check\"]\ntimeout_s = " + strconv.Itoa(timeoutS) + "\n"
}

// publishRepo makes repo's declared remote a repository whose main holds files (a README besides), and makes faro's
// own clone and the owner's live_path clones of it.
func (f *fixture) publishRepo(t *testing.T, repo document, files map[string]string) {
	t.Helper()
	id := repo["id"].(string)
	remote := filepath.Join(f.dir, "remote-"+id)
	runGit(t, f.dir, "init", "-q", "-b", "main", "--object-format=sha1", remote)
	put(t, filepath.Join(remote, "README.md"), []byte("fixture\n"))
	for name, body := range files {
		put(t, filepath.Join(remote, name), []byte(body))
	}
	runGit(t, remote, "add", "-A")
	runGit(t, remote, "commit", "-qm", "publish")
	clone, live := filepath.Join(f.dir, "clone-"+id), filepath.Join(f.dir, "owner-"+id)
	runGit(t, f.dir, "clone", "-q", remote, clone)
	runGit(t, f.dir, "clone", "-q", remote, live)
	repo["remote"], repo["path"], repo["live_path"], repo["main_branch"] = remote, clone, live, "main"
}

// publishRepoContract publishes repo with a faro-contract.toml holding a [dev] table and a [dev.check] table with
// timeout_s.
func (f *fixture) publishRepoContract(t *testing.T, repo document, timeoutS int) {
	t.Helper()
	f.publishRepo(t, repo, map[string]string{"faro-contract.toml": devContract(repo["id"].(string), timeoutS, false)})
}

// commitOnRemoteMain commits files onto the main branch of repo's declared remote, as a push to it would; an empty
// body deletes the file.
func commitOnRemoteMain(t *testing.T, repo document, files map[string]string) {
	t.Helper()
	remote := repo["remote"].(string)
	for name, body := range files {
		if body == "" {
			must(t, os.Remove(filepath.Join(remote, name)))
			continue
		}
		put(t, filepath.Join(remote, name), []byte(body))
	}
	runGit(t, remote, "add", "-A")
	runGit(t, remote, "commit", "-qm", "change the contract")
}

// bindDevRepo gives the fixture what the shipped dev.repo needs to be submitted: dev.repo-lite's binding, the
// test-author, reviewer and architect roles at a new agent-skills pin, the dev.repo and dev.repo-lite declarations with their result schemas,
// and the "build" toolchain image a repo contract names.
func (f *fixture) bindDevRepo(t *testing.T) {
	t.Helper()
	shipped.WriteWorkTypes(t, filepath.Join(f.dir, "types"), map[string][]byte{
		"dev.repo.json":      shipped.WorkType(t, "dev.repo"),
		"dev.repo-lite.json": shipped.WorkType(t, "dev.repo-lite"),
	})
	shipped.WriteWorkTypes(t, filepath.Join(f.dir, "types"), shipped.SchemasOf(t, "dev.repo"))
	shipped.WriteWorkTypes(t, filepath.Join(f.dir, "types"), shipped.SchemasOf(t, "dev.repo-lite"))
	f.bindDevRepoLite(t)
	skills := filepath.Join(f.dir, "skills")
	bridges := map[string]contract.RoleBridge{"test-author": skillstest.RW("dev.repo"), "reviewer": skillstest.RO("dev.repo"), "architect": skillstest.RO("dev.repo")}
	for _, id := range []string{"test-author", "reviewer", "architect"} {
		role := filepath.Join(skills, "roles", id)
		must(t, os.MkdirAll(role, 0o700))
		put(t, filepath.Join(role, "role.yaml"), []byte(skillstest.Manifest(id, bridges[id])))
		put(t, filepath.Join(role, "instructions.md"), []byte("A fixture role; it never runs.\n"))
	}
	runGit(t, skills, "add", "roles")
	runGit(t, skills, "commit", "-qm", "dev.repo roles")
	f.cfg["agent_skills"].(document)["ref"] = runGit(t, skills, "rev-parse", "HEAD")
	f.cfg["images"].(document)["build"] = document{"ref": "localhost/faro-build@sha256:" + strings.Repeat("d", 64)}
}

// refusal is api-write.v1's error reply.
type refusal struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// devSubmitter posts task specs over the daemon's Unix socket and answers each reply's status and body.
type devSubmitter struct{ unix *http.Client }

// post sends body to target over the socket and returns the status and the reply.
func (s devSubmitter) post(t *testing.T, target string, body []byte) (int, []byte) {
	t.Helper()
	resp, err := request(t, t.Context(), s.unix, http.MethodPost, target, "", body)
	must(t, err)
	defer func() { _ = resp.Body.Close() }()
	reply, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	must(t, err)
	return resp.StatusCode, reply
}

// submit posts a work type task on repo under key, held in backlog unless release.
func (s devSubmitter) submit(t *testing.T, workType, repo, key string, release bool) (int, []byte) {
	t.Helper()
	spec := example[document](t, "task-spec.research")
	spec["work_type"], spec["idempotency_key"], spec["tier"], spec["release"] = workType, "daemon:repo-contract:"+key, "S", release
	spec["repos"] = []any{document{"repo_id": repo, "kind": "primary"}}
	return s.post(t, unixTasks, jsonBytes(t, spec))
}

// refused fails t unless status and reply are the typed 422 repo_contract_unusable naming repo and every one of
// missing.
func refused(t *testing.T, what string, status int, reply []byte, repo string, missing ...string) {
	t.Helper()
	var got refusal
	if err := json.Unmarshal(reply, &got); err != nil || status != http.StatusUnprocessableEntity || got.Code != repoContractUnusable {
		t.Errorf("%s answered %d %s, want 422 %s", what, status, reply, repoContractUnusable)
		return
	}
	for _, text := range append([]string{repo}, missing...) {
		if !strings.Contains(got.Message, text) {
			t.Errorf("%s was refused with %q, want it naming %q", what, got.Message, text)
		}
	}
}

func (f *fixture) countTasks(t *testing.T) int {
	t.Helper()
	var n int
	must(t, f.openDB(t, "ro").QueryRowContext(t.Context(), "SELECT count(*) FROM tasks").Scan(&n))
	return n
}

// A dev.repo-lite task runs its repo's check, whose cost is the repo contract's check timeout, so intake reads the
// contract at the repo's main: a check timeout that is no time at all, or one longer than any run may hold capacity,
// is refused naming the repo, before any agent work, and stores no task. A check timeout as long as the S tier's whole
// wall budget is no reason to refuse an S task (task 7548: video-studio's 3600 s check in an S task). The refusal is
// the typed repo_contract_unusable every unusable repo contract answers (task 18372).
func TestServeRefusesATaskWhoseRepoCheckTimeoutIsNonsense(t *testing.T) {
	f := newFixture(t)
	shipped.WriteWorkTypes(t, filepath.Join(f.dir, "types"), map[string][]byte{
		"dev.repo-lite.json": shipped.WorkType(t, "dev.repo-lite"),
		devSchemaFile:        shipped.AllSchemas(t)[devSchemaFile],
	})
	f.bindDevRepoLite(t)
	f.cfg["images"].(document)["build"] = document{"ref": "localhost/faro-build@sha256:" + strings.Repeat("d", 64)}
	repos := f.cfg["repos"].([]any)
	video := document{"id": "video-studio"}
	f.cfg["repos"] = append(repos, video)
	timeouts := map[string]int{"hostres": 0, "video-studio": 1000000, "second-brain": 3600}
	for _, r := range f.cfg["repos"].([]any) {
		repo := r.(document)
		f.publishRepoContract(t, repo, timeouts[repo["id"].(string)])
	}
	f.writeConfig(t)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	s := devSubmitter{unix: unixClient(t, f.socket)}

	for _, repo := range []string{"hostres", "video-studio"} {
		status, body := s.submit(t, "dev.repo-lite", repo, "check-timeout:"+repo, true)
		refused(t, "a task on "+repo+", whose check timeout_s is "+strconv.Itoa(timeouts[repo])+",", status, body, repo, "timeout_s")
	}
	if n := f.countTasks(t); n != 0 {
		t.Errorf("%d tasks stored after the refused submissions", n)
	}

	status, body := s.submit(t, "dev.repo-lite", "second-brain", "check-timeout:second-brain", true)
	if status != http.StatusCreated {
		t.Fatalf("an S task on second-brain, whose check timeout_s is the S budget's 3600, answered %d %s, want created", status, body)
	}
	decodeAs[*contract.IntakeResponse](t, "faro/api-write.v1#/$defs/intake_response", body)
	p.terminate(t)
}

// AC-1: a dev.repo task runs in its repo's [dev] settings, so intake reads the repo contract at the repo's main and
// refuses at once, with the typed repo_contract_unusable naming the repo and what is missing, a task whose repo has
// no faro-contract.toml or a contract without a [dev] table: queued or held in backlog alike, and storing nothing.
// A repo whose contract has a [dev] table takes the task; a research task, which needs no repo contract, is taken on
// a repo that has none.
func TestServeRefusesADevRepoTaskWhoseRepoContractHasNoDevSettings(t *testing.T) {
	f := newFixture(t)
	f.bindDevRepo(t)
	repos := f.cfg["repos"].([]any)
	f.cfg["repos"] = append(repos, document{"id": "video-studio"})
	for _, r := range f.cfg["repos"].([]any) {
		repo := r.(document)
		switch id := repo["id"].(string); id {
		case "hostres":
			f.publishRepo(t, repo, nil)
		case "second-brain":
			f.publishRepo(t, repo, map[string]string{"faro-contract.toml": devContract(id, 1800, true)})
		default:
			f.publishRepoContract(t, repo, 1800)
		}
	}
	f.writeConfig(t)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	s := devSubmitter{unix: unixClient(t, f.socket)}

	for _, c := range []struct{ repo, missing string }{{"hostres", "faro-contract.toml"}, {"second-brain", "[dev]"}} {
		for _, release := range []bool{true, false} {
			key := c.repo + ":release=" + strconv.FormatBool(release)
			status, body := s.submit(t, "dev.repo", c.repo, key, release)
			refused(t, "a dev.repo task on "+c.repo+" (release "+strconv.FormatBool(release)+")", status, body, c.repo, c.missing)
		}
	}
	if n := f.countTasks(t); n != 0 {
		t.Fatalf("%d tasks stored after the refused submissions", n)
	}

	status, body := s.submit(t, "dev.repo", "video-studio", "video-studio", true)
	if status != http.StatusCreated {
		t.Fatalf("a dev.repo task on video-studio, whose contract has a [dev] table, answered %d %s, want created", status, body)
	}
	decodeAs[*contract.IntakeResponse](t, "faro/api-write.v1#/$defs/intake_response", body)
	status, body = s.submit(t, "research", "hostres", "research-on-hostres", true)
	if status != http.StatusCreated {
		t.Errorf("a research task on hostres, which has no repo contract, answered %d %s, want created", status, body)
	}
	p.terminate(t)
}

// AC-1: a backlog task's repo contract may change before it is released, so release reads it again at the repo's
// main: a dev.repo task held while its repo's contract had a [dev] table is refused at release, with the typed
// repo_contract_unusable naming the repo and what is missing, once its main loses the table or the whole contract, and
// stays in backlog.
func TestServeRefusesReleasingADevRepoTaskWhoseRepoContractBroke(t *testing.T) {
	f := newFixture(t)
	f.bindDevRepo(t)
	for _, r := range f.cfg["repos"].([]any) {
		f.publishRepoContract(t, r.(document), 1800)
	}
	f.writeConfig(t)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	s := devSubmitter{unix: unixClient(t, f.socket)}

	held := map[string]contract.UUID{}
	for _, r := range f.cfg["repos"].([]any) {
		id := r.(document)["id"].(string)
		status, body := s.submit(t, "dev.repo", id, "held:"+id, false)
		if status != http.StatusCreated {
			t.Fatalf("a backlog dev.repo task on %s, whose contract has a [dev] table, answered %d %s, want created", id, status, body)
		}
		held[id] = decodeAs[*contract.IntakeResponse](t, "faro/api-write.v1#/$defs/intake_response", body).TaskID
	}
	broken := map[string]map[string]string{
		"hostres":      {"faro-contract.toml": ""},
		"second-brain": {"faro-contract.toml": devContract("second-brain", 1800, true)},
	}
	missing := map[string]string{"hostres": "faro-contract.toml", "second-brain": "[dev]"}
	for _, r := range f.cfg["repos"].([]any) {
		repo := r.(document)
		commitOnRemoteMain(t, repo, broken[repo["id"].(string)])
	}

	for id, task := range held {
		release := jsonBytes(t, document{"schema": "faro.task-release.v1", "idempotency_key": "daemon:release:" + id})
		status, body := s.post(t, unixTasks+"/"+string(task)+"/release", release)
		refused(t, "releasing the backlog dev.repo task on "+id+" after its contract broke", status, body, id, missing[id])
		var state string
		must(t, f.openDB(t, "ro").QueryRowContext(t.Context(), "SELECT state FROM tasks WHERE id=?", string(task)).Scan(&state))
		if state != string(contract.TaskStateBacklog) {
			t.Errorf("the refused release left the task on %s in %s, want backlog", id, state)
		}
	}
	p.terminate(t)
}
