//go:build realproc

package codex_test

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/codexcli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/resultschema"
	"github.com/Shiftuia/faro/worker"
)

// AC-3: one real codex turn on a logged-in account returns a valid result.review.v2. It runs only
// with the realproc tag and CODEX_HOME naming a home that holds a ChatGPT login (its auth.json is
// the account's token_file), with `codex` on PATH and FARO_CODEX_REALPROC_MODEL naming the model.
// The turn reads an empty workspace and spends one small request.
func TestRealCodexTurnReturnsAReviewResult(t *testing.T) {
	home, model := os.Getenv("CODEX_HOME"), os.Getenv("FARO_CODEX_REALPROC_MODEL")
	if home == "" || model == "" {
		t.Skip("set CODEX_HOME to a home holding a ChatGPT login and FARO_CODEX_REALPROC_MODEL to its model")
	}
	if _, err := exec.LookPath("codex"); err != nil {
		t.Skip("no codex on PATH")
	}
	const file = "result.review.v2.json"
	schema, err := resultschema.Parse(file, shipped.ResultSchemaFile(t, "schemas/"+file))
	must(t, err)
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	job := codexJob(t, root, account{home: home, auth: filepath.Join(home, "auth.json")})
	job.Stage, job.WorkspaceKind = "review", contract.WorkspaceKindDir
	job.Spec.Agent.Role = "reviewer"
	job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRo}
	job.Spec.Agent.Route.Model, job.Spec.Agent.Route.Effort = contract.Key(model), contract.EffortLow
	job.Spec.Agent.Result = contract.AgentSpecResult{
		ID: schema.ID(), SHA256: schema.SHA256(), Schema: string(schema.JSON()), Wire: string(schema.Wire()),
	}
	job.Timeouts = contract.JobTimeouts{WallS: 600, StallS: 300, ExitGraceS: 30, StopGraceS: 5, ResumeMinS: 1}
	in := worker.Invocation{
		Job: job, Runner: codexcli.New(),
		Stdin: []byte("The workspace is empty: there is no change to review. Reply with status approve, a one-sentence summary, " +
			"no findings, a null question and no found items, as the output schema requires.\n"),
		Env: map[string]string{"TMPDIR": string(job.Paths.TempRoot)},
	}
	got, err := worker.HostProcess{}.Run(livewait.Context(t), in)
	must(t, err)
	if got.Failure != nil || got.Result == nil {
		t.Fatalf("real turn: failure %+v, result %v, stderr %s", got.Failure, got.Result, got.Stderr)
	}
	body, err := json.Marshal(got.Result.Body)
	must(t, err)
	if broken := schema.Validate(body, false); len(broken) > 0 {
		t.Fatalf("result %s breaks result.review.v2: %+v", body, broken)
	}
	if got.SessionID == nil || got.Usage.OutputTokens == 0 || got.Usage.CostUSD != nil || got.Transcript == nil {
		t.Errorf("session %v, usage %+v, transcript %+v: want a thread, tokens, a null cost and its rollout",
			got.SessionID, got.Usage, got.Transcript)
	}
	if !strings.HasPrefix(string(got.Transcript.Path), filepath.Join(home, "sessions")) {
		t.Errorf("transcript %s is not the thread's rollout under %s", got.Transcript.Path, home)
	}
}
