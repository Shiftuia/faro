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
)

const (
	acceptanceReadmeMaxLines = 60
	decisionsDoc             = "openspec/decisions.md"
	statusDoc                = "docs/status.md"
	vendoredDir              = "contracts/hostres/"
)

// Byte budgets of the agent-facing documents read on every task.
var byteBudgets = map[string]int{
	"AGENTS.md":  6000,
	decisionsDoc: 5000,
	statusDoc:    15000,
}

var lineBudgets = map[string]int{
	"AGENTS.md": 100,
	"README.md": 30,
	statusDoc:   150,
}

var requiredDocs = []string{"AGENTS.md", "CLAUDE.md", "README.md", statusDoc, decisionsDoc, openspecConfig}

var statusSections = []string{"Next", "Known defects", "Not verified"}

// Retired homes of documentation: behaviour lives only in the capability specs
// and decisions only in the decision log, so neither the old specification,
// ADR files nor repo skills (and their symlink) may come back, tracked or not.
var retiredPaths = []string{"docs/SPEC.md", "docs/decisions", ".agents/skills", ".claude/skills"}

// Go comments point at stable ids, never at document paths, sections or the
// retired documents.
var forbiddenInComments = []string{
	"docs/", "SPEC", "§", "decisions.md", "ARCHITECTURE", "INVARIANTS", "exotic-failures", "specs/", "openspec/",
}

// Requirement ids are defined by requirement headings and checked in every
// text file.
var specPrefixes = []string{"INV-", "FR-", "NFR-"}

// Scenario ids (G-1a, L-3b, R-9, P-1) and residual ids (X-n) are defined by
// scenario headings and AND clauses, and checked in Markdown and Go comments
// only: the frozen migration and old config comments still carry review ids
// of the same shape, and their bytes are kept.
var scenarioPrefixes = []string{"G-", "L-", "R-", "P-", "X-"}

// Non-Go files whose text is scanned for id citations.
var textExtensions = map[string]bool{
	".md": true, ".json": true, ".sql": true, ".py": true, ".sh": true,
	".yml": true, ".yaml": true, ".toml": true,
}

// Extensionless file names that a code span names as a repo path.
var extensionlessFiles = map[string]bool{
	"Makefile": true, "Dockerfile": true, "LICENSE": true, "CODEOWNERS": true, "Containerfile": true,
}

type repo struct {
	root     string
	files    []string
	tracked  map[string]bool
	dirs     map[string]bool
	top      map[string]bool
	basename map[string]bool
	suffixes map[string]bool
	cache    map[string]string
	problems []string
	warnings []string
}

func newRepo(root string, files []string) *repo {
	r := &repo{
		root:     root,
		files:    append([]string(nil), files...),
		tracked:  map[string]bool{},
		dirs:     map[string]bool{},
		top:      map[string]bool{},
		basename: map[string]bool{},
		suffixes: map[string]bool{},
		cache:    map[string]string{},
	}
	sort.Strings(r.files)
	for _, f := range r.files {
		r.tracked[f] = true
		r.top[strings.SplitN(f, "/", 2)[0]] = true
		r.basename[path.Base(f)] = true
		for d := path.Dir(f); d != "."; d = path.Dir(d) {
			r.dirs[d] = true
		}
	}
	for _, p := range append(append([]string(nil), r.files...), sortedKeys(r.dirs)...) {
		for i := 0; i < len(p); i++ {
			if p[i] == '/' {
				r.suffixes[p[i+1:]] = true
			}
		}
	}
	return r
}

// Check runs every rule against the files of the git index (slash-separated,
// relative to root) and returns the problems found and the warnings, sorted.
func Check(root string, files []string) (problems, warnings []string) {
	r := newRepo(root, files)
	r.checkRequired()
	r.checkAllowlist()
	r.checkRetired()
	r.checkOpenSpec()
	r.checkBudgets()
	r.checkStatus()
	r.checkFences()
	r.checkReferences()
	defs := r.definitions()
	r.checkCitations(defs)
	r.checkPreservedIDs()
	r.checkTestNames()
	r.checkGoComments()
	r.checkInvariantCoverage(defs)
	sort.Strings(r.problems)
	sort.Strings(r.warnings)
	return r.problems, r.warnings
}

func (r *repo) addf(format string, args ...any) {
	r.problems = append(r.problems, fmt.Sprintf(format, args...))
}

func (r *repo) warnf(format string, args ...any) {
	r.warnings = append(r.warnings, fmt.Sprintf(format, args...))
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

func isAcceptanceReadme(p string) bool {
	parts := strings.Split(p, "/")
	return len(parts) == 3 && parts[0] == "acceptance" && parts[2] == "README.md"
}

func allowedMarkdown(p string) bool {
	switch p {
	case "AGENTS.md", "CLAUDE.md", "README.md", statusDoc, decisionsDoc:
		return true
	}
	return isCapabilitySpec(p) || isOpenSpecChangeMarkdown(p) || isAcceptanceReadme(p)
}

func (r *repo) checkAllowlist() {
	for _, f := range r.files {
		if strings.HasSuffix(f, ".md") && !allowedMarkdown(f) && !underRetired(f) {
			r.addf("%s: Markdown outside the allowed tree (AGENTS.md lists it); fold it into an allowed document or delete it", f)
		}
	}
}

func underRetired(p string) bool {
	for _, rp := range retiredPaths {
		if p == rp || strings.HasPrefix(p, rp+"/") {
			return true
		}
	}
	return false
}

// checkRetired fails on any tracked file under a retired path and on the path
// itself in the work tree, so an untracked skills directory or symlink that
// agent tooling would still load is caught too.
func (r *repo) checkRetired() {
	for _, p := range retiredPaths {
		found := r.tracked[p]
		for _, f := range r.files {
			if strings.HasPrefix(f, p+"/") {
				found = true
				break
			}
		}
		if !found {
			if _, err := os.Lstat(filepath.Join(r.root, filepath.FromSlash(p))); err == nil {
				found = true
			}
		}
		if found {
			r.addf("%s: retired; behaviour lives in openspec/specs/<capability>/spec.md and decisions in %s", p, decisionsDoc)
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
	for f, max := range byteBudgets {
		if r.tracked[f] {
			if n := len(r.read(f)); n > max {
				r.addf("%s: %d bytes, budget %d", f, n, max)
			}
		}
	}
	for _, f := range r.markdown() {
		if isAcceptanceReadme(f) {
			if n := countLines(r.read(f)); n > acceptanceReadmeMaxLines {
				r.addf("%s: %d lines, budget %d", f, n, acceptanceReadmeMaxLines)
			}
		}
	}
}

// checkStatus keeps the three sections and names results, never the change
// folder that produced them: a change folder is deleted when it is archived.
func (r *repo) checkStatus() {
	if !r.tracked[statusDoc] {
		return
	}
	text := r.read(statusDoc)
	var got []string
	for i, l := range unfenced(text) {
		switch {
		case strings.HasPrefix(l, "## "):
			got = append(got, strings.TrimSpace(l[3:]))
		case strings.HasPrefix(l, "### "):
			r.addf("%s: subsection %q; keep only the sections %s", statusDoc, strings.TrimSpace(l[4:]), strings.Join(statusSections, ", "))
		}
		if strings.Contains(l, "openspec/changes/") {
			r.addf("%s:%d: names a change folder; name the result (a requirement or a behaviour) instead", statusDoc, i+1)
		}
	}
	if strings.Join(got, "\n") != strings.Join(statusSections, "\n") {
		r.addf("%s: sections %q, want exactly %q", statusDoc, got, statusSections)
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
// definitions, headings, references or links. Line numbers are kept.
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
// link definitions, with their lines, and the lines of definitions and inline
// destinations split across lines. Code spans and fenced blocks are not links;
// blockquote markers are stripped first.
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
// file extension, a known extensionless file name or a tracked file's base
// name, or names a Markdown or a known extensionless file.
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
	if hasSlash && first != "" && first != ".." && (checkedExtensions[path.Ext(s)] || extensionlessFiles[base] || r.basename[base]) {
		return s, true
	}
	if !hasSlash && (strings.HasSuffix(s, ".md") || extensionlessFiles[s]) {
		return s, true
	}
	return "", false
}

// resolves reports whether a relative path names a tracked file or directory
// the way Go import paths and repo paths are read: from the repository root,
// from the citing document's directory, or as the tail of a deeper path (a
// spec may name `static/x.js` for `ui/static/x.js`).
func (r *repo) resolves(p, from string) bool {
	return r.exists(p) || r.exists(path.Join(path.Dir(from), p)) || r.suffixes[p]
}

// stale reports whether a missing target of an acceptance README is a retired
// document: the acceptance author owns those READMEs, so the reference is a
// warning for them, not a failure of this run.
func stale(f, target string) bool {
	return isAcceptanceReadme(f) && (underRetired(target) || underRetired(path.Clean(path.Join(path.Dir(f), target))))
}

func (r *repo) checkReferences() {
	for _, f := range r.markdown() {
		text := r.read(f)
		spans, lines := codeSpans(text)
		for i, s := range spans {
			p, ok := r.repoPath(s)
			switch {
			case !ok || r.resolves(p, f):
			case stale(f, p):
				r.warnf("%s:%d: `%s` is retired; the acceptance author updates this README", f, lines[i], s)
			default:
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
					if stale(f, file) {
						r.warnf("%s:%d: link target %s is retired; the acceptance author updates this README", f, tl[i], file)
					} else {
						r.addf("%s:%d: link target %s does not exist", f, tl[i], file)
					}
					continue
				}
			}
			if frag != "" && strings.HasSuffix(p, ".md") && r.tracked[p] && !anchors(r.read(p))[frag] {
				r.addf("%s:%d: link fragment #%s has no matching heading in %s", f, tl[i], frag, p)
			}
		}
	}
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

// ids returns the ids of every prefix in text, skipping a sibling's.
func ids(text string, prefixes []string) []string {
	var out []string
	for _, p := range prefixes {
		for _, c := range citationsAt(text, p) {
			if !strings.HasSuffix(text[:c.at], siblingQualifier) {
				out = append(out, c.id)
			}
		}
	}
	return out
}

// isScenarioAnd reports whether a line is a scenario's AND bullet, where an
// accepted residual (X-n) or a scenario not yet pinned is recorded.
func isScenarioAnd(l string) bool {
	t := strings.TrimLeft(l, " \t")
	return strings.HasPrefix(t, "- **AND**") || strings.HasPrefix(t, "* **AND**")
}

// definitions collects the ids the documents define: requirement headings of
// the capability specs define INV-n, FR-n and NFR-n (once across the specs;
// a change delta's headings define them too, as a delta repeats what it
// modifies), scenario headings and AND clauses define scenario and residual
// ids, the decision log defines its entries' ADR numbers and lists the
// obsolete ids, and the obsolete ids resolve too.
func (r *repo) definitions() map[string]bool {
	defs := map[string]bool{}
	where := map[string]string{}
	define := func(f string, line int, id string) {
		at := fmt.Sprintf("%s:%d", f, line)
		if prev, dup := where[id]; dup && prev != at {
			r.addf("%s: %s is defined twice (also %s)", at, id, prev)
		}
		where[id] = at
		defs[id] = true
	}
	for _, f := range r.files {
		spec, delta := isCapabilitySpec(f), isOpenSpecChangeMarkdown(f)
		if !spec && !delta {
			continue
		}
		for i, l := range unfenced(r.read(f)) {
			switch {
			case strings.HasPrefix(l, "### Requirement:"):
				for _, id := range ids(l, specPrefixes) {
					if spec {
						define(f, i+1, id)
					} else {
						defs[id] = true
					}
				}
			case strings.HasPrefix(l, "#### Scenario:") || isScenarioAnd(l):
				for _, id := range ids(l, scenarioPrefixes) {
					if spec {
						define(f, i+1, id)
					} else {
						defs[id] = true
					}
				}
			}
		}
	}
	if r.tracked[decisionsDoc] {
		text := r.read(decisionsDoc)
		for _, n := range adrCitations(text) {
			defs["ADR "+n] = true
		}
		for _, id := range r.obsoleteIDs() {
			defs[id] = true
		}
	}
	return defs
}

// obsoleteMarker opens the decision log's line of obsolete ids.
const obsoleteMarker = "Obsolete ids:"

// obsoleteIDs returns the ids listed after the obsolete-ids marker of the
// decision log, up to the end of its line.
func (r *repo) obsoleteIDs() []string {
	if !r.tracked[decisionsDoc] {
		return nil
	}
	var out []string
	for _, l := range unfenced(r.read(decisionsDoc)) {
		if _, rest, ok := strings.Cut(l, obsoleteMarker); ok {
			out = append(out, ids(rest, specPrefixes)...)
		}
	}
	return out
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
			// The vendored hostres contract cites hostres's own ids, and
			// testdata holds captured documents, not citations.
			if strings.HasPrefix(f, vendoredDir) || underTestdata(f) || strings.HasSuffix(f, ".md") && !allowedMarkdown(f) {
				continue
			}
			out[f] = r.read(f)
		}
	}
	return out
}

func underTestdata(f string) bool {
	return strings.HasPrefix(f, "testdata/") || strings.Contains(f, "/testdata/")
}

func (r *repo) checkCitations(defs map[string]bool) {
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
		for _, id := range ids(text, prefixes) {
			if !defs[id] {
				missing[id] = true
			}
		}
		for _, n := range adrCitations(text) {
			if !defs["ADR "+n] {
				missing["ADR "+n] = true
			}
		}
		if strings.HasSuffix(f, ".md") {
			for _, id := range citations(text, "D-") {
				r.addf("%s: cites retired decision id %s; state the rule or name its entry in %s", f, id, decisionsDoc)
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
			// specs; a comment cites an invariant or a decision entry instead.
			// ADR-NNNN was the retired ADR series.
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
				r.addf("%s:%d: comment cites %s; comments explain why and may cite only INV-n, ADR NNNN, scenario ids or X-n", f, c.line, strings.Join(bad, ", "))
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

// testFuncs parses one _test.go file and returns its test functions.
func (r *repo) testFuncs(f string) []*ast.FuncDecl {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, f, r.read(f), parser.ParseComments)
	if err != nil {
		r.addf("%s: %v", f, err)
		return nil
	}
	testing := testingName(file)
	var out []*ast.FuncDecl
	for _, d := range file.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && isTestFunc(fn, testing) {
			out = append(out, fn)
		}
	}
	return out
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
	if !inModule(r, f) {
		return false
	}
	ctxt := build.Default
	ctxt.CgoEnabled = false
	ok, err := ctxt.MatchFile(filepath.Join(r.root, filepath.FromSlash(path.Dir(f))), path.Base(f))
	if err != nil {
		r.addf("%s: %v", f, err)
		return false
	}
	return ok
}

// inModule reports whether the go tool sees a file as part of this module's
// packages: not under testdata, "_" or "." directories or a nested module.
func inModule(r *repo, f string) bool {
	for d := path.Dir(f); d != "."; d = path.Dir(d) {
		b := path.Base(d)
		if b == "testdata" || strings.HasPrefix(b, "_") || strings.HasPrefix(b, ".") || r.tracked[d+"/go.mod"] {
			return false
		}
	}
	return true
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
			r.addf("openspec/specs: %s is not cited by any test function make check runs; add // %s to the doc comment or body of a test that proves it", id, id)
		}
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
