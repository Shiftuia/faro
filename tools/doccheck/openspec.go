package main

import (
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

const (
	// specMaxBytes caps the combined size of the capability specs. Raise it
	// deliberately, in the change whose text needs it.
	specMaxBytes = 94000

	// requirementMaxChars is the OpenSpec strict limit on a requirement's
	// text (between its heading and its first scenario); detail belongs in
	// the scenarios.
	requirementMaxChars = 500

	openspecConfig  = "openspec/config.yaml"
	openspecArchive = "openspec/changes/archive"
)

func isSlug(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return s[0] != '-' && s[len(s)-1] != '-'
}

func isCapabilitySpec(p string) bool {
	parts := strings.Split(p, "/")
	return len(parts) == 4 && parts[0] == "openspec" && parts[1] == "specs" && isSlug(parts[2]) && parts[3] == "spec.md"
}

// isOpenSpecChangeMarkdown reports a document of one open change: its
// proposal, design and tasks, and its delta specs.
func isOpenSpecChangeMarkdown(p string) bool {
	parts := strings.Split(p, "/")
	if len(parts) < 4 || parts[0] != "openspec" || parts[1] != "changes" || parts[2] == "archive" || !isSlug(parts[2]) {
		return false
	}
	if len(parts) == 4 {
		switch parts[3] {
		case "proposal.md", "design.md", "tasks.md":
			return true
		}
		return false
	}
	return len(parts) == 6 && parts[3] == "specs" && isSlug(parts[4]) && parts[5] == "spec.md"
}

func (r *repo) capabilitySpecs() []string {
	var out []string
	for _, f := range r.files {
		if isCapabilitySpec(f) {
			out = append(out, f)
		}
	}
	return out
}

func (r *repo) checkOpenSpec() {
	r.checkNoOpenSpecArchive()
	if r.tracked[openspecConfig] && !hasYAMLContent(r.read(openspecConfig)) {
		r.addf("%s: must not be empty", openspecConfig)
	}
	r.checkCapabilitySpecs(specMaxBytes)
}

// checkCapabilitySpecs checks the shape of every capability spec and their
// combined size against budget.
func (r *repo) checkCapabilitySpecs(budget int) {
	specs := r.capabilitySpecs()
	if len(specs) == 0 {
		r.addf("openspec/specs: no capability spec found; expected openspec/specs/<capability>/spec.md")
		return
	}
	total := 0
	for _, f := range specs {
		text := r.read(f)
		total += len(text)
		r.checkCapabilitySpec(f, text)
	}
	if total > budget {
		r.addf("openspec/specs: %d bytes across %d capabilities, budget %d", total, len(specs), budget)
	}
}

func (r *repo) checkNoOpenSpecArchive() {
	found := false
	for _, f := range r.files {
		if strings.HasPrefix(f, openspecArchive+"/") {
			found = true
			break
		}
	}
	if !found {
		if _, err := os.Lstat(filepath.Join(r.root, filepath.FromSlash(openspecArchive))); err == nil {
			found = true
		}
	}
	if found {
		r.addf("%s: forbidden; delete an archived change folder in the merge that archives it (git keeps history)", openspecArchive)
	}
}

func hasYAMLContent(s string) bool {
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, "#") {
			return true
		}
	}
	return false
}

func (r *repo) checkCapabilitySpec(f, text string) {
	lines := unfenced(text)
	purposeIdx, reqIdx := -1, -1
	purposeEnd, reqEnd := len(lines), len(lines)
	for i, l := range lines {
		if containsWordFold(l, "tbd") {
			r.addf("%s:%d: placeholder TBD; state the behaviour or move it to docs/status.md Next", f, i+1)
		}
		if !strings.HasPrefix(l, "## ") {
			continue
		}
		if purposeIdx >= 0 && purposeEnd == len(lines) {
			purposeEnd = i
		}
		if reqIdx >= 0 && reqEnd == len(lines) {
			reqEnd = i
		}
		switch strings.TrimSpace(l[3:]) {
		case "Purpose":
			if purposeIdx >= 0 {
				r.addf("%s:%d: duplicate ## Purpose section", f, i+1)
			} else {
				purposeIdx = i
			}
		case "Requirements":
			if reqIdx >= 0 {
				r.addf("%s:%d: duplicate ## Requirements section", f, i+1)
			} else {
				reqIdx = i
			}
		}
	}
	if purposeIdx < 0 {
		r.addf("%s: missing ## Purpose section", f)
	} else if !hasText(lines[purposeIdx+1 : purposeEnd]) {
		r.addf("%s: ## Purpose section is empty", f)
	}
	if reqIdx < 0 {
		r.addf("%s: missing ## Requirements section", f)
		return
	}
	if purposeIdx > reqIdx {
		r.addf("%s:%d: ## Purpose must appear before ## Requirements", f, purposeIdx+1)
	}
	r.checkRequirements(f, lines[reqIdx+1:reqEnd], reqIdx+2)
}

func hasText(lines []string) bool {
	for _, l := range lines {
		if strings.TrimSpace(l) != "" {
			return true
		}
	}
	return false
}

type parsedScenario struct {
	name                 string
	line                 int
	firstWhen, firstThen int
}

type parsedReq struct {
	name      string
	line      int
	hasShall  bool
	body      []string
	scenarios []parsedScenario
}

func (r *repo) checkRequirements(f string, lines []string, startLine int) {
	var reqs []parsedReq
	var req *parsedReq
	var scen *parsedScenario
	flushScenario := func() {
		if scen != nil && req != nil {
			req.scenarios = append(req.scenarios, *scen)
		}
		scen = nil
	}
	flush := func() {
		flushScenario()
		if req != nil {
			reqs = append(reqs, *req)
		}
		req = nil
	}
	for i, l := range lines {
		ln := startLine + i
		switch {
		case strings.HasPrefix(l, "### "):
			flush()
			name, ok := strings.CutPrefix(l, "### Requirement:")
			if !ok {
				r.addf("%s:%d: heading %q under ## Requirements must start with \"### Requirement:\"", f, ln, strings.TrimSpace(l))
				continue
			}
			if strings.TrimSpace(name) == "" {
				r.addf("%s:%d: ### Requirement: heading must have a name", f, ln)
			}
			req = &parsedReq{name: strings.TrimSpace(name), line: ln}
		case strings.HasPrefix(l, "#### "):
			if req == nil {
				r.addf("%s:%d: %q appears before any ### Requirement:", f, ln, strings.TrimSpace(l))
				continue
			}
			flushScenario()
			name, ok := strings.CutPrefix(l, "#### Scenario:")
			if !ok {
				r.addf("%s:%d: heading %q under requirement %q must start with \"#### Scenario:\"", f, ln, strings.TrimSpace(l), req.name)
				continue
			}
			scen = &parsedScenario{name: strings.TrimSpace(name), line: ln}
		case scen != nil:
			if isScenarioBullet(l, "WHEN") && scen.firstWhen == 0 {
				scen.firstWhen = ln
			}
			if isScenarioBullet(l, "THEN") && scen.firstThen == 0 {
				scen.firstThen = ln
			}
		case req != nil:
			if containsWord(l, "SHALL") || containsWord(l, "MUST") {
				req.hasShall = true
			}
			req.body = append(req.body, l)
		}
	}
	flush()
	if len(reqs) == 0 {
		r.addf("%s: ## Requirements has no ### Requirement: headings", f)
		return
	}
	for _, q := range reqs {
		if !q.hasShall {
			r.addf("%s:%d: requirement %q must include normative SHALL text", f, q.line, q.name)
		}
		if n := utf8.RuneCountInString(strings.TrimSpace(strings.Join(q.body, "\n"))); n > requirementMaxChars {
			r.addf("%s:%d: requirement %q text is %d characters, limit %d; move detail into its scenarios", f, q.line, q.name, n, requirementMaxChars)
		}
		if len(q.scenarios) == 0 {
			r.addf("%s:%d: requirement %q has no #### Scenario:", f, q.line, q.name)
		}
		for _, s := range q.scenarios {
			switch {
			case s.firstWhen == 0:
				r.addf("%s:%d: scenario %q has no - **WHEN** bullet", f, s.line, s.name)
			case s.firstThen == 0:
				r.addf("%s:%d: scenario %q has no - **THEN** bullet", f, s.line, s.name)
			case s.firstWhen > s.firstThen:
				r.addf("%s:%d: scenario %q puts **THEN** before **WHEN**", f, s.line, s.name)
			}
		}
	}
}

// isScenarioBullet reports whether line is a Markdown bullet carrying **WHEN**
// or **THEN** followed by non-empty clause text.
func isScenarioBullet(line, kw string) bool {
	t := strings.TrimLeft(line, " \t")
	if !strings.HasPrefix(t, "- ") && !strings.HasPrefix(t, "* ") {
		return false
	}
	rest, ok := strings.CutPrefix(strings.TrimLeft(t[2:], " \t"), "**"+kw+"**")
	return ok && strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(rest), ":")) != ""
}

// containsWord reports whether s contains word as a whole ASCII identifier
// token (not adjacent to letters, digits or underscores).
func containsWord(s, word string) bool {
	for i := 0; word != ""; {
		j := strings.Index(s[i:], word)
		if j < 0 {
			return false
		}
		at := i + j
		end := at + len(word)
		if (at == 0 || !isAlnum(s[at-1])) && (end == len(s) || !isAlnum(s[end])) {
			return true
		}
		i = at + 1
	}
	return false
}

func containsWordFold(s, lowerWord string) bool {
	return containsWord(strings.ToLower(s), lowerWord)
}

// checkPreservedIDs keeps every live id of the specification the specs
// replaced: each is defined by exactly one requirement heading or listed once
// as obsolete in the decision log, never both and never lost.
func (r *repo) checkPreservedIDs() {
	if len(r.capabilitySpecs()) == 0 {
		return
	}
	count := map[string]int{}
	for _, f := range r.capabilitySpecs() {
		for _, l := range unfenced(r.read(f)) {
			if strings.HasPrefix(l, "### Requirement:") {
				for _, id := range ids(l, specPrefixes) {
					count[id]++
				}
			}
		}
	}
	for _, id := range r.obsoleteIDs() {
		count[id]++
	}
	for _, id := range strings.Fields(preservedIDs) {
		if n := count[id]; n != 1 {
			r.addf("openspec/specs: %s appears %d times across requirement headings and the obsolete ids of %s, want exactly once", id, n, decisionsDoc)
		}
	}
}

// preservedIDs are the live requirement ids of the specification the
// capability specs replaced (tag docs-pre-openspec). Its reserved ids are
// covered by the decision log's rule that ids absent from the specs are
// reserved or retired and never reused.
var preservedIDs = `
INV-1 INV-2 INV-3 INV-4 INV-5 INV-6 INV-7 INV-8 INV-9 INV-10 INV-11 INV-12
INV-13 INV-14 INV-15 INV-16 INV-17 INV-18 INV-19 INV-20 INV-21 INV-22 INV-23
FR-1 FR-2 FR-3 FR-11 FR-12 FR-13 FR-14 FR-15 FR-19 FR-20 FR-21 FR-22 FR-23
FR-25 FR-26 FR-27 FR-28 FR-29 FR-30 FR-31 FR-34 FR-36 FR-37 FR-38 FR-39 FR-40
FR-41 FR-42 FR-43 FR-44 FR-45 FR-46 FR-58 FR-65 FR-66 FR-68 FR-70 FR-71 FR-72
FR-73 FR-74 FR-75 FR-76 FR-80 FR-81 FR-82 FR-83 FR-84 FR-87 FR-90 FR-91 FR-93
FR-95 FR-96 FR-97 FR-98 FR-99 FR-100 FR-101 FR-102 FR-104 FR-105 FR-106
FR-107 FR-108 FR-109 FR-110
NFR-1 NFR-2 NFR-3 NFR-4 NFR-5 NFR-6 NFR-7 NFR-8 NFR-9 NFR-10 NFR-11 NFR-12
NFR-13 NFR-14 NFR-15 NFR-16 NFR-17 NFR-18 NFR-19 NFR-20 NFR-21 NFR-22 NFR-23
`

// checkTestNames keeps every test a spec scenario or the status names real:
// a TestXxx token (a trailing * is a prefix, a /sub a subtest) must name a
// test function of the module, and in a scenario heading's "(pkg: TestA;
// pkg2: TestB)" list it must live in a package directory ending in pkg.
func (r *repo) checkTestNames() {
	where := map[string][]string{} // test name -> directories holding it
	for _, f := range r.files {
		if strings.HasSuffix(f, "_test.go") && inModule(r, f) {
			for _, fn := range r.testFuncs(f) {
				where[fn.Name.Name] = append(where[fn.Name.Name], path.Dir(f))
			}
		}
	}
	for _, f := range r.files {
		if !isCapabilitySpec(f) && !isOpenSpecChangeMarkdown(f) && f != statusDoc {
			continue
		}
		for i, l := range unfenced(r.read(f)) {
			qualified := map[string]string{}
			if strings.HasPrefix(l, "#### Scenario:") {
				qualified = headingPackages(l)
			}
			for _, name := range testTokens(l) {
				dirs := matchingTests(where, name)
				if len(dirs) == 0 {
					r.addf("%s:%d: names %s, which is not a test function of the module", f, i+1, name)
					continue
				}
				if pkg, ok := qualified[name]; ok && !anyDirIs(dirs, pkg) {
					r.addf("%s:%d: names %s under %q, but it is a test of %s", f, i+1, name, pkg, strings.Join(dirs, ", "))
				}
			}
		}
	}
}

// testTokens returns the TestXxx tokens of a line, a trailing * kept.
func testTokens(l string) []string {
	var out []string
	for i := 0; ; {
		j := strings.Index(l[i:], "Test")
		if j < 0 {
			return out
		}
		at := i + j
		k := at + len("Test")
		i = k
		if at > 0 && isAlnum(l[at-1]) || k >= len(l) || !startsTestName(l[k]) {
			continue
		}
		for k < len(l) && isAlnum(l[k]) {
			k++
		}
		if k < len(l) && l[k] == '*' {
			k++
		}
		out = append(out, l[at:k])
		i = k
	}
}

// startsTestName reports whether b may follow "Test" in a test's name as the
// go tool reads it: anything but a lowercase letter, here an upper-case
// letter, a digit or an underscore.
func startsTestName(b byte) bool {
	return b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}

// matchingTests returns the directories holding the named test, or any test
// the name prefixes when it ends in *.
func matchingTests(where map[string][]string, name string) []string {
	prefix, wild := strings.CutSuffix(name, "*")
	if !wild {
		return where[name]
	}
	var out []string
	for n, dirs := range where {
		if strings.HasPrefix(n, prefix) {
			out = append(out, dirs...)
		}
	}
	return out
}

func anyDirIs(dirs []string, pkg string) bool {
	for _, d := range dirs {
		if d == pkg || strings.HasSuffix(d, "/"+pkg) {
			return true
		}
	}
	return false
}

// headingPackages reads the trailing "(pkg: TestA, TestB; pkg2: TestC)" list of
// a scenario heading and maps each named test to its package.
func headingPackages(l string) map[string]string {
	out := map[string]string{}
	open := strings.LastIndexByte(l, '(')
	if open < 0 {
		return out
	}
	list, _, _ := strings.Cut(l[open+1:], ")")
	for _, seg := range strings.Split(list, ";") {
		pkg, names, ok := strings.Cut(seg, ":")
		if !ok {
			continue
		}
		for _, name := range testTokens(names) {
			out[name] = strings.TrimSpace(pkg)
		}
	}
	return out
}

// CheckOpenSpecTree checks the OpenSpec directory under root as an archived
// change would leave it: the capability specs' shape, their byte budget and
// requirement length, and the preserved ids. The preview script runs it on a
// scratch copy after `openspec archive`.
func CheckOpenSpecTree(root string, budget int) []string {
	var files []string
	err := filepath.WalkDir(filepath.Join(root, "openspec"), func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			rel, err := filepath.Rel(root, p)
			if err != nil {
				return err
			}
			files = append(files, filepath.ToSlash(rel))
		}
		return nil
	})
	r := newRepo(root, files)
	if err != nil {
		r.addf("openspec: %v", err)
	}
	r.checkCapabilitySpecs(budget)
	r.checkPreservedIDs()
	return r.problems
}
