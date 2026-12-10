package daemon_test

import (
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
)

// publishRepoContract makes repo's declared remote a repository whose main holds a faro-contract.toml with a [dev]
// table and a [dev.check] table with timeout_s, and makes faro's own clone and the owner's live_path clones of it.
func (f *fixture) publishRepoContract(t *testing.T, repo document, timeoutS int) {
	t.Helper()
	id := repo["id"].(string)
	remote := filepath.Join(f.dir, "remote-"+id)
	runGit(t, f.dir, "init", "-q", "-b", "main", "--object-format=sha1", remote)
	put(t, filepath.Join(remote, "faro-contract.toml"), []byte("contract = \"faro.repo-contract.v1\"\nrepo_id = \""+id+
		"\"\nenv = []\n\n[dev]\ntoolchain = \"build\"\nprotected_paths = [\"acceptance/\"]\nscratch_mib = 1024\n\n"+
		"[dev.check]\nargv = [\"make\", \"check\"]\ntimeout_s = "+strconv.Itoa(timeoutS)+"\n"))
	put(t, filepath.Join(remote, "README.md"), []byte("fixture\n"))
	runGit(t, remote, "add", "-A")
	runGit(t, remote, "commit", "-qm", "contract")
	clone, live := filepath.Join(f.dir, "clone-"+id), filepath.Join(f.dir, "owner-"+id)
	runGit(t, f.dir, "clone", "-q", remote, clone)
	runGit(t, f.dir, "clone", "-q", remote, live)
	repo["remote"], repo["path"], repo["live_path"], repo["main_branch"] = remote, clone, live, "main"
}

// A dev.repo-lite task runs its repo's check, whose cost is the repo contract's check timeout, so intake reads the
// contract at the repo's main: a check timeout that is no time at all, or one longer than any run may hold capacity,
// is refused naming the repo, before any agent work, and stores no task. A check timeout as long as the S tier's whole
// wall budget is no reason to refuse an S task (task 7548: video-studio's 3600 s check in an S task).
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
	unix := unixClient(t, f.socket)
	submit := func(repo string) (int, string) {
		spec := example[document](t, "task-spec.research")
		spec["work_type"], spec["idempotency_key"], spec["tier"] = "dev.repo-lite", "daemon:check-timeout:"+repo, "S"
		spec["repos"] = []any{document{"repo_id": repo, "kind": "primary"}}
		resp, err := request(t, t.Context(), unix, http.MethodPost, unixTasks, "", jsonBytes(t, spec))
		must(t, err)
		defer func() { _ = resp.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		must(t, err)
		return resp.StatusCode, string(body)
	}

	for _, repo := range []string{"hostres", "video-studio"} {
		status, body := submit(repo)
		if status < 400 || status >= 500 {
			t.Fatalf("a task on %s, whose check timeout_s is %d, answered %d %s, want a refusal", repo, timeouts[repo], status, body)
		}
		if !strings.Contains(body, repo) || !strings.Contains(body, "timeout_s") {
			t.Errorf("the refusal of a task on %s is %s, want it naming the repo and timeout_s", repo, body)
		}
	}
	var tasks int
	must(t, f.openDB(t, "ro").QueryRowContext(t.Context(), "SELECT count(*) FROM tasks").Scan(&tasks))
	if tasks != 0 {
		t.Errorf("%d tasks stored after the refused submissions", tasks)
	}

	status, body := submit("second-brain")
	if status != http.StatusCreated {
		t.Fatalf("an S task on second-brain, whose check timeout_s is the S budget's 3600, answered %d %s, want created", status, body)
	}
	decodeAs[*contract.IntakeResponse](t, "faro/api-write.v1#/$defs/intake_response", []byte(body))
	p.terminate(t)
}
