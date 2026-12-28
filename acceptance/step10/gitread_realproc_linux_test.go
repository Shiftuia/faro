//go:build realproc && linux

package step10_test

// `gitread_realproc_linux_test.go` (`-tags realproc`) needs `FARO_REALPROC_GIT_READ_TOKEN_FILE` and
// `FARO_REALPROC_TOOLCHAIN_IMAGE` and runs that launch in the real Go image with `go mod download` of
// `FARO_REALPROC_PRIVATE_MODULE`.

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/prepare"
)

// The read credential on the host: the launch a real Prepare publishes for a check, with a real read-only token
// and a Go module cache, lets `go mod download` of a private module succeed inside the real Go toolchain image
// confined as a check container; the same container without the credential cannot fetch it. Set
// FARO_REALPROC_GIT_READ_TOKEN_FILE to the owner's read-only token file (0600) and FARO_REALPROC_TOOLCHAIN_IMAGE to
// the deployed Go toolchain's digest-pinned ref; FARO_REALPROC_PRIVATE_MODULE (default
// github.com/Shiftuia/hostres@v0.9.0) and FARO_REALPROC_PRIVATE_PREFIX (default github.com/Shiftuia) name what to
// fetch.
func TestRealprocPrivateModuleDownloadsWithTheReadCredential(t *testing.T) {
	token, image := os.Getenv("FARO_REALPROC_GIT_READ_TOKEN_FILE"), os.Getenv("FARO_REALPROC_TOOLCHAIN_IMAGE")
	if token == "" || image == "" {
		t.Skip("set FARO_REALPROC_GIT_READ_TOKEN_FILE and FARO_REALPROC_TOOLCHAIN_IMAGE on the host")
	}
	if info, err := os.Stat(token); err != nil || !info.Mode().IsRegular() {
		t.Skipf("FARO_REALPROC_GIT_READ_TOKEN_FILE is no regular file: %v", err)
	}
	module := envOr("FARO_REALPROC_PRIVATE_MODULE", "github.com/Shiftuia/hostres@v0.9.0")
	prefix := envOr("FARO_REALPROC_PRIVATE_PREFIX", "github.com/Shiftuia")
	podman, err := exec.LookPath("podman")
	must(t, err)
	secret := strings.TrimSpace(string(read(t, token)))

	cacheRoot := shortDir(t)
	t.Cleanup(func() { _ = exec.Command("chmod", "-R", "u+w", cacheRoot).Run() })
	facts := devFacts{tokenFile: token, prefixes: []string{prefix}, cacheRoot: cacheRoot, cache: true, private: true}
	f, repo := checkFixture(t, "")
	out := runCheckFlow(t, f, checkFlow{repo: repo, config: facts.config})
	launch := launchOf(t, out.check)

	download := func(launch contract.DevLaunch) (string, error) {
		args := []string{"run", "--rm", "--pull", "never", "--userns", "keep-id", "--cap-drop", "all",
			"--security-opt", "no-new-privileges", "--read-only", "--read-only-tmpfs=false",
			"--tmpfs", "/tmp:size=512m,mode=1777", "--env", "TMPDIR=/tmp", "--workdir", "/tmp", "--entrypoint", ""}
		args = withLaunch(append(args, toolchainImage), launch)
		args = append(args[:len(args)-1], image, "go", "mod", "download", "-json", module)
		cmd := exec.CommandContext(withTimeout(t), podman, args...)
		cmd.Env = append(os.Environ(), "PATH="+filepath.Dir(podman)+":/usr/bin:/bin")
		raw, err := cmd.CombinedOutput()
		if strings.Contains(string(raw), secret) {
			t.Fatal("the container's output holds the token")
		}
		return string(raw), err
	}

	withoutCredential := contract.DevLaunch{}
	for _, m := range launch.Mounts {
		if string(m.Target) != gitReadTarget {
			withoutCredential.Mounts = append(withoutCredential.Mounts, m)
		}
	}
	for _, e := range launch.Env {
		if !strings.HasPrefix(e.Name, "GIT_CONFIG_") {
			withoutCredential.Env = append(withoutCredential.Env, e)
		}
	}
	if got, err := download(withoutCredential); err == nil {
		t.Fatalf("%s downloaded with no credential, so it proves nothing about one:\n%s", module, got)
	}
	got, err := download(launch)
	if err != nil {
		t.Fatalf("go mod download %s with the read credential: %v\n%s", module, err, got)
	}
	version := module[strings.LastIndex(module, "@")+1:]
	zipped := false
	must(t, filepath.WalkDir(filepath.Join(cacheRoot, "build"), func(path string, d fs.DirEntry, err error) error {
		zipped = zipped || (err == nil && d.Name() == version+".zip")
		return err
	}))
	if !zipped {
		t.Errorf("the shared cache holds no %s.zip after the download:\n%s", version, got)
	}
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

// The run and the host share a uid. Only the mount makes this otherwise
// writable store read-only to the command using the borrowed history.
func TestRealprocCheckReadsHistoryButCannotWriteTheBorrowedStore(t *testing.T) {
	image := os.Getenv("FARO_REALPROC_TOOLCHAIN_IMAGE")
	if image == "" {
		t.Skip("set FARO_REALPROC_TOOLCHAIN_IMAGE on the host")
	}
	repo := devFixtureRepo(t)
	job := preparedRun(t).job
	job.WorkspaceKind = contract.WorkspaceKindRwMain
	job.Repos[0].ClonePath = repo.Path
	pin := git(t, string(repo.Path), "rev-parse", "HEAD")
	must(t, pinnedCheckout(t.Context(), job, prepare.Pins{job.Repos[0].RepoID: contract.GitSHA(pin)}))
	checkIndependentCheckout(t, job, pin)
	job.Kind = contract.StageKindCheck
	job.Spec = contract.JobSpec{Type: contract.JobSpecTypeCheck, Check: &contract.CheckSpec{Image: image, TimeoutS: new(30)}}
	job.Dev = &contract.DevSpec{CheckArgv: []string{"sh", "-c", `
		test -d "$1" && test "$(git log -1 --format=%H)" = "$2" || exit 1
		touch .git/run-write || exit 2
		if touch "$1/run-write"; then exit 3; fi
	`, "probe", objectStore(job.Repos[0]), pin}}
	runtime := configuredContainerRuntime(containerSettings{verifyPlacement: func(context.Context, int) error { return nil }})
	var output bytes.Buffer
	result, err := runtime.RunCommand(withTimeout(t), worker.CommandSpec{Job: job, Output: &output})
	if err != nil || result.ExitCode == nil || *result.ExitCode != 0 {
		t.Fatalf("check probe: %+v, %v\n%s", result, err, output.String())
	}
}
