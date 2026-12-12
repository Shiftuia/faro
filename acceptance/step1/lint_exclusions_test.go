package acceptance_test

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// regexLintKeys are golangci-lint keys whose values are regular expressions.
var regexLintKeys = []string{"path", "path-except", "paths", "paths-except", "text", "source", "exclude", "exclude-rules"}

// TestLintConfigHasNoRegexExclusions: .golangci.yml (parsed as YAML) has no exclusion rule with a regex value: no
// path, path-except, paths, paths-except, text or source key below `exclusions` or `issues`, and no `exclude` or
// `exclude-rules`. The no-regex rule holds for the lint config too; an acceptance defect is fixed in acceptance, not excluded.
// INV-2
func TestLintConfigHasNoRegexExclusions(t *testing.T) {
	var name string
	var data []byte
	for _, c := range []string{".golangci.yml", ".golangci.yaml"} {
		if b, err := os.ReadFile(filepath.Join(repoRoot, c)); err == nil {
			name, data = c, b
			break
		}
	}
	if name == "" {
		t.Fatal("no .golangci.yml or .golangci.yaml at the module root")
	}
	var doc yaml.Node
	if err := yaml.Unmarshal(data, &doc); err != nil {
		t.Fatalf("%s does not parse: %v", name, err)
	}
	walkYAML(&doc, "", func(path string, k, _ *yaml.Node) {
		inExclusions := strings.Contains(path, " > exclusions") || strings.HasPrefix(path, " > issues")
		if slices.Contains(regexLintKeys, k.Value) && (inExclusions || k.Value == "exclude-rules" || k.Value == "exclude") {
			t.Errorf("%s:%d: %s > %s takes a regular expression (NFR-19)", name, k.Line, path, k.Value)
		}
	})
}
