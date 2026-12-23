package acceptance_test

// OpenSpec config and doccheck budget rules (task 83146, defect 82399): every rule scalar in the OpenSpec config is
// explicitly quoted so an unquoted ": " never turns a rule string into a YAML mapping and makes the CLI drop the list,
// its spec rules include the edit-in-place rule, and doccheck keeps the decisions file budget as a warning with no
// total spec-size cap.

import (
	"path"
	"strings"
	"testing"

	"github.com/BurntSushi/toml"
	"gopkg.in/yaml.v3"
)

type openSpecConfig struct {
	Schema  string              `yaml:"schema"`
	Context string              `yaml:"context"`
	Rules   map[string][]string `yaml:"rules"`
}

// openSpecConfigPath is the OpenSpec config path relative to the repo root, joined so comment rules stay clean.
var openSpecConfigPath = path.Join("openspec", "config.yaml")

// yamlMapLookup returns the value node for key in a YAML mapping node, or nil if absent.
func yamlMapLookup(m *yaml.Node, key string) *yaml.Node {
	if m == nil || m.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(m.Content); i += 2 {
		if m.Content[i].Value == key {
			return m.Content[i+1]
		}
	}
	return nil
}

// AC-1, AC-2: the OpenSpec config parses cleanly with every rule list loaded as strings (fixing defect 82399 where an
// unquoted ": " parsed a spec rule as a mapping), and every rule scalar is explicitly quoted.
func TestOpenSpecConfigRulesParseAsQuotedStrings(t *testing.T) {
	raw := readRepoFile(t, openSpecConfigPath)
	var cfg openSpecConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("%s failed to unmarshal rules as string lists: %v", openSpecConfigPath, err)
	}
	if len(cfg.Rules["specs"]) == 0 {
		t.Fatalf("%s loaded no specs rules", openSpecConfigPath)
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("parse %s AST: %v", openSpecConfigPath, err)
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		t.Fatalf("%s has no root document node", openSpecConfigPath)
	}
	rules := yamlMapLookup(doc.Content[0], "rules")
	if rules == nil || rules.Kind != yaml.MappingNode || len(rules.Content) == 0 {
		t.Fatalf("%s lacks a non-empty rules mapping", openSpecConfigPath)
	}
	for i := 0; i+1 < len(rules.Content); i += 2 {
		section, seq := rules.Content[i].Value, rules.Content[i+1]
		if seq.Kind != yaml.SequenceNode || len(seq.Content) == 0 {
			t.Errorf("%s rules.%s is not a non-empty sequence", openSpecConfigPath, section)
			continue
		}
		for idx, item := range seq.Content {
			if item.Kind != yaml.ScalarNode || item.Tag != "!!str" {
				t.Errorf("%s rules.%s[%d] (line %d) has kind=%d tag=%q, want a string scalar",
					openSpecConfigPath, section, idx, item.Line, item.Kind, item.Tag)
				continue
			}
			if item.Style != yaml.SingleQuotedStyle && item.Style != yaml.DoubleQuotedStyle {
				t.Errorf("%s rules.%s[%d] (line %d) is unquoted (style=%d); quote every rule scalar: %q",
					openSpecConfigPath, section, idx, item.Line, item.Style, item.Value)
			}
		}
	}
}

// AC-1: the OpenSpec config's specs rules include the edit-in-place rule (update the existing requirement covering a
// behaviour rather than appending a duplicate).
func TestOpenSpecConfigSpecsRulesIncludeEditInPlace(t *testing.T) {
	raw := readRepoFile(t, openSpecConfigPath)
	var cfg openSpecConfig
	if err := yaml.Unmarshal(raw, &cfg); err != nil {
		t.Fatalf("%s failed to unmarshal rules as string lists: %v", openSpecConfigPath, err)
	}
	for _, rule := range cfg.Rules["specs"] {
		low := strings.ToLower(rule)
		inPlace := strings.Contains(low, "in place") || strings.Contains(low, "in-place")
		editsExisting := (strings.Contains(low, "update") || strings.Contains(low, "edit") || strings.Contains(low, "modify")) &&
			strings.Contains(low, "requirement")
		if inPlace || editsExisting {
			return
		}
	}
	t.Errorf("%s rules.specs lacks an edit-in-place rule: %q", openSpecConfigPath, cfg.Rules["specs"])
}

// AC-2: doccheck.toml keeps the decisions file size budget as a warning and sets no total spec-size cap.
func TestDoccheckConfigKeepsDecisionsBudgetWarningAndNoSpecTotalCap(t *testing.T) {
	var cfg struct {
		Budgets struct {
			DecisionsBytesSeverity string `toml:"decisions_bytes_severity"`
			SpecsTotalBytes        int    `toml:"specs_total_bytes"`
		} `toml:"budgets"`
	}
	if err := toml.Unmarshal(readRepoFile(t, "doccheck.toml"), &cfg); err != nil {
		t.Fatalf("parse doccheck.toml: %v", err)
	}
	if cfg.Budgets.DecisionsBytesSeverity != "warning" {
		t.Errorf("doccheck.toml budgets.decisions_bytes_severity = %q, want %q", cfg.Budgets.DecisionsBytesSeverity, "warning")
	}
	if cfg.Budgets.SpecsTotalBytes != 0 {
		t.Errorf("doccheck.toml budgets.specs_total_bytes = %d, want unset (0): no total spec-size hard cap", cfg.Budgets.SpecsTotalBytes)
	}
}
