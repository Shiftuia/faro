package codex_test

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
	"github.com/Shiftuia/faro/adapters/codexcli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
)

// fixtureThread is the thread id the fixtures under testdata/codex name; the fake replaces it
// with the thread of the process it plays.
const fixtureThread = "019aef3c-5a11-7d42-9b8e-3f6c2a1d0e77"

// Canaries: the account's login tokens, and what a poisoned host environment holds.
const (
	accessCanary  = "codex-fixture-access-6f1c0b"
	refreshCanary = "codex-fixture-refresh-9a2e41"
	hostKeyCanary = "codex-host-api-key-poison-3d7f"
)

// assignedSession is the session faro assigns a fresh job; the Codex CLI names its own.
const assignedSession = "0193a1b2-c3d4-7e5f-8a9b-0000000008a2"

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
		t.Skip("the fake codex is a POSIX shell script run in its own process group")
	}
}

// fakeCodex is the only `codex` on the test PATH: it replays one planned turn per process,
// in order, and records each call under calls/<n>.
type fakeCodex struct {
	root    string
	planned int
}

// turn is one planned process of the fake.
type turn struct {
	stdout, stderr []byte
	code           int
	action         string
	// transcript is appended to the thread's rollout under $CODEX_HOME/sessions.
	transcript string
	// lastMessage is written to the file an --output-last-message names, if any.
	lastMessage []byte
	// refresh is what the process writes over $CODEX_HOME/auth.json, as a login refresh does.
	refresh []byte
}

func newFakeCodex(t *testing.T) *fakeCodex {
	t.Helper()
	unixOnly(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	for _, dir := range []string{"calls", "plan", "home", "ambient-codex-home"} {
		must(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
	}
	must(t, fakebin.Write(filepath.Join(root, "codex"), read(t, "testdata/fake-codex"), 0o700))
	// An exclusive PATH, a home of its own, and a poisoned environment the turn must not reach
	// its CLI: an ambient CODEX_HOME and API keys that would choose another account.
	t.Setenv("PATH", root)
	t.Setenv("HOME", filepath.Join(root, "home"))
	t.Setenv("CODEX_HOME", filepath.Join(root, "ambient-codex-home"))
	t.Setenv("OPENAI_API_KEY", hostKeyCanary)
	t.Setenv("CODEX_API_KEY", hostKeyCanary)
	t.Setenv("FARO_CODEX_CANARY", hostKeyCanary)
	return &fakeCodex{root: root}
}

// threadOf is the thread the fake's n-th process names when it starts a fresh one.
func threadOf(n int) string { return fmt.Sprintf("019aef3c-5a11-7d42-9b8e-%012d", 880+n) }

func (f *fakeCodex) plan(t *testing.T, p turn) {
	t.Helper()
	f.planned++
	prefix := filepath.Join(f.root, "plan", strconv.Itoa(f.planned))
	write(t, prefix+".stdout", p.stdout)
	write(t, prefix+".stderr", p.stderr)
	write(t, prefix+".exit", []byte(strconv.Itoa(p.code)))
	write(t, prefix+".action", []byte(p.action))
	write(t, prefix+".thread", []byte(threadOf(f.planned)))
	if p.transcript != "" {
		write(t, prefix+".transcript", []byte(p.transcript))
	}
	if p.lastMessage != nil {
		write(t, prefix+".last-message", p.lastMessage)
	}
	if p.refresh != nil {
		write(t, prefix+".refresh", p.refresh)
	}
}

func (f *fakeCodex) calls(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.root, "calls"))
	must(t, err)
	return len(entries)
}

func (f *fakeCodex) field(t *testing.T, n int, name string) string {
	t.Helper()
	return string(read(t, filepath.Join(f.root, "calls", strconv.Itoa(n), name)))
}

// argv is the arguments the n-th process got, its name aside.
func (f *fakeCodex) argv(t *testing.T, n int) []string {
	t.Helper()
	return strings.Split(strings.TrimSuffix(f.field(t, n, "argv"), "\x00"), "\x00")
}

// fixture is a capture under testdata/codex with its thread replaced by the fake's placeholder.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw := read(t, filepath.Join("..", "..", "testdata", "codex", name+".stdout.jsonl"))
	if !bytes.Contains(raw, []byte(fixtureThread)) {
		t.Fatalf("capture %s names no thread", name)
	}
	return bytes.ReplaceAll(raw, []byte(fixtureThread), []byte("__FARO_THREAD__"))
}

// withMessage replaces the text of the capture's last agent message with body, the stage result
// the CLI's final message carries.
func withMessage(t *testing.T, raw, body []byte) []byte {
	t.Helper()
	lines := bytes.Split(raw, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var event struct {
			Type string         `json:"type"`
			Item map[string]any `json:"item"`
		}
		if json.Unmarshal(lines[i], &event) != nil || event.Type != "item.completed" || event.Item["type"] != "agent_message" {
			continue
		}
		var whole map[string]any
		must(t, json.Unmarshal(lines[i], &whole))
		whole["item"].(map[string]any)["text"] = string(body)
		out, err := json.Marshal(whole)
		must(t, err)
		lines[i] = out
		return bytes.Join(lines, []byte("\n"))
	}
	t.Fatal("capture has no agent message")
	return nil
}

// researchBody is the shipped research result the conformance and worker jobs expect, compact.
func researchBody(t *testing.T) []byte {
	t.Helper()
	var compact bytes.Buffer
	must(t, json.Compact(&compact, shipped.ResearchDone[json.RawMessage](t)))
	return compact.Bytes()
}

// succeed is a successful turn whose final message is body and that appends to its rollout.
func succeed(t *testing.T, body []byte) turn {
	t.Helper()
	return turn{
		stdout: withMessage(t, fixture(t, "structured-ok"), body), lastMessage: body,
		transcript: "{\"type\":\"response_item\",\"payload\":{\"type\":\"message\",\"role\":\"assistant\"}}\n",
	}
}

// account is one Codex account: a CODEX_HOME holding a ChatGPT login.
type account struct {
	home, auth string
	login      []byte
}

func loginJSON(access, refresh string) []byte {
	return fmt.Appendf(nil, `{"OPENAI_API_KEY":null,"tokens":{"id_token":"codex-fixture-id","access_token":%q,"refresh_token":%q,"account_id":"codex-fixture-account"},"last_refresh":"2026-12-06T00:00:00Z"}`+"\n", access, refresh)
}

func newAccount(t *testing.T, parent string) account {
	t.Helper()
	home := filepath.Join(parent, "codex-home")
	must(t, os.MkdirAll(home, 0o700))
	a := account{home: home, auth: filepath.Join(home, "auth.json"), login: loginJSON(accessCanary, refreshCanary)}
	write(t, a.auth, a.login)
	return a
}

// codexJob is an execute job of the research declaration routed to a codex account, with its
// run directory, CLI directory, workspace and temp root in place.
func codexJob(t *testing.T, root string, a account) contract.Job {
	t.Helper()
	job := shipped.Instance[struct{ Payload struct{ Job contract.Job } }](t, "command.start-job").Payload.Job
	job.StageRunID = "0193a1b2-c3d4-7e5f-8a9b-0000000008a1"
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
		CLI: contract.CLICodex, Model: "gpt-5.2-codex", Effort: contract.EffortHigh,
		AccountID: "codex-a", Source: contract.RouteSourceRoutingTable,
	}
	agent.TokenFile = contract.AbsPath(a.auth)
	agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeNew, SessionID: assignedSession}
	agent.DecisionAutoDefault = nil
	job.Spec.Agent = &agent
	return job
}

const prompt = "Codex acceptance prompt.\n"

// runTurn runs one turn of job through the codex runner on the host, as a payload without a
// container does.
func runTurn(t *testing.T, job contract.Job) worker.InvocationResult {
	t.Helper()
	ctx := livewait.Context(t)
	got, err := worker.HostProcess{}.Run(ctx, worker.Invocation{
		Job: job, Runner: codexcli.New(), Stdin: []byte(prompt),
		Env: map[string]string{"TMPDIR": string(job.Paths.TempRoot)},
	})
	must(t, err)
	return got
}
