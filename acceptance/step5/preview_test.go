package step5_test

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
)

// surveyTypesDir is a work_types_dir holding research and a copy named survey whose agent stage needs a role, a
// capacity row and an image row config lacks, with the given status and gaps.
func surveyTypesDir(t *testing.T, status string, gaps []string) string {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(shipped.WorkType(t, "research"), &d); err != nil {
		t.Fatal(err)
	}
	d["name"], d["status"], d["gaps"] = "survey", status, gaps
	d["intake"].(map[string]any)["aliases"] = []any{}
	execute := d["stages"].([]any)[0].(map[string]any)
	execute["capacity"] = "agent-build"
	a := execute["agent"].(map[string]any)
	a["role"], a["image"] = "dev", "agent-go"
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	shipped.WriteWorkTypes(t, dir, shipped.WithSchemas(t, map[string][]byte{
		"survey.json": raw, "research.json": shipped.WorkType(t, "research"),
	}))
	return dir
}

// harvestSettings are the config an active rw stage needs besides its role (E4): the scanner and Faro's identity.
const harvestSettings = "\n[git]\ncredential_helper = \"/usr/bin/false\"\nauthor = {name = \"Faro Harvest\", email = \"faro@example.invalid\"}\n" +
	"\n[harvest]\ngitleaks = \"/usr/local/bin/gitleaks\"\n"

// rwSurveyDir is a work_types_dir holding research and survey, an active copy whose one stage writes an rw-main
// checkout as role dev.
func rwSurveyDir(t *testing.T) string {
	t.Helper()
	// An rw-main stage's rules declare its tree policies (declared-stage-outcomes).
	return rwSurveyDirWith(t, map[string]any{"done": map[string]any{"tree_policy": "changed"},
		"blocked": map[string]any{"tree_policy": "any"}})
}

// rwSurveyDirWith is rwSurveyDir with survey's stage declaring outcomes as its rules.
func rwSurveyDirWith(t *testing.T, outcomes map[string]any) string {
	t.Helper()
	var d map[string]any
	if err := json.Unmarshal(shipped.WorkType(t, "research"), &d); err != nil {
		t.Fatal(err)
	}
	d["name"] = "survey"
	d["intake"].(map[string]any)["repos"], d["intake"].(map[string]any)["aliases"] = []any{"one"}, []any{}
	a := d["stages"].([]any)[0].(map[string]any)["agent"].(map[string]any)
	a["role"], a["image"], a["permissions"] = "dev", "repo-toolchain", []any{"rw"}
	a["workspace"] = map[string]any{"zero": nil, "one": "rw-main", "many": nil}
	a["outcomes"] = outcomes
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	shipped.WriteWorkTypes(t, dir, shipped.WithSchemas(t, map[string][]byte{
		"survey.json": raw, "research.json": shipped.WorkType(t, "research"),
	}))
	return dir
}

// An active rw stage records its tree through the configured gitleaks under Faro's own identity: config without
// either refuses it naming the stage, and with both it loads, the limits it leaves out defaulting.
func TestConfigRefusesAnRwStageWithoutHarvestSettings(t *testing.T) {
	base := configTOML(t, t.TempDir(), rwSurveyDir(t)) + "\n[roles.dev]\npermission_ceiling = [\"ro\", \"rw\"]\nwork_types = [\"survey\"]\n"
	git := func(author string) string {
		return "\n[git]\ncredential_helper = \"/usr/bin/false\"\nauthor = " + author + "\n"
	}
	const faro = `{name = "Faro Harvest", email = "faro@example.invalid"}`
	for _, tc := range []struct{ name, extra, missing string }{
		{"no harvest table", git(faro), "execute"},
		{"no harvest table", git(faro), "harvest"},
		{"no author", "\n[harvest]\ngitleaks = \"/usr/local/bin/gitleaks\"\n", "execute"},
		{"no author", "\n[harvest]\ngitleaks = \"/usr/local/bin/gitleaks\"\n", "author"},
		{"a scanner found on PATH", git(faro) + "\n[harvest]\ngitleaks = \"gitleaks\"\n", "gitleaks"},
		{"an author name holding a delimiter", git(`{name = "Faro <Harvest>", email = "faro@example.invalid"}`) +
			"\n[harvest]\ngitleaks = \"/usr/local/bin/gitleaks\"\n", "author"},
		{"an author email holding a line break", git(`{name = "Faro Harvest", email = "faro@example.invalid\nX: y"}`) +
			"\n[harvest]\ngitleaks = \"/usr/local/bin/gitleaks\"\n", "author"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := loadWithTypes(t, base+tc.extra)
			if err == nil || !strings.Contains(err.Error(), tc.missing) {
				t.Fatalf("load = %v, want a refusal naming %s", err, tc.missing)
			}
		})
	}
	for name, settings := range map[string]string{
		"left out": harvestSettings,
		"set to 0": harvestSettings + "max_changed_files = 0\nmax_changed_bytes = 0\nmax_file_bytes = 0\nmin_free_mib = 0\n",
	} {
		t.Run("limits "+name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "config.toml")
			writeFile(t, path, base+settings)
			cfg, _, err := config.LoadWithTypes(path)
			check(t, err)
			if h := cfg.Harvest; h == nil || h.MaxChangedFiles != 400 || h.MaxChangedBytes != 8388608 || h.MaxFileBytes != 2097152 || h.MinFreeMiB != 2048 {
				t.Fatalf("harvest settings %+v, want the defaults 400, 8388608, 2097152 and 2048", h)
			}
		})
	}
}

// The reserved image key repo-toolchain names no config row: an active rw stage on rw-main resolves it through the
// repo contract at run time, so config loads without an [images.repo-toolchain] row; its role still needs rw.
func TestConfigLoadsAnRwStageWithoutAToolchainRow(t *testing.T) {
	dir := rwSurveyDir(t)
	base := configTOML(t, t.TempDir(), dir) + harvestSettings
	bridge := func(ceiling string) string {
		return "\n[roles.dev]\npermission_ceiling = " + ceiling + "\nwork_types = [\"survey\"]\n"
	}
	types, err := loadWithTypes(t, base+bridge(`["ro", "rw"]`))
	check(t, err)
	equal(t, len(types), 2)
	if _, err := loadWithTypes(t, base+bridge(`["ro"]`)); err == nil || !strings.Contains(err.Error(), "rw") {
		t.Fatalf("load with a dev ceiling lacking rw = %v, want a refusal naming rw", err)
	}
}

func loadWithTypes(t *testing.T, contents string) ([]config.WorkType, error) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.toml")
	writeFile(t, path, contents)
	_, types, err := config.LoadWithTypes(path)
	return types, err
}

// Config checks a declaration's bindings (role bridge, capacity and image rows) only when it is active:
// dev.repo-lite made a preview loads although config holds none of its rows, and a type needing rows config lacks
// loads as a preview but fails as active, naming what is missing.
func TestConfigLoadsAPreviewWithoutItsBindings(t *testing.T) {
	skills := t.TempDir()
	types, err := loadWithTypes(t, toml(t, skills))
	check(t, err)
	i := slices.IndexFunc(types, func(w config.WorkType) bool { return w.Ref.Name == "dev.repo-lite" })
	if i < 0 {
		t.Fatalf("config loaded %d work types without the dev.repo-lite preview", len(types))
	}
	equal(t, types[i].Decl.Status, contract.WorkTypeStatusPreview)
	equal(t, len(types[i].Decl.Gaps), 1)

	types, err = loadWithTypes(t, configTOML(t, skills, surveyTypesDir(t, "preview", []string{"dev-role"})))
	check(t, err)
	equal(t, len(types), 2)
	_, err = loadWithTypes(t, configTOML(t, skills, surveyTypesDir(t, "active", []string{})))
	if err == nil || !strings.Contains(err.Error(), "survey") {
		t.Fatalf("load with an active survey lacking its rows = %v, want a refusal naming survey", err)
	}
}

// Config may stage the bindings a preview needs before it turns active: a preview's name and stages are as known
// to config as an active type's, so a role bridge listing it and routing rows naming it or its stages load. A row
// naming a stage the preview lacks, or a bridge naming no declared type, still fails.
func TestConfigAcceptsBindingsStagedForAPreview(t *testing.T) {
	base := toml(t, t.TempDir())
	bridge := func(workType string) string {
		return fmt.Sprintf("\n[roles.dev]\npermission_ceiling = [\"ro\", \"rw\"]\nwork_types = [%q]\n", workType)
	}
	for _, v := range []struct {
		name, src string
		refusal   string // empty: the config loads; otherwise a word the load error names
	}{
		{"role bridge listing the preview", base + bridge("dev.repo-lite"), ""},
		{"routing row naming the preview", base + routeRow("dev.repo-lite", "*", "*"), ""},
		{"routing row naming a preview stage", base + routeRow("dev.repo-lite", "implement", "M"), ""},
		{"wildcard row naming a stage only a preview has", base + routeRow("*", "implement", "*"), ""},
		{"bridge and rows staged together", base + bridge("dev.repo-lite") +
			routeRow("dev.repo-lite", "implement", "*") + routeRow("dev.repo-lite", "check", "*"), ""},
		{"routing row naming a stage the preview lacks", base + routeRow("dev.repo-lite", "execute", "*"), "execute"},
		{"role bridge naming no declared type", base + bridge("dev.repo-full"), "dev.repo-full"},
	} {
		t.Run(v.name, func(t *testing.T) {
			_, err := load(t, v.src)
			if v.refusal == "" {
				check(t, err)
			} else if err == nil || !strings.Contains(err.Error(), v.refusal) {
				t.Fatalf("load error = %v, want a refusal naming %q", err, v.refusal)
			}
		})
	}
}
