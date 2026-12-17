package opencode_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/adapters/opencodecli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/worker"
)

// fixtureSession is the session id the captures under testdata/opencode name; the fake
// replaces it with the session id of the process it plays.
const fixtureSession = "ses_494719016ffe85dkDMj0FPRbHK"

// Canaries: what the account's home holds of its sign-in, and what a poisoned host environment
// holds that would choose another account or bill an API key instead of the account's own auth.
const (
	loginCanary   = "opencode-fixture-login-7e3a91"
	hostKeyCanary = "opencode-host-api-key-poison-92c1"
)

// assignedSession is the session faro assigns a fresh job; opencode names its own session.
const assignedSession = "0193a1b2-c3d4-7e5f-8a9b-000000000c91"

const (
	freeModel = "opencode/free-model"
	paidModel = "opencode/paid-model"
	prompt    = "OpenCode acceptance prompt.\n"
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
		t.Skip("the fake opencode is a POSIX shell script run in its own process group")
	}
}

// fakeOpencode is the only `opencode` on the test PATH: it replays one planned turn per process,
// in order, and records each call under calls/<n>.
type fakeOpencode struct {
	root    string
	planned int
}

// turn is one planned process of the fake.
type turn struct {
	stdout, stderr []byte
	code           int
	action         string
	keep           bool
	refresh        []byte
	edit           []byte
}

func newFakeOpencode(t *testing.T) *fakeOpencode {
	t.Helper()
	unixOnly(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	must(t, err)
	for _, dir := range []string{"calls", "plan", "host-home"} {
		must(t, os.MkdirAll(filepath.Join(root, dir), 0o700))
	}
	must(t, fakebin.Write(filepath.Join(root, "opencode"), read(t, "testdata/fake-opencode"), 0o700))
	t.Setenv("PATH", root)
	t.Setenv("HOME", filepath.Join(root, "host-home"))
	t.Setenv("OPENAI_API_KEY", hostKeyCanary)
	t.Setenv("ANTHROPIC_API_KEY", hostKeyCanary)
	t.Setenv("OPENROUTER_API_KEY", hostKeyCanary)
	t.Setenv("OPENCODE_API_KEY", hostKeyCanary)
	t.Setenv("FARO_OPENCODE_CANARY", hostKeyCanary)
	return &fakeOpencode{root: root}
}

// sessionOf is the session id the fake's n-th process names when it starts a fresh one.
func sessionOf(n int) string { return fmt.Sprintf("ses_faro_fixture_%06d", 60579+n) }

func (f *fakeOpencode) plan(t *testing.T, p turn) {
	t.Helper()
	f.planned++
	prefix := filepath.Join(f.root, "plan", strconv.Itoa(f.planned))
	write(t, prefix+".stdout", p.stdout)
	write(t, prefix+".stderr", p.stderr)
	write(t, prefix+".exit", []byte(strconv.Itoa(p.code)))
	write(t, prefix+".action", []byte(p.action))
	write(t, prefix+".session", []byte(sessionOf(f.planned)))
	if p.keep {
		write(t, prefix+".keep", nil)
	}
	if p.refresh != nil {
		write(t, prefix+".refresh", p.refresh)
	}
	if p.edit != nil {
		write(t, prefix+".edit", p.edit)
	}
}

func (f *fakeOpencode) calls(t *testing.T) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(f.root, "calls"))
	must(t, err)
	return len(entries)
}

func (f *fakeOpencode) field(t *testing.T, n int, name string) string {
	t.Helper()
	return string(read(t, filepath.Join(f.root, "calls", strconv.Itoa(n), name)))
}

func (f *fakeOpencode) argv(t *testing.T, n int) []string {
	t.Helper()
	return strings.Split(strings.TrimSuffix(f.field(t, n, "argv"), "\x00"), "\x00")
}

// capture is a recording under testdata/opencode as it is.
func capture(t *testing.T, name string) []byte {
	t.Helper()
	return read(t, filepath.Join("..", "..", "testdata", "opencode", name+".stdout.jsonl"))
}

// fixture is a capture with its session id replaced by the fake's placeholder.
func fixture(t *testing.T, name string) []byte {
	t.Helper()
	raw := capture(t, name)
	if !bytes.Contains(raw, []byte(fixtureSession)) {
		t.Fatalf("capture %s names no session", name)
	}
	return bytes.ReplaceAll(raw, []byte(fixtureSession), []byte("__FARO_SESSION__"))
}

// withText replaces the final text event's part.text with body, compact JSON.
func withText(t *testing.T, raw, body []byte) []byte {
	t.Helper()
	lines := bytes.Split(raw, []byte("\n"))
	for i := len(lines) - 1; i >= 0; i-- {
		var event map[string]any
		d := json.NewDecoder(bytes.NewReader(lines[i]))
		d.UseNumber()
		if d.Decode(&event) != nil || event["type"] != "text" {
			continue
		}
		part := event["part"].(map[string]any)
		part["text"] = string(body)
		out, err := json.Marshal(event)
		must(t, err)
		lines[i] = out
		return bytes.Join(lines, []byte("\n"))
	}
	t.Fatal("capture has no text event")
	return nil
}

func researchBody(t *testing.T) []byte {
	t.Helper()
	var compact bytes.Buffer
	must(t, json.Compact(&compact, shipped.ResearchDone[json.RawMessage](t)))
	return compact.Bytes()
}

func succeed(t *testing.T, body []byte) turn {
	t.Helper()
	return turn{stdout: withText(t, fixture(t, "free-ok"), body), keep: true}
}

// account is one opencode account: a HOME directory the CLI keeps its sign-in and sessions in.
type account struct {
	home, login string
	state       []byte
}

func newAccount(t *testing.T, parent string) account {
	t.Helper()
	home := filepath.Join(parent, "opencode-home")
	must(t, os.MkdirAll(filepath.Join(home, ".local", "share", "opencode"), 0o700))
	a := account{
		home:  home,
		login: filepath.Join(home, ".local", "share", "opencode", "auth.json"),
		state: loginJSON(loginCanary),
	}
	write(t, a.login, a.state)
	return a
}

func loginJSON(token string) []byte {
	return fmt.Appendf(nil, `{"opencode":{"type":"api","key":%q}}`+"\n", token)
}

func opencodeJob(t *testing.T, root string, a account, model string) contract.Job {
	t.Helper()
	job := shipped.Instance[struct{ Payload struct{ Job contract.Job } }](t, "command.start-job").Payload.Job
	job.StageRunID = "0193a1b2-c3d4-7e5f-8a9b-000000000c92"
	hex := strings.ReplaceAll(string(job.StageRunID), "-", "")
	job.Paths = contract.JobPaths{
		RunDir:    contract.AbsPath(filepath.Join(root, "runs", hex)),
		Workspace: contract.AbsPath(filepath.Join(root, "work", hex)),
		TempRoot:  contract.AbsPath(filepath.Join(root, "tmp")),
	}
	for _, dir := range []string{
		filepath.Join(string(job.Paths.RunDir), "cli", "skills"),
		string(job.Paths.Workspace),
		string(job.Paths.TempRoot),
	} {
		must(t, os.MkdirAll(dir, 0o700))
	}
	job.WorkspaceKind = contract.WorkspaceKindDir
	job.Repos = []contract.JobReposElem{}
	job.Timeouts = contract.JobTimeouts{WallS: 30, StallS: 15, ExitGraceS: 5, StopGraceS: 1, ResumeMinS: 1}
	agent := *job.Spec.Agent
	agent.Route = contract.Route{
		CLI: contract.CLIOpencode, Model: contract.Key(model), Effort: contract.EffortHigh,
		AccountID: "opencode-free", Source: contract.RouteSourceRoutingTable,
	}
	agent.TokenFile = contract.AbsPath(a.home)
	agent.Session = contract.AgentSpecSession{Mode: contract.AgentSpecSessionModeNew, SessionID: assignedSession}
	agent.DecisionAutoDefault = nil
	job.Spec.Agent = &agent
	return job
}

func runTurn(t *testing.T, job contract.Job) worker.InvocationResult {
	t.Helper()
	got, err := worker.HostProcess{}.Run(livewait.Context(t), worker.Invocation{
		Job: job, Runner: opencodecli.New(), Stdin: []byte(prompt),
		Env: map[string]string{"TMPDIR": string(job.Paths.TempRoot)},
	})
	must(t, err)
	return got
}

func decimalEqual(t *testing.T, got *contract.Decimal, want string) {
	t.Helper()
	if got == nil {
		t.Fatalf("decimal is nil, want %s", want)
	}
	a, okA := new(big.Rat).SetString(string(*got))
	b, okB := new(big.Rat).SetString(want)
	if !okA || !okB || a.Cmp(b) != 0 {
		t.Errorf("decimal = %q, want %s", *got, want)
	}
}
