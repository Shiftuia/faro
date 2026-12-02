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

const goodSpec = `# demo

## Purpose
A demo capability.

## Requirements

### Requirement: One writer (INV-1, FR-1)
The engine SHALL be the only writer.

#### Scenario: G-1a single writer (step1: TestWriter)
- **WHEN** two writers start
- **THEN** one fails
- **AND** X-1 residual: a rare one

### Requirement: Static binary (NFR-2)
Faro SHALL build statically.

#### Scenario: Build (step1: TestWriter)
- **WHEN** it is built
- **THEN** it is static
`

const goodDecisions = `# Decisions in force

- **One writer (ADR 0001).** One writer.
- **Ids.** Obsolete ids: FR-9 (gone).
`

// baseline is a tree that passes every rule.
func baseline() map[string]string {
	return map[string]string{
		"AGENTS.md":                   "# faro\nRun `make check`; behaviour is in `openspec/specs/demo/spec.md`.\n",
		"CLAUDE.md":                   "@AGENTS.md\n",
		"README.md":                   "# faro\nSee [the specs](openspec/specs/) and [decisions](openspec/decisions.md).\n",
		"docs/status.md":              "# status\n\n## Next\n- go\n\n## Known defects\nNone.\n\n## Not verified\n- FR-1 on a host (TestWriter)\n",
		"openspec/config.yaml":        "schema: spec-driven\n",
		"openspec/decisions.md":       goodDecisions,
		"openspec/specs/demo/spec.md": goodSpec,
		"acceptance/step1/README.md":  "# step 1\nRun `go test ./acceptance/step1/`.\n",
		"acceptance/step1/a_test.go":  "package step1\n\nimport \"testing\"\n\n// TestWriter: the writer is single (G-1a).\n// INV-1\nfunc TestWriter(t *testing.T) { t.Log() }\n",
		"engine/writer.go":            "package engine\n\n// Why: FR ids live in the specs; ADR 0001 explains (X-1).\nvar s = \"FR-1\"\n",
		"Makefile":                    "check:\n\tgo test ./...\n",
	}
}

// withPreserved swaps the preserved-id list for a test's own.
func withPreserved(t *testing.T, ids string) {
	t.Helper()
	old := preservedIDs
	preservedIDs = ids
	t.Cleanup(func() { preservedIDs = old })
}

func buildTree(t *testing.T, files map[string]string) (string, []string) {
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
	return root, names
}

func run(t *testing.T, files map[string]string) (problems, warnings []string) {
	t.Helper()
	withPreserved(t, "INV-1 FR-1 NFR-2 FR-9")
	root, names := buildTree(t, files)
	return Check(root, names)
}

func TestBaselinePasses(t *testing.T) {
	if p, w := run(t, baseline()); len(p)+len(w) != 0 {
		t.Fatalf("baseline problems:\n%s\nwarnings:\n%s", strings.Join(p, "\n"), strings.Join(w, "\n"))
	}
}

func TestRules(t *testing.T) {
	spec := "openspec/specs/demo/spec.md"
	cases := []struct {
		name   string
		mutate func(map[string]string)
		want   string
	}{
		{"stray markdown", func(m map[string]string) { m["docs/archive/old.md"] = "# old\n" }, "docs/archive/old.md: Markdown outside the allowed tree"},
		{"plan file", func(m map[string]string) { m["plan/brief.md"] = "# brief\n" }, "plan/brief.md: Markdown outside"},
		{"nested readme", func(m map[string]string) { m["contracts/README.md"] = "# c\n" }, "contracts/README.md: Markdown outside"},
		{"missing decision log", func(m map[string]string) { delete(m, decisionsDoc) }, "openspec/decisions.md: required document is missing"},
		{"claude import", func(m map[string]string) { m["CLAUDE.md"] = "Read AGENTS.md\n" }, "CLAUDE.md: must contain exactly @AGENTS.md"},
		{"agents lines", func(m map[string]string) { m["AGENTS.md"] = strings.Repeat("x\n", 101) }, "AGENTS.md: 101 lines, budget 100"},
		{"agents bytes", func(m map[string]string) { m["AGENTS.md"] = strings.Repeat("x", 6001) }, "AGENTS.md: 6001 bytes, budget 6000"},
		{"decisions bytes", func(m map[string]string) { m[decisionsDoc] += strings.Repeat("y", 5000) }, "openspec/decisions.md: "},
		{"status bytes", func(m map[string]string) { m[statusDoc] += "- " + strings.Repeat("a", 15000) + "\n" }, "docs/status.md: "},
		{"spec budget", func(m map[string]string) {
			m[spec] = strings.Replace(goodSpec, "A demo capability.", strings.Repeat("z", specMaxBytes), 1)
		}, "openspec/specs: "},
		{"long requirement", func(m map[string]string) {
			m[spec] = strings.Replace(goodSpec, "The engine SHALL be the only writer.", "The engine SHALL "+strings.Repeat("w ", 250), 1)
		}, "characters, limit 500"},
		{"requirement without shall", func(m map[string]string) { m[spec] = strings.Replace(goodSpec, "SHALL be", "is", 1) }, "must include normative SHALL text"},
		{"requirement without scenario", func(m map[string]string) { m[spec] += "\n### Requirement: Lonely\nIt SHALL stay alone.\n" }, "requirement \"Lonely\" has no #### Scenario:"},
		{"scenario without when", func(m map[string]string) { m[spec] = strings.Replace(goodSpec, "- **WHEN** it is built\n", "", 1) }, "has no - **WHEN** bullet"},
		{"then before when", func(m map[string]string) {
			m[spec] = strings.Replace(goodSpec, "- **WHEN** it is built\n- **THEN** it is static", "- **THEN** it is static\n- **WHEN** it is built", 1)
		}, "puts **THEN** before **WHEN**"},
		{"placeholder", func(m map[string]string) { m[spec] = strings.Replace(goodSpec, "A demo capability.", "TBD", 1) }, "placeholder TBD"},
		{"missing purpose", func(m map[string]string) {
			m[spec] = strings.Replace(goodSpec, "## Purpose\nA demo capability.\n", "", 1)
		}, "missing ## Purpose section"},
		{"bad heading under requirements", func(m map[string]string) { m[spec] += "\n### Notes\n" }, "must start with \"### Requirement:\""},
		{"tracked change archive", func(m map[string]string) { m["openspec/changes/archive/2026-x/proposal.md"] = "# x\n" }, "openspec/changes/archive: forbidden"},
		{"retired specification back", func(m map[string]string) { m["docs/SPEC.md"] = "# spec\n" }, "docs/SPEC.md: retired"},
		{"retired skill back", func(m map[string]string) { m[".agents/skills/x/SKILL.md"] = "# x\n" }, ".agents/skills: retired"},
		{"retired adr back", func(m map[string]string) { m["docs/decisions/0001-x.md"] = "# x\n" }, "docs/decisions: retired"},
		{"status sections", func(m map[string]string) { m[statusDoc] = "# s\n## Now\n## Next\n## Known defects\n## Not verified\n" }, "docs/status.md: sections"},
		{"status subsection", func(m map[string]string) {
			m[statusDoc] = "# s\n## Next\n### Step 5\n## Known defects\n## Not verified\n"
		}, "subsection \"Step 5\""},
		{"status names a change folder", func(m map[string]string) { m[statusDoc] += "- done in openspec/changes/grow-notes\n" }, "names a change folder"},
		{"dangling path", func(m map[string]string) { m["AGENTS.md"] = "Read `docs/ARCHITECTURE.md` first.\n" }, "AGENTS.md:1: `docs/ARCHITECTURE.md` does not exist"},
		{"dangling line ref", func(m map[string]string) { m[statusDoc] += "- `engine/gone.go:12`\n" }, "`engine/gone.go:12` does not exist"},
		{"tail of no tracked path", func(m map[string]string) {
			m["ui/static/x.js"] = "x\n"
			m[spec] += "\nServed from `elsewhere/x.js`.\n"
		}, "`elsewhere/x.js` does not exist"},
		{"dangling link", func(m map[string]string) { m["README.md"] = "See [arch](docs/ARCHITECTURE.md#x).\n" }, "link target docs/ARCHITECTURE.md does not exist"},
		{"local fragment", func(m map[string]string) { m["README.md"] += "See [below](#usage).\n" }, "link fragment #usage has no matching heading in README.md"},
		{"unclosed fence", func(m map[string]string) { m["README.md"] += "```\nnever closed\n" }, "fenced block never closes"},
		{"split reference definition", func(m map[string]string) { m["README.md"] += "See [arch].\n\n[arch]:\n  docs/A.md\n" }, "reference definition has no target on its line"},
		{"undefined requirement", func(m map[string]string) { m[statusDoc] += "- FR-77 on a host\n" }, "docs/status.md: cites FR-77, which is not defined"},
		{"undefined invariant in go", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Holds the permit first (INV-9).\n" }, "engine/x.go: cites INV-9"},
		{"undefined adr", func(m map[string]string) { m["README.md"] += "See ADR 0042.\n" }, "README.md: cites ADR 0042"},
		{"undefined scenario", func(m map[string]string) { m[statusDoc] += "- G-4c on a host\n" }, "cites G-4c"},
		{"scenario id only in a then clause", func(m map[string]string) {
			m[spec] = strings.Replace(goodSpec, "- **THEN** it is static", "- **THEN** it is static (X-7)", 1)
		}, "cites X-7, which is not defined"},
		{"undefined residual in a comment", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Handled generically (X-9).\n" }, "engine/x.go: cites X-9"},
		{"retired decision in md", func(m map[string]string) { m[statusDoc] += "- per D-109\n" }, "cites retired decision id D-109"},
		{"requirement id defined twice", func(m map[string]string) {
			m["openspec/specs/other/spec.md"] = strings.Replace(goodSpec, "G-1a single", "Single", 1)
		}, "FR-1 is defined twice"},
		{"scenario id defined twice", func(m map[string]string) {
			m[spec] = strings.Replace(goodSpec, "#### Scenario: Build", "#### Scenario: G-1a build", 1)
		}, "G-1a is defined twice"},
		{"preserved id lost", func(m map[string]string) {
			m[spec] = strings.Replace(goodSpec, "Static binary (NFR-2)", "Static binary", 1)
		}, "NFR-2 appears 0 times"},
		{"preserved id kept and obsolete", func(m map[string]string) {
			m[decisionsDoc] = strings.Replace(goodDecisions, "FR-9 (gone)", "FR-9, FR-1", 1)
		}, "FR-1 appears 2 times"},
		{"named test missing", func(m map[string]string) {
			m[spec] = strings.Replace(goodSpec, "(step1: TestWriter)\n- **WHEN** it", "(step1: TestGhost)\n- **WHEN** it", 1)
		}, "names TestGhost, which is not a test function"},
		{"named test in another package", func(m map[string]string) {
			m[spec] = strings.Replace(goodSpec, "(step1: TestWriter)\n- **WHEN** it", "(step2: TestWriter)\n- **WHEN** it", 1)
		}, "names TestWriter under \"step2\""},
		{"status names a missing test", func(m map[string]string) { m[statusDoc] += "- proven by TestGhost\n" }, "docs/status.md:11: names TestGhost, which is not"},
		{"test under testdata is not a test", func(m map[string]string) {
			m["acceptance/step1/testdata/b_test.go"] = "package b\n\nimport \"testing\"\n\nfunc TestOverlay(t *testing.T) { t.Log() }\n"
			m[statusDoc] += "- TestOverlay\n"
		}, "names TestOverlay"},
		{"comment doc path", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// See docs/SPEC.md.\n" }, "engine/x.go:3: comment cites docs/"},
		{"comment section", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n/* architecture §5 */\n" }, "comment cites §"},
		{"comment spec path", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// See openspec/specs/demo.\n" }, "comment cites specs/, openspec/"},
		{"comment decision", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Shipped in D-097.\n" }, "comment cites a decision id"},
		{"comment requirement", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Implements FR-1.\n" }, "comment cites FR-1"},
		{"comment nfr", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Implements NFR-2.\n" }, "comment cites NFR-2"},
		{"comment defect id", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Guard against race (K-87).\n" }, "comment cites K-87"},
		{"comment ac id", func(m map[string]string) {
			m["engine/x.go"] = "package engine\n\n// Bound handshake (step 10b AC-3).\n"
		}, "comment cites AC-3"},
		{"comment kfix tag", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Closed in kfix7.\n" }, "comment cites kfix"},
		{"comment round number", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Fixed in Round 3.\n" }, "comment cites round 3"},
		{"comment retired adr series", func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// Per ADR-0006.\n" }, "comment cites ADR-0006"},
		{"uncovered invariant", func(m map[string]string) {
			m[spec] = strings.Replace(goodSpec, "One writer (INV-1, FR-1)", "One writer (INV-1, INV-2, FR-1)", 1)
		}, "INV-2 is not cited by any test function"},
		{"invariant only in a helper", func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "package step1\n\nimport \"testing\"\n\n// INV-1\nfunc helper() {}\n\nfunc TestWriter(t *testing.T) { t.Log() }\n"
		}, "INV-1 is not cited by any test function"},
		{"test with an empty body", func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "package step1\n\nimport \"testing\"\n\n// INV-1\nfunc TestWriter(t *testing.T) {}\n"
		}, "INV-1 is not cited by any test function"},
		{"build-excluded test", func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "//go:build ignore\n\n" + baseline()["acceptance/step1/a_test.go"]
		}, "INV-1 is not cited by any test function"},
		{"unqualified sibling id", func(m map[string]string) { m[statusDoc] += "- needs FR-77\n" }, "cites FR-77, which is not defined"},
		{"stale path outside an acceptance readme", func(m map[string]string) { m["AGENTS.md"] += "See `docs/SPEC.md`.\n" }, "`docs/SPEC.md` does not exist"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := baseline()
			c.mutate(m)
			got, _ := run(t, m)
			for _, p := range got {
				if strings.Contains(p, c.want) {
					return
				}
			}
			t.Errorf("want a problem containing %q, got:\n%s", c.want, strings.Join(got, "\n"))
		})
	}
}

// Valid input the rules must keep accepting.
func TestValidFormsPass(t *testing.T) {
	for name, mutate := range map[string]func(map[string]string){
		"path resolved by its tail": func(m map[string]string) {
			m["ui/static/x.js"] = "x\n"
			m["openspec/specs/demo/spec.md"] += "\nServed from `static/x.js`.\n"
		},
		"obsolete id cited":    func(m map[string]string) { m[statusDoc] += "- FR-9 stays retired\n" },
		"decision entry cited": func(m map[string]string) { m["engine/x.go"] = "package engine\n\n// One writer (ADR 0001).\n" },
		"qualified sibling id": func(m map[string]string) { m[statusDoc] += "- needs hostres FR-77 and hostres S-3\n" },
		"wildcard test name":   func(m map[string]string) { m[statusDoc] += "- TestWri* on a host\n" },
		"subtest name":         func(m map[string]string) { m[statusDoc] += "- `TestWriter/fast` on a host\n" },
		"captured testdata is not scanned": func(m map[string]string) {
			m["adapters/vault/testdata/result.json"] = "{\"text\": \"FR-61 and FR-63\"}\n"
		},
		"open change delta defines its ids": func(m map[string]string) {
			m["openspec/changes/grow/proposal.md"] = "# grow\n\n## Why\nNotes.\n"
			m["openspec/changes/grow/specs/demo/spec.md"] = "## ADDED Requirements\n\n### Requirement: Notes (FR-200)\nFaro SHALL keep notes.\n\n#### Scenario: Notes (step1: TestWriter)\n- **WHEN** a note is written\n- **THEN** it is kept\n"
			m[statusDoc] += "- FR-200 next\n"
		},
		"allowed comment ids": func(m map[string]string) {
			m["engine/x.go"] = "package engine\n\n// Enforces INV-1 and ADR 0001 (G-1a, X-1) in around 2 ms (round-trip).\n"
		},
		"process ids allowed in test files": func(m map[string]string) {
			m["engine/x_test.go"] = "package engine\n\n// Regression for K-87, kfix7 round 2, AC-3.\n"
		},
		"aliased testing import": func(m map[string]string) {
			m["acceptance/step1/a_test.go"] = "package step1\n\nimport tt \"testing\"\n\n// INV-1\nfunc TestWriter(t *tt.T) { t.Log() }\n"
		},
		"fence inside a blockquote": func(m map[string]string) {
			m["README.md"] += "> ```\n> See `gone/x.go` and [x](gone.md).\n> ```\n"
		},
	} {
		t.Run(name, func(t *testing.T) {
			m := baseline()
			mutate(m)
			if p, _ := run(t, m); len(p) != 0 {
				t.Fatalf("problems:\n%s", strings.Join(p, "\n"))
			}
		})
	}
}

// The acceptance author owns acceptance/<step>/README.md: a pointer there to
// a retired document is a warning, not a failure of the run that retired it.
func TestRetiredReferenceInAcceptanceReadmeWarns(t *testing.T) {
	m := baseline()
	m["acceptance/step1/README.md"] += "Rules: `.agents/skills/acceptance-tests/references/step1.md`, [spec](../../docs/SPEC.md).\n"
	p, w := run(t, m)
	if len(p) != 0 || len(w) != 2 {
		t.Fatalf("want two warnings and no problem, got problems:\n%s\nwarnings:\n%s", strings.Join(p, "\n"), strings.Join(w, "\n"))
	}
}

// A retired directory left in the work tree is caught even when untracked,
// since agent tooling would still load it.
func TestUntrackedRetiredDirectory(t *testing.T) {
	withPreserved(t, "INV-1 FR-1 NFR-2 FR-9")
	root, names := buildTree(t, baseline())
	if err := os.MkdirAll(filepath.Join(root, ".claude", "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, _ := Check(root, names)
	if !strings.Contains(strings.Join(p, "\n"), ".claude/skills: retired") {
		t.Fatalf("want the untracked skills directory refused, got:\n%s", strings.Join(p, "\n"))
	}
}

func TestIsTestFunc(t *testing.T) {
	src := "package p\n\nimport \"testing\"\n\n" +
		"func Test(t *testing.T) {}\nfunc TestX(t *testing.T) {}\nfunc Test_x(*testing.T) {}\nfunc TestÄ(t *testing.T) {}\n" +
		"func Testimony(t *testing.T) {}\nfunc TestY(t *testing.T, n int) {}\nfunc TestZ[T any](t *testing.T) {}\n" +
		"func TestW(t testing.T) {}\nfunc TestV(t *testing.B) {}\nfunc Testé(t *testing.T) {}\n"
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "p_test.go", src, 0)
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

func TestTestTokens(t *testing.T) {
	got := testTokens("(step3: TestA1, TestB_c; x: TestPrefix*) Tests, Testimony, xTestC, TestD/sub")
	if strings.Join(got, " ") != "TestA1 TestB_c TestPrefix* TestD" {
		t.Errorf("tokens = %v", got)
	}
	pk := headingPackages("#### Scenario: G-2 cancel (step3: TestA, TestB; step8: TestC)")
	if pk["TestA"] != "step3" || pk["TestB"] != "step3" || pk["TestC"] != "step8" {
		t.Errorf("packages = %v", pk)
	}
}

func TestNotPaths(t *testing.T) {
	r := newRepo(".", []string{"engine/writer.go", "docs/status.md", "ui/static/x.js"})
	for _, s := range []string{
		"res-<class>-L<32 hex>.slice", "/dev/dri/renderD*", "$STATE_DIR/tokens", "go test ./engine/...",
		"event/lease-expired", "memory.events", "https://x/docs/a.md", "engine.Options", "delivery_dir/intent", "ro/web",
	} {
		if p, ok := r.repoPath(s); ok {
			t.Errorf("%q treated as repo path %q", s, p)
		}
	}
	for s, want := range map[string]string{
		"engine/writer.go:12": "engine/writer.go", "./engine/...": "engine", "retired/Makefile": "retired/Makefile",
		"Makefile": "Makefile", "docs/": "docs", "AGENTS.md": "AGENTS.md", "static/x.js": "static/x.js",
	} {
		if p, ok := r.repoPath(s); !ok || p != want {
			t.Errorf("%q: got %q %v, want %q", s, p, ok, want)
		}
	}
}

func TestCitations(t *testing.T) {
	if got := citations("FR-1, NFR-2, xFR-3, (FR-40) FR- FR-x INV-12a", "FR-"); strings.Join(got, " ") != "FR-1 FR-40" {
		t.Errorf("FR citations = %v", got)
	}
	if got := citations("G-1a, G-2, (L-3b) G-1A xG-4 R-9c.", "G-"); strings.Join(got, " ") != "G-1a G-2" {
		t.Errorf("G citations = %v", got)
	}
	if got := adrCitations("ADR 0001, ADR 12, ADR 00012, ADR 0002."); strings.Join(got, " ") != "0001 0002" {
		t.Errorf("ADR citations = %v", got)
	}
}
