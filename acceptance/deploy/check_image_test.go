package deploy_test

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// goCheckImage is a digest-pinned check_ref for the go row: its toolchain built without the agent CLIs.
const goCheckImage = "localhost/faro-toolchain-go-check@sha256:dddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddddd"

// agentCLIs are the agent CLIs by the command each installs, with the word its install names in a recipe.
var agentCLIs = map[string]string{
	"claude": "@anthropic-ai/claude-code", "codex": "@openai/codex", "agy": "antigravity", "opencode": "opencode",
}

// instructions is a Containerfile without its comment lines.
func instructions(recipe string) string {
	var out strings.Builder
	for line := range strings.Lines(recipe) {
		if !strings.HasPrefix(strings.TrimSpace(line), "#") {
			out.WriteString(line)
		}
	}
	return out.String()
}

// Task 124769, AC-1: a check runs no agent, so its image holds no agent CLI: every toolchain row names in check_from
// the row its check image builds FROM, and neither the toolchain's own recipe nor any recipe on that chain installs
// one, while the image agents run is built from the same recipe on the agent image, which alone installs them all.
// The check image still has the tini every check container starts with.
func TestCheckImagesInstallNoAgentCLI(t *testing.T) {
	rows := manifest(t)
	agent := instructions(recipeOf(t, "agent"))
	for command, install := range agentCLIs {
		if !strings.Contains(agent, install) {
			t.Errorf("the agent image does not install %s (%s)", command, install)
		}
	}
	for _, key := range []string{faroToolchain(t), videoKey} {
		row := rows[key]
		if row.CheckFrom == "" {
			t.Errorf("[images.%s] names no check_from: its checks would run the image that carries the agent CLIs", key)
			continue
		}
		if !slices.Contains(baseChain(t, rows, row.From), "agent") {
			t.Errorf("[images.%s] builds from %q, not on the agent image its agents need", key, row.From)
		}
		tini := false
		for _, layer := range append([]string{key}, baseChain(t, rows, row.CheckFrom)...) {
			recipe := instructions(recipeOf(t, layer))
			for command, install := range agentCLIs {
				if strings.Contains(recipe, install) {
					t.Errorf("the check image of [images.%s] installs %s through [images.%s]", key, command, layer)
				}
			}
			tini = tini || slices.Contains(parseContainerfile(recipe).aptPackages, "tini")
		}
		if !tini {
			t.Errorf("the check image of [images.%s] installs no tini, which its container starts with", key)
		}
	}
}

// Task 124769, AC-1: an image row's check_ref loads as written beside its ref, and a row without one has none.
func TestImageCheckRefLoadsAsWritten(t *testing.T) {
	f := newFixture(t)
	table(table(f.cfg, "images"), "go")["check_ref"] = goCheckImage
	cfg := f.load(t, f.cfg)
	if row := cfg.Images["go"]; row.Ref != goImage || row.CheckRef == nil || *row.CheckRef != goCheckImage {
		t.Errorf("images.go %+v, want ref %s and check_ref %s", row, goImage, goCheckImage)
	}
	if row := cfg.Images["agent"]; row.CheckRef != nil {
		t.Errorf("images.agent.check_ref %q, want none where none is written", *row.CheckRef)
	}
	f.write(t, f.cfg)
	if stdout, stderr, code := f.run(t, "config", "validate"); code != 0 || stdout != "ok\n" || stderr != "" {
		t.Errorf("validate: exit %d, stdout %q, stderr %q; want exit 0 and ok", code, stdout, stderr)
	}
}

// Task 124769, AC-1: a check_ref is held to ref's rules: one not pinned by digest, or whose image this host lacks, is
// refused by validate naming the row and the ref at fault.
func TestValidateRefusesAnUnusableCheckRef(t *testing.T) {
	refused := func(t *testing.T, f *fixture, mentions ...string) {
		t.Helper()
		f.write(t, f.cfg)
		stdout, stderr, code := f.run(t, "config", "validate")
		if code != 1 || stdout != "" || slices.ContainsFunc(mentions, func(m string) bool { return !strings.Contains(stderr, m) }) {
			t.Errorf("validate: exit %d, stdout %q, stderr %q; want exit 1 naming %q", code, stdout, stderr, mentions)
		}
	}
	for name, ref := range map[string]string{
		"a tag": "localhost/faro-toolchain-go-check:latest", "a short digest": "localhost/faro-toolchain-go-check@sha256:dddd",
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t)
			table(table(f.cfg, "images"), "go")["check_ref"] = ref
			refused(t, f, "images.go.check_ref", ref)
		})
	}
	t.Run("an absent image", func(t *testing.T) {
		f := newFixture(t)
		table(table(f.cfg, "images"), "go")["check_ref"] = goCheckImage
		put(t, filepath.Join(f.bin, "missing"), goCheckImage+"\n")
		refused(t, f, "go", goCheckImage)
	})
}
