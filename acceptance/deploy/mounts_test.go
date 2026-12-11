package deploy_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// siblingTarget is where the video row mounts the sibling checkout. The deployer mounts a real checkout at its own
// host path; the fixture's host directories live under os.TempDir() (/tmp, or /scratch in a check container), which
// a target may not be inside, so the fixture fixes the target outside every path Faro mounts itself.
const siblingTarget = "/opt/video-sibling/shuffler"

// videoRow is the video toolchain row as the deployer renders it: the engine models dir read-only at
// /opt/video-models with ENGINE_MODELS_DIR naming it, a sibling checkout at siblingTarget with no variable, a
// 64 MiB /dev/shm and /scratch on disk. models and sibling are host directories the fixture makes.
func videoRow(models, sibling string) document {
	return document{
		"ref": "localhost/faro-toolchain-video@sha256:cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc",
		"mounts": []any{
			document{"source": models, "target": "/opt/video-models", "env": "ENGINE_MODELS_DIR"},
			document{"source": sibling, "target": siblingTarget},
		},
		"shm_mib": int64(64),
		"scratch": "disk",
	}
}

// hostDirs makes the video row's two host directories under the fixture's root, outside its state dir.
func (f *fixture) hostDirs(t *testing.T) (models, sibling string) {
	t.Helper()
	models, sibling = filepath.Join(f.root, "share", "video-models"), filepath.Join(f.root, "dev", "shuffler")
	must(t, os.MkdirAll(models, 0o700))
	must(t, os.MkdirAll(sibling, 0o700))
	return models, sibling
}

// An [images.<key>] row's host mounts are config data: the video row's two mounts, its /dev/shm size and its disk
// scratch validate and load as written, mounts in order, a mount without env keeping none.
func TestImageMountsLoadAsWritten(t *testing.T) {
	f := newFixture(t)
	models, sibling := f.hostDirs(t)
	table(f.cfg, "images")["video"] = videoRow(models, sibling)
	cfg := f.load(t, f.cfg)
	row := cfg.Images["video"]
	want := []contract.HostMount{
		{Source: contract.AbsPath(models), Target: "/opt/video-models", Env: new("ENGINE_MODELS_DIR")},
		{Source: contract.AbsPath(sibling), Target: siblingTarget},
	}
	if !slices.EqualFunc(row.Mounts, want, sameMount) {
		t.Errorf("images.video.mounts %+v, want %+v", row.Mounts, want)
	}
	if row.ShmMiB == nil || *row.ShmMiB != 64 || row.Scratch == nil || *row.Scratch != contract.ScratchPlaceDisk {
		t.Errorf("images.video shm_mib %v, scratch %v; want 64 and disk", row.ShmMiB, row.Scratch)
	}
	if goRow := cfg.Images["go"]; len(goRow.Mounts) != 0 || goRow.ShmMiB != nil || goRow.Scratch != nil {
		t.Errorf("images.go %+v, want no mount, shm or scratch where none is written", goRow)
	}
	f.write(t, f.cfg)
	stdout, stderr, code := f.run(t, "config", "validate")
	if code != 0 || stdout != "ok\n" || stderr != "" {
		t.Fatalf("validate: exit %d, stdout %q, stderr %q; want exit 0 and ok", code, stdout, stderr)
	}
}

func sameMount(a, b contract.HostMount) bool {
	return a.Source == b.Source && a.Target == b.Target && (a.Env == nil) == (b.Env == nil) &&
		(a.Env == nil || *a.Env == *b.Env)
}

// A mount row that could give a container a writable, misplaced or absent host directory, or a variable two
// values, is refused at load: validate exits 1 with nothing on stdout and nothing in the state dir, naming the
// row's mounts (or the key at fault) and the offending value.
func TestValidateRefusesAMalformedImageMount(t *testing.T) {
	for _, c := range []struct {
		name string
		// edit changes the video row; models and sibling are its two host directories, root the fixture's.
		edit     func(row document, models, sibling, root string)
		mentions func(models, sibling, root string) []string
	}{
		{"a relative source", func(row document, _, _, _ string) { mount(row, 0)["source"] = "share/video-models" },
			names("mounts", "share/video-models")},
		{"an unclean source", func(row document, models, _, _ string) { mount(row, 0)["source"] = models + "/../video-models" },
			func(models, _, _ string) []string { return []string{"mounts", models + "/../video-models"} }},
		{"a missing source", func(row document, _, _, root string) {
			mount(row, 0)["source"] = filepath.Join(root, "share", "absent")
		},
			func(_, _, root string) []string { return []string{"mounts", filepath.Join(root, "share", "absent")} }},
		{"a source that is a file", func(row document, _, _, root string) { mount(row, 0)["source"] = filepath.Join(root, "secrets.env") },
			func(_, _, root string) []string { return []string{"mounts", filepath.Join(root, "secrets.env")} }},
		{"a source holding a colon", func(row document, models, _, _ string) { mount(row, 0)["source"] = models + ":rw" },
			func(models, _, _ string) []string { return []string{"mounts", models + ":rw"} }},
		{"a relative target", func(row document, _, _, _ string) { mount(row, 0)["target"] = "opt/video-models" },
			names("mounts", "opt/video-models")},
		{"an unclean target", func(row document, _, _, _ string) { mount(row, 0)["target"] = "/opt/video-models/" },
			names("mounts", "/opt/video-models/")},
		{"the root as target", func(row document, _, _, _ string) { mount(row, 0)["target"] = "/" }, names("mounts", "target")},
		{"a target inside /scratch", func(row document, _, _, _ string) { mount(row, 0)["target"] = "/scratch/models" },
			names("mounts", "/scratch/models")},
		{"a target inside /tmp", func(row document, _, _, _ string) { mount(row, 0)["target"] = "/tmp/models" },
			names("mounts", "/tmp/models")},
		{"a target over Faro's token mount", func(row document, _, _, _ string) { mount(row, 0)["target"] = "/faro" },
			names("mounts", "/faro")},
		{"a target at /dev/shm", func(row document, _, _, _ string) { mount(row, 0)["target"] = "/dev/shm" },
			names("mounts", "/dev/shm")},
		{"a target inside the state dir", func(row document, _, _, root string) { mount(row, 0)["target"] = filepath.Join(root, "state", "m") },
			func(_, _, root string) []string { return []string{"mounts", filepath.Join(root, "state", "m")} }},
		{"a target given twice", func(row document, _, _, _ string) { mount(row, 0)["target"] = siblingTarget },
			names("mounts", siblingTarget)},
		{"a writable mount", func(row document, _, _, _ string) { mount(row, 0)["read_only"] = false }, names("mounts")},
		{"an env that is no variable name", func(row document, _, _, _ string) { mount(row, 0)["env"] = "1MODELS" },
			names("mounts", "1MODELS")},
		{"an env given twice", func(row document, _, _, _ string) { mount(row, 1)["env"] = "ENGINE_MODELS_DIR" },
			names("mounts", "ENGINE_MODELS_DIR")},
		{"an env the lease sets", func(row document, _, _, _ string) { mount(row, 0)["env"] = "OMP_NUM_THREADS" },
			names("mounts", "OMP_NUM_THREADS")},
		{"an env that is a cache's env", func(row document, _, _, _ string) {
			row["caches"] = []any{document{"env": "UV_CACHE_DIR", "dir": "uv"}}
			mount(row, 0)["env"] = "UV_CACHE_DIR"
		}, names("UV_CACHE_DIR")},
		{"an env that is a thread_env name", func(row document, _, _, _ string) {
			row["thread_env"] = []any{document{"name": "UV_CONCURRENT_BUILDS", "value": "{threads}"}}
			mount(row, 0)["env"] = "UV_CONCURRENT_BUILDS"
		}, names("mounts", "UV_CONCURRENT_BUILDS")},
		{"a zero /dev/shm", func(row document, _, _, _ string) { row["shm_mib"] = int64(0) }, names("shm_mib")},
		{"an unknown scratch place", func(row document, _, _, _ string) { row["scratch"] = "ram" }, names("scratch")},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			models, sibling := f.hostDirs(t)
			row := videoRow(models, sibling)
			c.edit(row, models, sibling, f.root)
			table(f.cfg, "images")["video"] = row
			f.write(t, f.cfg)
			stdout, stderr, code := f.run(t, "config", "validate")
			mentions := c.mentions(models, sibling, f.root)
			if code != 1 || stdout != "" || !containsAll(stderr, mentions) {
				t.Errorf("validate: exit %d, stdout %q, stderr %q; want exit 1 naming %q", code, stdout, stderr, mentions)
			}
			entries := f.stateEntries(t)
			if len(entries) != 0 {
				t.Errorf("validate wrote %q into the state dir", entries)
			}
		})
	}
}

// A mount source that goes missing between two loads is refused by the second: the check is made on the host at
// load, not once at render.
func TestValidateRefusesAMountSourceRemovedSinceTheLastLoad(t *testing.T) {
	f := newFixture(t)
	models, sibling := f.hostDirs(t)
	table(f.cfg, "images")["video"] = videoRow(models, sibling)
	f.load(t, f.cfg)
	must(t, os.Remove(models))
	stdout, stderr, code := f.run(t, "config", "validate")
	if code != 1 || stdout != "" || !containsAll(stderr, []string{"mounts", models}) {
		t.Errorf("validate: exit %d, stdout %q, stderr %q; want exit 1 naming mounts and %s", code, stdout, stderr, models)
	}
}

// mount is the video row's i-th mount table.
func mount(row document, i int) document {
	return row["mounts"].([]any)[i].(document)
}

// names is a mentions func that ignores the fixture's paths.
func names(words ...string) func(string, string, string) []string {
	return func(string, string, string) []string { return words }
}

func containsAll(text string, words []string) bool {
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}
