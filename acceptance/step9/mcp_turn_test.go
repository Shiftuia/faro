package step9_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/mcptest"
	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// AC-2: a turn given MCP servers pre-approves exactly their tools, one mcp__<server> entry per server in
// --allowedTools beside --strict-mcp-config, for ro and rw alike; everything else it pre-approves is what the same
// turn without servers would. A turn given none names no mcp__ entry. No recorded capture holds a real MCP tool
// call, so the replayed stream is the structured one and the first real run is the residual check.
func TestClaudeRunnerPreapprovesTheTurnsMCPServers(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		capture := research(t, forSession(fixture(t, "structured-ok"), "a1"))
		cases := []struct {
			name    string
			rw      bool
			servers []string
			want    []string
		}{
			{"ro with servers", false, []string{"studio-media", "notes"}, []string{"mcp__notes", "mcp__studio-media"}},
			{"rw with servers", true, []string{"studio-media", "notes"}, []string{"Bash", "Edit", "Write", "mcp__notes", "mcp__studio-media"}},
			{"ro without servers", false, nil, nil},
			{"rw without servers", true, nil, []string{"Bash", "Edit", "Write"}},
		}
		plans := make([]replay, len(cases))
		for i := range plans {
			plans[i] = replay{stdout: capture}
		}
		f := fakeClaude(t, plans...)
		tokens := t.TempDir()
		for n, c := range cases {
			in := invocation(t, f)
			in.Job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRo}
			if c.rw {
				in.Job.WorkspaceKind = contract.WorkspaceKindRwMain
				in.Job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRw}
			}
			for _, name := range c.servers {
				token := contract.AbsPath(filepath.Join(tokens, name+".token"))
				must(t, os.WriteFile(string(token), []byte("step9-mcp-"+name), 0o600))
				in.Job.Spec.Agent.McpServers = append(in.Job.Spec.Agent.McpServers, contract.AgentSpecMcpServersElem{
					Name: contract.McpServerName(name), URL: "http://host.containers.internal:8790/mcp", TokenFile: &token})
			}
			got, err := bind().run(f.testContext(t), in)
			must(t, err)
			if got.Failure != nil || got.Result == nil {
				t.Fatalf("%s: failure %v, candidate %t; want the capture's candidate", c.name, got.Failure, got.Result != nil)
			}
			argv := withoutSchema(f.argv(t, n+1))
			allowed := slices.Sorted(slices.Values(toolList(argv, "--allowedTools")))
			if !slices.Equal(allowed, c.want) {
				t.Errorf("%s pre-approves %q, want %q: %q", c.name, allowed, c.want, argv)
			}
			if len(c.servers) > 0 && !slices.Contains(argv, "--strict-mcp-config") {
				t.Errorf("%s without --strict-mcp-config: %q", c.name, argv)
			}
			if denied := toolList(argv, "--disallowedTools"); len(denied) != 0 {
				t.Errorf("%s denies %q, want no denied tool", c.name, denied)
			}
			for _, arg := range argv {
				if strings.Contains(arg, "dangerously") || strings.Contains(arg, "bypassPermissions") {
					t.Errorf("%s bypasses permissions with %q", c.name, arg)
				}
			}
		}
	})
}

// withLogin names the elevenlabs server, reached with the account's sign-in in home, in the job.
func withLogin(job *contract.Job, home string) {
	path := contract.AbsPath(home)
	job.Spec.Agent.McpHome = &path
	job.Spec.Agent.McpServers = []contract.AgentSpecMcpServersElem{{Name: "elevenlabs", URL: mcptest.ElevenLabsURL, AccountLogin: true}}
}

// AC-2: a turn with a server reached by the account's sign-in runs with the account's mcp_home as the CLI's config
// directory, named to the container to mount, so the CLI finds the sign-in there and keeps its transcript there; a
// retry resumes the session from it. The turn's MCP config still lies under the run's own directory and goes with the
// turn. A turn without such a server runs in the run's own directory and names no mount.
func TestATurnWithAnAccountLoginRunsInTheAccountsMCPHome(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		capture := research(t, forSession(fixture(t, "structured-ok"), "a1"))
		f := fakeClaude(t, replay{stdout: capture, transcript: "first turn\n"}, replay{stdout: capture, transcript: "second turn\n"},
			replay{stdout: capture})
		home := filepath.Join(f.root, "mcp-home")
		mcptest.SignIn(t, home, "elevenlabs", mcptest.ElevenLabsURL)
		in := invocation(t, f)
		withLogin(&in.Job, home)
		turn, err := claudecli.New().Turn(in)
		must(t, err)
		if mounts := turn.Mounts(); !slices.Equal(mounts, []string{home}) {
			t.Errorf("the turn names mounts %q, want the account's mcp_home", mounts)
		}

		for n, mode := range []contract.AgentSpecSessionMode{contract.AgentSpecSessionModeNew, contract.AgentSpecSessionModeResume} {
			in.Job.Spec.Agent.Session.Mode, in.Job.Attempt = mode, n+1
			got, err := bind().run(f.testContext(t), in)
			must(t, err)
			if got.Failure != nil || got.Result == nil || got.SessionFallback != nil {
				t.Fatalf("turn %d: failure %v, candidate %t, fallback %v", n+1, got.Failure, got.Result != nil, got.SessionFallback)
			}
			eq(t, "config directory", string(f.call(t, n+1, "home")), home)
			if got.Transcript == nil || !strings.HasPrefix(string(got.Transcript.Path), home+string(filepath.Separator)) {
				t.Errorf("turn %d transcript %+v, want it read under the mcp_home", n+1, got.Transcript)
			}
			cfg := flag(t, f.argv(t, n+1), "--mcp-config")
			if !strings.HasPrefix(cfg, string(in.Job.Paths.RunDir)+string(filepath.Separator)) {
				t.Errorf("the MCP config %s lies outside the run's directory", cfg)
			}
			if _, err := os.Lstat(cfg); !os.IsNotExist(err) {
				t.Errorf("the MCP config outlived its turn (%v)", err)
			}
		}
		if !slices.Contains(f.argv(t, 2), "--resume") {
			t.Errorf("the retry did not resume the session kept in the mcp_home: %q", withoutSchema(f.argv(t, 2)))
		}

		plain := invocation(t, f)
		plain.Job.Spec.Agent.McpServers = []contract.AgentSpecMcpServersElem{{Name: "library", URL: "https://notes.example.invalid/mcp"}}
		turn, err = claudecli.New().Turn(plain)
		must(t, err)
		if mounts := turn.Mounts(); len(mounts) != 0 {
			t.Errorf("a turn without an account sign-in names mounts %q", mounts)
		}
		_, err = bind().run(f.testContext(t), plain)
		must(t, err)
		eq(t, "config directory without an account sign-in", string(f.call(t, 3, "home")), filepath.Join(string(plain.Job.Paths.RunDir), "cli"))
	})
}

// AC-2: a run whose account's mcp_home holds no sign-in for the server the job names, under that name and url, fails
// mcp_signed_out before the CLI starts, its detail naming the server, the account and the command that signs in.
func TestASignedOutMCPServerFailsTheRunByName(t *testing.T) {
	requireLinuxRunner(t)
	for name, prepare := range map[string]func(t *testing.T, home string){
		"never signed in": func(t *testing.T, home string) { must(t, os.MkdirAll(home, 0o700)) },
		"another server":  func(t *testing.T, home string) { mcptest.SignIn(t, home, "notes", mcptest.ElevenLabsURL) },
		"another url": func(t *testing.T, home string) {
			mcptest.SignIn(t, home, "elevenlabs", "https://old.example.invalid/mcp")
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := fakeClaude(t, replay{stdout: research(t, forSession(fixture(t, "structured-ok"), "a1"))})
			cmd, job := jobFixture(t, f, 1)
			home := filepath.Join(f.root, "mcp-home")
			prepare(t, home)
			withLogin(&job, home)
			// The unit may end nonzero, as it does for any turn it could not start: the recorded failure is what counts.
			w, state, start := startWorker(t, f, cmd, job, &unitFake{})
			must(t, w.Handle(f.testContext(t), start, 1))
			checkOutcome(t, job, state.end, contract.FailureClassMcpSignedOut)
			f.count(t, 0)
			detail := ""
			if state.end.Failure.Detail != nil {
				detail = *state.end.Failure.Detail
			}
			for _, part := range []string{"elevenlabs", string(job.Spec.Agent.Route.AccountID), "mcp login"} {
				if !strings.Contains(detail, part) {
					t.Errorf("the failure detail %q does not name %q", detail, part)
				}
			}
		})
	}
}

// AC-1: the runner answers whether an account's mcp_home is signed in to a server without starting the CLI: signed in
// by the server's name and url, signed out without them, unknown when the CLI's record cannot be read.
func TestTheClaudeRunnerReadsAnAccountsMCPSignIn(t *testing.T) {
	runner, ok := any(claudecli.New()).(worker.MCPRunner)
	if !ok {
		t.Fatal("the Claude runner gives a turn no MCP servers")
	}
	root := t.TempDir()
	signedIn, empty, broken := filepath.Join(root, "in"), filepath.Join(root, "empty"), filepath.Join(root, "broken")
	mcptest.SignIn(t, signedIn, "elevenlabs", mcptest.ElevenLabsURL)
	must(t, os.Mkdir(empty, 0o700))
	mcptest.SignIn(t, broken, "elevenlabs", mcptest.ElevenLabsURL)
	must(t, os.WriteFile(filepath.Join(broken, ".credentials.json"), []byte("{"), 0o600))
	for _, tc := range []struct {
		home, server, url string
		want              contract.McpSignIn
	}{
		{signedIn, "elevenlabs", mcptest.ElevenLabsURL, contract.McpSignInSignedIn},
		{signedIn, "notes", mcptest.ElevenLabsURL, contract.McpSignInSignedOut},
		{signedIn, "elevenlabs", "https://old.example.invalid/mcp", contract.McpSignInSignedOut},
		{empty, "elevenlabs", mcptest.ElevenLabsURL, contract.McpSignInSignedOut},
		{broken, "elevenlabs", mcptest.ElevenLabsURL, contract.McpSignInUnknown},
	} {
		got := runner.MCPSignIn(contract.AbsPath(tc.home), contract.McpServerName(tc.server), contract.McpServerURL(tc.url))
		eq(t, filepath.Base(tc.home)+" "+tc.server+" "+tc.url, got, tc.want)
	}
}
