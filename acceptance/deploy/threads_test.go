package deploy_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// goCaches is the Go toolchain row's one package cache as the deployer renders it: GOMODCACHE in gomod.
func goCaches() []any {
	return []any{document{"env": "GOMODCACHE", "dir": "gomod"}}
}

// goThreadEnv is the Go toolchain row's parallelism declaration as the deployer renders it.
func goThreadEnv() []any {
	return []any{
		document{"name": "GOMAXPROCS", "value": "{threads}"},
		document{"name": "GOFLAGS", "value": "-trimpath -p={threads}"},
	}
}

// A toolchain row's thread_env is data: the go row declaring GOMAXPROCS and GOFLAGS, beside its cache and private
// variables, validates and loads with both entries as written, in order, {threads} kept for Prepare to replace.
func TestToolchainThreadEnvLoadsAsWritten(t *testing.T) {
	f := newFixture(t)
	row := table(table(f.cfg, "images"), "go")
	row["caches"], row["private_env"], row["thread_env"] = goCaches(), "GOPRIVATE", goThreadEnv()
	cfg := f.load(t, f.cfg)
	want := []contract.ThreadEnvVar{{Name: "GOMAXPROCS", Value: "{threads}"}, {Name: "GOFLAGS", Value: "-trimpath -p={threads}"}}
	if got := cfg.Images["go"].ThreadEnv; !slices.Equal(got, want) {
		t.Errorf("images.go.thread_env %+v, want %+v", got, want)
	}
	f.write(t, f.cfg)
	stdout, stderr, code := f.run(t, "config", "validate")
	if code != 0 || stdout != "ok\n" || stderr != "" {
		t.Fatalf("validate: exit %d, stdout %q, stderr %q; want exit 0 and ok", code, stdout, stderr)
	}
}

// A thread_env that would give a container no variable or one variable two values is refused at load, naming
// thread_env and the variable: a name that is no environment variable name, a name given twice, a generic thread
// variable hostres's grant already sets (HOSTRES_CPU, OMP_NUM_THREADS) and one of the row's own caches' env.
func TestValidateRefusesAMalformedThreadEnv(t *testing.T) {
	for _, c := range []struct {
		name, variable string
		env            []any
	}{
		{"a name starting with a digit", "1GOMAXPROCS", []any{document{"name": "1GOMAXPROCS", "value": "{threads}"}}},
		{"a name given twice", "GOMAXPROCS", append(goThreadEnv(), document{"name": "GOMAXPROCS", "value": "2"})},
		{"the lease's cpu variable", "HOSTRES_CPU", []any{document{"name": "HOSTRES_CPU", "value": "{threads}"}}},
		{"a generic thread variable", "OMP_NUM_THREADS", []any{document{"name": "OMP_NUM_THREADS", "value": "{threads}"}}},
		{"the row's cache variable", "GOMODCACHE", []any{document{"name": "GOMODCACHE", "value": "/tmp/{threads}"}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			row := table(table(f.cfg, "images"), "go")
			row["caches"], row["thread_env"] = goCaches(), c.env
			f.write(t, f.cfg)
			stdout, stderr, code := f.run(t, "config", "validate")
			if code != 1 || stdout != "" || !strings.Contains(stderr, "thread_env") || !strings.Contains(stderr, c.variable) {
				t.Errorf("validate: exit %d, stdout %q, stderr %q; want exit 1 naming thread_env and %s", code, stdout,
					stderr, c.variable)
			}
		})
	}
}
