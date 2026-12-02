package main

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const goodSpec = `# spec

- **FR-1** Sessions.
- **NFR-2** Static binary.
- **INV-1** One writer.
- **G-1a** A scenario.

### Scenarios
`

const goodADR = `# 0001 One writer

## Context
Two writers raced.

## Decision
One writer.

## Why not the alternative
Two writers split replay and ownership.
`

const goodSkill = `---
name: recovery
description: Use when changing restart recovery.
---
# Recovery
See ` + "`engine/writer.go`" + ` and ADR 0001.
`

// baseline is a tree that passes every rule.
func baseline() map[string]string {
	return map[string]string{
		"AGENTS.md":                         "# faro\nRun `make check`. Skills live in `.agents/skills/recovery/SKILL.md`.\n",
		"CLAUDE.md":                         "@AGENTS.md\n",
		"README.md":                         "# faro\nSee [the spec](docs/SPEC.md).\n",
		"docs/SPEC.md":                      goodSpec,
		"docs/status.md":                    "# status\n\n## Next\n- go\n\n## Known defects\nNone.\n\n## Not verified\n- FR-1 on a host\n",
		"docs/decisions/0001-one-writer.md": goodADR,
		".agents/skills/recovery/SKILL.md":  goodSkill,
		"acceptance/step1/README.md":        "# step 1\nRun `go test ./acceptance/step1/`.\n",
		"acceptance/step1/a_test.go":        "package step1\n\nimport \"testing\"\n\n// TestWriter: the writer is single (G-1a).\n// INV-1\nfunc TestWriter(t *testing.T) { t.Log() }\n",
		"engine/writer.go":                  "package engine\n\n// Why: FR ids live in the spec; ADR 0001 explains (X-1).\nvar s = \"docs/SPEC.md FR-1\"\n",
		".agents/skills/failure-triage/SKILL.md": "---\nname: failure-triage\ndescription: Use when triaging.\n---\n| id | failure |\n|---|---|\n| X-1 | a rare one |\n",
		"Makefile":                          "check:\n\tgo test ./...\n",
	}
}

// indexedLink is the index entry of a staged skills symlink, or none.
func indexedLink(link bool) LinkEntry {
	if !link {
		return LinkEntry{}
	}
	return LinkEntry{Mode: "120000", Target: skillsLinkTarget}
}

func buildTree(t *testing.T, files map[string]string, link bool) (string, []string) {
	t.Helper()
	root := t.TempDir()
	var names []string
	for name, body := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
		names = append(names, name)
	}
	if link {
		if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(skillsLinkTarget, filepath.Join(root, ".claude", "skills")); err != nil {
			t.Fatal(err)
		}
		names = append(names, skillsLink)
	}
	return root, names
}

func run(t *testing.T, files map[string]string, link bool) []string {
	t.Helper()
	root, names := buildTree(t, files, link)
	return Check(root, names, indexedLink(link))
}

func TestBaselinePasses(t *testing.T) {
	if p := run(t, baseline(), true); len(p) != 0 {
		t.Fatalf("baseline problems:\n%s", strings.Join(p, "\n"))
	}
}

func TestRules(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(map[string]string)
		noLink bool
		want   string
	}{
		{"stray markdown", func(m map[string]string) { m["docs/archive/old.md"] = "# old\n" }, false, "docs/archive/old.md: Markdown outside the allowed tree"},
		{"plan file", func(m map[string]string) { m["plan/brief.md"] = "# brief\n" }, false, "plan/brief.md: Markdown outside"},
		{"bad adr name", func(m map[string]string) { m["docs/decisions/one-writer.md"] = goodADR }, false, "docs/decisions/one-writer.md: Markdown outside"},
		{"nested readme", func(m map[string]string) { m["contracts/README.md"] = "# c\n" }, false, "contracts/README.md: Markdown outside"},
		{"missing required", func(m map[string]string) { delete(m, "docs/status.md") }, false, "docs/status.md: required document is missing"},
		{"claude import", func(m map[string]string) { m["CLAUDE.md"] = "Read AGENTS.md\n" }, false, "CLAUDE.md: must contain exactly @AGENTS.md"},
		{"agents budget", func(m map[string]string) { m["AGENTS.md"] = strings.Repeat("x\n", 101) }, false, "AGENTS.md: 101 lines, budget 100"},
		{"readme budget", func(m map[string]string) { m["README.md"] = strings.Repeat("x\n", 31) }, false, "README.md: 31 lines, budget 30"},
		{"spec budget", func(m map[string]string) { m["docs/SPEC.md"] = goodSpec + strings.Repeat("y", specMaxBytes) }, false, "docs/SPEC.md: "},
		{"status byte budget", func(m map[string]string) {
			m["docs/status.md"] += "- " + strings.Repeat("a", statusMaxBytes) + "\n"
		}, false, "docs/status.md: "},
		{"adr non-blank line budget", func(m map[string]string) {
			m["docs/decisions/0001-one-writer.md"] = goodADR + strings.Repeat("z\n", 10)
		}, false, "non-blank lines, budget 15"},
		{"adr byte budget", func(m map[string]string) {
			m["docs/decisions/0001-one-writer.md"] = goodADR + strings.Repeat("a", adrMaxBytes) + "\n"
		}, false, "bytes, budget 1000"},
		{"adr section", func(m map[string]string) {
			m["docs/decisions/0001-one-writer.md"] = strings.Replace(goodADR, "## Why not the alternative", "## Consequences", 1)
		}, false, "sections"},
		{"adr extra status section", func(m map[string]string) {
			m["docs/decisions/0001-one-writer.md"] = goodADR + "\n## Status\nActive\n"
		}, false, "sections"},
		{"adr wrong section order", func(m map[string]string) {
			m["docs/decisions/0001-one-writer.md"] = "# 0001 One writer\n\n## Decision\nOne.\n\n## Context\nTwo.\n\n## Why not the alternative\nSplit.\n"
		}, false, "sections"},
		{"adr empty section", func(m map[string]string) {
			m["docs/decisions/0001-one-writer.md"] = "# 0001 One writer\n\n## Context\nTwo.\n\n## Decision\n\n## Why not the alternative\nSplit.\n"
		}, false, "section ## Decision is empty"},
		{"adr subsection", func(m map[string]string) {
			m["docs/decisions/0001-one-writer.md"] = goodADR + "### Extra\nText.\n"
		}, false, "subsection \"Extra\""},
		{"duplicate adr number", func(m map[string]string) { m["docs/decisions/0001-again.md"] = goodADR }, false, "ADR number 0001 is also used"},
		{"skill budget", func(m map[string]string) {
			m[".agents/skills/recovery/SKILL.md"] = goodSkill + strings.Repeat("w\n", 300)
		}, false, "budget 300"},
		{"skill description", func(m map[string]string) {
			m[".agents/skills/recovery/SKILL.md"] = strings.Replace(goodSkill, "Use when changing", "Changes", 1)
		}, false, "description must start"},
		{"skill name", func(m map[string]string) {
			m[".agents/skills/recovery/SKILL.md"] = strings.Replace(goodSkill, "name: recovery", "name: restart", 1)
		}, false, "must equal the directory name"},
		{"skill extra key", func(m map[string]string) {
			m[".agents/skills/recovery/SKILL.md"] = strings.Replace(goodSkill, "---\n#", "license: MIT\n---\n#", 1)
		}, false, "exactly name and description"},
		{"skill colon in plain value", func(m map[string]string) {
			m[".agents/skills/recovery/SKILL.md"] = strings.Replace(goodSkill, "changing restart", "changing GPU: gpu_held", 1)
		}, false, "plain value contains \": \""},
		{"skill duplicate key", func(m map[string]string) {
			m[".agents/skills/recovery/SKILL.md"] = strings.Replace(goodSkill, "---\n#", "name: recovery\n---\n#", 1)
		}, false, "frontmatter key \"name\" appears twice"},
		{"skill comment in plain value", func(m map[string]string) {
			m[".agents/skills/recovery/SKILL.md"] = strings.Replace(goodSkill, "changing restart", "changing #1 restart", 1)
		}, false, "starts a YAML comment"},
		{"skill indicator", func(m map[string]string) {
			m[".agents/skills/recovery/SKILL.md"] = strings.Replace(goodSkill, "name: recovery", "name: *recovery", 1)
		}, false, "starts with a YAML indicator"},
		{"skill unterminated quote", func(m map[string]string) {
			m[".agents/skills/recovery/SKILL.md"] = strings.Replace(goodSkill, "Use when changing restart recovery.", "\"Use when changing restart recovery.", 1)
		}, false, "unterminated double-quoted value"},
		{"skill no space after colon", func(m map[string]string) {
			m[".agents/skills/recovery/SKILL.md"] = strings.Replace(goodSkill, "name: recovery", "name:recovery", 1)
		}, false, "a space must follow"},
		{"status sections", func(m map[string]string) {
			m["docs/status.md"] = "# s\n## Now\n## Next\n## Known defects\n## Not verified\n"
		}, false, "docs/status.md: sections"},
		{"status subsection", func(m map[string]string) {
			m["docs/status.md"] = "# s\n## Next\n### Step 5\n## Known defects\n## Not verified\n"
		}, false, "subsection \"Step 5\""},
		{"dangling path", func(m map[string]string) { m["AGENTS.md"] = "Read `docs/ARCHITECTURE.md` first.\n" }, false, "AGENTS.md:1: `docs/ARCHITECTURE.md` does not exist"},
		{"dangling line ref", func(m map[string]string) { m["docs/status.md"] += "- `engine/gone.go:12`\n" }, false, "`engine/gone.go:12` does not exist"},
		{"dangling md name", func(m map[string]string) { m["README.md"] = "See `INVARIANTS.md`.\n" }, false, "`INVARIANTS.md` does not exist"},
		{"dangling link", func(m map[string]string) { m["README.md"] = "See [arch](docs/ARCHITECTURE.md#x).\n" }, false, "link target docs/ARCHITECTURE.md does not exist"},
		{"undefined requirement", func(m map[string]string) { m["docs/status.md"] += "- FR-77 on a host\n" }, false, "docs/status.md: cites FR-77, which is not defined"},
		{"undefined invariant in go", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Holds the permit first (INV-9).\n" }, false, "engine/x.go: cites INV-9"},
		{"undefined adr", func(m map[string]string) { m["README.md"] += "See ADR 0042.\n" }, false, "README.md: cites ADR 0042"},
		{"undefined scenario", func(m map[string]string) { m["docs/SPEC.md"] += "As in G-4c and L-2.\n" }, false, "cites G-4c"},
		{"undefined register id", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Handled generically (X-9).\n" }, false, "engine/x.go: cites X-9"},
		{"retired decision in md", func(m map[string]string) { m["docs/SPEC.md"] += "Per D-109.\n" }, false, "cites retired decision id D-109"},
		{"duplicate definition", func(m map[string]string) { m["docs/SPEC.md"] += "- **FR-1** again\n" }, false, "FR-1 is defined twice"},
		{"comment doc path", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// See docs/SPEC.md.\n" }, false, "engine/x.go:3: comment cites docs/"},
		{"comment section", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n/* architecture §5 */\n" }, false, "comment cites §"},
		{"comment decision", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Shipped in D-097.\n" }, false, "comment cites a decision id"},
		{"comment requirement", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Implements FR-1.\n" }, false, "comment cites FR-1"},
		{"comment nfr", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Implements NFR-2.\n" }, false, "comment cites NFR-2"},
		{"comment spec", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// As the SPEC says.\n" }, false, "comment cites SPEC"},
		{"comment defect id", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Guard against race (K-87).\n" }, false, "comment cites K-87"},
		{"comment ac id", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Bound handshake (step 10b AC-3).\n" }, false, "comment cites AC-3"},
		{"comment kfix tag", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Closed in kfix7.\n" }, false, "comment cites kfix"},
		{"comment round number", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Fixed in round 2.\n" }, false, "comment cites round 2"},
		{"comment round uppercase", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Fixed in Round 3.\n" }, false, "comment cites round 3"},
		{"uncovered invariant", func(m map[string]string) { m["docs/SPEC.md"] += "- **INV-2** Two.\n" }, false, "INV-2 is not cited by any test function"},
		{"invariant only in a string", func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "package step1\n\nvar s = \"INV-1\"\n"
		}, false, "INV-1 is not cited by any test function"},
		{"invariant only in a package comment", func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "// INV-1\npackage step1\n\nimport \"testing\"\n\nfunc TestWriter(t *testing.T) {}\n"
		}, false, "INV-1 is not cited by any test function"},
		{"invariant only in a helper", func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "package step1\n\n// INV-1\nfunc helper() {}\n"
		}, false, "INV-1 is not cited by any test function"},
		{"definition only in a fence", func(m map[string]string) {
			m["docs/SPEC.md"] += "```\n- **FR-9** example\n```\n"
			m["docs/status.md"] += "- FR-9\n"
		}, false, "cites FR-9, which is not defined"},
		{"adr heading only in a fence", func(m map[string]string) {
			m["docs/decisions/0001-one-writer.md"] = strings.Replace(goodADR, "## Why not the alternative", "```\n## Why not the alternative\n```", 1)
		}, false, "sections"},
		{"path under a deleted directory", func(m map[string]string) { m["README.md"] += "See `gone/x.go`.\n" }, false, "`gone/x.go` does not exist"},
		{"reference-style link", func(m map[string]string) { m["README.md"] += "See [arch].\n\n[arch]: docs/ARCHITECTURE.md\n" }, false, "link target docs/ARCHITECTURE.md does not exist"},
		{"local fragment", func(m map[string]string) { m["README.md"] += "See [below](#usage).\n" }, false, "link fragment #usage has no matching heading in README.md"},
		{"fragment in another file", func(m map[string]string) { m["README.md"] += "See [G-1a](docs/SPEC.md#g-1a-x).\n" }, false, "link fragment #g-1a-x has no matching heading in docs/SPEC.md"},
		{"missing link", nil, true, ".claude/skills: missing"},
		// The gaps the hostres layout review found.
		{"testimony helper is not a test", func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "package step1\n\nimport \"testing\"\n\n// INV-1\nfunc Testimony(t *testing.T) {}\n"
		}, false, "INV-1 is not cited by any test function"},
		{"test with a wrong signature", func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "package step1\n\nimport \"testing\"\n\n// INV-1\nfunc TestWriter(b *testing.B) {}\n"
		}, false, "INV-1 is not cited by any test function"},
		{"test with a result", func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "package step1\n\nimport \"testing\"\n\n// INV-1\nfunc TestWriter(t *testing.T) error { return nil }\n"
		}, false, "INV-1 is not cited by any test function"},
		{"tilde line inside a backtick fence", func(m map[string]string) {
			m["docs/SPEC.md"] += "```\n~~~\n- **FR-9** example\n```\n"
			m["docs/status.md"] += "- FR-9\n"
		}, false, "cites FR-9, which is not defined"},
		{"short closing fence", func(m map[string]string) {
			m["docs/SPEC.md"] += "````\n```\n- **FR-9** example\n````\n"
			m["docs/status.md"] += "- FR-9\n"
		}, false, "cites FR-9, which is not defined"},
		{"unclosed fence", func(m map[string]string) { m["README.md"] += "```\nnever closed\n" }, false, "README.md:3: fenced block never closes"},
		{"split reference definition", func(m map[string]string) {
			m["README.md"] += "See [arch].\n\n[arch]:\n  docs/ARCHITECTURE.md\n"
		}, false, "reference definition has no target on its line"},
		{"extensionless path under a deleted directory", func(m map[string]string) { m["README.md"] += "See `retired/Makefile`.\n" }, false, "`retired/Makefile` does not exist"},
		// Faro's own additions.
		{"comment cites a retired document", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// See ARCHITECTURE.md.\n" }, false, "comment cites ARCHITECTURE"},
		{"comment cites a spec-lite", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// See specs/0007-leases.md.\n" }, false, "comment cites specs/"},
		{"comment cites a retired adr", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Per ADR-0006.\n" }, false, "comment cites ADR-0006"},
		{"markdown cites a retired adr", func(m map[string]string) { m["README.md"] += "Per ADR-0006.\n" }, false, "cites ADR-0006; write ADR NNNN"},
		{"undefined scenario in a comment", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Recovers G-9z.\n" }, false, "engine/x.go: cites G-9z"},
		{"vendored contract is not scanned but faro's is", func(m map[string]string) {
			m["contracts/hostres/v1/lease.schema.json"] = "{\"description\": \"FR-77\"}\n"
			m["contracts/task.v1.json"] = "{\"description\": \"FR-78\"}\n"
		}, false, "contracts/task.v1.json: cites FR-78"},
		{"duplicate register row", func(m map[string]string) {
			m[".agents/skills/failure-triage/SKILL.md"] += "| X-1 | again |\n"
		}, false, "X-1 is defined twice"},
		// The gaps the faro layout review found.
		{"skill name decodes as null", func(m map[string]string) {
			delete(m, ".agents/skills/recovery/SKILL.md")
			m[".agents/skills/null/SKILL.md"] = strings.Replace(goodSkill, "name: recovery", "name: null", 1)
		}, false, "frontmatter name must be a YAML string, got !!null"},
		{"skill name decodes as an integer", func(m map[string]string) {
			delete(m, ".agents/skills/recovery/SKILL.md")
			m[".agents/skills/123/SKILL.md"] = strings.Replace(goodSkill, "name: recovery", "name: 123", 1)
		}, false, "frontmatter name must be a YAML string, got !!int"},
		{"quoted fence closes with its quote", func(m map[string]string) {
			m["README.md"] += "> ```\n> example\nSee `gone/y.go`.\n"
		}, false, "`gone/y.go` does not exist"},
		{"split reference definition in a blockquote", func(m map[string]string) {
			m["README.md"] += "See [arch].\n\n> [arch]:\n> docs/ARCHITECTURE.md\n"
		}, false, "reference definition has no target on its line"},
		{"reference definition in a blockquote", func(m map[string]string) {
			m["README.md"] += "See [arch].\n\n> [arch]: docs/ARCHITECTURE.md\n"
		}, false, "link target docs/ARCHITECTURE.md does not exist"},
		{"inline destination split across lines", func(m map[string]string) {
			m["README.md"] += "See [arch](\ndocs/ARCHITECTURE.md).\n"
		}, false, "inline link destination does not close"},
		{"unclosed bold definition", func(m map[string]string) {
			m["docs/SPEC.md"] += "- **FR-999\n"
			m["docs/status.md"] += "- FR-999\n"
		}, false, "bold list item never closes its **"},
		{"unclosed bold defines nothing", func(m map[string]string) {
			m["docs/SPEC.md"] += "- **FR-999\n"
			m["docs/status.md"] += "- FR-999\n"
		}, false, "cites FR-999, which is not defined"},
		{"extensionless path cited as a link", func(m map[string]string) { m["README.md"] += "See [check](retired/check).\n" }, false, "link target retired/check does not exist"},
		{"build-excluded test", func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "//go:build ignore\n\n" + baseline()["acceptance/step1/a_test.go"]
		}, false, "INV-1 is not cited by any test function"},
		{"test under testdata", func(m map[string]string) {
			m["acceptance/step1/testdata/a_test.go"] = m["acceptance/step1/a_test.go"]
			delete(m, "acceptance/step1/a_test.go")
		}, false, "INV-1 is not cited by any test function"},
		{"test with an empty body", func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "package step1\n\nimport \"testing\"\n\n// INV-1\nfunc TestWriter(t *testing.T) {}\n"
		}, false, "INV-1 is not cited by any test function"},
		{"unqualified sibling id", func(m map[string]string) { m["docs/status.md"] += "- needs FR-77\n" }, false, "cites FR-77, which is not defined"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := baseline()
			if c.mutate != nil {
				c.mutate(m)
			}
			got := run(t, m, !c.noLink)
			for _, p := range got {
				if strings.Contains(p, c.want) {
					return
				}
			}
			t.Errorf("want a problem containing %q, got:\n%s", c.want, strings.Join(got, "\n"))
		})
	}
}

func TestSymlinkTarget(t *testing.T) {
	root, names := buildTree(t, baseline(), false)
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../elsewhere", filepath.Join(root, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	got := strings.Join(Check(root, append(names, skillsLink), indexedLink(true)), "\n")
	if !strings.Contains(got, "points to \"../elsewhere\"") {
		t.Errorf("want a wrong-target problem, got:\n%s", got)
	}
}

func TestUntrackedSymlink(t *testing.T) {
	root, names := buildTree(t, baseline(), true)
	var untracked []string
	for _, n := range names {
		if n != skillsLink {
			untracked = append(untracked, n)
		}
	}
	got := strings.Join(Check(root, untracked, LinkEntry{}), "\n")
	if !strings.Contains(got, ".claude/skills: not tracked by git") {
		t.Errorf("want an untracked-symlink problem, got:\n%s", got)
	}
}

// The work tree holds the right symlink, but the index (what a commit takes)
// holds a regular file or another target.
func TestSymlinkIndexEntry(t *testing.T) {
	for _, c := range []struct {
		entry LinkEntry
		want  string
	}{
		{LinkEntry{Mode: "100644"}, "the index records mode 100644"},
		{LinkEntry{Mode: "120000", Target: "../elsewhere"}, "the index records target \"../elsewhere\""},
	} {
		root, names := buildTree(t, baseline(), true)
		got := strings.Join(Check(root, names, c.entry), "\n")
		if !strings.Contains(got, c.want) {
			t.Errorf("want %q, got:\n%s", c.want, got)
		}
	}
}

func TestIsTestFunc(t *testing.T) {
	src := "package p\n\nimport \"testing\"\n\n" +
		"func Test(t *testing.T) {}\nfunc TestX(t *testing.T) {}\nfunc Test_x(*testing.T) {}\nfunc TestÄ(t *testing.T) {}\n" +
		"func Testimony(t *testing.T) {}\nfunc TestY(t *testing.T, n int) {}\nfunc TestZ[T any](t *testing.T) {}\n" +
		"func TestW(t testing.T) {}\nfunc TestV(t *testing.B) {}\nfunc Testé(t *testing.T) {}\n"
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "p_test.go"), []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, filepath.Join(root, "p_test.go"), nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range f.Decls {
		if fn, ok := d.(*ast.FuncDecl); ok && isTestFunc(fn, "testing") {
			got = append(got, fn.Name.Name)
		}
	}
	if strings.Join(got, " ") != "Test TestX Test_x TestÄ" {
		t.Errorf("tests = %v", got)
	}
}

func TestNotPaths(t *testing.T) {
	r := &repo{top: map[string]bool{"engine": true, "docs": true}}
	for _, s := range []string{
		"res-<class>-L<32 hex>.slice", "/dev/dri/renderD*", "$STATE_DIR/tokens", "go test ./engine/...",
		"event/lease-expired", "memory.events", "https://x/docs/a.md", "engine.Options", "delivery_dir/intent", "ro/web",
	} {
		if p, ok := r.repoPath(s); ok {
			t.Errorf("%q treated as repo path %q", s, p)
		}
	}
	for s, want := range map[string]string{
		"engine/writer.go:12": "engine/writer.go", "./engine/...": "engine", "retired/Makefile": "retired/Makefile", "Makefile": "Makefile", "docs/": "docs", "AGENTS.md": "AGENTS.md",
	} {
		if p, ok := r.repoPath(s); !ok || p != want {
			t.Errorf("%q: got %q %v, want %q", s, p, ok, want)
		}
	}
}

func TestFrontmatterQuoted(t *testing.T) {
	for line, want := range map[string]string{
		`description: "Use when GPU: gpu_held"`: "Use when GPU: gpu_held",
		`description: 'it''s: fine'`:            "it's: fine",
		"description: Use when a, b or c.":      "Use when a, b or c.",
		"description: Use when x:y holds":       "Use when x:y holds",
	} {
		_, v, p := frontmatterLine(line)
		if p != "" || v != want {
			t.Errorf("%s: got %q, problem %q; want %q", line, v, p, want)
		}
	}
}

// Valid input the review found rejected or that the gaps' fixes must keep.
func TestValidFormsPass(t *testing.T) {
	for name, mutate := range map[string]func(map[string]string){
		"fence inside a blockquote": func(m map[string]string) {
			m["README.md"] += "> ```\n> See `gone/x.go` and [x](gone.md).\n> ```\n"
		},
		"nested quote inside a quoted fence": func(m map[string]string) {
			m["README.md"] += "> ```\n> > `gone/x.go`\n> ```\n"
		},
		"bold prose item": func(m map[string]string) { m["docs/SPEC.md"] += "- **Two profiles.** Full and agent-facing.\n" },
		"aliased testing import": func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "package step1\n\nimport tt \"testing\"\n\n// INV-1\nfunc TestWriter(t *tt.T) { t.Log() }\n"
		},
		"dot testing import": func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "package step1\n\nimport . \"testing\"\n\n// INV-1\nfunc TestWriter(t *T) { t.Log() }\n"
		},
		"qualified sibling id": func(m map[string]string) {
			m["docs/status.md"] += "- needs hostres FR-77 and hostres NFR-3\n"
		},
		"quoted skill name": func(m map[string]string) {
			m[".agents/skills/null/SKILL.md"] = strings.Replace(goodSkill, "name: recovery", "name: \"null\"", 1)
		},
		"adr blank lines do not count toward 15 non-blank budget": func(m map[string]string) {
			m["docs/decisions/0001-one-writer.md"] = "# 0001 One writer\n\n\n## Context\n\nLine 1.\n\nLine 2.\n\n## Decision\n\nLine 3.\n\n## Why not the alternative\n\nLine 4.\n\n\n"
		},
		"allowed comment ids and around phrasing in non-test go": func(m map[string]string) {
			m["engine/x.go"] = "package engine\n\n// Enforces INV-1, ADR 0001, and S-1 in around 2 ms (round-trip).\n"
		},
		"process ids allowed in test files": func(m map[string]string) {
			m["engine/x_test.go"] = "package engine\n\n// Regression for K-87, kfix7 round 2, AC-3.\n"
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := baseline()
			mutate(m)
			if p := run(t, m, true); len(p) != 0 {
				t.Fatalf("problems:\n%s", strings.Join(p, "\n"))
			}
		})
	}
}

func TestFragmentsResolve(t *testing.T) {
	m := baseline()
	m["README.md"] += "See [G-1a](docs/SPEC.md#scenarios), [top](#faro) and [ref].\n\n[ref]: docs/SPEC.md#fr-1-sessions\n"
	m["docs/SPEC.md"] += "\n## FR-1 sessions\n"
	if p := run(t, m, true); len(p) != 0 {
		t.Fatalf("problems:\n%s", strings.Join(p, "\n"))
	}
}

func TestCitations(t *testing.T) {
	got := citations("FR-1, NFR-2, xFR-3, (FR-40) FR- FR-x INV-12a", "FR-")
	if strings.Join(got, " ") != "FR-1 FR-40" {
		t.Errorf("FR citations = %v", got)
	}
	if got := citations("G-1a, G-2, (L-3b) G-1A xG-4 R-9c.", "G-"); strings.Join(got, " ") != "G-1a G-2" {
		t.Errorf("G citations = %v", got)
	}
	if got := adrCitations("ADR 0001, ADR 12, ADR 00012, ADR 0002."); strings.Join(got, " ") != "0001 0002" {
		t.Errorf("ADR citations = %v", got)
	}
}
