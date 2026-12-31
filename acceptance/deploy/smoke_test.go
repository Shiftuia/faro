package deploy_test

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// smokeCommands are, per toolchain image key, the commands its gate starts by name, each of which must resolve on
// the image's own final PATH: `openspec` (worker/check.go archives a task's change with `openspec archive <id> -y`
// before the check), the contract check's argv[0] and what that check runs. Faro's `make check` runs go, git,
// sqlc, go-arch-lint, golangci-lint and gitleaks; video-studio's runs `bash scripts/test.sh --all`, whose
// doccheck needs go, and HyperFrames and the pinned FFmpeg.
var smokeCommands = map[string][]string{
	"go":    {"openspec", "make", "go", "git", "sqlc", "go-arch-lint", "golangci-lint", "gitleaks"},
	"video": {"openspec", "hyperframes", "ffmpeg", "go", "bash"},
}

// smokeScript is the smoke test of a toolchain image: smoke.sh in its build directory.
func smokeScript(t *testing.T, row imageRow) string {
	t.Helper()
	return filepath.Join(shipped.Root(t), "images", row.Dir, "smoke.sh")
}

// fakeTools writes one fake per name into a fresh directory: each appends its name and arguments to calls and
// exits with status, so the smoke runs against a PATH that holds exactly these commands.
func fakeTools(t *testing.T, names []string, calls string, status map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for _, name := range names {
		code := status[name]
		if code == "" {
			code = "0"
		}
		executable(t, filepath.Join(dir, name), "#!/bin/sh\necho \""+name+" $*\" >> '"+calls+"'\necho \""+name+
			" fake\"\nexit "+code+"\n")
	}
	return dir
}

// runSmoke runs an image's smoke.sh with sh and a PATH holding only bin, as the build's last RUN does with the
// image's final PATH: the smoke uses shell builtins and the commands it checks, nothing else.
func runSmoke(t *testing.T, script, bin string) (string, error) {
	t.Helper()
	cmd := exec.CommandContext(t.Context(), "/bin/sh", script)
	cmd.Env = []string{"PATH=" + bin, "HOME=" + t.TempDir(), "TMPDIR=" + t.TempDir()}
	cmd.Dir = t.TempDir()
	out, err := cmd.CombinedOutput()
	return string(out), err
}

// AC-2: each toolchain image's smoke passes when every command its gate starts resolves on PATH and
// `openspec --version` runs; it fails naming the command when any one of them is missing from PATH (v0.65.0's
// openspec installed off the image's PATH), and fails when `openspec --version` does not run.
func TestToolchainSmokeFindsEveryCommandTheGateStarts(t *testing.T) {
	rows := manifest(t)
	for key, commands := range smokeCommands {
		t.Run(key, func(t *testing.T) {
			row, ok := rows[key]
			if !ok {
				t.Fatalf("images/images.toml has no [images.%s]", key)
			}
			script := smokeScript(t, row)
			calls := filepath.Join(t.TempDir(), "calls")
			if out, err := runSmoke(t, script, fakeTools(t, commands, calls, nil)); err != nil {
				t.Fatalf("smoke with every command on PATH: %v\n%s", err, out)
			}
			raw, _ := os.ReadFile(calls)
			if !slices.Contains(strings.Split(string(raw), "\n"), "openspec --version") {
				t.Errorf("the smoke never ran `openspec --version`; calls:\n%s", raw)
			}
			for _, missing := range commands {
				rest := slices.DeleteFunc(slices.Clone(commands), func(c string) bool { return c == missing })
				out, err := runSmoke(t, script, fakeTools(t, rest, calls, nil))
				if err == nil || !strings.Contains(out, missing) {
					t.Errorf("smoke without %s on PATH: err %v, output %q; want a failure naming %s", missing, err, out, missing)
				}
			}
			out, err := runSmoke(t, script, fakeTools(t, commands, calls, map[string]string{"openspec": "1"}))
			if err == nil {
				t.Errorf("smoke passed although `openspec --version` exits 1:\n%s", out)
			}
		})
	}
}

// AC-2: the smoke is part of every toolchain image's build, the check image's too, after the image's PATH is final: the final stage
// copies smoke.sh and a RUN after that stage's last ENV runs it, so a build whose PATH misses a gate command fails.
func TestEveryToolchainBuildRunsItsSmokeOnTheFinalPath(t *testing.T) {
	for key, row := range manifest(t) {
		if row.CheckFrom == "" {
			continue
		}
		if _, err := os.Stat(smokeScript(t, row)); err != nil {
			t.Errorf("[images.%s]: %v", key, err)
			continue
		}
		copied, ran := false, false
		recipe := string(shipped.Read(t, filepath.Join("images", row.Dir, "Containerfile")))
		for line := range strings.Lines(strings.ReplaceAll(recipe, "\\\n", " ")) {
			fields := strings.Fields(line)
			switch {
			case len(fields) == 0:
			case fields[0] == "FROM":
				copied, ran = false, false
			case fields[0] == "ENV":
				ran = false
			case fields[0] == "COPY" && len(fields) >= 3 && !slices.ContainsFunc(fields, isCopyFromStage):
				copied = copied || slices.ContainsFunc(fields[1:len(fields)-1], func(f string) bool {
					return filepath.Clean(f) == "smoke.sh"
				})
			case fields[0] == "RUN" && strings.Contains(line, "smoke.sh"):
				ran = true
			}
		}
		if !copied || !ran {
			t.Errorf("images/%s/Containerfile: final stage copies smoke.sh %v, runs it after its last ENV %v; want both",
				row.Dir, copied, ran)
		}
	}
}

// AC-1, AC-2: every `npm install -g` of an image installs into a prefix it names, never one npm takes from the PATH
// its base hands down, and that prefix's bin is on the image's final PATH; the agent image's is also on the final PATH of every
// image built on it, so the agent CLIs stay reachable in a toolchain that sets a PATH of its own. The
// prefix is `--prefix <dir>`, or the Node a `PATH=<node bin>:...` assignment for that command puts first (npm's
// global prefix is its Node's).
func TestEveryGlobalNpmInstallLandsOnTheImagesPath(t *testing.T) {
	rows := manifest(t)
	for key := range rows {
		recipe := recipeOf(t, key)
		args := parseContainerfile(recipe).args
		expand := func(s string) string {
			return os.Expand(strings.Trim(s, `"'`), func(k string) string { return args[k] })
		}
		for line := range strings.Lines(strings.ReplaceAll(recipe, "\\\n", " ")) {
			script, ok := strings.CutPrefix(strings.TrimSpace(line), "RUN ")
			if !ok {
				continue
			}
			for step := range strings.SplitSeq(script, "&&") {
				fields := strings.Fields(step)
				at := slices.IndexFunc(fields, func(f string) bool { return path.Base(f) == "npm" })
				if at < 0 || !slices.Contains(fields[at:], "install") || !slices.Contains(fields[at:], "-g") {
					continue
				}
				prefix := npmGlobalPrefix(fields, at, expand)
				if prefix == "" {
					t.Errorf("[images.%s] %q takes its global prefix from the inherited PATH", key, strings.TrimSpace(step))
					continue
				}
				for user := range rows {
					chain := baseChain(t, rows, user)
					if user != key && (key != "agent" || !slices.Contains(chain, key)) {
						continue
					}
					if final := finalPath(t, chain); !slices.Contains(final, path.Join(prefix, "bin")) {
						t.Errorf("[images.%s] %q installs into %s, whose bin is not on the final PATH %v of [images.%s]",
							key, strings.TrimSpace(step), prefix, final, user)
					}
				}
			}
		}
	}
}

// finalPath is the PATH of the image at the head of chain, each recipe's ENV PATH expanded over its base's, the
// root's over Debian's default.
func finalPath(t *testing.T, chain []string) []string {
	t.Helper()
	final := "/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin"
	for _, key := range slices.Backward(chain) {
		recipe := recipeOf(t, key)
		args := parseContainerfile(recipe).args
		args["PATH"] = final
		if own := envAssignments(recipe, args)["PATH"]; own != "" {
			final = own
		}
	}
	return strings.Split(final, ":")
}

// npmGlobalPrefix is the global prefix the npm at fields[at] installs into when a Containerfile names it: its
// `--prefix`, else the parent of the first PATH entry an assignment before it sets; "" when it names none.
func npmGlobalPrefix(fields []string, at int, expand func(string) string) string {
	prefix := ""
	for i, f := range fields {
		switch {
		case i > at && f == "--prefix" && i+1 < len(fields):
			return expand(fields[i+1])
		case i > at && strings.HasPrefix(f, "--prefix="):
			return expand(strings.TrimPrefix(f, "--prefix="))
		case i < at && strings.HasPrefix(f, "PATH="):
			first, _, _ := strings.Cut(expand(strings.TrimPrefix(f, "PATH=")), ":")
			prefix = path.Dir(first)
		}
	}
	return prefix
}
