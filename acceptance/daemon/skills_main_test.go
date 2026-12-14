package daemon_test

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/skillstest"
	"github.com/Shiftuia/faro/contract"
)

// followMain makes the fixture's agent-skills a remote whose main holds the fixture's pin, gives faro its own clone
// of it with agent_skills.ref left to its default (main), and then pushes a commit adding critic, a read-only role
// for research that no config names, to the remote alone: faro's clone does not hold it.
func (f *fixture) followMain(t *testing.T) {
	t.Helper()
	remote, clone, author := filepath.Join(f.dir, "skills-remote"), filepath.Join(f.dir, "skills-clone"), filepath.Join(f.dir, "skills-author")
	runGit(t, f.dir, "init", "-q", "--bare", "-b", "main", "--object-format=sha1", remote)
	runGit(t, filepath.Join(f.dir, "skills"), "push", "-q", remote, f.pin+":refs/heads/main")
	runGit(t, f.dir, "clone", "-q", remote, clone)
	runGit(t, f.dir, "clone", "-q", remote, author)
	role := filepath.Join(author, "roles", "critic")
	must(t, os.MkdirAll(role, 0o700))
	put(t, filepath.Join(role, "role.yaml"), []byte(skillstest.Manifest("critic", skillstest.RO("research"))))
	put(t, filepath.Join(role, "instructions.md"), []byte("Doubt the fixture; it will never run.\n"))
	runGit(t, author, "add", "roles")
	runGit(t, author, "commit", "-qm", "critic role")
	runGit(t, author, "push", "-q", "origin", "main")
	f.cfg["agent_skills"] = document{"path": clone}
	f.writeConfig(t)
}

// AC-1: the composed faro serve takes its roles from agent-skills main through its own fetch: a research task in
// critic, a role pushed to the remote after faro's clone was made and named by no config, is created; a role main
// lacks is refused as unknown.
func TestServeTakesARolePushedToAgentSkillsMain(t *testing.T) {
	f := newFixture(t)
	f.followMain(t)
	p := start(t, faroBinary, f)
	p.awaitUnix(t, f.socket)
	unix := devSubmitter{unix: unixClient(t, f.socket)}
	resp, err := request(t, t.Context(), unix.unix, http.MethodPost, "http://faro/v1/switches", "", pauseBody(t))
	decodeAs[*contract.Accepted](t, "faro/api-write.v1#/$defs/accepted", response(t, resp, err, http.StatusOK))

	for _, c := range []struct {
		role   string
		status int
		code   string
	}{{"critic", http.StatusCreated, ""}, {"ghost", http.StatusUnprocessableEntity, "unknown_role"}} {
		spec := example[document](t, "task-spec.research")
		spec["idempotency_key"], spec["role"] = "daemon:skills-main:"+c.role, c.role
		status, reply := unix.post(t, unixTasks, jsonBytes(t, spec))
		var got refusal
		_ = json.Unmarshal(reply, &got)
		if status != c.status || got.Code != c.code {
			t.Errorf("a research task in role %s answered %d %s, want %d %s", c.role, status, reply, c.status, c.code)
		}
	}
	p.terminate(t)
}
