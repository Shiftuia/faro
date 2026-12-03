package boundary_test

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"go/scanner"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

const repoRoot = "../.."

var brokerWords = []string{
	"hostres", "lease id", "lease request", "lease observed", "lease lost",
	"lease gen", "lease json", "lease seq", "open lease", "slice", "cgroup", "cgroups", "cgroup2",
	"mem high", "memory high", "tenant token", "daemon recovering",
	"enforcement unavailable", "interactive tenant limit", "mem live floor",
	"grant preparing", "gpu lock delay", "client release", "session expired",
}

// notifierWords name the chat tool and its transport; only the Notifier
// adapter and configuration may use them.
var notifierWords = []string{"discord", "webhook", "webhooks", "allowed mentions"}

var actorNames = []string{
	"dima", "randy", "agy", "antigravity", "claude", "codex", "gemini", "hermes",
}

func words(source string) []string {
	var separated strings.Builder
	runes := []rune(source)
	for i, current := range runes {
		if !unicode.IsLetter(current) && !unicode.IsDigit(current) {
			separated.WriteByte(' ')
			continue
		}
		if i > 0 && unicode.IsUpper(current) &&
			(unicode.IsLower(runes[i-1]) ||
				(unicode.IsUpper(runes[i-1]) && i+1 < len(runes) && unicode.IsLower(runes[i+1]))) {
			separated.WriteByte(' ')
		}
		separated.WriteRune(unicode.ToLower(current))
	}
	return strings.Fields(separated.String())
}

func forbiddenTerms(source string, terms []string) []string {
	normalized := " " + strings.Join(words(source), " ") + " "
	var found []string
	for _, term := range terms {
		if strings.Contains(normalized, " "+term+" ") {
			found = append(found, term)
		}
	}
	return found
}

type vocabularyFindings map[int][]string

func (f vocabularyFindings) add(line int, terms []string) {
	for _, term := range terms {
		if !slices.Contains(f[line], term) {
			f[line] = append(f[line], term)
		}
	}
}

func scanTextVocabulary(source []byte, terms []string, findings vocabularyFindings) {
	for i, line := range strings.Split(string(source), "\n") {
		findings.add(i+1, forbiddenTerms(line, terms))
	}
}

func scanGoVocabulary(path string, source []byte, terms []string, findings vocabularyFindings) error {
	// Keep checking comments and source phrases, and reserve slice for the
	// standalone field identifier and its wire spelling.
	textTerms := slices.DeleteFunc(slices.Clone(terms), func(term string) bool { return term == "slice" })
	scanTextVocabulary(source, textTerms, findings)
	checkSlice := slices.Contains(terms, "slice")
	file := token.NewFileSet().AddFile(path, -1, len(source))
	var lexer scanner.Scanner
	var scanErrors scanner.ErrorList
	lexer.Init(file, source, scanErrors.Add, 0)
	previous := token.ILLEGAL
	for {
		pos, kind, literal := lexer.Scan()
		line := file.PositionFor(pos, false).Line
		switch {
		case kind == token.EOF:
			return scanErrors.Err()
		case kind == token.STRING:
			value, err := strconv.Unquote(literal)
			if err != nil {
				return fmt.Errorf("line %d: %w", line, err)
			}
			findings.add(line, forbiddenTerms(value, textTerms))
			if checkSlice && (value == "slice" || strings.Contains(value, `"slice"`)) {
				findings.add(line, []string{"slice"})
			}
		case checkSlice && kind == token.IDENT && literal == "Slice" && previous != token.PERIOD:
			findings.add(line, []string{"slice"})
		}
		previous = kind
	}
}

func scanJSONVocabulary(source []byte, terms []string, findings vocabularyFindings) error {
	if !json.Valid(source) {
		return errors.New("invalid JSON document")
	}
	// Token keeps repeated object keys visible and decodes escapes in keys and values.
	decoder := json.NewDecoder(bytes.NewReader(source))
	decoder.UseNumber()
	var offset int64
	line := 1
	for {
		value, err := decoder.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		end := decoder.InputOffset()
		line += bytes.Count(source[offset:end], []byte{'\n'})
		offset = end
		if value, ok := value.(string); ok {
			findings.add(line, forbiddenTerms(value, terms))
		}
	}
}

type vocabularyScope struct {
	dir       string
	extension string
	terms     []string
}

func scanVocabulary(base string, scope vocabularyScope) ([]string, error) {
	root := filepath.Join(base, scope.dir)
	var findings []string
	count := 0
	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() {
			name := entry.Name()
			if path != root && (name == "testdata" || strings.HasPrefix(name, ".") || strings.HasPrefix(name, "_")) {
				return filepath.SkipDir
			}
			if scope.dir == "contracts" && filepath.Dir(path) == root {
				switch name {
				case "examples", "hostres":
					return filepath.SkipDir
				}
			}
			return nil
		}
		if entry.Type()&fs.ModeSymlink != 0 || filepath.Ext(path) != scope.extension || strings.HasSuffix(path, "_test.go") {
			return nil
		}
		terms := scope.terms
		if scope.dir == "contracts" && path == filepath.Join(root, "config.v1.json") {
			terms = actorNames // The broker selector and its adapter settings belong to configuration.
		}
		count++
		source, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		found := vocabularyFindings{}
		switch scope.extension {
		case ".go":
			err = scanGoVocabulary(path, source, terms, found)
		case ".json":
			err = scanJSONVocabulary(source, terms, found)
		default:
			scanTextVocabulary(source, terms, found)
		}
		if err != nil {
			return fmt.Errorf("scan %s: %w", path, err)
		}
		for _, line := range slices.Sorted(maps.Keys(found)) {
			findings = append(findings, fmt.Sprintf("%s:%d contains forbidden vocabulary %q", path, line, found[line]))
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if count == 0 {
		return nil, fmt.Errorf("no %s files in %s", scope.extension, root)
	}
	return findings, nil
}

// TestFaroVocabulary covers public schemas, including their shared definitions,
// plus every Go and SQL surface crossed by a capacity observation or a
// notification on its way to the Notifier port.
func TestFaroVocabulary(t *testing.T) {
	terms := slices.Concat(brokerWords, notifierWords, actorNames)
	for _, scope := range []vocabularyScope{
		{"core", ".go", terms}, {"engine", ".go", terms}, {"store", ".go", terms},
		{"api", ".go", terms}, {"notify", ".go", terms}, {"dispatch", ".go", terms},
		{"db", ".sql", terms}, {"contracts", ".json", terms}, {"contracts", ".yaml", terms},
	} {
		t.Run(scope.dir+scope.extension, func(t *testing.T) {
			findings, err := scanVocabulary(repoRoot, scope)
			if err != nil {
				t.Fatal(err)
			}
			for _, finding := range findings {
				t.Error(finding)
			}
		})
	}
}

// AC-2. Exercise the full scan on isolated inputs so each bypass fails on its own.
func TestVocabularyScanFindsHiddenTerms(t *testing.T) {
	for _, tc := range []struct {
		name, dir, extension, file, source, term string
	}{
		{"escaped-property", "contracts", ".json", "escaped.v1.json",
			`{"type":"object","properties":{"\u0073lice":{"type":"string"}}}`, "slice"},
		{"raw-go-key", "engine", ".go", "raw.go",
			"package engine\nfunc read(m map[string]int) int { return m[`slice`] }\n", "slice"},
		{"nested-schema", "contracts", ".json", "shared/v2/nested.v1.json",
			`{"type":"object","properties":{"lease_id":{"type":"string"}}}`, "lease id"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := t.TempDir()
			root := filepath.Join(base, tc.dir)
			path := filepath.Join(root, tc.file)
			if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
				t.Fatal(err)
			}
			clean := "{}"
			if tc.extension == ".go" {
				clean = "package engine"
			}
			for file, source := range map[string]string{filepath.Join(root, "clean"+tc.extension): clean, path: tc.source} {
				if err := os.WriteFile(file, []byte(source), 0600); err != nil {
					t.Fatal(err)
				}
			}
			findings, err := scanVocabulary(base, vocabularyScope{tc.dir, tc.extension, brokerWords})
			if err != nil {
				t.Fatal(err)
			}
			if len(findings) != 1 || !strings.Contains(findings[0], path) || !strings.Contains(findings[0], tc.term) {
				t.Fatalf("scan findings = %q, want one for %s containing %q", findings, tc.file, tc.term)
			}
		})
	}
}

func readEnum(t *testing.T, file string, keys ...string) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(repoRoot, "contracts", file))
	if err != nil {
		t.Fatal(err)
	}
	var node any
	if err := json.Unmarshal(raw, &node); err != nil {
		t.Fatal(err)
	}
	for _, key := range keys {
		obj, ok := node.(map[string]any)
		if !ok {
			t.Fatalf("%s: cannot descend into %s along %v", file, key, keys)
		}
		node = obj[key]
	}
	items, ok := node.([]any)
	if !ok || len(items) == 0 {
		t.Fatalf("%s: missing or empty enum at %v", file, keys)
	}
	values := make([]string, 0, len(items))
	for _, item := range items {
		value, ok := item.(string)
		if !ok {
			t.Fatalf("%s: non-string enum member at %v: %v", file, keys, item)
		}
		values = append(values, value)
	}
	return values
}

// TestAlertAndEventKinds checks decoded enum values, including JSON escapes; an
// open vocabulary is checked on the values the build knows.
func TestAlertAndEventKinds(t *testing.T) {
	for _, enum := range []struct{ name, file, definition, member string }{
		{"alert_kind", "common.v1.json", "alert_kind", "x-faro-known"},
		{"event_kind", "event.v1.json", "kind", "enum"},
	} {
		t.Run(enum.name, func(t *testing.T) {
			terms := slices.Concat(brokerWords, notifierWords, actorNames)
			for _, value := range readEnum(t, enum.file, "$defs", enum.definition, enum.member) {
				if found := forbiddenTerms(value, terms); len(found) > 0 {
					t.Errorf("%s %q contains %q", enum.name, value, found)
				}
			}
		})
	}
}

func TestVocabularyMatcher(t *testing.T) {
	terms := slices.Concat(brokerWords, notifierWords, actorNames)
	for _, tc := range []struct {
		source string
		want   []string
	}{
		{"HostresLeaseRef with leaseID and cgroup", []string{"hostres", "lease id", "cgroup"}},
		{"cfg.Notify.Discord.WebhookURLFile, allowed_mentions", []string{"discord", "webhook", "allowed mentions"}},
		{"notification_target, send_notification, Notifier.Send", nil},
		{"mem_high memory.high ALLOW_DIMA CLIGemini", []string{"mem high", "memory high", "dima", "gemini"}},
		{"slices.Clone(), release_id, repo_lease_fencing_token, bogusagy", nil},
		{"broker_ref, actor, capacity_lost, held, waiting, ended", nil},
	} {
		t.Run(fmt.Sprintf("%q", tc.source), func(t *testing.T) {
			if got := forbiddenTerms(tc.source, terms); !slices.Equal(got, tc.want) {
				t.Fatalf("found %q, want %q", got, tc.want)
			}
		})
	}
}

func TestVocabularyGoSliceIsNotABrokerField(t *testing.T) {
	for _, tc := range []struct {
		line       string
		prohibited bool
	}{
		{"values := extractObjectSlice(raw) // a nil slice", false},
		{"case reflect.Slice:", false},
		{"Slice *string", true},
		{"Reference string `json:\"slice\"`", true},
		{`msg := body["slice"]`, true},
	} {
		found := vocabularyFindings{}
		if err := scanGoVocabulary("snippet.go", []byte(tc.line), brokerWords, found); err != nil {
			t.Fatal(err)
		}
		if got := found[1]; (len(got) > 0) != tc.prohibited {
			t.Errorf("%q matched %q, want prohibited=%v", tc.line, got, tc.prohibited)
		}
	}
}
