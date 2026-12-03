package step10_test

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// The shipped unit payload fails closed on missing trusted placement, even with a valid job.json naming a pinned
// image; the image comes from the job, so no environment setting can be missing.
// INV-3
func TestPayloadAgentIsolationSettings(t *testing.T) {
	binary := filepath.Join(shortDir(t), "faro")
	build := exec.CommandContext(t.Context(), "go", "build", "-o", binary, "./cmd/faro")
	build.Dir = "../.."
	build.Env = append(os.Environ(), "GOPROXY=off", "CGO_ENABLED=0", "GOWORK=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build shipped payload: %v\n%s", err, out)
	}
	// The payload serves its run's own model proxy (X-49), so no proxy socket
	// setting exists to be missing.
	for _, name := range []string{"missing-placement"} {
		t.Run(name, func(t *testing.T) { checkPayloadRefusal(t, binary, name) })
	}
}

func checkPayloadRefusal(t *testing.T, binary, name string) {
	t.Helper()
	f := preparedRun(t)
	want := "placement"
	cmd := exec.CommandContext(withTimeout(t), binary, "worker", "exec", string(f.job.Paths.RunDir))
	// Only fake Podman is on PATH, and there is no granted lease unit.
	cmd.Env = []string{"PATH=" + f.fake.root}
	out, err := cmd.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() <= 0 || !strings.Contains(string(out), want) {
		t.Errorf("payload should refuse %s with diagnostic containing %q, got %v\n%s", name, want, err, out)
	}
	if sawPodmanVerb(f.fake.calls(t), "create", "run", "start", "exec") {
		t.Error("payload attempted to run a container without verified isolation")
	}
}

// Step 10b AC-3. Keep the outer test buildable on the red commit. Once the
// production seam exists the child probes it directly with a fake procfs.
func TestProductionLeasePlacementVerifier(t *testing.T) {
	cmd := exec.CommandContext(withTimeout(t), "go", "test", "-count=1", "-tags", "step10b_placement",
		"-run", "TestLeasePlacementCases", ".")
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("production lease placement cases: %v\n%s", err, out)
	}
}
