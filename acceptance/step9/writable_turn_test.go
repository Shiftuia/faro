package step9_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// An rw turn runs non-interactively with edits and shell pre-approved and no MCP server it was not given, never
// bypassing permissions and denying no tool: the container is the boundary (ADR 0026). The replayed stream is the
// recorded tool-use capture. An ro turn of the same job keeps its arguments.
func TestClaudeRunnerReplaysAWritableTurn(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		capture := research(t, forSession(fixture(t, "tool-use-ok"), "a1"))
		f := fakeClaude(t, replay{stdout: capture}, replay{stdout: capture})
		in := invocation(t, f)
		in.Job.WorkspaceKind = contract.WorkspaceKindRwMain
		in.Job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRw}
		got, err := bind().run(f.testContext(t), in)
		must(t, err)
		if got.Failure != nil || got.Result == nil {
			t.Fatalf("rw turn: failure %v, candidate %t; want the capture's candidate", got.Failure, got.Result != nil)
		}
		rw := withoutSchema(f.argv(t, 1))
		allowed := toolList(rw, "--allowedTools")
		for _, tool := range []string{"Bash", "Edit", "Write"} {
			if !slices.Contains(allowed, tool) {
				t.Errorf("rw turn pre-approves %q, want %s among them: %q", allowed, tool, rw)
			}
		}
		if !slices.Contains(rw, "--strict-mcp-config") {
			t.Errorf("rw turn without --strict-mcp-config: %q", rw)
		}
		if denied := toolList(rw, "--disallowedTools"); len(denied) != 0 {
			t.Errorf("rw turn denies %q, want no denied tool", denied)
		}
		for _, arg := range rw {
			if strings.Contains(arg, "dangerously") || strings.Contains(arg, "bypassPermissions") {
				t.Errorf("rw turn bypasses permissions with %q", arg)
			}
		}

		in.Job.WorkspaceKind = contract.WorkspaceKindRoMain
		in.Job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRo}
		_, err = bind().run(f.testContext(t), in)
		must(t, err)
		if ro := withoutSchema(f.argv(t, 2)); len(toolList(ro, "--allowedTools")) != 0 || slices.Contains(ro, "--strict-mcp-config") {
			t.Errorf("ro turn took the rw arguments: %q", ro)
		}
	})
}

// A stage declaring web pre-approves the CLI's own web tools on its turns, beside rw's edits when it holds both; a
// stage without web names neither web tool. No turn denies a tool.
func TestClaudeRunnerPreapprovesWebForAWebStage(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		capture := research(t, forSession(fixture(t, "structured-ok"), "a1"))
		f := fakeClaude(t, replay{stdout: capture}, replay{stdout: capture}, replay{stdout: capture})
		for n, permissions := range [][]contract.Permission{
			{contract.PermissionRo, contract.PermissionWeb},
			{contract.PermissionRw, contract.PermissionWeb},
			{contract.PermissionRo},
		} {
			in := invocation(t, f)
			in.Job.Spec.Agent.Permissions = permissions
			if slices.Contains(permissions, contract.PermissionRw) {
				in.Job.WorkspaceKind = contract.WorkspaceKindRwMain
			}
			got, err := bind().run(f.testContext(t), in)
			must(t, err)
			if got.Failure != nil || got.Result == nil {
				t.Fatalf("%v turn: failure %v, candidate %t", permissions, got.Failure, got.Result != nil)
			}
			argv := withoutSchema(f.argv(t, n+1))
			allowed := toolList(argv, "--allowedTools")
			web := slices.Contains(permissions, contract.PermissionWeb)
			for _, tool := range []string{"WebSearch", "WebFetch"} {
				if slices.Contains(allowed, tool) != web {
					t.Errorf("%v turn pre-approves %q: %s named %t, want %t", permissions, allowed, tool, !web, web)
				}
			}
			if slices.Contains(permissions, contract.PermissionRw) && !slices.Contains(allowed, "Edit") {
				t.Errorf("%v turn lost rw's pre-approved edits: %q", permissions, allowed)
			}
			if denied := toolList(argv, "--disallowedTools"); len(denied) != 0 {
				t.Errorf("%v turn denies %q", permissions, denied)
			}
		}
	})
}

// toolList is every tool a flag lists, inline (--flag=a,b) or as the arguments after it up to the next flag.
func toolList(args []string, flag string) []string {
	var tools []string
	split := func(s string) []string {
		return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
	}
	for i, arg := range args {
		if value, inline := strings.CutPrefix(arg, flag+"="); inline {
			tools = append(tools, split(value)...)
			continue
		}
		if arg != flag {
			continue
		}
		for _, next := range args[i+1:] {
			if strings.HasPrefix(next, "-") {
				break
			}
			tools = append(tools, split(next)...)
		}
	}
	return tools
}

// withoutSchema is argv with the --json-schema value elided, so a failure message stays readable.
func withoutSchema(args []string) []string {
	out := slices.Clone(args)
	if i := slices.Index(out, "--json-schema"); i >= 0 && i+1 < len(out) {
		out[i+1] = "<schema>"
	}
	return out
}

// A job naming a workdir runs its turn there: the CLI's working directory is the workdir, not Faro's own workspace,
// and Claude adds that workspace with --add-dir so its tools still reach the inputs/ the prompt names. A job without
// one keeps the workspace as its directory and adds none.
func TestClaudeRunnerRunsAWorkdirTurnInTheWorkdir(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		capture := research(t, forSession(fixture(t, "structured-ok"), "a1"))
		f := fakeClaude(t, replay{stdout: capture}, replay{stdout: capture})
		in := invocation(t, f)
		workdir := filepath.Join(t.TempDir(), "client", "episode-7")
		must(t, os.MkdirAll(workdir, 0o700))
		in.Job.WorkspaceKind = contract.WorkspaceKindWorkdir
		in.Job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRw, contract.PermissionWeb}
		in.Job.Paths.Workdir = &contract.JobPathsWorkdir{Path: contract.AbsPath(workdir),
			Roots: []contract.AbsPath{contract.AbsPath(filepath.Dir(workdir))}}
		got, err := bind().run(f.testContext(t), in)
		must(t, err)
		if got.Failure != nil || got.Result == nil {
			t.Fatalf("workdir turn: failure %v, candidate %t", got.Failure, got.Result != nil)
		}
		eq(t, "cwd", string(f.call(t, 1, "cwd")), workdir)
		argv := withoutSchema(f.argv(t, 1))
		if !slices.Contains(toolList(argv, "--add-dir"), filepath.Clean(string(in.Job.Paths.Workspace))) {
			t.Errorf("workdir turn adds no --add-dir %s: %q", in.Job.Paths.Workspace, argv)
		}
		for _, tool := range []string{"Bash", "Edit", "Write", "WebSearch", "WebFetch"} {
			if !slices.Contains(toolList(argv, "--allowedTools"), tool) {
				t.Errorf("workdir turn pre-approves no %s: %q", tool, argv)
			}
		}

		in = invocation(t, f)
		in.Job.WorkspaceKind = contract.WorkspaceKindWorkdir
		in.Job.Spec.Agent.Permissions = []contract.Permission{contract.PermissionRw, contract.PermissionWeb}
		_, err = bind().run(f.testContext(t), in)
		must(t, err)
		eq(t, "cwd without a workdir", string(f.call(t, 2, "cwd")), filepath.Clean(string(in.Job.Paths.Workspace)))
		if added := toolList(withoutSchema(f.argv(t, 2)), "--add-dir"); len(added) != 0 {
			t.Errorf("a turn in its own workspace adds %q", added)
		}
	})
}
