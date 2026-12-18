//go:build realproc && linux && amd64

package opencode_test

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/livewait"
)

// recordEnv set to 1 writes the real help over the capture instead of comparing them.
const recordEnv = "FARO_OPENCODE_RECORD_HELP"

// archiveEnv names an already downloaded release archive to use instead of downloading it; it is checked
// against the pin all the same.
const archiveEnv = "FARO_OPENCODE_ARCHIVE"

// AC-2: the recorded `opencode run --help` the default suite checks the adapter's flags against is the
// one the pinned binary prints. The test takes the release the agent image installs (its download URL,
// OPENCODE_VERSION and OPENCODE_SHA256 from the image recipe), checks the archive's sha256, and runs
// `opencode run --help` under an empty HOME: only the help, never a turn. The download is about 130 MB;
// raise FARO_TEST_WAIT_S on a slow link. With FARO_OPENCODE_RECORD_HELP=1 it records the capture for a
// new pin instead.
func TestPinnedOpencodeRunHelpMatchesItsCapture(t *testing.T) {
	args := imageArgs(t)
	version, sum := args["OPENCODE_VERSION"], args["OPENCODE_SHA256"]
	if version == "" || sum == "" {
		t.Fatalf("%s pins OPENCODE_VERSION %q and OPENCODE_SHA256 %q", containerfile, version, sum)
	}
	archive := pinnedArchive(t, version)
	if got := sha256.Sum256(archive); hex.EncodeToString(got[:]) != sum {
		t.Fatalf("the OpenCode %s archive has sha256 %x, the image pins %s", version, got, sum)
	}
	dir := t.TempDir()
	bin := filepath.Join(dir, "opencode")
	write(t, bin, member(t, archive, "opencode"))
	must(t, os.Chmod(bin, 0o755))
	home := filepath.Join(dir, "home")
	must(t, os.Mkdir(home, 0o700))
	cmd := exec.CommandContext(livewait.Context(t), bin, "run", "--help")
	cmd.Dir, cmd.Env = home, []string{"HOME=" + home, "PATH=/usr/bin:/bin", "OPENCODE_DISABLE_AUTOUPDATE=true", "TERM=dumb"}
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("opencode %s run --help: %v\n%s", version, err, stderr.Bytes())
	}
	capture := runHelpCapture(version)
	if os.Getenv(recordEnv) == "1" {
		write(t, capture, stdout.Bytes())
		t.Logf("recorded %s", capture)
		return
	}
	want := helpFlags(string(read(t, capture)))
	if got := helpFlags(stdout.String()); !maps.EqualFunc(got, want, slices.Equal) {
		t.Errorf("opencode %s run --help lists flags %v, its capture %s lists %v; re-record it with %s=1",
			version, slices.Sorted(maps.Keys(got)), capture, slices.Sorted(maps.Keys(want)), recordEnv)
	}
}

// pinnedArchive is the release archive at the URL the image recipe downloads, or the file archiveEnv names.
func pinnedArchive(t *testing.T, version string) []byte {
	t.Helper()
	if path := os.Getenv(archiveEnv); path != "" {
		return read(t, path)
	}
	var url string
	for field := range strings.FieldsSeq(string(read(t, containerfile))) {
		if strings.HasPrefix(field, "https://opencode.ai/") {
			url = strings.ReplaceAll(field, "${OPENCODE_VERSION}", version)
		}
	}
	if url == "" {
		t.Fatalf("%s downloads OpenCode from no https://opencode.ai/ URL", containerfile)
	}
	req, err := http.NewRequestWithContext(livewait.Context(t), http.MethodGet, url, nil)
	must(t, err)
	resp, err := http.DefaultClient.Do(req)
	must(t, err)
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET %s: %s", url, resp.Status)
	}
	body, err := io.ReadAll(resp.Body)
	must(t, err)
	return body
}

// member is the regular file name in the gzipped tar archive.
func member(t *testing.T, archive []byte, name string) []byte {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(archive))
	must(t, err)
	tr := tar.NewReader(zr)
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			t.Fatalf("the archive holds no %s", name)
		}
		must(t, err)
		if hdr.Name == name && hdr.Typeflag == tar.TypeReg {
			body, err := io.ReadAll(tr)
			must(t, err)
			return body
		}
	}
}
