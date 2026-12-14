package roles

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/internal/fakebin"
)

const webRole = "version: \"1\"\nid: scout\nstatus: active\ninstructions: [instructions.md]\nwork_types: [research]\npermission_ceiling: [ro, web]\n"

func TestAManifestMayCeilingAtWeb(t *testing.T) {
	m, err := decodeManifest([]byte(webRole), "scout")
	if err != nil {
		t.Fatal(err)
	}
	if got := m.bridge().PermissionCeiling; len(got) != 2 || got[1] != contract.PermissionWeb {
		t.Fatalf("permission ceiling = %v, want [ro web]", got)
	}
}

// stalledFetchFixture is a clone of one commit whose git fetch stalls, and the marker file that fetch leaves.
func stalledFetchFixture(t *testing.T) (cfg contract.Config, commit, marker string) {
	t.Helper()
	repo := filepath.Join(t.TempDir(), "agent-skills")
	writeSkillFixture(t, filepath.Join(repo, "roles/scout/role.yaml"), webRole)
	writeSkillFixture(t, filepath.Join(repo, "roles/scout/instructions.md"), "Look.\n")
	skillsGit(t, repo, "init", "-q", "-b", "main", "--object-format=sha1")
	skillsGit(t, repo, "add", ".")
	skillsGit(t, repo, "commit", "-qm", "scout")
	commit = skillsGit(t, repo, "rev-parse", "HEAD")
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	bin, marker := t.TempDir(), filepath.Join(t.TempDir(), "fetched")
	shim := "#!/bin/sh\ncase \"$*\" in *fetch*) : > '" + marker + "'; exec sleep 30;; esac\nexec '" + real + "' \"$@\"\n"
	if err := fakebin.Write(filepath.Join(bin, "git"), []byte(shim), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	cfg.AgentSkills.Path, cfg.AgentSkills.Ref = contract.AbsPath(repo), "main"
	cfg.Timeouts.GitS, cfg.Timeouts.GitFetchS = 10, 1
	return cfg, commit, marker
}

func TestCheckRefResolvesTheClonesRefWithoutFetching(t *testing.T) {
	cfg, _, marker := stalledFetchFixture(t)
	if err := CheckRef(t.Context(), cfg); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("CheckRef fetched")
	}
	cfg.AgentSkills.Ref = "nope"
	if err := CheckRef(t.Context(), cfg); err == nil {
		t.Fatal("CheckRef accepted a ref the clone cannot resolve")
	}
}

func TestAFetchThatTimesOutFallsBackToTheClonesCommit(t *testing.T) {
	cfg, commit, marker := stalledFetchFixture(t)
	src := NewSource(func() contract.Config { return cfg }, time.Now)
	got, bridges, err := src.Current(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(marker); err != nil {
		t.Fatal("the fetch never ran")
	}
	if string(got) != commit || len(bridges["scout"].WorkTypes) != 1 {
		t.Fatalf("Current = %s %v, want %s with the scout role", got, bridges, commit)
	}
}
