package harvest

import (
	"context"
	"go/ast"
	"go/parser"
	"go/token"
	"path"
	"slices"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// maxWeakening is common.v1 stage_output.test_weakening's bound; the items past it are dropped, since the note is
// information for the review and a change that long needs reading in full anyway.
const maxWeakening = 200

// goAssertCalls are the testing.T methods a Go test fails through.
var goAssertCalls = []string{"Error", "Errorf", "Fatal", "Fatalf", "Fail", "FailNow"}

// goSkipCalls are the testing.T methods that skip a test.
var goSkipCalls = []string{"Skip", "Skipf", "SkipNow"}

// textKind holds the needles a line scan counts in a test file of a language Go's parser does not read.
type textKind struct {
	asserts, skips []string
	// testDef is the prefix a test function's definition line starts with, empty when the language names no tests by it.
	testDef string
}

var (
	pythonKind = textKind{
		asserts: []string{"assert ", "assert(", "self.assert", "pytest.raises"},
		skips:   []string{"pytest.mark.skip", "pytest.mark.xfail", "pytest.skip(", "unittest.skip"},
		testDef: "def test",
	}
	scriptKind = textKind{
		asserts: []string{"expect(", "assert(", "assert."},
		skips:   []string{".skip(", ".only(", "xit(", "xdescribe(", "xtest("},
	}
)

// runnerWords mark a line of a Makefile or script as one that runs tests.
var runnerWords = []string{"go test", "pytest", "vitest", "jest", "playwright"}

// testWeakening is what the change from the start's tree to tree does to the tests, in path order, by parsing the
// files, never by a regular expression (the review reads it as information, never a gate).
func testWeakening(ctx context.Context, g gitRunner, from, tree contract.GitSHA, diff []diffEntry) ([]contract.TestWeakening, error) {
	var out []contract.TestWeakening
	for _, e := range diff {
		if len(out) >= maxWeakening {
			break
		}
		kind := testFileKind(e.path)
		if kind == "" {
			continue
		}
		var before, after string
		if e.status != "A" { // a new file weakens nothing, so its before text is never read
			var err error
			if before, err = blobAt(ctx, g, from, e.path); err != nil {
				return nil, err
			}
		}
		if e.status != "D" {
			var err error
			if after, err = blobAt(ctx, g, tree, e.path); err != nil {
				return nil, err
			}
		}
		p := contract.RelPath(e.path)
		switch {
		case e.status == "D" && kind == "test":
			out = append(out, item(p, contract.TestWeakeningKindDeletedFile, "", ""))
		case e.status == "D":
			// A deleted script or Makefile is a weakening only when it ran a test runner.
			if _, changed := configChange(e.path, before, after); changed {
				out = append(out, item(p, contract.TestWeakeningKindTestConfig, "", "deleted"))
			}
		case e.status != "M":
			// A new file weakens nothing.
		case kind == "config":
			if detail, changed := configChange(e.path, before, after); changed {
				out = append(out, item(p, contract.TestWeakeningKindTestConfig, "", detail))
			}
		default:
			out = append(out, testFileChange(p, before, after)...)
		}
	}
	return out[:min(len(out), maxWeakening)], nil
}

func item(p contract.RelPath, kind contract.TestWeakeningKind, name, detail string) contract.TestWeakening {
	w := contract.TestWeakening{Path: p, Kind: kind}
	if name != "" {
		w.Name = &name
	}
	if detail != "" {
		w.Detail = &detail
	}
	return w
}

// blobAt is path's content at rev, "" never meaning a missing path: callers read only paths the diff names.
func blobAt(ctx context.Context, g gitRunner, rev contract.GitSHA, p string) (string, error) {
	raw, err := g.run(ctx, "cat-file", "blob", string(rev)+":"+p)
	if err != nil {
		return "", &StepError{Step: "cat-file", Err: err}
	}
	return string(raw), nil
}

// TestFile is whether p holds tests by the same rule the weakening check applies.
func TestFile(p string) bool { return testFileKind(p) == "test" }

// testFileKind is "test" for a path holding tests, "config" for one that sets how tests run, else "".
func testFileKind(p string) string {
	base := path.Base(p)
	switch {
	case strings.HasSuffix(base, "_test.go"), strings.HasPrefix(base, "test_") && strings.HasSuffix(base, ".py"),
		strings.HasSuffix(base, "_test.py"), scriptTest(base), slices.Contains(strings.Split(p, "/"), "__tests__"):
		return "test"
	case base == "Makefile", base == "makefile", base == "GNUmakefile", strings.HasSuffix(base, ".mk"), strings.HasSuffix(base, ".sh"),
		base == "pytest.ini", base == "conftest.py", base == "tox.ini",
		strings.HasPrefix(base, "vitest.config."), strings.HasPrefix(base, "vitest.workspace."),
		strings.HasPrefix(base, "jest.config."), strings.HasPrefix(base, "playwright.config."):
		return "config"
	}
	return ""
}

// scriptTest is whether base is a JavaScript or TypeScript test file by its .test. or .spec. infix.
func scriptTest(base string) bool {
	if !slices.Contains([]string{".ts", ".tsx", ".js", ".jsx", ".mjs", ".cjs", ".mts", ".cts"}, path.Ext(base)) {
		return false
	}
	stem := strings.TrimSuffix(base, path.Ext(base))
	return strings.HasSuffix(stem, ".test") || strings.HasSuffix(stem, ".spec")
}

// configChange says whether a Makefile, script or test configuration file changed what runs the tests: the
// recognised test-runner lines of a Makefile or script, every byte of the dedicated configuration files.
func configChange(p, before, after string) (string, bool) {
	base := path.Base(p)
	if !strings.HasSuffix(base, ".sh") && !strings.Contains(strings.ToLower(base), "makefile") && !strings.HasSuffix(base, ".mk") {
		return "edited", before != after
	}
	was, now := runnerLines(before), runnerLines(after)
	if slices.Equal(was, now) {
		return "", false
	}
	return clipDetail("test command: " + strings.Join(was, "; ") + " -> " + strings.Join(now, "; ")), true
}

// runnerLines is the trimmed lines of text that run a test runner.
func runnerLines(text string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		for _, w := range runnerWords {
			if strings.Contains(line, w) {
				out = append(out, line)
				break
			}
		}
	}
	return out
}

func clipDetail(s string) string {
	if r := []rune(s); len(r) > 500 {
		return string(r[:497]) + "..."
	}
	return s
}

// testFileChange is what a kept test file's edit weakens, by the language its name says.
func testFileChange(p contract.RelPath, before, after string) []contract.TestWeakening {
	switch {
	case strings.HasSuffix(string(p), ".go"):
		return goChange(p, before, after)
	case strings.HasSuffix(string(p), ".py"):
		return textChange(p, before, after, pythonKind)
	}
	return textChange(p, before, after, scriptKind)
}

// goFacts is a Go test file's functions by name: assertion and skip calls counted in each body.
type goFacts struct {
	names   []string
	asserts map[string]int
	skips   map[string]int
}

// parseGo is src's functions, nil when it does not parse (a broken file is the check's to refuse, not the note's).
func parseGo(src string) *goFacts {
	f, err := parser.ParseFile(token.NewFileSet(), "", src, 0)
	if err != nil {
		return nil
	}
	facts := &goFacts{asserts: map[string]int{}, skips: map[string]int{}}
	for _, d := range f.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || fn.Body == nil {
			continue
		}
		name := funcKey(fn)
		if !slices.Contains(facts.names, name) {
			facts.names = append(facts.names, name)
		}
		ast.Inspect(fn.Body, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok {
				return true
			}
			recv, _ := sel.X.(*ast.Ident)
			switch {
			case slices.Contains(goSkipCalls, sel.Sel.Name):
				facts.skips[name]++
			case slices.Contains(goAssertCalls, sel.Sel.Name), recv != nil && (recv.Name == "assert" || recv.Name == "require"):
				facts.asserts[name]++
			}
			return true
		})
	}
	return facts
}

// funcKey is a function's name, qualified by its receiver type for a method, so two types' Close methods are two
// facts and a Test-named method is no test function.
func funcKey(fn *ast.FuncDecl) string {
	if fn.Recv == nil || len(fn.Recv.List) == 0 {
		return fn.Name.Name
	}
	t := fn.Recv.List[0].Type
	for {
		switch x := t.(type) {
		case *ast.StarExpr:
			t = x.X
			continue
		case *ast.IndexExpr:
			t = x.X
			continue
		case *ast.IndexListExpr:
			t = x.X
			continue
		case *ast.Ident:
			return x.Name + "." + fn.Name.Name
		}
		return "?." + fn.Name.Name
	}
}

// goChange compares a Go test file's functions: a Test function gone, a skip call added to one, and the assertions
// of the functions both versions hold dropping (a deleted test is its own item, not a second one here).
func goChange(p contract.RelPath, before, after string) []contract.TestWeakening {
	was, now := parseGo(before), parseGo(after)
	if was == nil || now == nil {
		return nil
	}
	var out []contract.TestWeakening
	for _, name := range was.names {
		if isGoTest(name) && !slices.Contains(now.names, name) {
			out = append(out, item(p, contract.TestWeakeningKindDeletedTest, name, ""))
		}
	}
	for _, name := range now.names {
		if now.skips[name] > was.skips[name] {
			out = append(out, item(p, contract.TestWeakeningKindAddedSkip, name, ""))
		}
	}
	var wasN, nowN int
	for _, name := range was.names {
		if slices.Contains(now.names, name) {
			wasN += was.asserts[name]
			nowN += now.asserts[name]
		}
	}
	if nowN < wasN {
		out = append(out, item(p, contract.TestWeakeningKindFewerAssertions, "", "assertions "+strconv.Itoa(wasN)+" -> "+strconv.Itoa(nowN)))
	}
	return out
}

func isGoTest(name string) bool {
	return strings.HasPrefix(name, "Test") || strings.HasPrefix(name, "Benchmark") || strings.HasPrefix(name, "Fuzz")
}

// textChange is goChange's line scan for a language Go does not parse: skips and assertions counted in the whole file,
// and, where the language names a test by a definition line, the tests gone.
// shortcut: JavaScript cases are not named, upgrade with a real parser when the note must name one.
func textChange(p contract.RelPath, before, after string, k textKind) []contract.TestWeakening {
	var out []contract.TestWeakening
	deleted := false
	if k.testDef != "" {
		now := testDefs(after, k.testDef)
		for _, name := range testDefs(before, k.testDef) {
			if !slices.Contains(now, name) {
				out = append(out, item(p, contract.TestWeakeningKindDeletedTest, name, ""))
				deleted = true
			}
		}
	}
	if s0, s1 := countAll(before, k.skips), countAll(after, k.skips); s1 > s0 {
		out = append(out, item(p, contract.TestWeakeningKindAddedSkip, "", "skips "+strconv.Itoa(s0)+" -> "+strconv.Itoa(s1)))
	}
	// A deleted test takes its assertions along: it is reported once, as itself.
	if a0, a1 := countAll(before, k.asserts), countAll(after, k.asserts); a1 < a0 && !deleted {
		out = append(out, item(p, contract.TestWeakeningKindFewerAssertions, "", "assertions "+strconv.Itoa(a0)+" -> "+strconv.Itoa(a1)))
	}
	return out
}

// testDefs is the names of the test functions text defines, one per line starting with prefix after its indentation.
func testDefs(text, prefix string) []string {
	var out []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimPrefix(strings.TrimSpace(line), "async ")
		if rest, ok := strings.CutPrefix(line, prefix); ok {
			name, _, _ := strings.Cut(prefix[len("def "):]+rest, "(")
			out = append(out, name)
		}
	}
	return out
}

func countAll(text string, needles []string) int {
	n := 0
	for _, needle := range needles {
		n += strings.Count(text, needle)
	}
	return n
}
