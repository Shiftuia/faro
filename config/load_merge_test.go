package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// mergeFixture is a loadable file whose work types are the shipped research declaration alone.
func mergeFixture(t *testing.T) (file []byte, types string) {
	t.Helper()
	types = t.TempDir()
	if err := os.Mkdir(filepath.Join(types, "schemas"), 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"research.json", "schemas/result.research.v2.json"} {
		raw, err := os.ReadFile(filepath.Join("work-types", name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(types, name), raw, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	body, err := os.ReadFile("testdata/merge.toml")
	if err != nil {
		t.Fatal(err)
	}
	token := filepath.Join(t.TempDir(), "spare.token")
	if err := os.WriteFile(token, []byte("CLAUDE_CODE_OAUTH_TOKEN=fixture\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return []byte(strings.NewReplacer("WORK_TYPES_DIR", types, "SKILLS_DIR", t.TempDir(), "TOKEN_FILE", token).Replace(string(body))), types
}

// Task 20274 AC-3: the loader's own checks run on what the merge returns, so a restart-only edit the merge
// drops (here a work_types_dir that does not exist) cannot fail the load or choose the work types it returns.
func TestLoadChecksTheMergedConfigNotTheFile(t *testing.T) {
	file, types := mergeFixture(t)
	edited := strings.Replace(string(file), types, filepath.Join(t.TempDir(), "absent"), 1)
	if _, _, err := LoadDataWithTypes("c.toml", []byte(edited)); err == nil {
		t.Fatal("the unmerged edit loads")
	}
	var sawDefaults bool
	cfg, loaded, err := LoadDataWithTypesAs("c.toml", []byte(edited), func(next contract.Config) (contract.Config, error) {
		sawDefaults = next.Server.UnixSocket != ""
		next.WorkTypesDir = contract.AbsPath(types)
		return next, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !sawDefaults || string(cfg.WorkTypesDir) != types || len(loaded) != 1 || loaded[0].Ref.Name != "research" {
		t.Errorf("merged load: defaults %v, dir %q, types %d", sawDefaults, cfg.WorkTypesDir, len(loaded))
	}
}

func TestLoadReturnsTheMergeError(t *testing.T) {
	file, _ := mergeFixture(t)
	boom := errors.New("merge failed")
	_, _, err := LoadDataWithTypesAs("c.toml", file, func(contract.Config) (contract.Config, error) {
		return contract.Config{}, boom
	})
	if !errors.Is(err, boom) {
		t.Errorf("error = %v, want the merge's", err)
	}
}
