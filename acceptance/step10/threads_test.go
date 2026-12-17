package step10_test

// Dev containers honour their lease size: every rw-main agent container and check container gets, through its
// job's dev.launch and so on the container itself, the stage's capacity class's cpu tokens as HOSTRES_CPU and
// hostres's thread variables, plus its toolchain row's own declared parallelism variables (thread_env) with
// {threads} replaced by that budget. A toolchain row declaring none gets the generic variables alone.
//
// `threads_test.go` (`dev-lease-threads`) sizes the `agent-build` and `check` capacity classes (4 and 1, then 1 and 4)
// and gives the build row config.v1's `thread_env` (`GOMAXPROCS` = `{threads}`, `GOFLAGS` = `-trimpath -p={threads}`).
// It assumes `contract.ThreadEnvVar`, `ImageRow.ThreadEnv` and `ToolchainFacts.ThreadEnv`, and that Prepare publishes
// in `dev.launch` env `HOSTRES_CPU` and hostres's four thread variables from `job.capacity.cpu_tokens`, then the
// toolchain's `thread_env` with `{threads}` replaced: each create is today's plus that launch, and the check's exec is
// unchanged. A row declaring no `thread_env` gets the generic variables alone, so `gitread_test.go` expects them in
// every launch.

import (
	"maps"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// fixtureCPUTokens is what both fixture classes, withDev's agent-build and runCheckFlow's check, hold.
const fixtureCPUTokens = 1

// genericThreadVars is what hostres's grant of n cpu tokens sets: HOSTRES_CPU to n and its four thread variables
// to max(n, 1), which is n for every capacity row config accepts.
func genericThreadVars(n int) map[string]string {
	v := strconv.Itoa(n)
	return map[string]string{"HOSTRES_CPU": v, "OMP_NUM_THREADS": v, "OPENBLAS_NUM_THREADS": v,
		"MKL_NUM_THREADS": v, "NUMEXPR_MAX_THREADS": v}
}

// goThreadEnv is the Go toolchain row's declaration: GOMAXPROCS is the budget, and GOFLAGS keeps the image's own
// -trimpath beside the package parallelism.
var goThreadEnv = []contract.ThreadEnvVar{
	{Name: "GOMAXPROCS", Value: "{threads}"},
	{Name: "GOFLAGS", Value: "-trimpath -p={threads}"},
}

// goThreadVars is goThreadEnv for a budget of n threads.
func goThreadVars(n int) map[string]string {
	v := strconv.Itoa(n)
	return map[string]string{"GOMAXPROCS": v, "GOFLAGS": "-trimpath -p=" + v}
}

// leaseSize is a config edit: the implement stage's class agent-build holds agent cpu tokens and the check's class
// check holds check, each keeping its memory; the build row declares env as its thread_env when it is not nil.
func leaseSize(agent, check int, env []contract.ThreadEnvVar) func(cfg *contract.Config) {
	return func(cfg *contract.Config) {
		for class, tokens := range map[string]int{"agent-build": agent, "check": check} {
			row := cfg.Capacity[class]
			row.CPUTokens = tokens
			cfg.Capacity[class] = row
		}
		if env != nil {
			row := cfg.Images["build"]
			row.ThreadEnv = slices.Clone(env)
			cfg.Images["build"] = row
		}
	}
}

// requireThreadLaunch requires job's capacity to hold tokens and its published launch to add no mount and set
// exactly want, each once.
func requireThreadLaunch(t *testing.T, job *contract.Job, tokens int, want map[string]string) {
	t.Helper()
	if job.Capacity.CPUTokens != tokens {
		t.Errorf("%s job capacity holds %d cpu tokens, want %d", job.Stage, job.Capacity.CPUTokens, tokens)
	}
	launch := launchOf(t, job)
	if len(launch.Mounts) != 0 {
		t.Errorf("%s launch mounts %+v, want none", job.Stage, launch.Mounts)
	}
	if got := launchVars(t, launch); !maps.Equal(got, want) {
		t.Errorf("%s launch variables\n got %v\nwant %v", job.Stage, got, want)
	}
}

// requireGoflagsKeepTrimpath requires create to set GOFLAGS once, holding both -trimpath and -p=<threads>.
func requireGoflagsKeepTrimpath(t *testing.T, what string, create []string, threads int) {
	t.Helper()
	var goflags []string
	for _, kv := range values(create, "--env") {
		if value, ok := strings.CutPrefix(kv, "GOFLAGS="); ok {
			goflags = append(goflags, value)
		}
	}
	if len(goflags) != 1 {
		t.Fatalf("%s sets GOFLAGS %q, want once", what, goflags)
	}
	flags := strings.Fields(goflags[0])
	if !slices.Contains(flags, "-trimpath") || !slices.Contains(flags, "-p="+strconv.Itoa(threads)) {
		t.Errorf("%s GOFLAGS %q, want -trimpath kept beside -p=%d", what, goflags[0], threads)
	}
}

// A grant of N cpu tokens, N being 1 and 4 for each of the implement (agent) and check containers in turn, reaches
// both containers as their thread budget: each job's capacity holds its own class's tokens, its dev.toolchains
// carries the build row's thread_env as declared, and its launch sets HOSTRES_CPU, OMP_NUM_THREADS,
// OPENBLAS_NUM_THREADS, MKL_NUM_THREADS and NUMEXPR_MAX_THREADS to N, GOMAXPROCS to N and GOFLAGS to
// "-trimpath -p=N", and nothing else. Each create is today's with exactly that launch on the container, before its
// image, so every exec inherits it, and the check's exec stays today's.
func TestDevContainersCarryTheLeaseThreadBudget(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name         string
		agent, check int
	}{{"agent 4 check 1", 4, 1}, {"agent 1 check 4", 1, 4}} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			withAdapter(t, func(t *testing.T) {
				f, repo := checkFixture(t, "")
				out := runCheckFlow(t, f, checkFlow{repo: repo, config: leaseSize(c.agent, c.check, goThreadEnv)})
				checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
				for _, run := range []struct {
					job    *contract.Job
					tokens int
				}{{out.implement, c.agent}, {out.check, c.check}} {
					facts, ok := run.job.Dev.Toolchains["build"]
					if !ok || !slices.Equal(facts.ThreadEnv, goThreadEnv) || len(facts.Caches) != 0 || facts.PrivateEnv != nil {
						t.Errorf("%s job toolchains %+v, want build with the declared thread_env alone", run.job.Stage,
							run.job.Dev.Toolchains)
					}
					want := genericThreadVars(run.tokens)
					maps.Copy(want, goThreadVars(run.tokens))
					requireThreadLaunch(t, run.job, run.tokens, want)
				}

				implement, check := stageRun(t, out.detail, "implement"), stageRun(t, out.detail, "check")
				create, _ := checkContainer(t, f, implement.ID)
				requireArgv(t, "implement create", create,
					withLaunch(todayAgentCreate(runName(implement.ID), *out.implement), launchOf(t, out.implement)))
				requireGoflagsKeepTrimpath(t, "implement create", create, c.agent)
				create, execs := checkContainer(t, f, check.ID)
				requireArgv(t, "check create", create,
					withLaunch(todayCheckCreate(runName(check.ID), *out.check), launchOf(t, out.check)))
				requireGoflagsKeepTrimpath(t, "check create", create, c.check)
				if len(execs) != 1 {
					t.Fatalf("check execs %q, want one", execs)
				}
				requireArgv(t, "check exec", execs[0], todayCheckExec(runName(check.ID), *out.check))
			})
		})
	}
}

// The toolchain's variables are data of its own row: with the build row declaring Go's thread_env and the check
// stage naming the node row, which declares none, the implement container gets the generic variables and Go's,
// while the check container gets the generic variables for its own class alone, with no GOMAXPROCS or GOFLAGS in
// its create or its exec.
func TestAToolchainWithoutThreadEnvGetsOnlyTheGenericThreadVariables(t *testing.T) {
	t.Parallel()
	withAdapter(t, func(t *testing.T) {
		f, repo := checkFixture(t, "")
		out := runCheckFlow(t, f, checkFlow{repo: repo, checkImage: "node",
			config: func(cfg *contract.Config) {
				leaseSize(2, 3, goThreadEnv)(cfg)
				cfg.Images["node"] = contract.ImageRow{Ref: nodeImage}
			},
		})
		checkVerdict(t, stageRun(t, out.detail, "check"), contract.CheckStatusPassed)
		if got := out.check.Dev.Toolchain; got == nil || *got != "node" {
			t.Fatalf("check job publishes dev.toolchain %q, want node", optional(got))
		}
		if _, ok := out.check.Dev.Toolchains["node"]; ok {
			t.Errorf("check job toolchains %+v, want no facts for the node row, which declares none", out.check.Dev.Toolchains)
		}
		implementVars := genericThreadVars(2)
		maps.Copy(implementVars, goThreadVars(2))
		requireThreadLaunch(t, out.implement, 2, implementVars)
		requireThreadLaunch(t, out.check, 3, genericThreadVars(3))

		check := stageRun(t, out.detail, "check")
		create, execs := checkContainer(t, f, check.ID)
		base := todayCheckCreate(runName(check.ID), *out.check)
		base[slices.Index(base, toolchainImage)] = nodeImage
		requireArgv(t, "check create", create, withLaunch(base, launchOf(t, out.check)))
		for _, args := range append(execs, create) {
			for _, kv := range values(args, "--env") {
				if name, _, _ := strings.Cut(kv, "="); name == "GOMAXPROCS" || name == "GOFLAGS" {
					t.Errorf("check %s sets %q, which only the build row declares", args[0], kv)
				}
			}
		}
	})
}
