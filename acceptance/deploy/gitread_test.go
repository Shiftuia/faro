package deploy_test

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
)

// sentinelToken stands for the owner's read-only token: no output, message or loaded config may ever hold it.
const sentinelToken = "github_pat_SENTINEL_deploy_7f3c9a"

// withGitRead sets [dev] git_read_token_file to path in f's config.
func withGitRead(f *fixture, path string) {
	table(f.cfg, "dev")["git_read_token_file"] = path
}

// A configured read token file that faro could not hand to a container fails load before serve opens anything: a
// missing path, a directory, a file another user may read and an empty file each fail `faro config validate` with
// the key named and serve with that same message, and config.Load with config.ErrGitReadTokenFile. No refusal
// holds the file's content.
func TestValidateRefusesAnUnusableGitReadTokenFile(t *testing.T) {
	for _, c := range []struct {
		name  string
		place func(t *testing.T, path string)
	}{
		{"missing", func(*testing.T, string) {}},
		{"a directory", func(t *testing.T, path string) { must(t, os.Mkdir(path, 0o700)) }},
		{"readable by the group", func(t *testing.T, path string) {
			put(t, path, sentinelToken+"\n")
			must(t, os.Chmod(path, 0o640))
		}},
		{"empty", func(t *testing.T, path string) { put(t, path, "") }},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			path := filepath.Join(f.root, "github-read.token")
			c.place(t, path)
			withGitRead(f, path)
			f.write(t, f.cfg)

			_, err := config.Load(f.path)
			if !errors.Is(err, config.ErrGitReadTokenFile) {
				t.Fatalf("config.Load: %v, want an error matching config.ErrGitReadTokenFile", err)
			}
			if strings.Contains(err.Error(), sentinelToken) {
				t.Errorf("the load error holds the token: %v", err)
			}
			stdout, stderr, code := f.run(t, "config", "validate")
			message, ended := strings.CutSuffix(stderr, "\n")
			if code != 1 || stdout != "" || !ended || !strings.Contains(message, "dev.git_read_token_file") {
				t.Fatalf("validate: exit %d, stdout %q, stderr %q; want exit 1 and one refusal naming dev.git_read_token_file",
					code, stdout, stderr)
			}
			if got := f.stateEntries(t); len(got) != 0 {
				t.Errorf("validate left %q in the state dir", got)
			}
			_, served, code := f.run(t, "serve")
			if code != 1 || !strings.Contains(served, "error="+strconv.Quote(message)) {
				t.Errorf("serve exit %d logged\n%s\nwant exit 1 with error=%s", code, served, strconv.Quote(message))
			}
			for _, out := range []string{message, served} {
				if strings.Contains(out, sentinelToken) {
					t.Errorf("a refusal holds the token: %q", out)
				}
			}
		})
	}
}

// A private, non-empty token file loads: validate prints ok, the loaded config names the file and its defaults
// (the github.com scope, no private prefix), and neither the output nor the config as config.applied records it
// holds the token.
func TestValidateAcceptsAPrivateGitReadTokenFile(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.root, "github-read.token")
	put(t, path, sentinelToken+"\n")
	withGitRead(f, path)
	cfg := f.load(t, f.cfg)
	if cfg.Dev.GitReadTokenFile == nil || string(*cfg.Dev.GitReadTokenFile) != path {
		t.Fatalf("dev.git_read_token_file %v, want %s", cfg.Dev.GitReadTokenFile, path)
	}
	if cfg.Dev.GitReadURL != "https://github.com" || len(cfg.Dev.PrivateModulePrefixes) != 0 {
		t.Errorf("dev %+v, want git_read_url https://github.com and no private prefix by default", cfg.Dev)
	}
	recorded, err := json.Marshal(cfg)
	must(t, err)
	if strings.Contains(string(recorded), sentinelToken) {
		t.Error("the loaded config holds the token")
	}
	stdout, stderr, code := f.run(t, "config", "validate")
	if code != 0 || stdout != "ok\n" || stderr != "" {
		t.Fatalf("validate: exit %d, stdout %q, stderr %q; want exit 0 and ok", code, stdout, stderr)
	}
}

// The other new host facts are checked at load too, each refusal naming its key: a credential scope that is not
// plain https (http, a user in the URL), a private module prefix holding a comma, which GOPRIVATE would split, an
// image row's cache or private variable that is no environment variable name, a cache-declaring row whose key is
// no single path component (its cache would lie beside, above or inside another), and a cache root or token file
// path that is relative or unclean, even one resolving from the working directory to a usable file. A scope
// carrying a password is refused by validate and serve without echoing it.
func TestValidateRefusesMalformedDevContainerFacts(t *testing.T) {
	cacheRow := func(key string) func(t *testing.T, f *fixture) {
		return func(_ *testing.T, f *fixture) {
			table(f.cfg, "images")[key] = document{"ref": goImage, "caches": goCaches()}
		}
	}
	password := "https://x-access-token:" + sentinelToken + "@github.com"
	for _, c := range []struct {
		name   string
		names  []string
		secret string
		breaks func(t *testing.T, f *fixture)
	}{
		{"http scope", []string{"dev.git_read_url"}, "", func(_ *testing.T, f *fixture) {
			table(f.cfg, "dev")["git_read_url"] = "http://github.com"
		}},
		{"a user in the scope", []string{"dev.git_read_url"}, "", func(_ *testing.T, f *fixture) {
			table(f.cfg, "dev")["git_read_url"] = "https://owner@github.com"
		}},
		{"a password in the scope", []string{"dev.git_read_url"}, sentinelToken, func(_ *testing.T, f *fixture) {
			table(f.cfg, "dev")["git_read_url"] = password
		}},
		{"a comma in a prefix", []string{"dev.private_module_prefixes"}, "", func(_ *testing.T, f *fixture) {
			table(f.cfg, "dev")["private_module_prefixes"] = []any{"github.com/a,github.com/b"}
		}},
		{"a cache variable starting with a digit", []string{"caches", "1GOMODCACHE"}, "", func(_ *testing.T, f *fixture) {
			table(table(f.cfg, "images"), "go")["caches"] = []any{document{"env": "1GOMODCACHE", "dir": "gomod"}}
		}},
		{"a private variable holding a dash", []string{"private_env"}, "", func(_ *testing.T, f *fixture) {
			table(table(f.cfg, "images"), "go")["private_env"] = "GO-PRIVATE"
		}},
		{"a cache row keyed by a nested path", []string{"images", "go/1.27", "caches"}, "", cacheRow("go/1.27")},
		{"a cache row keyed by the parent", []string{"images", "caches"}, "", cacheRow("..")},
		{"a cache row keyed by the root itself", []string{"images", "caches"}, "", cacheRow(".")},
		{"a relative cache root", []string{"server.cache_root"}, "", func(_ *testing.T, f *fixture) {
			table(f.cfg, "server")["cache_root"] = "cache"
		}},
		{"an unclean cache root", []string{"server.cache_root"}, "", func(_ *testing.T, f *fixture) {
			table(f.cfg, "server")["cache_root"] = f.root + "/state/../cache"
		}},
		{"a relative token file", []string{"dev.git_read_token_file"}, "", func(t *testing.T, f *fixture) {
			// validate and serve run in the fixture root, where a private token file of that name exists.
			put(t, filepath.Join(f.root, "github-read.token"), sentinelToken+"\n")
			withGitRead(f, "github-read.token")
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			c.breaks(t, f)
			f.write(t, f.cfg)
			stdout, stderr, code := f.run(t, "config", "validate")
			named := true
			for _, name := range c.names {
				named = named && strings.Contains(stderr, name)
			}
			if code != 1 || stdout != "" || !named {
				t.Errorf("validate: exit %d, stdout %q, stderr %q; want exit 1 naming %q", code, stdout, stderr, c.names)
			}
			if c.secret == "" {
				return
			}
			_, served, code := f.run(t, "serve")
			if code != 1 {
				t.Errorf("serve exit %d, want 1:\n%s", code, served)
			}
			for _, out := range []string{stderr, served} {
				if strings.Contains(out, c.secret) {
					t.Errorf("a refusal echoes the secret: %q", out)
				}
			}
		})
	}
}

// A row with no caches keeps today's key rule: a nested key such as go/1.27 names no directory and still loads.
func TestAnImageRowWithoutACacheKeepsItsKey(t *testing.T) {
	f := newFixture(t)
	table(f.cfg, "images")["go/1.27"] = document{"ref": goImage}
	if cfg := f.load(t, f.cfg); cfg.Images["go/1.27"].Ref != goImage {
		t.Errorf("images %+v, want the go/1.27 row loaded", cfg.Images)
	}
}

// Serve resolves server.cache_root with the run roots, once, at start: a root reached through a link is made
// (0700) and recorded as its real path, so Prepare's mounts and GC's sweep name the same directory however the link
// changes later.
func TestResolveRootsResolvesTheCacheRoot(t *testing.T) {
	f := newFixture(t)
	target := filepath.Join(f.root, "real")
	must(t, os.Mkdir(target, 0o700))
	link := filepath.Join(f.root, "linked")
	must(t, os.Symlink(target, link))
	table(f.cfg, "server")["cache_root"] = filepath.Join(link, "cache")
	resolved, err := config.ResolveRoots(f.load(t, f.cfg))
	must(t, err)
	if want := filepath.Join(target, "cache"); string(resolved.Server.CacheRoot) != want {
		t.Errorf("resolved cache_root %q, want %q", resolved.Server.CacheRoot, want)
	}
	info, err := os.Lstat(filepath.Join(target, "cache"))
	must(t, err)
	if !info.IsDir() || info.Mode().Perm() != 0o700 {
		t.Errorf("the cache root is %v, want a 0700 directory", info.Mode())
	}
}

// Well-formed values of every new fact load and read back as written: a token file, a path scope, two private
// prefixes in order, the go row's module cache and private variable, an explicit cache root and cache bound.
func TestDevContainerFactsLoadAsWritten(t *testing.T) {
	f := newFixture(t)
	path := filepath.Join(f.root, "github-read.token")
	put(t, path, sentinelToken+"\n")
	dev := table(f.cfg, "dev")
	dev["git_read_token_file"], dev["git_read_url"] = path, "https://github.com/Shiftuia"
	dev["private_module_prefixes"] = []any{"github.com/Shiftuia", "example.com/owner"}
	row := table(table(f.cfg, "images"), "go")
	row["caches"], row["private_env"] = goCaches(), "GOPRIVATE"
	cacheRoot := filepath.Join(f.root, "cache")
	table(f.cfg, "server")["cache_root"] = cacheRoot
	table(f.cfg, "maintenance")["toolchain_cache_max_mib"] = int64(4096)
	cfg := f.load(t, f.cfg)
	if cfg.Dev.GitReadURL != "https://github.com/Shiftuia" ||
		strings.Join(cfg.Dev.PrivateModulePrefixes, " ") != "github.com/Shiftuia example.com/owner" {
		t.Errorf("dev %+v, want the scope and both prefixes as written", cfg.Dev)
	}
	got := cfg.Images["go"]
	if !slices.Equal(got.Caches, []contract.ToolchainCache{{Env: "GOMODCACHE", Dir: "gomod"}}) ||
		got.PrivateEnv == nil || *got.PrivateEnv != "GOPRIVATE" {
		t.Errorf("images.go %+v, want caches GOMODCACHE in gomod and private_env GOPRIVATE", got)
	}
	if string(cfg.Server.CacheRoot) != cacheRoot || cfg.Maintenance.ToolchainCacheMaxMiB != 4096 {
		t.Errorf("cache_root %q and toolchain_cache_max_mib %d, want %q and 4096", cfg.Server.CacheRoot,
			cfg.Maintenance.ToolchainCacheMaxMiB, cacheRoot)
	}
}
