package podman

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
	"github.com/Shiftuia/faro/internal/sshcmd"
)

// fakeBin writes an executable shell script into a fresh directory and returns its path.
func fakeBin(t *testing.T, name, script string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := fakebin.Write(path, []byte("#!/bin/sh\n"+script), 0o700); err != nil {
		t.Fatal(err)
	}
	return path
}

// hostPodman answers the image's ID and streams size bytes as its save.
func hostPodman(t *testing.T, size string) Transport {
	return Local(fakeBin(t, "podman", `case "$1" in
inspect|image) echo sha256:abc123 ;;
save) head -c `+size+` /dev/zero ;;
esac
`))
}

// A node whose load dies at once must end the transfer with the load's own error, not leave the save blocked on
// a pipe nobody reads: the parent holds no end of the pipe past the start.
func TestATransferWhoseLoadDiesEndsWithTheLoadsError(t *testing.T) {
	bin := filepath.Dir(fakeBin(t, "ssh", `case "$*" in
*"'exists'"*) exit 1 ;;
*"'load'"*) echo "no space left" >&2; exit 3 ;;
esac
`))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	transfer := ImageTransfer{Host: hostPodman(t, "4194304"), Node: sshcmd.New("mini"), LockDir: t.TempDir()}
	done := make(chan error, 1)
	go func() { _, err := transfer.Ensure(t.Context(), "localhost/toolchain@sha256:1"); done <- err }()
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "load") || !strings.Contains(err.Error(), "no space left") {
			t.Errorf("error %v, want the load's own", err)
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the transfer is blocked on a save nobody reads")
	}
}

// Two runs of one image on one node share the lock in the job's temp root, whatever their own TMPDIR: the image moves once and the second finds it.
func TestRunsSharingALockDirectoryTransferAnImageOnce(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "loads")
	have := filepath.Join(dir, "have")
	bin := filepath.Dir(fakeBin(t, "ssh", `case "$*" in
*"'exists'"*) [ -e `+have+` ] ;;
*"'load'"*) cat >/dev/null; sleep 0.3; echo load >> `+log+`; : > `+have+` ;;
esac
`))
	t.Setenv("PATH", bin+":"+os.Getenv("PATH"))
	host := hostPodman(t, "1024")
	sandbox := &NodeSandbox{images: ImageTransfer{Host: host, Node: sshcmd.New("mini")}}
	root := t.TempDir()
	var wg sync.WaitGroup
	for range 2 {
		var job contract.Job
		job.Paths.TempRoot = contract.AbsPath(root)
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := sandbox.imagesFor(job).Ensure(t.Context(), "localhost/toolchain@sha256:1"); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	raw, _ := os.ReadFile(log)
	if n := strings.Count(string(raw), "load"); n != 1 {
		t.Errorf("the image was loaded %d times, want once", n)
	}
}
