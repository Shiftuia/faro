package deploy_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// videoCaches is the video row's package caches as the deployer renders them: uv's and npm's, each its own
// directory under <cache_root>/video.
func videoCaches() []any {
	return []any{
		document{"env": "UV_CACHE_DIR", "dir": "uv"},
		document{"env": "npm_config_cache", "dir": "npm"},
	}
}

// An [images.<key>] row's caches are config data: the video row's two caches validate and load as written, in
// order, beside its mounts and disk scratch, and a row writing none keeps none.
func TestImageCachesLoadAsWritten(t *testing.T) {
	f := newFixture(t)
	models, sibling := f.hostDirs(t)
	row := videoRow(models, sibling)
	row["caches"] = videoCaches()
	table(f.cfg, "images")["video"] = row
	cfg := f.load(t, f.cfg)
	want := []contract.ToolchainCache{{Env: "UV_CACHE_DIR", Dir: "uv"}, {Env: "npm_config_cache", Dir: "npm"}}
	if got := cfg.Images["video"].Caches; !slices.Equal(got, want) {
		t.Errorf("images.video.caches %+v, want %+v", got, want)
	}
	if got := cfg.Images["go"].Caches; len(got) != 0 {
		t.Errorf("images.go.caches %+v, want none where none is written", got)
	}
	f.write(t, f.cfg)
	stdout, stderr, code := f.run(t, "config", "validate")
	if code != 0 || stdout != "ok\n" || stderr != "" {
		t.Fatalf("validate: exit %d, stdout %q, stderr %q; want exit 0 and ok", code, stdout, stderr)
	}
}

// A cache entry that could mount a container's cache outside its row's directory, give one variable two values or
// break podman's --volume syntax is refused at load: validate exits 1 with nothing on stdout and nothing in the
// state dir, naming the value at fault (and caches where the value alone is ambiguous).
func TestValidateRefusesAMalformedImageCache(t *testing.T) {
	for _, c := range []struct {
		name     string
		caches   []any
		extra    func(row document)
		mentions []string
	}{
		{"an env that is no variable name", []any{document{"env": "1UV_CACHE_DIR", "dir": "uv"}}, nil,
			[]string{"caches", "1UV_CACHE_DIR"}},
		{"an env given twice", []any{document{"env": "UV_CACHE_DIR", "dir": "uv"}, document{"env": "UV_CACHE_DIR", "dir": "uv2"}},
			nil, []string{"caches", "UV_CACHE_DIR"}},
		{"an env the lease sets", []any{document{"env": "OMP_NUM_THREADS", "dir": "omp"}}, nil,
			[]string{"caches", "OMP_NUM_THREADS"}},
		{"an env that is the row's private_env", []any{document{"env": "GOPRIVATE", "dir": "private"}},
			func(row document) { row["private_env"] = "GOPRIVATE" }, []string{"GOPRIVATE"}},
		{"a dir given twice", []any{document{"env": "UV_CACHE_DIR", "dir": "shared"}, document{"env": "npm_config_cache", "dir": "shared"}},
			nil, []string{"caches", "shared"}},
		{"a nested dir", []any{document{"env": "UV_CACHE_DIR", "dir": "uv/cache"}}, nil, []string{"caches", "uv/cache"}},
		{"the parent as dir", []any{document{"env": "UV_CACHE_DIR", "dir": ".."}}, nil, []string{"caches", ".."}},
		{"the row's own directory as dir", []any{document{"env": "UV_CACHE_DIR", "dir": "."}}, nil, []string{"caches"}},
		{"a dir holding a colon", []any{document{"env": "UV_CACHE_DIR", "dir": "uv:ro"}}, nil, []string{"caches", "uv:ro"}},
		{"a dir holding a comma", []any{document{"env": "UV_CACHE_DIR", "dir": "uv,npm"}}, nil, []string{"caches", "uv,npm"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			row := table(table(f.cfg, "images"), "go")
			row["caches"] = c.caches
			if c.extra != nil {
				c.extra(row)
			}
			f.write(t, f.cfg)
			stdout, stderr, code := f.run(t, "config", "validate")
			if code != 1 || stdout != "" || !containsAll(stderr, c.mentions) {
				t.Errorf("validate: exit %d, stdout %q, stderr %q; want exit 1 naming %q", code, stdout, stderr, c.mentions)
			}
			if entries := f.stateEntries(t); len(entries) != 0 {
				t.Errorf("validate wrote %q into the state dir", entries)
			}
		})
	}
}

// The retired single cache_env is no shim: a row still writing it fails validate and serve with one message
// naming cache_env and its replacement caches, alone or beside caches, so an old rendering stops the release
// before the restart instead of silently losing its cache.
func TestValidateRefusesTheRetiredCacheEnv(t *testing.T) {
	for _, c := range []struct {
		name   string
		caches []any
	}{{"alone", nil}, {"beside caches", goCaches()}} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			row := table(table(f.cfg, "images"), "go")
			row["cache_env"] = "GOMODCACHE"
			if c.caches != nil {
				row["caches"] = c.caches
			}
			f.write(t, f.cfg)
			stdout, stderr, code := f.run(t, "config", "validate")
			message, ended := strings.CutSuffix(stderr, "\n")
			if code != 1 || stdout != "" || !ended || !containsAll(message, []string{"cache_env", "caches"}) {
				t.Fatalf("validate: exit %d, stdout %q, stderr %q; want exit 1 naming cache_env and caches", code, stdout, stderr)
			}
			if entries := f.stateEntries(t); len(entries) != 0 {
				t.Errorf("validate wrote %q into the state dir", entries)
			}
			_, served, code := f.run(t, "serve")
			if code != 1 || !strings.Contains(served, "cache_env") {
				t.Errorf("serve exit %d logged\n%s\nwant exit 1 naming cache_env", code, served)
			}
		})
	}
}
