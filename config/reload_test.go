package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

func TestReloadKeepsRestartOnlyFieldsAndNamesTheirChanges(t *testing.T) {
	started := contract.Config{Broker: contract.ConfigBrokerNone}
	started.Server.UnixSocket = "/run/a.sock"
	// A zero table is absent from the JSON tree and would be named as a whole; a started file always sets limits.
	started.Limits.AgentSlots = 1
	running := started
	running.Server.RunRoot = "/resolved/run"
	next := started
	next.Server.UnixSocket = "/run/b.sock"
	next.Repos = []contract.ConfigReposElem{{ID: "r"}}
	next.Routing.Accounts = []contract.Account{{ID: "spare"}}
	next.Limits.AgentSlots = 3

	got, changed, err := Reload(started, running, next)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"limits.agent_slots", "repos", "server.unix_socket"}; !slices.Equal(changed, want) {
		t.Errorf("restart-only changes = %v, want %v", changed, want)
	}
	if got.Server != running.Server || len(got.Repos) != 0 || got.Limits != running.Limits {
		t.Errorf("restart-only fields were not kept as running: server %+v repos %+v limits %+v", got.Server, got.Repos, got.Limits)
	}
	if len(got.Routing.Accounts) != 1 {
		t.Errorf("the reloadable routing was not applied: %+v", got.Routing.Accounts)
	}
}

func TestReloadOfAnUnchangedFileNamesNothing(t *testing.T) {
	started := contract.Config{Broker: contract.ConfigBrokerNone}
	running := started
	running.Server.RunRoot = "/resolved/run"
	if _, changed, err := Reload(started, running, started); err != nil || len(changed) != 0 {
		t.Errorf("an unchanged file reported %v, %v", changed, err)
	}
}

func TestReloadAppliesAnAgentSkillsRefButNotItsPath(t *testing.T) {
	started := contract.Config{Broker: contract.ConfigBrokerNone}
	started.AgentSkills.Path, started.AgentSkills.Ref = "/skills", "main"
	next := started
	next.AgentSkills.Path, next.AgentSkills.Ref = "/elsewhere", "v2"

	got, changed, err := Reload(started, started, next)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"agent_skills.path"}; !slices.Equal(changed, want) {
		t.Errorf("restart-only changes = %v, want %v", changed, want)
	}
	if got.AgentSkills.Path != "/skills" || got.AgentSkills.Ref != "v2" {
		t.Errorf("agent_skills = %+v, want the running path and the new ref", got.AgentSkills)
	}
}

func TestReloadNamesAnOptionalRestartOnlyTableTheFileDropped(t *testing.T) {
	started := contract.Config{Broker: contract.ConfigBrokerNone, Git: &contract.ConfigGit{}}
	next := started
	next.Git = nil

	got, changed, err := Reload(started, started, next)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"git"}; !slices.Equal(changed, want) {
		t.Errorf("restart-only changes = %v, want %v", changed, want)
	}
	if got.Git == nil {
		t.Error("the dropped table was not kept as running")
	}
}

// liveSections are the only top-level sections a reload applies (task 20274 AC-1): routing (accounts, the
// routing table and with it the review candidates) and roles (rw_allowed), with the agent-skills ref the roles
// are read at, the clients' workdir_roots, and the model catalog and MCP registry files, re-read on each reload. Every other section is restart-only.
var liveSections = []string{"agent_skills", "mcp_registry_file", "model_catalog_file", "roles", "routing", "workdir_roots"}

// exampleDoc is a fresh copy of the shipped example configuration as a JSON document, so each case edits
// its own maps.
func exampleDoc(t *testing.T) map[string]any {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "contracts", "examples", "config.example.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		Instance map[string]any `json:"instance"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.Instance
}

func asConfig(t *testing.T, doc map[string]any) contract.Config {
	t.Helper()
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	var cfg contract.Config
	if err := json.Unmarshal(raw, &cfg); err != nil {
		t.Fatal(err)
	}
	return cfg
}

type section = map[string]any

// restartOnlyEdits changes one value in every restart-only section of the example, by its JSON name.
var restartOnlyEdits = map[string]func(doc map[string]any){
	"broker":          func(d map[string]any) { d["broker"] = "fake" },
	"capacity":        func(d map[string]any) { d["capacity"].(section)["extra"] = section{"cpu_tokens": 2, "mem_mib": 256} },
	"check_executors": func(d map[string]any) { d["check_executors"] = []any{"host"} },
	"clients":         func(d map[string]any) { d["clients"] = append(d["clients"].([]any), section{"name": "another"}) },
	"config_version":  func(d map[string]any) { d["config_version"] = 2 },
	"dev":             func(d map[string]any) { d["dev"].(section)["git_read_url"] = "https://git.example.invalid" },
	"gates":           func(d map[string]any) { d["gates"].(section)["deadline_s"] = section{"decision": 3600} },
	"git":             func(d map[string]any) { d["git"] = section{} },
	"harvest":         func(d map[string]any) { d["harvest"] = section{} },
	"hostres":         func(d map[string]any) { delete(d, "hostres") },
	"images": func(d map[string]any) {
		d["images"].(section)["agent"].(section)["ref"] = "localhost/faro-agent@sha256:" + strings.Repeat("d", 64)
	},
	"limits":      func(d map[string]any) { d["limits"].(section)["agent_slots"] = 7 },
	"maintenance": func(d map[string]any) { d["maintenance"].(section)["backup_keep"] = 3 },
	"nodes": func(d map[string]any) {
		d["nodes"] = []any{section{"id": "mini", "ssh": "mini-lan", "cpu_tokens": 8, "mem_mib": 18432}}
	},
	"notify":         func(d map[string]any) { d["notify"].(section)["per_kind_min_interval_s"] = 60 },
	"observability":  func(d map[string]any) { d["observability"].(section)["disk_min_free_mib"] = 1 },
	"owner":          func(d map[string]any) { d["owner"] = section{} },
	"quota":          func(d map[string]any) { d["quota"] = section{"probe_after_h": 12} },
	"repos":          func(d map[string]any) { d["repos"] = d["repos"].([]any)[:1] },
	"retry":          func(d map[string]any) { d["retry"].(section)["resume_attempts"] = 0 },
	"server":         func(d map[string]any) { d["server"].(section)["unix_socket"] = "/run/user/1000/faro/moved.sock" },
	"timeouts":       func(d map[string]any) { d["timeouts"].(section)["git_s"] = 61 },
	"work_types_dir": func(d map[string]any) { d["work_types_dir"] = "/home/shiftuia/.config/faro/other-types" },
}

// liveEdits change every reloadable part: an added account, a changed routing candidate, an added rw_allowed role and
// the agent-skills ref.
func liveEdits(d map[string]any) {
	routing := d["routing"].(section)
	spare := map[string]any{}
	for k, v := range routing["accounts"].([]any)[0].(section) {
		spare[k] = v
	}
	spare["id"] = "spare-account"
	routing["accounts"] = append(routing["accounts"].([]any), spare)
	routing["table"].([]any)[0].(section)["candidates"].([]any)[0].(section)["model"] = "spare-model"
	roles := d["roles"].(section)
	roles["rw_allowed"] = append(roles["rw_allowed"].([]any), "reviewer")
	d["agent_skills"].(section)["ref"] = "v2"
	d["workdir_roots"] = []any{section{"client": "another", "root": "/srv/clients/another"}}
	d["model_catalog_file"] = "/srv/faro/models.toml"
	d["mcp_registry_file"] = "/srv/faro/mcp.toml"
}

func topLevelKeys() []string {
	var keys []string
	typ := reflect.TypeFor[contract.Config]()
	for i := range typ.NumField() {
		name, _, _ := strings.Cut(typ.Field(i).Tag.Get("json"), ",")
		keys = append(keys, name)
	}
	return keys
}

// Task 20274 AC-1: a reload applies only routing and roles (with the agent-skills ref); a change to any other
// section is named once, by its dotted field, and the running value stays.
func TestReloadAppliesOnlyRoutingAndRoles(t *testing.T) {
	for _, key := range topLevelKeys() {
		if _, ok := restartOnlyEdits[key]; !ok && !slices.Contains(liveSections, key) {
			t.Errorf("config section %q has no case here: it must be restart-only unless it is routing or roles", key)
		}
	}
	started := asConfig(t, exampleDoc(t))
	running := started
	running.Server.RunRoot = "/resolved/runs"
	edited := exampleDoc(t)
	liveEdits(edited)
	for _, edit := range restartOnlyEdits {
		edit(edited)
	}
	next := asConfig(t, edited)

	got, changed, err := Reload(started, running, next)
	if err != nil {
		t.Fatal(err)
	}
	want := running
	want.Routing, want.Roles, want.AgentSkills.Ref, want.WorkdirRoots = next.Routing, next.Roles, next.AgentSkills.Ref, next.WorkdirRoots
	want.ModelCatalogFile, want.McpRegistryFile = next.ModelCatalogFile, next.McpRegistryFile
	if !reflect.DeepEqual(got, want) {
		gotJSON, _ := json.Marshal(got)
		wantJSON, _ := json.Marshal(want)
		t.Errorf("reloaded config:\n got %s\nwant %s", gotJSON, wantJSON)
	}

	if !slices.IsSorted(changed) || len(slices.Compact(slices.Clone(changed))) != len(changed) {
		t.Errorf("restart-only changes are not named once each, in order: %v", changed)
	}
	named := map[string]bool{}
	for _, field := range changed {
		top, _, _ := strings.Cut(field, ".")
		named[top] = true
		if slices.Contains(liveSections, top) && field != "agent_skills.path" {
			t.Errorf("a reloadable field was reported as needing a restart: %s (all: %v)", field, changed)
		}
	}
	for key := range restartOnlyEdits {
		if !named[key] {
			t.Errorf("the change to restart-only section %q was not named: %v", key, changed)
		}
	}
}

// Task 20274 AC-1: a file that changes only restart-only sections leaves the running configuration whole.
func TestReloadOfOnlyRestartOnlyChangesAppliesNothing(t *testing.T) {
	started := asConfig(t, exampleDoc(t))
	edited := exampleDoc(t)
	for _, key := range []string{"images", "notify", "limits"} {
		restartOnlyEdits[key](edited)
	}
	got, changed, err := Reload(started, started, asConfig(t, edited))
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, started) {
		t.Errorf("restart-only edits reached the running config: images %+v notify %+v limits %+v", got.Images, got.Notify, got.Limits)
	}
	want := []string{"images.agent.ref", "limits.agent_slots", "notify.per_kind_min_interval_s"}
	if !slices.Equal(changed, want) {
		t.Errorf("restart-only changes = %v, want %v", changed, want)
	}
}
