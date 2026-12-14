// Package config loads and strictly validates Faro's TOML daemon configuration
// against faro/config.v1, semantic rules, configured work types, and routing rules.
package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/resultschema"
	"github.com/Shiftuia/faro/worktype"
)

// Load parses a TOML config file at path, validates it strictly against faro/config.v1,
// enforces non-regex semantic rules, loads all work-type declarations from work_types_dir,
// and verifies role bridges and routing table unambiguity.
func Load(path string) (contract.Config, error) {
	cfg, _, err := LoadWithTypes(path)
	return cfg, err
}

// WorkType is one declaration file as loaded: its pinned identity, its bytes, the declaration
// itself and the result schemas it names, all already validated.
type WorkType struct {
	Ref     contract.WorkTypeRef
	JSON    []byte
	Decl    contract.WorkType
	Schemas []*resultschema.Schema
}

// LoadWithTypes is Load that also returns the declarations it validated, read
// once, so what is stored is what was checked.
func LoadWithTypes(path string) (contract.Config, []WorkType, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return contract.Config{}, nil, fmt.Errorf("config: read %s: %w", path, err)
	}
	return LoadDataWithTypes(path, data)
}

// LoadDataWithTypes is LoadWithTypes over bytes the caller already read, so one
// snapshot of the file can serve every decision about it. The path only names the
// file in diagnostics.
func LoadDataWithTypes(path string, data []byte) (contract.Config, []WorkType, error) {
	return LoadDataWithTypesAs(path, data, nil)
}

// LoadDataWithTypesAs is LoadDataWithTypes where merge, when not nil, replaces the decoded file
// (its pure defaults filled) before any check that reads the configuration or the disk runs, so
// every check, the work-types directory included, sees the configuration that will be run and an
// edit merge drops can neither fail nor shape the load. A merge error is returned as it is.
func LoadDataWithTypesAs(path string, data []byte, merge func(contract.Config) (contract.Config, error)) (contract.Config, []WorkType, error) {
	if len(data) > decode.DefaultMaxMessageBytes {
		return contract.Config{}, nil, fmt.Errorf("config: %s exceeds %d bytes", path, decode.DefaultMaxMessageBytes)
	}
	var raw map[string]any
	if _, err := toml.Decode(string(data), &raw); err != nil {
		return contract.Config{}, nil, fmt.Errorf("config: parse TOML %s: %w", path, err)
	}
	if raw == nil {
		return contract.Config{}, nil, fmt.Errorf("config: %s is empty", path)
	}
	norm, err := normalizeTOMLMap(raw)
	if err != nil {
		return contract.Config{}, nil, fmt.Errorf("config: %s: %w", path, err)
	}
	if err := refuseRetiredCacheEnv(norm); err != nil {
		return contract.Config{}, nil, fmt.Errorf("config: %s: %w", path, err)
	}
	if err := refuseRoleBridgeTables(norm); err != nil {
		return contract.Config{}, nil, fmt.Errorf("config: %s: %w", path, err)
	}
	injectOmittedNulls(norm)
	jsonBytes, err := json.Marshal(norm)
	if err != nil {
		return contract.Config{}, nil, fmt.Errorf("config: encode JSON %s: %w", path, err)
	}
	v, err := decode.Decode("faro/config.v1", jsonBytes)
	if err != nil {
		if unknown := decode.UnknownKeys(err); len(unknown) > 0 {
			return contract.Config{}, nil, fmt.Errorf("config: schema %s: %w (unknown keys: %s)", path, err, strings.Join(unknown, ", "))
		}
		return contract.Config{}, nil, fmt.Errorf("config: schema %s: %w", path, err)
	}
	cfg, err := unwrapConfig(v)
	if err != nil {
		return contract.Config{}, nil, err
	}
	cfg = defaultHarvest(fillServerPathDefaults(cfg))
	if cfg.AgentSkills.Ref == "" {
		cfg.AgentSkills.Ref = defaultAgentSkillsRef
	}
	if merge != nil {
		if cfg, err = merge(cfg); err != nil {
			return contract.Config{}, nil, err
		}
	}
	if err := validateSemantics(cfg); err != nil {
		return contract.Config{}, nil, err
	}
	decls, files, err := loadWorkTypesDir(string(cfg.WorkTypesDir))
	if err != nil {
		return contract.Config{}, nil, err
	}
	if err := validateRolesAndRouting(cfg, decls); err != nil {
		return contract.Config{}, nil, err
	}
	if err := validateStageNeeds(cfg, decls); err != nil {
		return contract.Config{}, nil, err
	}
	if err := validateOutcomeRules(decls); err != nil {
		return contract.Config{}, nil, err
	}
	if err := requireHarvestSettings(cfg, decls); err != nil {
		return contract.Config{}, nil, err
	}
	types := make([]WorkType, 0, len(decls))
	for _, d := range decls {
		types = append(types, WorkType{Ref: d.Ref, JSON: files[string(d.Decl.Name)+".json"], Decl: d.Decl, Schemas: d.Schemas})
	}
	return cfg, types, nil
}

// defaultAgentSkillsRef is what an omitted agent_skills.ref reads as: the schema's default.
const defaultAgentSkillsRef = "main"

// refuseRoleBridgeTables fails a config that still holds a [roles.<id>] bridge: the schema alone would only say
// "additionalProperties", and the role would silently lose its ceiling and work types.
func refuseRoleBridgeTables(norm map[string]any) error {
	roles, _ := norm["roles"].(map[string]any)
	for _, id := range slices.Sorted(maps.Keys(roles)) {
		if _, table := roles[id].(map[string]any); table {
			return fmt.Errorf("roles.%s is retired: a role's bridge (work_types, permission_ceiling, default_model, image) is "+
				"roles/%s/role.yaml in agent-skills; only roles.rw_allowed stays in faro.toml", id, id)
		}
	}
	return nil
}

// refuseRetiredCacheEnv fails a config whose [images.<key>] row still writes the single cache_env
// that caches replaced, naming both: the schema alone would only say "additionalProperties", and
// reading it as one cache would hide that an old rendering lost its other caches.
func refuseRetiredCacheEnv(norm map[string]any) error {
	images, _ := norm["images"].(map[string]any)
	for _, key := range slices.Sorted(maps.Keys(images)) {
		if row, _ := images[key].(map[string]any); row != nil {
			if _, ok := row["cache_env"]; ok {
				return fmt.Errorf("images.%s.cache_env is retired: declare caches, a list of {env, dir}, instead", key)
			}
		}
	}
	return nil
}

func unwrapConfig(v any) (contract.Config, error) {
	switch x := v.(type) {
	case contract.Config:
		return x, nil
	case *contract.Config:
		if x == nil {
			return contract.Config{}, errors.New("config: nil decoded config")
		}
		return *x, nil
	default:
		return contract.Config{}, fmt.Errorf("config: unexpected decoded type %T", v)
	}
}

func normalizeTOMLMap(m map[string]any) (map[string]any, error) {
	out := make(map[string]any, len(m))
	for k, v := range m {
		nv, err := normalizeTOMLValue(k, v)
		if err != nil {
			return nil, err
		}
		out[k] = nv
	}
	return out, nil
}

func normalizeTOMLValue(key string, v any) (any, error) {
	switch x := v.(type) {
	case string, bool, int64:
		return x, nil
	case float64:
		return nil, fmt.Errorf("floating-point value not allowed for %q", key)
	case map[string]any:
		return normalizeTOMLMap(x)
	case []map[string]any:
		out := make([]any, len(x))
		for i, elem := range x {
			m, err := normalizeTOMLMap(elem)
			if err != nil {
				return nil, err
			}
			out[i] = m
		}
		return out, nil
	case []any:
		out := make([]any, len(x))
		for i, elem := range x {
			nv, err := normalizeTOMLValue(key, elem)
			if err != nil {
				return nil, err
			}
			out[i] = nv
		}
		return out, nil
	default:
		return nil, fmt.Errorf("unsupported TOML value type %T for %q", v, key)
	}
}

// injectOmittedNulls fills explicit JSON nulls for TOML-omitted nullable properties
// of faro/config.v1 (TOML has no null literal).
func injectOmittedNulls(root map[string]any) {
	if srv, ok := root["server"].(map[string]any); ok {
		if _, exists := srv["http_listen"]; !exists {
			srv["http_listen"] = nil
		}
	}
	if repos, ok := root["repos"].([]any); ok {
		for _, item := range repos {
			if repo, ok := item.(map[string]any); ok {
				if _, exists := repo["live_path"]; !exists {
					repo["live_path"] = nil
				}
			}
		}
	}
	if notify, ok := root["notify"].(map[string]any); ok {
		if _, exists := notify["discord"]; !exists {
			notify["discord"] = nil
		}
		if _, exists := notify["target"]; !exists {
			notify["target"] = nil
		}
	}
}

func loadWorkTypesDir(dir string) ([]worktype.Declaration, map[string][]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("config: read work_types_dir %s: %w", dir, err)
	}
	files := make(map[string][]byte)
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, nil, fmt.Errorf("config: read work type %s: %w", e.Name(), err)
		}
		files[e.Name()] = b
	}
	if len(files) == 0 {
		return nil, nil, fmt.Errorf("config: no work-type declarations found in %s", dir)
	}
	schemaEntries, err := os.ReadDir(filepath.Join(dir, "schemas"))
	if err != nil {
		return nil, nil, fmt.Errorf("config: read %s/schemas: %w", dir, err)
	}
	for _, e := range schemaEntries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, "schemas", e.Name()))
		if err != nil {
			return nil, nil, fmt.Errorf("config: read result schema %s: %w", e.Name(), err)
		}
		files["schemas/"+e.Name()] = b
	}
	decls, err := worktype.Load(files)
	if err != nil {
		return nil, nil, fmt.Errorf("config: load work types from %s: %w", dir, err)
	}
	return decls, files, nil
}
