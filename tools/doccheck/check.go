package main

import (
	"fmt"
	"go/ast"
	"go/build"
	"go/parser"
	"go/scanner"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// specMaxBytes is the spec's size when the layout migration landed (82199
// bytes) plus 10 %. Raise it deliberately, in the commit whose text needs it.
const specMaxBytes = 90419

// statusMaxBytes is ≈60% of the status file's pre-cleanup size (22311 bytes).
const statusMaxBytes = 13500

const (
	adrMaxNonBlankLines      = 15
	adrMaxBytes              = 1000
	skillMaxLines            = 300
	acceptanceReadmeMaxLines = 60
	skillsLink               = ".claude/skills"
	skillsLinkTarget         = "../.agents/skills"
	registerDir              = ".agents/skills/failure-triage/"
	vendoredDir              = "contracts/hostres/"
)

var lineBudgets = map[string]int{
	"AGENTS.md":      100,
	"README.md":      30,
	"docs/status.md": 150,
}

var requiredDocs = []string{"AGENTS.md", "CLAUDE.md", "README.md", "docs/SPEC.md", "docs/status.md"}

var statusSections = []string{"Next", "Known defects", "Not verified"}

var adrSections = []string{"Context", "Decision", "Why not the alternative"}

// Go comments point at stable ids, never at document paths, sections or the
// retired documents.
var forbiddenInComments = []string{
	"docs/", "SPEC", "§", "decisions.md", "ARCHITECTURE", "INVARIANTS", "exotic-failures", "specs/",
}

// Ids checked in every text file: they are defined in the spec.
var specPrefixes = []string{"INV-", "FR-", "NFR-"}

// Scenario ids (G-1a, L-3b, R-9, P-1) and register ids (X-n) are checked in
// Markdown and Go comments only. The frozen migration and old config comments
// still carry review-finding ids of the same shape, and their bytes are kept.
var scenarioPrefixes = []string{"G-", "L-", "R-", "P-", "X-"}

// Ids the spec defines; X-n rows live in the failure register.
var defined = []string{"INV-", "FR-", "NFR-", "G-", "L-", "R-", "P-"}

// Non-Go files whose text is scanned for id citations.
var textExtensions = map[string]bool{
	".md": true, ".json": true, ".sql": true, ".py": true, ".sh": true,
	".yml": true, ".yaml": true, ".toml": true,
}

// Extensionless file names that a code span names as a repo path.
var extensionlessFiles = map[string]bool{
	"Makefile": true, "Dockerfile": true, "LICENSE": true, "CODEOWNERS": true, "Containerfile": true,
}

// LinkEntry is what the git index records for the skills symlink: its mode and,
// for a symlink (mode 120000), the target stored as its blob. The work tree can
// hold a symlink while the index holds a regular file, and a commit takes the
// index.
type LinkEntry struct {
	Mode   string
	Target string
}

type repo struct {
	root     string
	link     LinkEntry
	files    []string
	tracked  map[string]bool
	dirs     map[string]bool
	top      map[string]bool
	cache    map[string]string
	problems []string
}

// Check runs every rule against the files of the git index (slash-separated,
// relative to root) and returns the problems found, sorted. link is the index
// entry of the skills symlink.
func Check(root string, files []string, link LinkEntry) []string {
	r := &repo{
		root:    root,
		link:    link,
		files:   append([]string(nil), files...),
		tracked: map[string]bool{},
		dirs:    map[string]bool{},
		top:     map[string]bool{},
		cache:   map[string]string{},
	}
	sort.Strings(r.files)
	for _, f := range r.files {
		r.tracked[f] = true
		r.top[strings.SplitN(f, "/", 2)[0]] = true
		for d := path.Dir(f); d != "."; d = path.Dir(d) {
			r.dirs[d] = true
		}
	}
	r.checkRequired()
	r.checkAllowlist()
	r.checkBudgets()
	r.checkADRs()
	r.checkSkills()
	r.checkStatus()
	r.checkFences()
	r.checkReferences()
	defs := r.definitions()
	r.checkCitations(defs)
	r.checkGoComments()
	r.checkInvariantCoverage(defs)
	r.checkSkillsLink()
	sort.Strings(r.problems)
	return r.problems
}

func (r *repo) addf(format string, args ...any) {
	r.problems = append(r.problems, fmt.Sprintf(format, args...))
}

func (r *repo) read(name string) string {
	if s, ok := r.cache[name]; ok {
		return s
	}
	b, err := os.ReadFile(filepath.Join(r.root, filepath.FromSlash(name)))
	if err != nil {
		r.addf("%s: %v", name, err)
	}
	r.cache[name] = string(b)
	return string(b)
}

func (r *repo) exists(p string) bool {
	return r.tracked[p] || r.dirs[p]
}

func countLines(s string) int {
	n := strings.Count(s, "\n")
	if s != "" && !strings.HasSuffix(s, "\n") {
		n++
	}
	return n
}

func countNonBlankLines(s string) int {
	n := 0
	for _, l := range strings.Split(s, "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	return n
}

func (r *repo) markdown() []string {
	var out []string
	for _, f := range r.files {
		if strings.HasSuffix(f, ".md") && allowedMarkdown(f) {
			out = append(out, f)
		}
	}
	return out
}

func (r *repo) checkRequired() {
	for _, f := range requiredDocs {
		if !r.tracked[f] {
			r.addf("%s: required document is missing", f)
		}
	}
	if r.tracked["CLAUDE.md"] && strings.TrimSuffix(r.read("CLAUDE.md"), "\n") != "@AGENTS.md" {
		r.addf("CLAUDE.md: must contain exactly @AGENTS.md")
	}
}

func isADR(p string) bool {
	dir, base := path.Split(p)
	if dir != "docs/decisions/" || !strings.HasSuffix(base, ".md") || len(base) < len("0000-x.md") {
		return false
	}
	for _, c := range base[:4] {
		if c < '0' || c > '9' {
			return false
		}
	}
	if base[4] != '-' {
		return false
	}
	for _, c := range strings.TrimSuffix(base[5:], ".md") {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return false
		}
	}
	return true
}

func allowedMarkdown(p string) bool {
	switch p {
	case "AGENTS.md", "CLAUDE.md", "README.md", "docs/SPEC.md", "docs/status.md":
		return true
	}
	if isADR(p) {
		return true
	}
	parts := strings.Split(p, "/")
	switch {
	case len(parts) == 4 && parts[0] == ".agents" && parts[1] == "skills" && parts[3] == "SKILL.md":
		return true
	case len(parts) == 5 && parts[0] == ".agents" && parts[1] == "skills" && parts[3] == "references":
		return true
	case len(parts) == 3 && parts[0] == "acceptance" && parts[2] == "README.md":
		return true
	}
	return false
}

func (r *repo) checkAllowlist() {
	for _, f := range r.files {
		if strings.HasSuffix(f, ".md") && !allowedMarkdown(f) {
			r.addf("%s: Markdown outside the allowed tree (AGENTS.md lists it); fold it into an allowed document or delete it", f)
		}
	}
}

func (r *repo) checkBudgets() {
	for f, max := range lineBudgets {
		if r.tracked[f] {
			if n := countLines(r.read(f)); n > max {
				r.addf("%s: %d lines, budget %d", f, n, max)
			}
		}
	}
	if r.tracked["docs/SPEC.md"] {
		if n := len(r.read("docs/SPEC.md")); n > specMaxBytes {
			r.addf("docs/SPEC.md: %d bytes, budget %d", n, specMaxBytes)
		}
	}
	if r.tracked["docs/status.md"] {
		if n := len(r.read("docs/status.md")); n > statusMaxBytes {
			r.addf("docs/status.md: %d bytes, budget %d", n, statusMaxBytes)
		}
	}
	for _, f := range r.markdown() {
		switch {
		case isADR(f):
			text := r.read(f)
			if n := countNonBlankLines(text); n > adrMaxNonBlankLines {
				r.addf("%s: %d non-blank lines, budget %d", f, n, adrMaxNonBlankLines)
			}
			if n := len(text); n > adrMaxBytes {
				r.addf("%s: %d bytes, budget %d", f, n, adrMaxBytes)
			}
		case strings.HasSuffix(f, "/SKILL.md"):
			if n := countLines(r.read(f)); n > skillMaxLines {
				r.addf("%s: %d lines, budget %d", f, n, skillMaxLines)
			}
		case strings.HasPrefix(f, "acceptance/"):
			if n := countLines(r.read(f)); n > acceptanceReadmeMaxLines {
				r.addf("%s: %d lines, budget %d", f, n, acceptanceReadmeMaxLines)
			}
		}
	}
}

// adrNumbers maps each ADR number to its file.
func (r *repo) adrNumbers() map[string]string {
	out := map[string]string{}
	for _, f := range r.files {
		if isADR(f) {
			n := path.Base(f)[:4]
			if prev, dup := out[n]; dup {
				r.addf("%s: ADR number %s is also used by %s", f, n, prev)
			}
			out[n] = f
		}
	}
	return out
}

func (r *repo) checkADRs() {
	type heading struct {
		name string
		line int
	}
	for _, f := range r.files {
		if !isADR(f) {
			continue
		}
		lines := unfenced(r.read(f))
		var headings []heading
		for i, l := range lines {
			if strings.HasPrefix(l, "## ") {
				headings = append(headings, heading{name: strings.TrimSpace(l[3:]), line: i})
			} else if strings.HasPrefix(l, "### ") {
				r.addf("%s: subsection %q; keep only the sections %s", f, strings.TrimSpace(l[4:]), strings.Join(adrSections, ", "))
			}
		}
		got := make([]string, len(headings))
		for i, h := range headings {
			got[i] = h.name
		}
		if strings.Join(got, "\n") != strings.Join(adrSections, "\n") {
			r.addf("%s: sections %q, want exactly %q", f, got, adrSections)
			continue
		}
		for i, h := range headings {
			end := len(lines)
			if i+1 < len(headings) {
				end = headings[i+1].line
			}
			hasBody := false
			for _, l := range lines[h.line+1 : end] {
				if strings.TrimSpace(l) != "" {
					hasBody = true
					break
				}
			}
			if !hasBody {
				r.addf("%s: section ## %s is empty", f, h.name)
			}
		}
	}
}

func (r *repo) checkSkills() {
	for _, f := range r.files {
		parts := strings.Split(f, "/")
		if len(parts) != 4 || parts[0] != ".agents" || parts[1] != "skills" || parts[3] != "SKILL.md" {
			continue
		}
		text := r.read(f)
		if !strings.HasPrefix(text, "---\n") {
			r.addf("%s: must start with --- frontmatter", f)
			continue
		}
		front, _, ok := strings.Cut(text[4:], "\n---\n")
		if !ok {
			r.addf("%s: unterminated frontmatter", f)
			continue
		}
		keys := map[string]string{}
		for _, l := range strings.Split(front, "\n") {
			k, v, err := frontmatterLine(l)
			if err != "" {
				r.addf("%s: frontmatter line %q: %s", f, l, err)
				continue
			}
			if _, dup := keys[k]; dup {
				r.addf("%s: frontmatter key %q appears twice", f, k)
			}
			keys[k] = v
		}
		if len(keys) != 2 || keys["name"] == "" || keys["description"] == "" {
			r.addf("%s: frontmatter must hold exactly name and description", f)
		}
		r.checkFrontmatterYAML(f, front, keys)
		if keys["name"] != parts[2] {
			r.addf("%s: name %q must equal the directory name %q", f, keys["name"], parts[2])
		}
		if !strings.HasPrefix(keys["description"], "Use when ") {
			r.addf("%s: description must start \"Use when \"", f)
		}
	}
}

// checkFrontmatterYAML decodes the frontmatter as a skill loader does and
// requires a mapping whose every value is a string scalar equal to the value
// the line rules read. A plain null, true or 123 passes the line rules but
// decodes as another type, so the loader would not see the name or description.
func (r *repo) checkFrontmatterYAML(f, front string, keys map[string]string) {
	var doc yaml.Node
	if err := yaml.Unmarshal([]byte(front), &doc); err != nil {
		r.addf("%s: frontmatter is not valid YAML: %v", f, err)
		return
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		r.addf("%s: frontmatter must be one YAML mapping", f)
		return
	}
	m := doc.Content[0].Content
	for i := 0; i+1 < len(m); i += 2 {
		k, v := m[i], m[i+1]
		if v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
			r.addf("%s: frontmatter %s must be a YAML string, got %s; quote it", f, k.Value, v.Tag)
			continue
		}
		if want, ok := keys[k.Value]; ok && v.Value != want {
			r.addf("%s: frontmatter %s reads %q in YAML, not %q", f, k.Value, v.Value, want)
		}
	}
}

// frontmatterLine parses one "key: value" line of skill frontmatter under the
// YAML rules a skill loader applies, and returns the problem, if any. Only the
// flat subset skills need is accepted: an unindented key, then a plain,
// single-quoted or double-quoted scalar on the same line. A plain scalar
// containing ": " or " #", or opening with an indicator, does not parse as one
// string in YAML, so the loader would drop the skill or read a different value.
func frontmatterLine(l string) (key, value, problem string) {
	k, v, ok := strings.Cut(l, ":")
	if !ok {
		return "", "", "not key: value"
	}
	if k == "" || strings.TrimSpace(k) != k {
		return "", "", "key must be unindented and non-empty"
	}
	for _, c := range k {
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '_' && c != '-' {
			return "", "", "key must be lowercase letters, digits, - or _"
		}
	}
	if v != "" && v[0] != ' ' {
		return "", "", "a space must follow the key's colon"
	}
	v = strings.TrimSpace(v)
	if strings.ContainsRune(v, '\t') {
		return "", "", "tab in value"
	}
	switch {
	case v == "":
		return k, "", ""
	case v[0] == '"':
		inner := v[1:]
		if len(v) < 2 || !strings.HasSuffix(inner, `"`) {
			return "", "", "unterminated double-quoted value"
		}
		inner = strings.TrimSuffix(inner, `"`)
		if strings.ContainsAny(inner, "\"\\") {
			return "", "", "double-quoted value may not contain quotes or backslashes"
		}
		return k, inner, ""
	case v[0] == '\'':
		inner := v[1:]
		if len(v) < 2 || !strings.HasSuffix(inner, "'") {
			return "", "", "unterminated single-quoted value"
		}
		inner = strings.TrimSuffix(inner, "'")
		if strings.Contains(strings.ReplaceAll(inner, "''", ""), "'") {
			return "", "", "a quote inside a single-quoted value must be doubled"
		}
		return k, strings.ReplaceAll(inner, "''", "'"), ""
	case strings.ContainsRune("-?:,[]{}#&*!|>%@`", rune(v[0])):
		return "", "", "plain value starts with a YAML indicator; quote it"
	case strings.Contains(v, ": ") || strings.HasSuffix(v, ":"):
		return "", "", "plain value contains \": \"; quote it or use a comma"
	case strings.Contains(v, " #"):
		return "", "", "plain value contains \" #\", which starts a YAML comment; quote it"
	}
	return k, v, ""
}

func (r *repo) checkStatus() {
	if !r.tracked["docs/status.md"] {
		return
	}
	var got []string
	for _, l := range unfenced(r.read("docs/status.md")) {
		if strings.HasPrefix(l, "## ") {
			got = append(got, strings.TrimSpace(l[3:]))
		} else if strings.HasPrefix(l, "### ") {
			r.addf("docs/status.md: subsection %q; keep only the sections %s", strings.TrimSpace(l[4:]), strings.Join(statusSections, ", "))
		}
	}
	if strings.Join(got, "\n") != strings.Join(statusSections, "\n") {
		r.addf("docs/status.md: sections %q, want exactly %q", got, statusSections)
	}
}

// fenceOpen reports whether a line opens a CommonMark code fence: up to three
// spaces, then a run of at least three backticks or tildes (a backtick fence's
// info string holds no backtick). It returns the marker and its length.
func fenceOpen(l string) (marker byte, n int, ok bool) {
	t := strings.TrimLeft(l, " ")
	if len(l)-len(t) > 3 || t == "" || (t[0] != '`' && t[0] != '~') {
		return 0, 0, false
	}
	for n < len(t) && t[n] == t[0] {
		n++
	}
	if n < 3 || (t[0] == '`' && strings.IndexByte(t[n:], '`') >= 0) {
		return 0, 0, false
	}
	return t[0], n, true
}

// fenceCloses reports whether a line closes a fence opened with marker x n: the
// same character, at least as many, and nothing after it but spaces.
func fenceCloses(l string, marker byte, n int) bool {
	t := strings.TrimLeft(l, " ")
	if len(l)-len(t) > 3 {
		return false
	}
	k := 0
	for k < len(t) && t[k] == marker {
		k++
	}
	return k >= n && strings.TrimSpace(t[k:]) == ""
}

// unfenced returns the lines of a Markdown text with every fenced block line,
// fences included, blanked, so examples inside a fence never count as
// definitions, headings, references or links. Line numbers are kept. A fence
// closes only on its own marker character with at least its opening length.
func unfenced(text string) []string {
	lines, _ := fenceScan(text)
	return lines
}

// unquote strips the blockquote markers of a line (each up to three spaces, a
// ">" and one optional space) and returns how many it stripped and the rest.
func unquote(l string) (depth int, rest string) {
	for {
		t := strings.TrimLeft(l, " ")
		if len(l)-len(t) > 3 || !strings.HasPrefix(t, ">") {
			return depth, l
		}
		l = strings.TrimPrefix(t[1:], " ")
		depth++
	}
}

// fenceScan is unfenced plus the 1-based line of a fence left open at the end,
// or 0. A fence inside a blockquote is read after its quote markers and closes
// when its quote ends, as CommonMark has it.
func fenceScan(text string) ([]string, int) {
	lines := strings.Split(text, "\n")
	var marker byte
	n, open, quote := 0, 0, 0
	for i, l := range lines {
		depth, body := unquote(l)
		if open != 0 {
			if depth >= quote {
				if depth == quote && fenceCloses(body, marker, n) {
					open = 0
				}
				lines[i] = ""
				continue
			}
			// The quote holding the fence ended on this line, and the fence with it.
			open = 0
		}
		if m, k, ok := fenceOpen(body); ok {
			marker, n, open, quote = m, k, i+1, depth
			lines[i] = ""
		}
	}
	return lines, open
}

func (r *repo) checkFences() {
	for _, f := range r.markdown() {
		if _, open := fenceScan(r.read(f)); open > 0 {
			r.addf("%s:%d: fenced block never closes", f, open)
		}
	}
}

// codeSpans returns the inline code spans of a Markdown text, with the line
// each starts on. Fenced blocks are skipped.
func codeSpans(text string) (spans []string, lines []int) {
	for i, l := range unfenced(text) {
		for {
			start := strings.IndexByte(l, '`')
			if start < 0 {
				break
			}
			n := 0
			for start+n < len(l) && l[start+n] == '`' {
				n++
			}
			fence := l[start : start+n]
			rest := l[start+n:]
			end := strings.Index(rest, fence)
			if end < 0 {
				break
			}
			spans = append(spans, strings.TrimSpace(rest[:end]))
			lines = append(lines, i+1)
			l = rest[end+n:]
		}
	}
	return spans, lines
}

// refDefinition parses a reference-style link definition ("[label]: target")
// on one line. split reports a definition whose target is not on its line,
// which CommonMark allows but this check does not follow.
func refDefinition(l string) (target string, ok, split bool) {
	t := strings.TrimLeft(l, " ")
	if len(l)-len(t) > 3 || !strings.HasPrefix(t, "[") {
		return "", false, false
	}
	j := strings.Index(t, "]:")
	if j <= 1 {
		return "", false, false
	}
	rest := strings.TrimSpace(t[j+2:])
	if rest == "" {
		return "", true, true
	}
	target, _, _ = strings.Cut(rest, " ")
	return strings.TrimSuffix(strings.TrimPrefix(target, "<"), ">"), true, false
}

// links returns the targets of inline Markdown links and of reference-style
// link definitions ("[label]: target"), with their lines, and the lines of
// definitions and inline destinations split across lines, which CommonMark
// allows but this check does not follow. Code spans and fenced blocks are not
// links; blockquote markers are stripped first.
func links(text string) (targets []string, lines []int, splitRefs, splitInline []int) {
	for i, l := range unfenced(text) {
		_, l = unquote(l)
		l = withoutCodeSpans(l)
		if target, ok, isSplit := refDefinition(l); ok {
			if isSplit {
				splitRefs = append(splitRefs, i+1)
			} else {
				targets = append(targets, target)
				lines = append(lines, i+1)
			}
			continue
		}
		for {
			j := strings.Index(l, "](")
			if j < 0 {
				break
			}
			rest := l[j+2:]
			end := strings.IndexByte(rest, ')')
			if end < 0 {
				splitInline = append(splitInline, i+1)
				break
			}
			targets = append(targets, rest[:end])
			lines = append(lines, i+1)
			l = rest[end+1:]
		}
	}
	return targets, lines, splitRefs, splitInline
}

// withoutCodeSpans drops the inline code spans of one line.
func withoutCodeSpans(l string) string {
	var b strings.Builder
	for {
		start := strings.IndexByte(l, '`')
		if start < 0 {
			break
		}
		n := 0
		for start+n < len(l) && l[start+n] == '`' {
			n++
		}
		end := strings.Index(l[start+n:], l[start:start+n])
		if end < 0 {
			break
		}
		b.WriteString(l[:start])
		l = l[start+n+end+n:]
	}
	b.WriteString(l)
	return b.String()
}

// anchors returns the fragment ids GitHub gives the headings of a Markdown
// text: lowercased, punctuation other than "-" and "_" dropped, spaces turned
// into "-", and "-1", "-2" … appended to repeats.
func anchors(text string) map[string]bool {
	out := map[string]bool{}
	seen := map[string]int{}
	for _, l := range unfenced(text) {
		t := strings.TrimLeft(l, "#")
		if t == l || len(l)-len(t) > 6 || (t != "" && t[0] != ' ') {
			continue
		}
		var b strings.Builder
		for _, c := range strings.ToLower(strings.TrimSpace(t)) {
			switch {
			case c == ' ':
				b.WriteByte('-')
			case c == '-' || c == '_' || unicode.IsLetter(c) || unicode.IsDigit(c):
				b.WriteRune(c)
			}
		}
		id := b.String()
		if n := seen[id]; n > 0 {
			out[fmt.Sprintf("%s-%d", id, n)] = true
		} else {
			out[id] = true
		}
		seen[id]++
	}
	return out
}

// checkedExtensions mark a code span as a file reference whatever directory
// it names, so a path under a deleted top-level directory is still checked.
var checkedExtensions = map[string]bool{
	".go": true, ".md": true, ".json": true, ".sql": true, ".py": true, ".sh": true,
	".toml": true, ".yml": true, ".yaml": true, ".mod": true,
}

// repoPath reports whether a code span names a path in this repository and
// returns it normalized. A span is a repo path when it has no spaces or
// placeholder characters and either starts with a top-level tracked name
// followed by a slash, or is a relative path with a slash ending in a checked
// file extension or a known extensionless file name, or names a Markdown or a
// known extensionless file.
func (r *repo) repoPath(s string) (string, bool) {
	if s == "" || strings.ContainsAny(s, " \t<>*{}$~|=\"'()[],;?#@") || strings.Contains(s, "://") {
		return "", false
	}
	s = strings.TrimPrefix(s, "./")
	if i := strings.LastIndexByte(s, ':'); i > 0 {
		if digits(s[i+1:]) {
			s = s[:i]
		} else {
			return "", false
		}
	}
	first, _, hasSlash := strings.Cut(s, "/")
	s = strings.TrimSuffix(s, "/...")
	s = strings.TrimSuffix(s, "/")
	base := path.Base(s)
	if hasSlash && r.top[first] {
		return s, true
	}
	if hasSlash && first != "" && first != ".." && (checkedExtensions[path.Ext(s)] || extensionlessFiles[base]) {
		return s, true
	}
	if !hasSlash && (strings.HasSuffix(s, ".md") || extensionlessFiles[s]) {
		return s, true
	}
	return "", false
}

func digits(s string) bool {
	if s == "" {
		return false
	}
	for _, c := range s {
		if c < '0' || c > '9' {
			return false
		}
	}
	return true
}

func (r *repo) checkReferences() {
	for _, f := range r.markdown() {
		text := r.read(f)
		spans, lines := codeSpans(text)
		for i, s := range spans {
			// A path resolves from the repository root or, as a skill's
			// `references/…` does, from the document's own directory.
			if p, ok := r.repoPath(s); ok && !r.exists(p) && !r.exists(path.Join(path.Dir(f), p)) {
				r.addf("%s:%d: `%s` does not exist in the repository", f, lines[i], s)
			}
		}
		targets, tl, splitRefs, splitInline := links(text)
		for _, l := range splitRefs {
			r.addf("%s:%d: reference definition has no target on its line; keep \"[label]: target\" on one line", f, l)
		}
		for _, l := range splitInline {
			r.addf("%s:%d: inline link destination does not close on the line of its \"](\"; keep \"](target)\" on one line", f, l)
		}
		for i, t := range targets {
			if t == "" || strings.Contains(t, "://") || strings.HasPrefix(t, "mailto:") {
				continue
			}
			file, frag, _ := strings.Cut(t, "#")
			p := f
			if file != "" {
				p = path.Clean(path.Join(path.Dir(f), file))
				if !r.exists(p) {
					r.addf("%s:%d: link target %s does not exist", f, tl[i], file)
					continue
				}
			}
			if frag != "" && strings.HasSuffix(p, ".md") && r.tracked[p] && !anchors(r.read(p))[frag] {
				r.addf("%s:%d: link fragment #%s has no matching heading in %s", f, tl[i], frag, p)
			}
		}
	}
}

func isAlnum(b byte) bool {
	return b >= '0' && b <= '9' || b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b == '_'
}

// citations returns every id with the given prefix in text: the prefix must
// not follow a letter, digit or hyphen and must be followed by at least one
// digit. Lowercase letters right after the digits belong to the id (G-1a).
func citations(text, prefix string) []string {
	var out []string
	for _, c := range citationsAt(text, prefix) {
		out = append(out, c.id)
	}
	return out
}

type citation struct {
	id string
	at int
}

// citationsAt is citations with the byte offset of each id.
func citationsAt(text, prefix string) []citation {
	var out []citation
	for i := 0; ; {
		j := strings.Index(text[i:], prefix)
		if j < 0 {
			return out
		}
		at := i + j
		end := at + len(prefix)
		k := end
		for k < len(text) && text[k] >= '0' && text[k] <= '9' {
			k++
		}
		if k > end {
			for k < len(text) && text[k] >= 'a' && text[k] <= 'z' {
				k++
			}
		}
		if k > end && (at == 0 || !isAlnum(text[at-1]) && text[at-1] != '-') && (k == len(text) || !isAlnum(text[k])) {
			out = append(out, citation{id: text[at:k], at: at})
		}
		i = end
	}
}

// siblingQualifier marks an id of the hostres repository ("hostres FR-n"),
// which Faro's documents cite when they map a dependency; it is not Faro's.
const siblingQualifier = "hostres "

// isID reports whether s is exactly one id with one of the prefixes.
func isID(s string, prefixes []string) bool {
	for _, p := range prefixes {
		if c := citations(s, p); len(c) == 1 && c[0] == s {
			return true
		}
	}
	return false
}

// adrCitations returns every "ADR NNNN" in text as the four-digit number.
func adrCitations(text string) []string {
	var out []string
	for i := 0; ; {
		j := strings.Index(text[i:], "ADR ")
		if j < 0 {
			return out
		}
		at := i + j + len("ADR ")
		if at+4 <= len(text) && digits(text[at:at+4]) && (at+4 == len(text) || !isAlnum(text[at+4])) {
			out = append(out, text[at:at+4])
		}
		i = at
	}
}

// definitions collects the ids the spec defines (list items that open with a
// bold id, "- **INV-4** ...") and the failure register rows of the
// failure-triage skill ("| X-3 | ..."). A bold list item that opens with
// anything but one id defines nothing, and one whose bold never closes is a
// problem: Markdown would not render it as a definition.
func (r *repo) definitions() map[string]bool {
	defs := map[string]bool{}
	define := func(f string, line int, id string) {
		if defs[id] {
			r.addf("%s:%d: %s is defined twice", f, line, id)
		}
		defs[id] = true
	}
	if r.tracked["docs/SPEC.md"] {
		for i, l := range unfenced(r.read("docs/SPEC.md")) {
			if strings.HasPrefix(l, "- **") {
				id, _, closed := strings.Cut(l[len("- **"):], "**")
				switch {
				case !closed:
					r.addf("docs/SPEC.md:%d: bold list item never closes its **", i+1)
				case isID(id, defined):
					define("docs/SPEC.md", i+1, id)
				}
			}
		}
	}
	for _, f := range r.markdown() {
		if !strings.HasPrefix(f, registerDir) {
			continue
		}
		for i, l := range unfenced(r.read(f)) {
			if strings.HasPrefix(l, "| X-") {
				id, _, _ := strings.Cut(l[len("| "):], " ")
				define(f, i+1, id)
			}
		}
	}
	return defs
}

// citingTexts returns, for every file that can cite ids, the text to scan:
// comments for Go files, the whole file otherwise.
func (r *repo) citingTexts() map[string]string {
	out := map[string]string{}
	for _, f := range r.files {
		switch {
		case strings.HasSuffix(f, ".go"):
			var b strings.Builder
			for _, c := range r.goComments(f) {
				b.WriteString(c.text)
				b.WriteByte('\n')
			}
			out[f] = b.String()
		case textExtensions[path.Ext(f)] || path.Base(f) == "Makefile":
			// The vendored hostres contract cites hostres's own ids.
			if strings.HasPrefix(f, vendoredDir) || strings.HasSuffix(f, ".md") && !allowedMarkdown(f) {
				continue
			}
			out[f] = r.read(f)
		}
	}
	return out
}

func (r *repo) checkCitations(defs map[string]bool) {
	adrs := r.adrNumbers()
	texts := r.citingTexts()
	for _, f := range r.files {
		text, ok := texts[f]
		if !ok {
			continue
		}
		prefixes := specPrefixes
		if strings.HasSuffix(f, ".md") || strings.HasSuffix(f, ".go") {
			prefixes = append(append([]string(nil), specPrefixes...), scenarioPrefixes...)
		}
		missing := map[string]bool{}
		for _, p := range prefixes {
			for _, c := range citationsAt(text, p) {
				if !defs[c.id] && !strings.HasSuffix(text[:c.at], siblingQualifier) {
					missing[c.id] = true
				}
			}
		}
		for _, n := range adrCitations(text) {
			if _, ok := adrs[n]; !ok {
				missing["ADR "+n] = true
			}
		}
		if strings.HasSuffix(f, ".md") {
			for _, id := range citations(text, "D-") {
				r.addf("%s: cites retired decision id %s; cite an ADR or state the rule", f, id)
			}
			if ids := citations(text, "ADR-"); len(ids) > 0 {
				r.addf("%s: cites %s; write ADR NNNN", f, ids[0])
			}
		}
		for _, id := range sortedKeys(missing) {
			r.addf("%s: cites %s, which is not defined", f, id)
		}
	}
}

type comment struct {
	line int
	text string
}

func (r *repo) goComments(f string) []comment {
	src := []byte(r.read(f))
	fset := token.NewFileSet()
	file := fset.AddFile(f, fset.Base(), len(src))
	var s scanner.Scanner
	s.Init(file, src, nil, scanner.ScanComments)
	var out []comment
	for {
		pos, tok, lit := s.Scan()
		if tok == token.EOF {
			return out
		}
		if tok == token.COMMENT {
			out = append(out, comment{line: fset.Position(pos).Line, text: lit})
		}
	}
}

func isTestGoFile(f string) bool {
	return strings.HasSuffix(f, "_test.go") || strings.HasPrefix(f, "acceptance/")
}

// hasProcessToken reports whether text contains a case-insensitive token
// opening with kw at a word boundary.
func hasProcessToken(text, kw string) bool {
	lower := strings.ToLower(text)
	for i := 0; ; {
		j := strings.Index(lower[i:], kw)
		if j < 0 {
			return false
		}
		at := i + j
		if at == 0 || !isAlnum(lower[at-1]) {
			return true
		}
		i = at + len(kw)
	}
}

// roundCitations returns every case-insensitive "round <digits>" token in text.
func roundCitations(text string) []string {
	lower := strings.ToLower(text)
	var out []string
	const kw = "round "
	for i := 0; ; {
		j := strings.Index(lower[i:], kw)
		if j < 0 {
			return out
		}
		at := i + j
		end := at + len(kw)
		k := end
		for k < len(lower) && lower[k] >= '0' && lower[k] <= '9' {
			k++
		}
		if k > end && (at == 0 || !isAlnum(lower[at-1])) && (k == len(lower) || !isAlnum(lower[k])) {
			out = append(out, lower[at:k])
		}
		i = end
	}
}

func (r *repo) checkGoComments() {
	for _, f := range r.files {
		if !strings.HasSuffix(f, ".go") {
			continue
		}
		nonTest := !isTestGoFile(f)
		for _, c := range r.goComments(f) {
			var bad []string
			for _, s := range forbiddenInComments {
				if strings.Contains(c.text, s) {
					bad = append(bad, s)
				}
			}
			if len(citations(c.text, "D-")) > 0 {
				bad = append(bad, "a decision id")
			}
			// Requirement ids (FR-n, and NFR-n, which contains it) stay in the
			// spec; a comment cites an invariant or an ADR instead. ADR-NNNN
			// was the retired ADR series.
			for _, p := range []string{"FR-", "NFR-", "ADR-"} {
				if ids := citations(c.text, p); len(ids) > 0 {
					bad = append(bad, ids[0])
				}
			}
			// Process ids (defect ids, acceptance-criterion ids, hotfix labels,
			// review round numbers) never belong in non-test code comments.
			if nonTest {
				for _, p := range []string{"K-", "AC-"} {
					if ids := citations(c.text, p); len(ids) > 0 {
						bad = append(bad, ids[0])
					}
				}
				if hasProcessToken(c.text, "kfix") {
					bad = append(bad, "kfix")
				}
				if ids := roundCitations(c.text); len(ids) > 0 {
					bad = append(bad, ids[0])
				}
			}
			if len(bad) > 0 {
				r.addf("%s:%d: comment cites %s; comments explain why and may cite only INV-n, ADR NNNN, S-n, scenario ids or X-n", f, c.line, strings.Join(bad, ", "))
			}
		}
	}
}

// isTestFunc reports whether fn is a test the go tool runs: a top-level,
// non-generic func named Test or Test followed by a rune that is not a
// lowercase letter, taking exactly one *testing.T and returning nothing.
// testing is the file's name for the "testing" import ("." for a dot import,
// "" when the file does not import it).
func isTestFunc(fn *ast.FuncDecl, testing string) bool {
	name := fn.Name.Name
	if testing == "" || fn.Recv != nil || !strings.HasPrefix(name, "Test") || fn.Type.TypeParams != nil {
		return false
	}
	if rest := name[len("Test"):]; rest != "" {
		if c, _ := utf8.DecodeRuneInString(rest); unicode.IsLower(c) {
			return false
		}
	}
	if fn.Type.Results != nil && len(fn.Type.Results.List) > 0 {
		return false
	}
	params := fn.Type.Params.List
	if len(params) != 1 || len(params[0].Names) > 1 {
		return false
	}
	star, ok := params[0].Type.(*ast.StarExpr)
	if !ok {
		return false
	}
	if testing == "." {
		id, ok := star.X.(*ast.Ident)
		return ok && id.Name == "T"
	}
	sel, ok := star.X.(*ast.SelectorExpr)
	if !ok || sel.Sel.Name != "T" {
		return false
	}
	pkg, ok := sel.X.(*ast.Ident)
	return ok && pkg.Name == testing
}

// testingName returns the name a file gives its "testing" import, "." for a
// dot import, or "" when it has none usable.
func testingName(file *ast.File) string {
	for _, imp := range file.Imports {
		if imp.Path.Value != `"testing"` {
			continue
		}
		if imp.Name == nil {
			return "testing"
		}
		if imp.Name.Name != "_" {
			return imp.Name.Name
		}
	}
	return ""
}

// testCitations returns the invariants cited in the doc comment or body of a
// test function of a _test.go file. A citation elsewhere in the file, such as
// the package comment or a helper, proves nothing by itself, and neither does
// one in a test with an empty body. Whether the test's assertions prove the
// invariant is for review; this checks only where the citation sits.
func (r *repo) testCitations(f string) []string {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, f, r.read(f), parser.ParseComments)
	if err != nil {
		r.addf("%s: %v", f, err)
		return nil
	}
	testing := testingName(file)
	var out []string
	for _, d := range file.Decls {
		fn, ok := d.(*ast.FuncDecl)
		if !ok || !isTestFunc(fn, testing) || fn.Body == nil || len(fn.Body.List) == 0 {
			continue
		}
		start, end := fn.Pos(), fn.End()
		if fn.Doc != nil {
			start = fn.Doc.Pos()
		}
		for _, g := range file.Comments {
			if g.Pos() >= start && g.End() <= end {
				out = append(out, citations(g.Text(), "INV-")...)
			}
		}
	}
	return out
}

// gateBuilds reports whether make check compiles a test file: the go tool
// skips testdata, "_" and "." directories and nested modules, and the gate
// runs with the default build tags and CGO_ENABLED=0.
func (r *repo) gateBuilds(f string) bool {
	dir := path.Dir(f)
	for d := dir; d != "."; d = path.Dir(d) {
		b := path.Base(d)
		if b == "testdata" || strings.HasPrefix(b, "_") || strings.HasPrefix(b, ".") || r.tracked[d+"/go.mod"] {
			return false
		}
	}
	ctxt := build.Default
	ctxt.CgoEnabled = false
	ok, err := ctxt.MatchFile(filepath.Join(r.root, filepath.FromSlash(dir)), path.Base(f))
	if err != nil {
		r.addf("%s: %v", f, err)
		return false
	}
	return ok
}

func (r *repo) checkInvariantCoverage(defs map[string]bool) {
	cited := map[string]bool{}
	for _, f := range r.files {
		if !strings.HasSuffix(f, "_test.go") || !r.gateBuilds(f) {
			continue
		}
		for _, id := range r.testCitations(f) {
			cited[id] = true
		}
	}
	for _, id := range sortedKeys(defs) {
		if strings.HasPrefix(id, "INV-") && !cited[id] {
			r.addf("docs/SPEC.md: %s is not cited by any test function make check runs; add // %s to the doc comment or body of a test that proves it", id, id)
		}
	}
}

func (r *repo) checkSkillsLink() {
	switch {
	case !r.tracked[skillsLink]:
		r.addf("%s: not tracked by git; commit the symlink", skillsLink)
	case r.link.Mode != "120000":
		r.addf("%s: the index records mode %s, not a symlink (120000); stage the symlink", skillsLink, r.link.Mode)
	case r.link.Target != skillsLinkTarget:
		r.addf("%s: the index records target %q, want %s; stage the symlink", skillsLink, r.link.Target, skillsLinkTarget)
	}
	name := filepath.Join(r.root, filepath.FromSlash(skillsLink))
	fi, err := os.Lstat(name)
	if err != nil {
		r.addf("%s: missing; it must be a symlink to %s", skillsLink, skillsLinkTarget)
		return
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		r.addf("%s: must be a symlink to %s", skillsLink, skillsLinkTarget)
		return
	}
	if target, err := os.Readlink(name); err != nil || target != skillsLinkTarget {
		r.addf("%s: points to %q, want %s", skillsLink, target, skillsLinkTarget)
		return
	}
	if fi, err := os.Stat(name); err != nil || !fi.IsDir() {
		r.addf("%s: does not resolve to a directory", skillsLink)
	}
}

func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
