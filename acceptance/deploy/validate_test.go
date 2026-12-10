package deploy_test

import (
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// A config serve would start on validates: `ok` on stdout and exit 0, from an explicit path or FARO_CONFIG, while
// another process holds the lock, and nothing appears under the state dir: no database, socket or run root.
func TestValidateAcceptsAConfigServeWouldStart(t *testing.T) {
	f := newFixture(t)
	lock, err := os.OpenFile(filepath.Join(f.state, "faro.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	must(t, err)
	t.Cleanup(func() { _ = lock.Close() })
	must(t, syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB))
	for _, args := range [][]string{{"config", "validate", f.path}, {"config", "validate"}} {
		stdout, stderr, code := f.run(t, args...)
		if code != 0 || stdout != "ok\n" || stderr != "" {
			t.Fatalf("faro %v: exit %d, stdout %q, stderr %q; want exit 0 and ok", args, code, stdout, stderr)
		}
	}
	if got := f.stateEntries(t); !slices.Equal(got, []string{"faro.lock"}) {
		t.Errorf("validate left %q in the state dir, want only the held lock", got)
	}
}

// Each config serve refuses before opening its database fails validation with serve's own message: exit 1, the
// message alone on stderr, nothing under the state dir; serve then refuses logging that same message. That holds
// for what serve reads before its lock, the file as TOML and the server paths, as for what it checks after.
func TestValidateRefusesWhatServeRefuses(t *testing.T) {
	for _, c := range []struct {
		name   string
		breaks func(t *testing.T, f *fixture)
		// names are the words the refusal holds; "dev.repo" names whichever shipped development type is checked first.
		names []string
	}{
		{"the file is no TOML", func(t *testing.T, f *fixture) {
			put(t, f.path, "[server\n")
		}, []string{"config.toml"}},
		{"server.lock_file is no path string", func(t *testing.T, f *fixture) {
			f.cfg["server"].(document)["lock_file"] = int64(1)
		}, []string{"server.lock_file"}},
		{"server.unix_socket is relative", func(t *testing.T, f *fixture) {
			f.cfg["server"].(document)["unix_socket"] = "faro.sock"
		}, []string{"server.unix_socket"}},
		{"a stage's capacity key has no row", func(t *testing.T, f *fixture) {
			delete(f.cfg["capacity"].(document), "check")
		}, []string{"dev.repo", "capacity", `"check"`}},
		{"a configured image is not present", func(t *testing.T, f *fixture) {
			put(t, filepath.Join(f.bin, "missing"), goImage+"\n")
		}, []string{"go", goImage}},
		{"a live path is no checkout", func(t *testing.T, f *fixture) {
			plain := filepath.Join(f.root, "plain")
			must(t, os.Mkdir(plain, 0o700))
			f.cfg["repos"].([]map[string]any)[1]["live_path"] = plain
		}, []string{"dev.repo", "deliver", "second-brain"}},
		{"a role is not at the agent-skills pin", func(t *testing.T, f *fixture) {
			f.cfg["roles"].(document)["ghost"] = document{"permission_ceiling": []any{"ro"}, "work_types": []any{"research"}}
		}, []string{"ghost"}},
		{"a role selects a bundled: skill", func(t *testing.T, f *fixture) {
			f.selectSkills(t, "agent-run", "humanizer")
		}, []string{"agent-run", "humanizer"}},
		{"a role selects a bundled: skill after a usable one", func(t *testing.T, f *fixture) {
			f.selectSkills(t, "reviewer", "codebase-inspection", "humanizer")
		}, []string{"reviewer", "humanizer"}},
		{"a role selects a skill the registry lacks", func(t *testing.T, f *fixture) {
			f.selectSkills(t, "research", "ghost-skill")
		}, []string{"research", "ghost-skill"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t)
			f.write(t, f.cfg)
			c.breaks(t, f)
			if c.name != "the file is no TOML" {
				f.write(t, f.cfg)
			}
			stdout, stderr, code := f.run(t, "config", "validate")
			message, ended := strings.CutSuffix(stderr, "\n")
			if code != 1 || stdout != "" || !ended || message == "" {
				t.Fatalf("validate: exit %d, stdout %q, stderr %q; want exit 1 and one refusal on stderr", code, stdout, stderr)
			}
			for _, word := range c.names {
				if !strings.Contains(message, word) {
					t.Errorf("refusal %q does not name %s", message, word)
				}
			}
			if got := f.stateEntries(t); len(got) != 0 {
				t.Errorf("validate left %q in the state dir", got)
			}
			_, served, code := f.run(t, "serve")
			if code != 1 || !strings.Contains(served, "error="+strconv.Quote(message)) {
				t.Errorf("serve exit %d logged\n%s\nwant exit 1 with error=%s", code, served, strconv.Quote(message))
			}
		})
	}
}
