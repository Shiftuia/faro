//go:build realproc && linux

package uishots_test

import (
	"bytes"
	"context"
	"encoding/binary"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
)

// The pages and viewports the script photographs: the owner screen, a task page and the work types, each at a
// laptop, the HQ iframe (the HQ sidebar takes about 300 of 1920 px), a large screen and the owner's phone (task
// 69097: an iPhone, 390 x 844).
var (
	shotPages     = []string{"screen", "task", "work-types"}
	shotViewports = [][2]int{{1280, 800}, {1600, 900}, {2560, 1400}, {390, 844}}
)

// shotBudget is how long the whole script may take on a warm build cache.
const shotBudget = 60 * time.Second

// TestUIShotsPhotographsEveryPageAtEveryViewport pins AC-1 on the machine it runs on (the Go toolchain image's
// headless chromium; the deploy suite runs it there with no network): scripts/ui-shots.sh, run from the repository
// root with no module download allowed, finishes in under 60 s, lists on stdout exactly one PNG per page and
// viewport, each $TMPDIR/ui-shots/<page>-<W>x<H>.png of exactly W x H pixels and showing a rendered page, and leaves
// nothing else behind in $TMPDIR and no process of its own running.
func TestUIShotsPhotographsEveryPageAtEveryViewport(t *testing.T) {
	root := shipped.Root(t)
	tmp, err := os.MkdirTemp("", "faro-shots-")
	must(t, err)
	t.Cleanup(func() { _ = os.RemoveAll(tmp) })
	tmp, err = filepath.EvalSymlinks(tmp)
	must(t, err)
	env := append(os.Environ(), "TMPDIR="+tmp, "GOPROXY=off", "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")

	// Warm the build cache first: the budget is the script's own, not a cold compile of the module.
	warm := exec.CommandContext(t.Context(), "go", "build", "-o", os.DevNull, "./cmd/faro")
	warm.Dir, warm.Env = root, env
	if out, err := warm.CombinedOutput(); err != nil {
		t.Fatalf("go build ./cmd/faro: %v\n%s", err, out)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 3*shotBudget)
	defer cancel()
	cmd := exec.CommandContext(ctx, filepath.Join(root, "scripts", "ui-shots.sh"))
	cmd.Dir, cmd.Env = root, env
	// A child still holding the script's stdout or stderr (a faro serve left behind) fails Wait instead of hanging.
	cmd.WaitDelay = 5 * time.Second
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	started := time.Now()
	err = cmd.Run()
	elapsed := time.Since(started)
	if err != nil {
		t.Fatalf("scripts/ui-shots.sh: %v\nstdout:\n%s\nstderr:\n%s", err, stdout.String(), stderr.String())
	}
	if elapsed >= shotBudget {
		t.Errorf("scripts/ui-shots.sh took %s, want under %s", elapsed.Round(time.Millisecond), shotBudget)
	}

	listed := listedShots(t, stdout.String(), filepath.Join(tmp, "ui-shots"))
	for _, vp := range shotViewports {
		var images [][]byte
		for _, page := range shotPages {
			name := page + "-" + strconv.Itoa(vp[0]) + "x" + strconv.Itoa(vp[1]) + ".png"
			path, ok := listed[name]
			if !ok {
				t.Errorf("stdout does not list %s", name)
				continue
			}
			images = append(images, wantShot(t, path, vp[0], vp[1]))
		}
		for i := range images {
			for j := i + 1; j < len(images); j++ {
				if bytes.Equal(images[i], images[j]) {
					t.Errorf("at %dx%d, %s and %s are the same picture", vp[0], vp[1], shotPages[i], shotPages[j])
				}
			}
		}
	}
	wantNothingLeft(t, tmp)
}

// listedShots reads the script's stdout: one absolute PNG path per line and nothing else, every one in dir, and
// every PNG in dir listed. It returns the paths by file name.
func listedShots(t *testing.T, stdout, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for line := range strings.Lines(stdout) {
		path := strings.TrimRight(line, "\r\n")
		if path == "" {
			continue
		}
		if filepath.Dir(path) != dir || filepath.Ext(path) != ".png" {
			t.Errorf("stdout line %q is not a PNG in %s", path, dir)
			continue
		}
		if _, dup := out[filepath.Base(path)]; dup {
			t.Errorf("stdout lists %s twice", path)
		}
		out[filepath.Base(path)] = path
	}
	if want := len(shotPages) * len(shotViewports); len(out) != want {
		t.Errorf("stdout lists %d PNGs, want %d:\n%s", len(out), want, stdout)
	}
	entries, err := os.ReadDir(dir)
	must(t, err)
	for _, e := range entries {
		if filepath.Ext(e.Name()) == ".png" && out[e.Name()] == "" {
			t.Errorf("%s holds %s, which stdout does not list", dir, e.Name())
		}
	}
	return out
}

// wantShot checks one screenshot: a PNG whose IHDR says width x height, decoding to a picture that is not one flat
// colour (a blank or unrendered page). It returns the file's bytes.
func wantShot(t *testing.T, path string, width, height int) []byte {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Errorf("screenshot %s: %v", path, err)
		return nil
	}
	w, h, ok := pngSize(raw)
	if !ok {
		t.Errorf("%s is not a PNG", path)
		return raw
	}
	if w != width || h != height {
		t.Errorf("%s is %dx%d, want %dx%d", path, w, h, width, height)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Errorf("%s does not decode: %v", path, err)
		return raw
	}
	if flat(img) {
		t.Errorf("%s is one flat colour: nothing rendered", path)
	}
	return raw
}

// pngSize reads width and height from a PNG's signature and leading IHDR chunk.
func pngSize(raw []byte) (width, height int, ok bool) {
	signature := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	if len(raw) < 24 || !bytes.Equal(raw[:8], signature) || string(raw[12:16]) != "IHDR" {
		return 0, 0, false
	}
	return int(binary.BigEndian.Uint32(raw[16:20])), int(binary.BigEndian.Uint32(raw[20:24])), true
}

func flat(img image.Image) bool {
	b := img.Bounds()
	first := img.At(b.Min.X, b.Min.Y)
	r0, g0, b0, a0 := first.RGBA()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			r, g, bl, a := img.At(x, y).RGBA()
			if r != r0 || g != g0 || bl != b0 || a != a0 {
				return false
			}
		}
	}
	return true
}

// wantNothingLeft checks that the script cleaned up after itself: $TMPDIR holds only ui-shots (the throwaway state
// dir and the browser's profile are gone), and no process names $TMPDIR in its arguments or environment.
func wantNothingLeft(t *testing.T, tmp string) {
	t.Helper()
	entries, err := os.ReadDir(tmp)
	must(t, err)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if !slices.Equal(names, []string{"ui-shots"}) {
		t.Errorf("$TMPDIR holds %q after the script, want only ui-shots", names)
	}
	procs, err := os.ReadDir("/proc")
	must(t, err)
	self := strconv.Itoa(os.Getpid())
	for _, p := range procs {
		if _, err := strconv.Atoi(p.Name()); err != nil || p.Name() == self {
			continue
		}
		for _, file := range []string{"cmdline", "environ"} {
			raw, err := os.ReadFile(filepath.Join("/proc", p.Name(), file))
			if err == nil && bytes.Contains(raw, []byte(tmp)) {
				cmdline, _ := os.ReadFile(filepath.Join("/proc", p.Name(), "cmdline"))
				t.Errorf("process %s (%s) outlives the script", p.Name(), bytes.ReplaceAll(cmdline, []byte{0}, []byte{' '}))
				break
			}
		}
	}
}
