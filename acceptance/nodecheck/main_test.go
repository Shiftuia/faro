package nodecheck_test

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// runID is every fixture's stage run: the shipped binary is built once with one fixture procfs, whose cgroup names
// this run's lease unit, so the payload's own lease placement check passes for every fixture's run directory.
const runID = "01a2724a-b000-7000-8000-000000017709"

// testSlice is the granted slice lease.json names and the fixture procfs places the payload under.
const testSlice = "faro-nodecheck.slice"

// faroBinary is the shipped command, built once by TestMain with main.procRoot at procDir.
var faroBinary, procDir string

func TestMain(m *testing.M) {
	// A fake's wrapper re-enters this test binary with its role set: it runs the fake and never a test.
	if role := os.Getenv(fakeRoleEnv); role != "" {
		os.Exit(runFake(role, os.Getenv(fakeRootEnv), os.Args[1:]))
	}
	os.Exit(runSuite(m))
}

func runSuite(m *testing.M) int {
	dir, err := os.MkdirTemp("", "faro-nc-build-")
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = os.RemoveAll(dir) }()
	if dir, err = filepath.EvalSymlinks(dir); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err)
		return 1
	}
	procDir = filepath.Join(dir, "proc")
	unit := "/user.slice/" + testSlice + "/faro-R" + strings.ReplaceAll(runID, "-", "") + ".service"
	for leaf, membership := range map[string]string{"self": unit, "4242": unit + "/container"} {
		if err := os.MkdirAll(filepath.Join(procDir, leaf), 0o700); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if err := os.WriteFile(filepath.Join(procDir, leaf, "cgroup"), []byte("0::"+membership+"\n"), 0o600); err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	faroBinary = filepath.Join(dir, "faro")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	build := exec.CommandContext(ctx, "go", "build", "-ldflags=-X main.procRoot="+procDir, "-o", faroBinary, "./cmd/faro")
	build.Dir = "../.."
	build.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local", "CGO_ENABLED=0")
	if out, err := build.CombinedOutput(); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "build faro: %v\n%s", err, out)
		return 1
	}
	return m.Run()
}
