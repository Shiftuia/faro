package boundary_test

import (
	"os"
	"os/exec"
	"testing"
)

// TestEveryPackageVetsForDarwin: the owner develops on macOS, so every
// package, tests included, type-checks and vets for darwin/arm64 as well as
// for the host it runs on. A syscall field whose width differs between the
// two (unix.Stat_t.Mode is uint16 on darwin) fails here, not on a laptop.
func TestEveryPackageVetsForDarwin(t *testing.T) {
	cmd := exec.CommandContext(t.Context(), "go", "vet", "./...")
	cmd.Dir = repoRoot
	cmd.Env = append(os.Environ(), "GOOS=darwin", "GOARCH=arm64", "CGO_ENABLED=0",
		"GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("GOOS=darwin go vet ./...: %v\n%s", err, out)
	}
}
