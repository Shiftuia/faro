package boundary_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// workTypeTerms are the names every shipped declaration brings: its own name and aliases, its delivery targets
// and the repos it leases by id, each as the words the vocabulary scan compares.
func workTypeTerms(t *testing.T) []string {
	t.Helper()
	dir := filepath.Join(repoRoot, "config", "work-types")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, entry := range entries {
		if !entry.Type().IsRegular() || filepath.Ext(entry.Name()) != ".json" {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name()))
		if err != nil {
			t.Fatal(err)
		}
		var d struct {
			Name   string `json:"name"`
			Intake struct {
				Aliases []struct {
					Name string `json:"name"`
				} `json:"aliases"`
			} `json:"intake"`
			Stages []struct {
				RepoLease *struct {
					RepoID *string `json:"repo_id"`
				} `json:"repo_lease"`
				Deliver *struct {
					Target string `json:"target"`
				} `json:"deliver"`
			} `json:"stages"`
		}
		if err := json.Unmarshal(raw, &d); err != nil {
			t.Fatalf("%s: %v", entry.Name(), err)
		}
		names = append(names, d.Name)
		for _, a := range d.Intake.Aliases {
			names = append(names, a.Name)
		}
		for _, s := range d.Stages {
			if s.Deliver != nil {
				names = append(names, s.Deliver.Target)
			}
			if s.RepoLease != nil && s.RepoLease.RepoID != nil {
				names = append(names, *s.RepoLease.RepoID)
			}
		}
	}
	var terms []string
	for _, name := range names {
		if term := strings.Join(words(name), " "); !slices.Contains(terms, term) {
			terms = append(terms, term)
		}
	}
	return terms
}

// conformanceKits are worker subpackages that drive an adapter through a shipped work type's data on purpose.
var conformanceKits = []string{filepath.Join("worker", "delivertest"), filepath.Join("worker", "runnertest")}

// A work type is data: the generic packages' production Go never names a shipped work type, alias,
// delivery target or leased repo, so a new type or a renamed one needs no Go change there.
func TestWorkTypeVocabulary(t *testing.T) {
	terms := workTypeTerms(t)
	for _, want := range []string{"research", "vault", "second brain", "dev repo lite", "local branch"} {
		if !slices.Contains(terms, want) {
			t.Fatalf("terms %q lack %q: the shipped declarations were not read", terms, want)
		}
	}
	for _, dir := range []string{"core", "engine", "store", "api", "dispatch", "notify", "ui", "cli", "resultschema", "worker"} {
		t.Run(dir, func(t *testing.T) {
			findings, err := scanVocabulary(repoRoot, vocabularyScope{dir, ".go", terms, nil})
			if err != nil {
				t.Fatal(err)
			}
			for _, finding := range findings {
				if !slices.ContainsFunc(conformanceKits, func(kit string) bool {
					return strings.HasPrefix(finding, filepath.Join(repoRoot, kit)+string(filepath.Separator))
				}) {
					t.Error(finding)
				}
			}
		})
	}
}
