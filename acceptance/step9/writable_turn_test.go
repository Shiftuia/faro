package step9_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// An rw turn runs non-interactively with edits and shell pre-approved, no MCP server it was not given and web tools
// still denied, never bypassing permissions: the container is the boundary (ADR 0026), and a tool a CLI update adds
// stays refused. The replayed stream is the recorded tool-use capture. An ro turn of the same job keeps its arguments.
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
		denied := toolList(rw, "--disallowedTools")
		if !slices.Contains(denied, "WebSearch") || !slices.Contains(denied, "WebFetch") {
			t.Errorf("rw turn denies %q, want WebSearch and WebFetch", denied)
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
