package opencode_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/adapters/opencodecli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// containerfile is the agent image recipe that pins the OpenCode CLI every container turn runs.
const containerfile = "../../images/agent/Containerfile"

// imageArgs reads the agent image recipe's ARG defaults, keyed by name.
func imageArgs(t *testing.T) map[string]string {
	t.Helper()
	recipe := strings.ReplaceAll(string(read(t, containerfile)), "\\\n", " ")
	args := map[string]string{}
	for line := range strings.SplitSeq(recipe, "\n") {
		if operands, ok := strings.CutPrefix(strings.TrimSpace(line), "ARG "); ok {
			key, value, _ := strings.Cut(strings.TrimSpace(operands), "=")
			args[key] = value
		}
	}
	return args
}

// pinnedOpencodeVersion is the OpenCode release the agent image installs.
func pinnedOpencodeVersion(t *testing.T) string {
	t.Helper()
	version := imageArgs(t)["OPENCODE_VERSION"]
	if version == "" {
		t.Fatalf("%s pins no OPENCODE_VERSION", containerfile)
	}
	return version
}

// runHelpCapture is the path of the pinned release's `opencode run --help`, recorded by
// TestPinnedOpencodeRunHelpMatchesItsCapture (realproc).
func runHelpCapture(version string) string {
	return filepath.Join("..", "..", "testdata", "opencode", "run-help-"+version+".txt")
}

// helpFlags reads the flags a `--help` page lists, each with the values a choice flag accepts (nil
// for any other flag). A flag line starts with its names, `--long, -s`, then an optional value
// kind, then its description, which a choice flag ends with `(choices: a, b)`.
func helpFlags(page string) map[string][]string {
	flags := map[string][]string{}
	for line := range strings.SplitSeq(page, "\n") {
		fields := strings.Fields(line)
		if len(fields) == 0 || !strings.HasPrefix(fields[0], "-") {
			continue
		}
		var choices []string
		if _, list, ok := strings.Cut(line, "(choices: "); ok {
			list, _, _ = strings.Cut(list, ")")
			for choice := range strings.SplitSeq(list, ",") {
				choices = append(choices, strings.TrimSpace(choice))
			}
		}
		for _, field := range fields {
			if !strings.HasPrefix(field, "-") {
				break
			}
			flags[strings.TrimSuffix(field, ",")] = choices
		}
	}
	return flags
}

// AC-2: every flag the adapter puts on any turn's command line is one the pinned CLI's `run --help`
// lists, and a choice flag's value is one of its choices. The help is the recording for the version
// the agent image pins, so bumping OPENCODE_VERSION without recording the new release's help fails
// here, and so does a recorded release that dropped a flag the adapter passes.
func TestOpencodeTurnFlagsAreInThePinnedCLIRunHelp(t *testing.T) {
	version := pinnedOpencodeVersion(t)
	capture := runHelpCapture(version)
	raw, err := os.ReadFile(capture)
	if err != nil {
		t.Fatalf("no `opencode run --help` recorded for the pinned OpenCode %s (%v): record it with "+
			"`FARO_OPENCODE_RECORD_HELP=1 go test -tags realproc -run TestPinnedOpencodeRunHelpMatchesItsCapture ./acceptance/opencode`",
			version, err)
	}
	page := string(raw)
	if !strings.Contains(page, "opencode run ") {
		t.Fatalf("%s is not the help of `opencode run`", capture)
	}
	known := helpFlags(page)
	if len(known) == 0 {
		t.Fatalf("%s lists no flags", capture)
	}
	for _, effort := range contract.KnownEffortValues {
		for _, mode := range []contract.AgentSpecSessionMode{contract.AgentSpecSessionModeNew, contract.AgentSpecSessionModeResume} {
			t.Run(string(effort)+"-"+string(mode), func(t *testing.T) {
				root, err := filepath.EvalSymlinks(t.TempDir())
				must(t, err)
				job := opencodeJob(t, root, newAccount(t, root), freeModel)
				job.Spec.Agent.Route.Effort = effort
				if mode == contract.AgentSpecSessionModeResume {
					job.Spec.Agent.Session = contract.AgentSpecSession{Mode: mode, SessionID: sessionOf(1)}
				}
				runner := opencodecli.New()
				plan, err := runner.Turn(worker.Invocation{Job: job, Runner: runner, Stdin: []byte(prompt)})
				must(t, err)
				checkArgvAgainstHelp(t, plan.Command(), known)
				wantModel := freeModel + "#" + string(effort)
				if effort == contract.EffortNone {
					wantModel = freeModel
				}
				if model, _ := option(plan.Command(), "--model", "-m"); model != wantModel {
					t.Errorf("--model %q, want %s", model, wantModel)
				}
			})
		}
	}
}

func checkArgvAgainstHelp(t *testing.T, command []string, known map[string][]string) {
	t.Helper()
	if len(command) < 2 || command[0] != "opencode" || command[1] != "run" {
		t.Fatalf("command %q, want opencode run", command)
	}
	argv := command[2:]
	for i, arg := range argv {
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		name, value, inline := strings.Cut(arg, "=")
		choices, ok := known[name]
		if !ok {
			t.Errorf("argv %q passes %s, which the pinned CLI's run --help does not list", argv, name)
			continue
		}
		if choices == nil {
			continue
		}
		if !inline && i+1 < len(argv) {
			value = argv[i+1]
		}
		if !slices.Contains(choices, value) {
			t.Errorf("argv %q passes %s %q, outside its choices %q", argv, name, value, choices)
		}
	}
}
