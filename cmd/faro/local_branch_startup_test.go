package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
)

// shippedWorkTypes are the declarations under config/work-types as startup's stage check reads them.
func shippedWorkTypes(t *testing.T) []config.WorkType {
	t.Helper()
	names, err := filepath.Glob(filepath.Join("..", "..", "config", "work-types", "*.json"))
	if err != nil || len(names) == 0 {
		t.Fatalf("no shipped declarations: %v", err)
	}
	types := make([]config.WorkType, 0, len(names))
	for _, name := range names {
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		var decl contract.WorkType
		if err := json.Unmarshal(raw, &decl); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		types = append(types, config.WorkType{Ref: contract.WorkTypeRef{Name: decl.Name, Version: decl.Version}, JSON: raw, Decl: decl})
	}
	return types
}

// checkout is a fresh git checkout standing in for the owner's own clone of a repo.
func checkout(t *testing.T) *contract.AbsPath {
	t.Helper()
	dir := t.TempDir()
	cmd := exec.CommandContext(t.Context(), "git", "-c", "core.hooksPath="+os.DevNull, "init", "-q", dir)
	cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL="+os.DevNull, "GIT_CONFIG_NOSYSTEM=1")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git init: %v\n%s", err, out)
	}
	p := contract.AbsPath(dir)
	return &p
}

// The shipped dev.repo-lite delivers into the owner's own clone of whichever configured repo a task names, so serve
// admits it only when every configured repo has a git checkout as its live path, and otherwise refuses before it
// opens its database, naming the work type, its deliver stage and the repo. INV-3
func TestServeAdmitsTheShippedDevRepoLiteOnlyWithALocalClone(t *testing.T) {
	built, err := buildDeliverers()
	if err != nil {
		t.Fatal(err)
	}
	types := shippedWorkTypes(t)
	missing := contract.AbsPath(filepath.Join(t.TempDir(), "missing"))
	plain := contract.AbsPath(t.TempDir())
	configWith := func(doccheck *contract.AbsPath) contract.Config {
		return contract.Config{Repos: []contract.ConfigReposElem{
			{ID: "second-brain", MainBranch: "main", LivePath: checkout(t)},
			{ID: "doccheck", MainBranch: "main", LivePath: doccheck},
		}}
	}
	if err := checkStageNeeds(configWith(checkout(t)), types, built); err != nil {
		t.Fatalf("checkStageNeeds refused the shipped declarations with a local clone per repo: %v", err)
	}
	if err := checkStageNeeds(configWith(nil), types, built); err != nil {
		t.Fatalf("checkStageNeeds refused a repo with no live path, which is no dev target: %v", err)
	}
	for name, live := range map[string]*contract.AbsPath{"a missing path": &missing, "a plain directory": &plain} {
		t.Run(name, func(t *testing.T) {
			err := checkStageNeeds(configWith(live), types, built)
			for _, word := range []string{"dev.repo-lite", "deliver", "doccheck"} {
				if err == nil || !strings.Contains(err.Error(), word) {
					t.Fatalf("checkStageNeeds = %v, want a refusal naming dev.repo-lite, deliver and doccheck", err)
				}
			}
		})
	}
}
