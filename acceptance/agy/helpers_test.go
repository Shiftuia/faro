package agy_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/agycli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
)

// fixtureConversation is the conversation id the captures under testdata/agy name; the fake
// replaces it with the conversation of the process it plays.
const fixtureConversation = "7d1c4e2a-90b3-4f5e-8a61-2c0b9e4f3a17"

// Canaries: what the account's home holds of its sign-in, and what a poisoned host environment
// holds that would choose another account or bill an API key instead of the subscription.
const (
	loginCanary   = "agy-fixture-login-5b0e7c"
	hostKeyCanary = "agy-host-api-key-poison-81d4"
)

// assignedSession is the session faro assigns a fresh job; agy names its own conversation.
const assignedSession = "0193a1b2-c3d4-7e5f-8a9b-000000000a91"

// geminiModel and claudeModel are route models of the account's two limit pools.
const (
	geminiModel = "gemini-3.1-pro-high"
	claudeModel = "claude-sonnet-4-6"
)

func must(t testing.TB, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

func read(t testing.TB, path string) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	must(t, err)
	return raw
}

func write(t testing.TB, path string, raw []byte) {
	t.Helper()
	must(t, os.WriteFile(path, raw, 0o600))
}

func unixOnly(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "linux" && runtime.GOOS != "darwin" {
		t.Skip("the fake agy is a POSIX shell script run in its own process group")
	}
}

// fakeAgy is the only `agy` on the test PATH: it replays one planned turn per process, in
// order, and records each call under calls/<n>.
type fakeAgy struct {
	root    string
	planned int
}

// turn is one planned process of the fake.
type turn struct {
	stdout, stderr []byte
	code           int
	action         string
	// keep marks the conversation as one the CLI keeps, so a later process can resume it.
	keep bool
	// refresh is what the process writes as its sign-in state under $HOME/.gemini.
	refresh []byte
}

func newFakeAgy(t *testing.T) *fakeAgy {
	t.Helper()
	unixOnly(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	for _, dir := range []string{"calls", "plan", "host-home"} {
		must(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
	}
	must(t, fakebin.Write(filepath.Join(root, "agy"), read(t, "testdata/fake-agy"), 0o700))
	// An exclusive PATH, a host home that is no account's, and a poisoned environment the turn
	// must not hand its CLI: API keys and cloud credentials that would bill or choose otherwise.
	t.Setenv("PATH", root)
	t.Setenv("HOME", filepath.Join(root, "host-home"))
	t.Setenv("GEMINI_API_KEY", hostKeyCanary)
	t.Setenv("GOOGLE_API_KEY", hostKeyCanary)
	t.Setenv("GOOGLE_APPLICATION_CREDENTIALS", filepath.Join(root, "host-home", "adc.json"))
	t.Setenv("GOOGLE_CLOUD_PROJECT", hostKeyCanary)
	t.Setenv("FARO_AGY_CANARY", hostKeyCanary)
	return &fakeAgy{root: root}
}

// conversationOf is the conversation the fake's n-th process names when it starts a fresh one.
func conversationOf(n int) string { return fmt.Sprintf("7d1c4e2a-90b3-4f5e-8a61-%012d", 2330+n) }

func (f *fakeAgy) plan(t *testing.T, p turn) {
	t.Helper()
	f.planned++
	prefix := filepath.Join(f.root, "plan", strconv.Itoa(f.planned))
	write(t, prefix+".stdout", p.stdout)
	write(t, prefix+".stderr", p.stderr)
	write(t, prefix+".exit", []byte(strconv.Itoa(p.code)))
	write(t, prefix+".action", []byte(p.action))
	write(t, prefix+".conversation", []byte(conversationOf(f.planned)))
	if p.keep {
		write(t, prefix+".keep", nil)
	}
	if p.refresh != nil {
		write(t, prefix+".refresh", p.refresh)
	}
}

func (f *fakeAgy) calls(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.root, "calls"))
	must(t, err)
	return len(entries)
}

func (f *fakeAgy) field(t *testing.T, n int, name string) string {
	t.Helper()
	return string(read(t, filepath.Join(f.root, "calls", strconv.Itoa(n), name)))
}

// argv is the arguments the n-th process got, its name aside.
func (f *fakeAgy) argv(t *testing.T, n int) []string {
	t.Helper()
	return strings.Split(strings.TrimSuffix(f.field(t, n, "argv"), "\x00"), "\x00")
}

// capture is a recording under testdata/agy as it is.
func capture(t *testing.T, name string) []byte {
	t.Helper()
	return read(t, filepath.Join("..", "..", "testdata", "agy", name+".stdout.jsonl"))
}

// fixture is a capture with its conversation replaced by the fake's placeholder.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw := capture(t, name)
	if !bytes.Contains(raw, []byte(fixtureConversation)) {
		t.Fatalf("capture %s names no conversation", name)
	}
	return bytes.ReplaceAll(raw, []byte(fixtureConversation), []byte("__FARO_CONVERSATION__"))
}

// withResult replaces the structured output of the capture's result event with body, the stage
// result the CLI's terminal event carries.
func withResult(t *testing.T, raw, body []byte) []byte {
	t.Helper()
	lines := bytes.Split(raw, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var event struct {
			Event  string         `json:"event"`
			Result map[string]any `json:"result"`
		}
		if json.Unmarshal(lines[i], &event) != nil || event.Event != "result" {
			continue
		}
		var whole map[string]any
		d := json.NewDecoder(bytes.NewReader(lines[i]))
		d.UseNumber()
		must(t, d.Decode(&whole))
		var structured any
		must(t, json.Unmarshal(body, &structured))
		result := whole["result"].(map[string]any)
		result["structured_output"], result["response"] = structured, string(body)+"\n"
		out, err := json.Marshal(whole)
		must(t, err)
		lines[i] = out
		return bytes.Join(lines, []byte("\n"))
	}
	t.Fatal("capture has no result event")
	return nil
}

// researchBody is the shipped research result the conformance and worker jobs expect, compact.
func researchBody(t *testing.T) []byte {
	t.Helper()
	var compact bytes.Buffer
	must(t, json.Compact(&compact, shipped.ResearchDone[json.RawMessage](t)))
	return compact.Bytes()
}

// succeed is a successful turn whose structured output is body, in a conversation the CLI keeps.
func succeed(t *testing.T, body []byte) turn {
	t.Helper()
	return turn{stdout: withResult(t, fixture(t, "structured-ok"), body), keep: true}
}

// account is one agy account: a HOME directory the CLI keeps its sign-in and conversations in.
type account struct {
	home, login string
	state       []byte
}

func newAccount(t *testing.T, parent string) account {
	t.Helper()
	home := filepath.Join(parent, "agy-home")
	must(t, os.MkdirAll(filepath.Join(home, ".gemini", "antigravity-cli"), 0o700))
	a := account{home: home, login: filepath.Join(home, ".gemini", "oauth_creds.json"), state: loginJSON(loginCanary)}
	write(t, a.login, a.state)
	write(t, filepath.Join(home, ".gemini", "antigravity-cli", "settings.json"), []byte("{}\n"))
	return a
}

func loginJSON(token string) []byte {
	return fmt.Appendf(nil, `{"access_token":%q,"refresh_token":"agy-fixture-refresh","expiry_date":1796000000000}`+"\n", token)
}

// agyJob is an execute job of the research declaration routed to an agy account on model, with
// its run directory, CLI directory, workspace and temp root in place.
func agyJob(t *testing.T, root string, a account, model string) contract.Job {
	t.Helper()
	job := shipped.Instance[struct{ Payload struct{ Job contract.Job } }](t, "command.start-job").Payload.Job
	job.StageRunID = "0193a1b2-c3d4-7e5f-8a9b-000000000a92"
	hex := strings.ReplaceAll(string(job.StageRunID), "-", "")
	job.Paths = contract.JobPaths{
		RunDir:    contract.AbsPath(filepath.Join(root, "runs", hex)),
		Workspace: contract.AbsPath(filepath.Join(root, "work", hex)),
		TempRoot:  contract.AbsPath(filepath.Join(root, "tmp")),
	}
	for _, dir := range []string{filepath.Join(string(job.Paths.RunDir), "cli", "skills"), string(job.Paths.Workspace), string(job.Paths.TempRoot)} {
		must(t, os.MkdirAll(dir, 0o700))
	}
	job.WorkspaceKind = contract.WorkspaceKindDir
	job.Repos = []contract.JobReposElem{}
	job.Timeouts = contract.JobTimeouts{WallS: 30, StallS: 15, ExitGraceS: 5, StopGraceS: 1, ResumeMinS: 1}
	agent := *job.Spec.Agent
	agent.Route = contract.Route{
		CLI: contract.CLIAgy, Model: contract.Key(model), Effort: contract.EffortHigh,
		AccountID: "agy-owner", Source: contract.RouteSourceRoutingTable,
	}
	agent.TokenFile = contract.AbsPath(a.home)
	agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeNew, SessionID: assignedSession}
	agent.DecisionAutoDefault = nil
	job.Spec.Agent = &agent
	return job
}

const prompt = "Agy acceptance prompt.\n"

// runTurn runs one turn of job through the agy runner on the host, as a payload without a
// container does.
func runTurn(t *testing.T, job contract.Job) worker.InvocationResult {
	t.Helper()
	ctx := livewait.Context(t)
	got, err := worker.HostProcess{}.Run(ctx, worker.Invocation{
		Job: job, Runner: agycli.New(), Stdin: []byte(prompt),
		Env: map[string]string{"TMPDIR": string(job.Paths.TempRoot)},
	})
	must(t, err)
	return got
}
