package step10_test

// Dev containers and the owner's private modules: with [dev] git_read_token_file configured, an implement run's
// container and its check's mount the token file read-only and carry a git credential helper scoped to the
// configured URL that reads it there, plus the toolchain's private-module variable; a toolchain row declaring a
// cache gets its directory under server.cache_root/<key>, shared by every task and kept across restarts. Without
// either, both containers' argv is today's plus the lease's thread budget alone. The token itself reaches no argv,
// env, record, log or tree.
//
// `gitread_test.go` (`dev-git-read-credential`) runs the check flow with `checkFlow.config` editing the config: `[dev]
// git_read_token_file` (a sentinel token), `private_module_prefixes`, the build row's `caches` (`GOMODCACHE` in
// `gomod`)/`private_env` and `server.cache_root`. Without them both creates and the check exec are pinned to today's
// argv. With them it reads the published `dev.git_read`, `dev.toolchains` and `dev.launch` (mounts: the token
// read-only at `/faro/git-read-token`, then each cache, `<cache_root>/<key>/<dir>`, read-write at its own path in the
// caches' order; env: `GIT_CONFIG_*`, `GOPRIVATE`, `GOMODCACHE`), requires each create to be today's with the launch's
// `--volume src:dst:ro|rw` then `--env NAME=value` just before the image, and runs the host's `git credential fill` on
// the launch's variables, the mounted path read as the token's host file. The sentinel must be in no podman call, run
// file, table row, slog line or harvested commit. `checkFlow.checkImage` gives the check stage its own image row:
// `TestACheckImageGetsItsOwnRowsFacts` requires that key as the check's start and published `dev.toolchain` and that
// row's launch, also when two rows share a digest.

import (
	"database/sql"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// gitReadSentinel stands for the owner's read-only token.
const gitReadSentinel = "github_pat_SENTINEL_step10_5d1e"

// gitReadTarget is where every dev container finds the token file.
const gitReadTarget = "/faro/git-read-token"

// helperKey is the git config key scoping the credential helper to config's default git_read_url.
const helperKey = "credential.https://github.com.helper"

// devFacts is a config edit: [dev] git_read_token_file when tokenFile is set, with prefixes; the build row's
// caches GOMODCACHE in gomod when cache and private_env GOPRIVATE when private; server.cache_root when cacheRoot is set.
type devFacts struct {
	tokenFile, cacheRoot string
	prefixes             []string
	cache, private       bool
}

func (d devFacts) config(cfg *contract.Config) {
	if d.tokenFile != "" {
		token := contract.AbsPath(d.tokenFile)
		cfg.Dev.GitReadTokenFile = &token
	}
	cfg.Dev.PrivateModulePrefixes = d.prefixes
	row := cfg.Images["build"]
	if d.cache {
		row.Caches = []contract.ToolchainCache{{Env: "GOMODCACHE", Dir: "gomod"}}
	}
	if d.private {
		row.PrivateEnv = new("GOPRIVATE")
	}
	cfg.Images["build"] = row
	if d.cacheRoot != "" {
		cfg.Server.CacheRoot = contract.AbsPath(d.cacheRoot)
	}
}

// tokenFile is a private file holding the sentinel token, outside every root Faro owns.
func tokenFile(t *testing.T) string {
	t.Helper()
	path := filepath.Join(shortDir(t), "github-read.token")
	must(t, os.WriteFile(path, []byte(gitReadSentinel+"\n"), 0o600))
	return path
}

// todayAgentCreate is the create argv an rw-main implement run's container had before dev containers took any
// host fact: the fixture contract's 1024 MiB scratch and the toolchain image.
func todayAgentCreate(name string, job contract.Job) []string {
	ws := string(job.Paths.Workspace)
	store := objectStore(job.Repos[0])
	cli := filepath.Join(string(job.Paths.RunDir), "cli")
	skills := filepath.Join(cli, "skills")
	return []string{"create", "--name", name, "--pull", "never", "--runtime", "crun", "--cgroups", "disabled",
		"--userns", "keep-id", "--cap-drop", "all", "--security-opt", "no-new-privileges", "--read-only",
		"--read-only-tmpfs=false", "--tmpfs", "/tmp:size=512m,mode=1777",
		"--env", "TMPDIR=/scratch", "--env", "GOTMPDIR=/scratch", "--entrypoint", "/usr/bin/tini",
		"--volume", ws + ":" + ws + ":rw", "--volume", cli + ":" + cli, "--volume", skills + ":" + skills + ":ro",
		"--volume", store + ":" + store + ":ro", "--tmpfs", "/scratch:size=1024m,mode=1777", toolchainImage, "--", "sleep", "infinity"}
}

// todayCheckCreate is the check container's create argv before dev containers took any host fact.
func todayCheckCreate(name string, job contract.Job) []string {
	ws := string(job.Paths.Workspace)
	store := objectStore(job.Repos[0])
	return []string{"create", "--name", name, "--pull", "never", "--runtime", "crun", "--cgroups", "disabled",
		"--userns", "keep-id", "--cap-drop", "all", "--security-opt", "no-new-privileges", "--read-only",
		"--read-only-tmpfs=false", "--tmpfs", "/tmp:size=512m,mode=1777", "--entrypoint", "/usr/bin/tini",
		"--volume", ws + ":" + ws + ":rw", "--volume", store + ":" + store + ":ro", "--tmpfs", "/scratch:size=1024m,mode=1777", toolchainImage,
		"--", "sleep", "infinity"}
}

// todayCheckExec is the check's one exec: only TMPDIR, as the fixture contract declares no env, then the argv.
func todayCheckExec(name string, job contract.Job) []string {
	return append([]string{"exec", "--workdir", string(job.Paths.Workspace), "--env", "TMPDIR=/scratch", name},
		checkArgv...)
}

// withLaunch is base with the published launch additions just before the image: every mount as --volume
// source:target:ro or :rw, then every variable as --env NAME=value, each in the job's order.
func withLaunch(base []string, launch contract.DevLaunch) []string {
	var extra []string
	for _, m := range launch.Mounts {
		mode := "rw"
		if m.ReadOnly {
			mode = "ro"
		}
		extra = append(extra, "--volume", string(m.Source)+":"+string(m.Target)+":"+mode)
	}
	for _, e := range launch.Env {
		extra = append(extra, "--env", e.Name+"="+e.Value)
	}
	at := slices.Index(base, "--") - 1 // the image, just before the entrypoint's arguments
	return slices.Concat(base[:at], extra, base[at:])
}

func requireArgv(t *testing.T, what string, got, want []string) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Errorf("%s argv\n got %q\nwant %q", what, got, want)
	}
}

// launchOf is job's published launch, failing the test when it has none.
func launchOf(t *testing.T, job *contract.Job) contract.DevLaunch {
	t.Helper()
	if job == nil || job.Dev == nil || job.Dev.Launch == nil {
		t.Fatal("a published dev job carries no dev.launch")
	}
	return *job.Dev.Launch
}

// launchVars is launch's variables by name; a name given twice fails the test.
func launchVars(t *testing.T, launch contract.DevLaunch) map[string]string {
	t.Helper()
	vars := map[string]string{}
	for _, e := range launch.Env {
		if _, twice := vars[e.Name]; twice {
			t.Errorf("launch sets %s twice: %+v", e.Name, launch.Env)
		}
		vars[e.Name] = e.Value
	}
	return vars
}

// checkLaunchEnv requires launch's variables to be exactly: with credential, GIT_CONFIG_COUNT and its numbered
// key/value pairs, one of them the helper for github.com reading the mounted token file; GOPRIVATE when private is
// not empty; GOMODCACHE when cacheDir is not empty. No value holds the token.
func checkLaunchEnv(t *testing.T, launch contract.DevLaunch, credential bool, private, cacheDir string) {
	t.Helper()
	toolchain := map[string]string{}
	if private != "" {
		toolchain["GOPRIVATE"] = private
	}
	if cacheDir != "" {
		toolchain["GOMODCACHE"] = cacheDir
	}
	checkLaunchVars(t, launch, credential, toolchain)
}

// checkLaunchVars is checkLaunchEnv with the toolchain's variables given by name: launch sets exactly those, with
// these values, beside the credential's and the generic thread variables of the fixture classes' one cpu token.
func checkLaunchVars(t *testing.T, launch contract.DevLaunch, credential bool, toolchain map[string]string) {
	t.Helper()
	vars := launchVars(t, launch)
	want := map[string]bool{}
	for name, value := range genericThreadVars(fixtureCPUTokens) {
		want[name] = true
		equal(t, name, vars[name], value)
	}
	if credential {
		count, err := strconv.Atoi(vars["GIT_CONFIG_COUNT"])
		if err != nil || count < 1 {
			t.Fatalf("GIT_CONFIG_COUNT %q, want a count of at least 1 in %+v", vars["GIT_CONFIG_COUNT"], launch.Env)
		}
		want["GIT_CONFIG_COUNT"] = true
		helper := false
		for n := range count {
			key, value := "GIT_CONFIG_KEY_"+strconv.Itoa(n), "GIT_CONFIG_VALUE_"+strconv.Itoa(n)
			want[key], want[value] = true, true
			helper = helper || (vars[key] == helperKey && strings.Contains(vars[value], gitReadTarget))
		}
		if !helper {
			t.Errorf("no %s reading %s among %+v", helperKey, gitReadTarget, launch.Env)
		}
	}
	for name, value := range toolchain {
		want[name] = true
		equal(t, name, vars[name], value)
	}
	for name, value := range vars {
		if !want[name] {
			t.Errorf("launch sets %s=%q beyond the credential, private, cache and thread variables", name, value)
		}
		if strings.Contains(value, gitReadSentinel) {
			t.Errorf("launch variable %s holds the token", name)
		}
	}
	for name := range want {
		if _, ok := vars[name]; !ok {
			t.Errorf("launch lacks %s: %+v", name, launch.Env)
		}
	}
}

// credentialServed runs the host's git credential fill with only launch's variables, the mounted path read as
// token (its host file), and returns what git answered for host.
func credentialServed(t *testing.T, launch contract.DevLaunch, token, host string) string {
	t.Helper()
	env := []string{"PATH=" + os.Getenv("PATH"), "HOME=" + shortDir(t), "GIT_CONFIG_GLOBAL=" + os.DevNull,
		"GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0"}
	for _, e := range launch.Env {
		env = append(env, e.Name+"="+strings.ReplaceAll(e.Value, gitReadTarget, token))
	}
	cmd := exec.CommandContext(withTimeout(t), "git", "credential", "fill")
	cmd.Env, cmd.Dir = env, shortDir(t)
	cmd.Stdin = strings.NewReader("protocol=https\nhost=" + host + "\n\n")
	out, _ := cmd.CombinedOutput()
	return string(out)
}

// requireTokenNowhere requires that no podman call, file under either run's dir, stored row, log line or the
// implement run's harvested commit holds the token, and that the harvest recorded the agent's note alone.
func requireTokenNowhere(t *testing.T, f runFixture, out checkOutcome, logs *warnings) {
	t.Helper()
	for _, call := range f.fake.calls(t) {
		if strings.Contains(strings.Join(call, "\x00"), gitReadSentinel) {
			t.Errorf("podman %q carries the token", call)
		}
	}
	for _, job := range []*contract.Job{out.implement, out.check} {
		must(t, filepath.WalkDir(string(job.Paths.RunDir), func(path string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() {
				return err
			}
			if strings.Contains(string(read(t, path)), gitReadSentinel) {
				t.Errorf("%s holds the token", path)
			}
			return nil
		}))
	}
	requireStoreWithout(t, out.db, gitReadSentinel)
	logs.mu.Lock()
	logged := logs.out.String()
	logs.mu.Unlock()
	if strings.Contains(logged, gitReadSentinel) {
		t.Errorf("a log line holds the token:\n%s", logged)
	}
	implement := stageRun(t, out.detail, "implement")
	if implement.Output == nil || out.implement.Dev.Base == nil {
		t.Fatalf("implement output %v, base %v; want both", implement.Output, out.implement.Dev.Base)
	}
	clone := string(out.implement.Repos[0].ClonePath)
	commit, base := string(implement.Output.Commit), string(*out.implement.Dev.Base)
	equal(t, "harvested paths", git(t, clone, "diff", "--no-renames", "--name-only", base, commit), "notes/change.txt")
	grep := exec.CommandContext(withTimeout(t), "git", "-C", clone, "grep", "-I", "-c", "-e", gitReadSentinel, commit)
	grep.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=" + os.DevNull, "GIT_CONFIG_NOSYSTEM=1"}
	hits, err := grep.CombinedOutput()
	if code := grep.ProcessState.ExitCode(); code != 1 || len(hits) != 0 {
		// git grep exits 1, printing nothing, exactly when nothing matches.
		t.Errorf("git grep for the token in the harvested commit: exit %d, %v:\n%s", code, err, hits)
	}
}

// requireStoreWithout requires that no column of any row of any table holds secret.
func requireStoreWithout(t *testing.T, db *sql.DB, secret string) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), "SELECT name FROM sqlite_master WHERE type = 'table'")
	must(t, err)
	var tables []string
	for rows.Next() {
		var name string
		must(t, rows.Scan(&name))
		tables = append(tables, name)
	}
	must(t, rows.Err())
	must(t, rows.Close())
	for _, table := range tables {
		rows, err := db.QueryContext(t.Context(), "SELECT * FROM \""+table+"\"")
		must(t, err)
		columns, err := rows.Columns()
		must(t, err)
		for rows.Next() {
			values := make([]sql.NullString, len(columns))
			pointers := make([]any, len(columns))
			for i := range values {
				pointers[i] = &values[i]
			}
			must(t, rows.Scan(pointers...))
			for i, v := range values {
				if strings.Contains(v.String, secret) {
					t.Errorf("table %s column %s holds the token", table, columns[i])
				}
			}
		}
		must(t, rows.Err())
		must(t, rows.Close())
	}
}

// Without a read token or a toolchain declaring a variable, both dev containers are today's plus the lease's
// thread budget alone: no mount, and on the container only HOSTRES_CPU and hostres's four thread variables set to
// the class's one cpu token; the check's exec passes only TMPDIR, and the jobs carry no credential or toolchain
// facts.
func TestDevContainersKeepTodaysArgvWithoutCredentialOrCache(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runCheckFlow(t, f, checkFlow{repo: repo})
		checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
		implement, check := stageRun(t, out.detail, "implement"), stageRun(t, out.detail, "check")
		create, _ := checkContainer(t, f, implement.ID)
		requireArgv(t, "implement create", create,
			withLaunch(todayAgentCreate(runName(implement.ID), *out.implement), launchOf(t, out.implement)))
		create, execs := checkContainer(t, f, check.ID)
		requireArgv(t, "check create", create,
			withLaunch(todayCheckCreate(runName(check.ID), *out.check), launchOf(t, out.check)))
		if len(execs) != 1 {
			t.Fatalf("check execs %q, want one", execs)
		}
		requireArgv(t, "check exec", execs[0], todayCheckExec(runName(check.ID), *out.check))
		for _, job := range []*contract.Job{out.implement, out.check} {
			if job.Dev.GitRead != nil || len(job.Dev.Toolchains) != 0 {
				t.Errorf("%s job carries git_read %+v and toolchains %+v, want neither", job.Stage, job.Dev.GitRead,
					job.Dev.Toolchains)
			}
			requireThreadLaunch(t, job, fixtureCPUTokens, genericThreadVars(fixtureCPUTokens))
		}
	})
}

// With a read token configured, the implement and check containers each mount the token file read-only at
// /faro/git-read-token and set, on the container, a git credential helper for https://github.com that reads it and
// GOPRIVATE to the configured prefixes; their argv is today's plus exactly those additions, and the check's exec
// is unchanged. The helper serves the token for github.com and nothing for another host. The token appears in no
// argv, variable, run file, stored row, log line or harvested tree.
func TestDevContainersCarryTheReadCredentialWhenConfigured(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		logs := captureWarnings(t)
		token := tokenFile(t)
		prefixes := []string{"github.com/Shiftuia", "example.com/owner"}
		facts := devFacts{tokenFile: token, prefixes: prefixes, private: true}
		f, repo := checkFixture(t, "")
		out := runCheckFlow(t, f, checkFlow{repo: repo, config: facts.config})
		checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)

		for _, job := range []*contract.Job{out.implement, out.check} {
			read := job.Dev.GitRead
			if read == nil || string(read.TokenFile) != token || read.URL != "https://github.com" ||
				!slices.Equal(read.PrivateModules, prefixes) {
				t.Errorf("%s job git_read %+v, want the token file, https://github.com and %q", job.Stage, read, prefixes)
			}
			facts, ok := job.Dev.Toolchains["build"]
			if !ok || len(facts.Caches) != 0 || facts.PrivateEnv == nil || *facts.PrivateEnv != "GOPRIVATE" {
				t.Errorf("%s job toolchains %+v, want build with private_env GOPRIVATE alone", job.Stage, job.Dev.Toolchains)
			}
			launch := launchOf(t, job)
			want := []contract.DevLaunchMountsElem{{Source: contract.AbsPath(token), Target: gitReadTarget, ReadOnly: true}}
			if !slices.Equal(launch.Mounts, want) {
				t.Errorf("%s launch mounts %+v, want the token file read-only alone", job.Stage, launch.Mounts)
			}
			checkLaunchEnv(t, launch, true, "github.com/Shiftuia,example.com/owner", "")
			if served := credentialServed(t, launch, token, "github.com"); !strings.Contains(served, "password="+gitReadSentinel+"\n") {
				t.Errorf("the helper did not serve the mounted token for github.com:\n%s", served)
			}
			if served := credentialServed(t, launch, token, "gitlab.com"); strings.Contains(served, gitReadSentinel) {
				t.Errorf("the helper served the token beyond its scope:\n%s", served)
			}
		}

		implement, check := stageRun(t, out.detail, "implement"), stageRun(t, out.detail, "check")
		create, _ := checkContainer(t, f, implement.ID)
		requireArgv(t, "implement create", create,
			withLaunch(todayAgentCreate(runName(implement.ID), *out.implement), launchOf(t, out.implement)))
		create, execs := checkContainer(t, f, check.ID)
		requireArgv(t, "check create", create, withLaunch(todayCheckCreate(runName(check.ID), *out.check), launchOf(t, out.check)))
		if len(execs) != 1 {
			t.Fatalf("check execs %q, want one", execs)
		}
		requireArgv(t, "check exec", execs[0], todayCheckExec(runName(check.ID), *out.check))
		requireTokenNowhere(t, f, out, logs)
	})
}

// A read token with no private prefix, on a toolchain that names a private variable, sets no GOPRIVATE: the
// credential alone is added.
func TestNoPrivateVariableWithoutPrefixes(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		token := tokenFile(t)
		f, repo := checkFixture(t, "")
		out := runCheckFlow(t, f, checkFlow{repo: repo, config: devFacts{tokenFile: token, private: true}.config})
		checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
		for _, job := range []*contract.Job{out.implement, out.check} {
			checkLaunchEnv(t, launchOf(t, job), true, "", "")
		}
	})
}

// A toolchain row caching GOMODCACHE in gomod gets one cache directory, <cache_root>/build/gomod (0700): both dev
// containers mount it read-write at the same path with GOMODCACHE set to it, and no credential. A second task on a new writer,
// worker and fake Podman (a restart) mounts the same directory, and what the first left there is still there.
func TestToolchainCacheIsSharedAcrossTasksAndRestarts(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		cacheRoot := shortDir(t)
		dir := filepath.Join(cacheRoot, "build", "gomod")
		marker := filepath.Join(dir, "cache", "download", "example.com", "m", "@v", "v1.0.0.info")
		facts := devFacts{cacheRoot: cacheRoot, cache: true}
		for round := 1; round <= 2; round++ {
			f, repo := checkFixture(t, "")
			out := runCheckFlow(t, f, checkFlow{repo: repo, config: facts.config})
			checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
			for _, job := range []*contract.Job{out.implement, out.check} {
				got, ok := job.Dev.Toolchains["build"]
				wantCaches := []contract.ToolchainFactsCachesElem{{Env: "GOMODCACHE", Dir: contract.AbsPath(dir)}}
				if !ok || !slices.Equal(got.Caches, wantCaches) || got.PrivateEnv != nil || job.Dev.GitRead != nil {
					t.Errorf("round %d %s job toolchains %+v, git_read %+v; want build's cache %s alone", round, job.Stage,
						job.Dev.Toolchains, job.Dev.GitRead, dir)
				}
				launch := launchOf(t, job)
				want := []contract.DevLaunchMountsElem{{Source: contract.AbsPath(dir), Target: contract.AbsPath(dir)}}
				if !slices.Equal(launch.Mounts, want) {
					t.Errorf("round %d %s launch mounts %+v, want the cache read-write alone", round, job.Stage, launch.Mounts)
				}
				checkLaunchEnv(t, launch, false, "", dir)
			}
			implement, check := stageRun(t, out.detail, "implement"), stageRun(t, out.detail, "check")
			create, _ := checkContainer(t, f, implement.ID)
			requireArgv(t, "implement create", create,
				withLaunch(todayAgentCreate(runName(implement.ID), *out.implement), launchOf(t, out.implement)))
			create, _ = checkContainer(t, f, check.ID)
			requireArgv(t, "check create", create,
				withLaunch(todayCheckCreate(runName(check.ID), *out.check), launchOf(t, out.check)))
			info, err := os.Stat(dir)
			must(t, err)
			if !info.IsDir() || info.Mode().Perm() != 0o700 {
				t.Errorf("round %d: cache %s is %v, want a 0700 directory", round, dir, info.Mode())
			}
			if round == 1 {
				must(t, os.MkdirAll(filepath.Dir(marker), 0o700))
				must(t, os.WriteFile(marker, []byte(`{"Version":"v1.0.0"}`), 0o444))
				continue
			}
			equal(t, "what the first task left in the cache", string(read(t, marker)), `{"Version":"v1.0.0"}`)
		}
	})
}

// nodeImage is a second toolchain row's own digest-pinned ref.
const nodeImage = "localhost/faro-toolchain-node@sha256:eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee"

// A check stage naming its own image row gets that row's toolchain facts, not the repo toolchain's: core puts the
// row's key in the check's start job as dev.toolchain and Prepare publishes it unchanged, so the check container
// mounts <cache_root>/node/npm with NPM_CONFIG_CACHE and gets neither GOMODCACHE nor GOPRIVATE, while the implement
// container keeps the build row's. The key decides even when both rows share one digest.
func TestACheckImageGetsItsOwnRowsFacts(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, nodeRef string }{{"own digest", nodeImage}, {"shared digest", toolchainImage}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				token, cacheRoot := tokenFile(t), shortDir(t)
				facts := devFacts{tokenFile: token, cacheRoot: cacheRoot, prefixes: []string{"github.com/Shiftuia"},
					cache: true, private: true}
				var startToolchain any = "no check start job"
				f, repo := checkFixture(t, "")
				out := runCheckFlow(t, f, checkFlow{repo: repo, checkImage: "node",
					config: func(cfg *contract.Config) {
						facts.config(cfg)
						cfg.Images["node"] = contract.ImageRow{Ref: c.nodeRef,
							Caches: []contract.ToolchainCache{{Env: "NPM_CONFIG_CACHE", Dir: "npm"}}}
					},
					startJob: func(job map[string]any) {
						if job["kind"] == string(contract.StageKindCheck) {
							startToolchain = job["dev"].(map[string]any)["toolchain"]
						}
					},
				})
				checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
				if startToolchain != "node" {
					t.Errorf("the check's start job names dev.toolchain %v, want its own image row node", startToolchain)
				}
				tokenMount := contract.DevLaunchMountsElem{Source: contract.AbsPath(token), Target: gitReadTarget, ReadOnly: true}
				for _, run := range []struct {
					job          *contract.Job
					key, dir     string
					toolchainEnv map[string]string
				}{
					{out.implement, "build", "gomod", map[string]string{
						"GOPRIVATE": "github.com/Shiftuia", "GOMODCACHE": filepath.Join(cacheRoot, "build", "gomod")}},
					{out.check, "node", "npm", map[string]string{"NPM_CONFIG_CACHE": filepath.Join(cacheRoot, "node", "npm")}},
				} {
					if got := run.job.Dev.Toolchain; got == nil || string(*got) != run.key {
						t.Errorf("%s job publishes dev.toolchain %q, want %s", run.job.Stage, optional(got), run.key)
					}
					cache := contract.AbsPath(filepath.Join(cacheRoot, run.key, run.dir))
					launch := launchOf(t, run.job)
					if want := []contract.DevLaunchMountsElem{tokenMount, {Source: cache, Target: cache}}; !slices.Equal(launch.Mounts, want) {
						t.Errorf("%s launch mounts %+v, want the token and the %s cache", run.job.Stage, launch.Mounts, run.key)
					}
					checkLaunchVars(t, launch, true, run.toolchainEnv)
				}
				if out.check.Spec.Check == nil || out.check.Spec.Check.Image != c.nodeRef {
					t.Fatalf("check spec %+v, want the node row's ref %s", out.check.Spec.Check, c.nodeRef)
				}
				check := stageRun(t, out.detail, "check")
				create, _ := checkContainer(t, f, check.ID)
				base := todayCheckCreate(runName(check.ID), *out.check)
				base[slices.Index(base, toolchainImage)] = c.nodeRef
				requireArgv(t, "check create", create, withLaunch(base, launchOf(t, out.check)))
			})
		})
	}
}
