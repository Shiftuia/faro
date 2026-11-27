package step3_test

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
	"unicode"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// Step 3l, amended rule 1':
// AC-1: The generated wire descriptions tell the agent the value rules for each affected field.
// AC-2: Core turns violations into invalid_output even when the report envelope is valid.
// AC-3: Core accepts and preserves values on the allowed side of the same rules.
func TestAgentFacingResearchConstraints(t *testing.T) {
	wire, wireSchema := researchWireSchema(t)
	env := newEnv(t)
	g, err := declarationWith(t, func(d map[string]any) { d["decision_auto_default"] = true })
	if err != nil {
		t.Fatal(err)
	}
	env.Graph = g

	check := func(t *testing.T, body map[string]any, valid bool) {
		t.Helper()
		if valid {
			if err := wireSchema.Validate(body); err != nil {
				t.Fatalf("wire schema rejected valid result: %v", err)
			}
			if _, err := decode.Decode("faro/result.research.v1", mustJSON(t, body)); err != nil {
				t.Fatalf("full research decoder rejected valid result: %v", err)
			}
		}

		w := newWorldEnv(t, env)
		run := w.toRunning()
		key := contract.StageOutcome(body["status"].(string))
		in := w.endedWith(run, contract.OutputContractFaroResultResearchV1, key, body)
		expectValidEnvelope(t, in)
		res := w.accept(in)
		if !valid {
			mustInvalidOutputPath(t, w, res, run)
			return
		}
		rec := w.run(run)
		if rec.State != contract.StageRunStateSucceeded || !jsonEqual(t, rec.Result, body) {
			t.Fatalf("core did not preserve the valid result: %s", describe(in, res.out))
		}
		if key == contract.StageOutcomeBlocked {
			question := body["question"].(map[string]any)
			gate := w.openGate()
			if gate == nil || gate.Kind != contract.GateKindDecision ||
				string(gate.DefaultOption) != question["default_option"] || gate.Question != question["text"] {
				t.Fatalf("valid result did not open the requested decision gate: %s", describe(in, res.out))
			}
			for _, item := range question["options"].([]any) {
				option := item.(map[string]any)
				if !slices.ContainsFunc(gate.Options, func(got contract.Option) bool {
					return string(got.ID) == option["id"] && string(got.Label) == option["label"] && got.Effect == contract.GateEffectResume
				}) {
					t.Errorf("decision gate lost agent option %v", option)
				}
			}
		}
	}

	const question = "Continue the research?"
	decision := func() map[string]any { return blockedBody(question, "cancel", [2]string{"go", "Go"}) }
	questionObject := func(body map[string]any) map[string]any { return body["question"].(map[string]any) }
	firstObject := func(body map[string]any, array string) map[string]any {
		return body[array].([]any)[0].(map[string]any)
	}

	questionProps := []string{"$defs", "question", "properties"}
	optionProps := []string{"$defs", "question", "properties", "options", "items", "properties"}
	for _, field := range []struct {
		name      string
		wirePath  []string
		multiline bool
		set       func(map[string]any, string)
	}{
		{"title", []string{"properties", "title"}, false, func(b map[string]any, s string) { b["title"] = s }},
		{"summary", []string{"properties", "summary"}, true, func(b map[string]any, s string) { b["summary"] = s }},
		{"document_md", []string{"properties", "document_md"}, true, func(b map[string]any, s string) { b["document_md"] = s }},
		{"sources[].ref", []string{"properties", "sources", "items", "properties", "ref"}, true, func(b map[string]any, s string) { firstObject(b, "sources")["ref"] = s }},
		{"sources[].note", []string{"properties", "sources", "items", "properties", "note"}, true, func(b map[string]any, s string) { firstObject(b, "sources")["note"] = s }},
		{"findings[].finding", []string{"properties", "findings", "items", "properties", "finding"}, true, func(b map[string]any, s string) { firstObject(b, "findings")["finding"] = s }},
		{"findings[].evidence", []string{"properties", "findings", "items", "properties", "evidence"}, true, func(b map[string]any, s string) { firstObject(b, "findings")["evidence"] = s }},
		{"open_questions[]", []string{"properties", "open_questions", "items"}, true, func(b map[string]any, s string) { b["open_questions"] = []any{s} }},
		{"question.text", append(questionProps, "text"), true, func(b map[string]any, s string) { questionObject(b)["text"] = s }},
		{"question.options[].label", append(optionProps, "label"), false, func(b map[string]any, s string) { firstObject(questionObject(b), "options")["label"] = s }},
		{"question.options[].id", append(optionProps, "id"), false, func(b map[string]any, s string) { firstObject(questionObject(b), "options")["id"] = s }},
		{"question.default_option", append(questionProps, "default_option"), false, func(b map[string]any, s string) { questionObject(b)["default_option"] = s }},
	} {
		t.Run(field.name, func(t *testing.T) {
			desc := researchConstraintDescription(wire, field.name, field.wirePath...)
			if field.name == "question.default_option" {
				// An offered ID inherits the documented constraints on options[].id.
				requireResearchDescription(t, desc, "control", "options[].id", "offered option", "listed option")
			} else {
				requireResearchDescription(t, desc, "control")
			}
			if field.multiline {
				requireResearchDescription(t, desc, "tab", `\t`)
				requireResearchDescription(t, desc, "newline", "line feed", `\n`)
				requireResearchDescription(t, desc, "carriage return", `\r`)
			}

			body := func(s string) map[string]any {
				b := researchBody(false)
				if strings.HasPrefix(field.name, "question.") {
					b = decision()
				}
				field.set(b, s)
				return b
			}
			for _, sample := range []struct{ name, value string }{
				{"NUL", "до\x00после"},
				{"BEL", "до\x07после"},
				{"DEL", "до\x7fпосле"},
				{"C1", "до\u0085после"},
			} {
				t.Run(sample.name, func(t *testing.T) { check(t, body(sample.value), false) })
			}
			t.Run("tab and line breaks", func(t *testing.T) {
				check(t, body("до\t\r\nпосле"), field.multiline)
			})
		})
	}

	for _, limit := range []struct {
		name     string
		wirePath []string
		maxRunes int
		body     func(string) map[string]any
	}{
		{"question.text", append(questionProps, "text"), 4000,
			func(s string) map[string]any { return blockedBody(s, "cancel", [2]string{"go", "Go"}) }},
		{"question.options[].id", append(optionProps, "id"), 64,
			func(s string) map[string]any { return blockedBody(question, "cancel", [2]string{s, "Go"}) }},
		{"question.options[].label", append(optionProps, "label"), 200,
			func(s string) map[string]any { return blockedBody(question, "cancel", [2]string{"go", s}) }},
	} {
		t.Run("length/"+limit.name, func(t *testing.T) {
			desc := researchConstraintDescription(wire, limit.name, limit.wirePath...)
			requireResearchDescription(t, desc, strconv.Itoa(limit.maxRunes))
			requireResearchDescription(t, desc, "1", "nonempty", "non-empty", "at least one")
			requireResearchDescription(t, desc, "character", "rune", "code point")
			for _, sample := range []struct {
				name  string
				runes int
				valid bool
			}{
				{"empty", 0, false}, {"minimum", 1, true},
				{"maximum", limit.maxRunes, true}, {"above maximum", limit.maxRunes + 1, false},
			} {
				t.Run(sample.name, func(t *testing.T) {
					check(t, limit.body(strings.Repeat("д", sample.runes)), sample.valid)
				})
			}
		})
	}

	t.Run("option IDs in the shipped timeout fixture", func(t *testing.T) {
		desc := researchConstraintDescription(wire, "question.options[].id", append(optionProps, "id")...)
		requireResearchDescription(t, desc, "whitespace", "white space", "space")
		for _, sample := range []struct {
			id    string
			valid bool
		}{
			{"go", true}, {"continue research", false}, {"go-ahead.v1_x", true}, {"go\u00a0ahead", true},
		} {
			t.Run(sample.id, func(t *testing.T) {
				check(t, blockedBody(question, "cancel", [2]string{sample.id, "Go"}), sample.valid)
			})
		}
		for _, option := range gateKinds(t)["decision"].options {
			t.Run("reserved/"+option.id, func(t *testing.T) {
				requireResearchDescription(t, desc, "reserved", "fixed")
				requireResearchDescription(t, desc, option.id)
				fixed := blockedBody(question, "cancel", [2]string{"go", "Go"}, [2]string{option.id, "Reserved"})
				check(t, fixed, false)
				check(t, blockedBody(question, "cancel", [2]string{option.id + "-later", "Go"}), true)
			})
		}
	})
}

// AC-4: Editing the fixed option policy once changes both the wire guidance and
// core's reserved-ID checks. In particular, the old ID can become an agent option.
func TestResearchReservedIDsFollowRegeneratedPolicy(t *testing.T) {
	const probe = "FARO_STEP3_RESERVED_ID_PROBE"
	const reserved = "stop-research"
	if os.Getenv(probe) == "1" {
		wire, _ := researchWireSchema(t)
		desc := researchConstraintDescription(wire, "question.options[].id",
			"$defs", "question", "properties", "options", "items", "properties", "id")
		requireResearchDescription(t, desc, "reserved", "fixed")
		requireResearchDescription(t, desc, reserved)
		for _, id := range []string{reserved, "cancel"} {
			t.Run(id, func(t *testing.T) {
				w := newWorld(t)
				run := w.toRunning()
				body := blockedBody("Continue?", "go", [2]string{"go", "Go"}, [2]string{id, "Alternative"})
				in := w.endedWith(run, contract.OutputContractFaroResultResearchV1, contract.StageOutcomeBlocked, body)
				expectValidEnvelope(t, in)
				res := w.accept(in)
				if id == reserved {
					mustInvalidOutputPath(t, w, res, run)
					return
				}
				gate := w.openGate()
				if gate == nil || gate.Kind != contract.GateKindDecision ||
					optionMap(gate.Options)[id] != "resume" || optionMap(gate.Options)[reserved] != "cancel" {
					t.Fatalf("decision gate did not distinguish the agent and fixed options: %s", describe(in, res.out))
				}
			})
		}
		return
	}
	if testing.Short() {
		t.Skip("regenerates a modified decision policy in a temporary tree")
	}

	src := readFile(t, filepath.Join(contractsDir, "gate.v1.json"))
	policy := rawMembers(t, src, "gate.v1")["x-faro-gate-kinds"]
	kinds := rawMembers(t, policy, "gate kinds")
	decision := rawMembers(t, kinds["decision"], "decision")
	options := rawMembers(t, decision["options"], "decision options")
	options[reserved] = options["cancel"]
	delete(options, "cancel")
	decision["options"] = mustJSON(t, options)
	gate := replacePolicyObject(t, src, kinds["decision"], mustJSON(t, decision))

	dir := copyTree(t)
	if err := os.WriteFile(filepath.Join(dir, "contracts", "gate.v1.json"), gate, 0o644); err != nil {
		t.Fatal(err)
	}
	env := append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local", probe+"=1")
	for _, cmd := range []*exec.Cmd{
		exec.Command("make", "-s", "contracts"),
		exec.Command("go", "test", "./acceptance/step3", "-run", "TestResearchReservedIDsFollowRegeneratedPolicy", "-count=1"),
	} {
		cmd.Dir, cmd.Env = dir, env
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%v with modified decision policy: %v\n%s", cmd.Args, err, out)
		}
	}
}

// AC-5: The pre-generator result and gate paths must drop their handwritten
// value checks when the generated validators take over. Shared helpers can
// still serve other contracts, and shape and routing checks still belong here.
func TestResearchResultPathsDropHandwrittenValueChecks(t *testing.T) {
	fileSet := token.NewFileSet()
	coreDir := filepath.Join(repoRoot, "core", "task")
	entries, err := os.ReadDir(coreDir)
	if err != nil {
		t.Fatal(err)
	}
	var resultPaths []*ast.FuncDecl
	generated := map[string]bool{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		file, err := parser.ParseFile(fileSet, filepath.Join(coreDir, name), nil, parser.ParseComments)
		if err != nil {
			t.Fatal(err)
		}
		for _, decl := range file.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil {
				continue
			}
			if ast.IsGenerated(file) {
				generated[fn.Name.Name] = true
				continue
			}
			switch fn.Name.Name {
			case "validateResearchResultBody", "parseDecisionQuestion":
				resultPaths = append(resultPaths, fn)
			}
		}
	}
	for _, fn := range resultPaths {
		ast.Inspect(fn.Body, func(node ast.Node) bool {
			switch expr := node.(type) {
			case *ast.CallExpr:
				if id, ok := expr.Fun.(*ast.Ident); ok && !generated[id.Name] {
					switch id.Name {
					case "validAgentText", "validKey", "runeLenInRange":
						t.Errorf("%s: %s calls handwritten %s outside the generated value rules", fileSet.Position(id.Pos()), fn.Name, id.Name)
					}
				}
			case *ast.IfStmt:
				ast.Inspect(expr.Cond, func(condition ast.Node) bool {
					if index, ok := condition.(*ast.IndexExpr); ok {
						if id, ok := index.X.(*ast.Ident); ok && id.Name == "fixedIDs" {
							t.Errorf("%s: %s checks reserved IDs outside the generated value rules", fileSet.Position(id.Pos()), fn.Name)
						}
					}
					return true
				})
			}
			return true
		})
	}
}

// Accept field-local prose and explicitly named rules in the top-level description.
func researchConstraintDescription(wire map[string]any, field string, path ...string) string {
	local, _ := dig(wire, append(path, "description")...).(string)
	if field == "open_questions[]" {
		// This array contains only strings, so its description can explain the item rule.
		array, _ := dig(wire, "properties", "open_questions", "description").(string)
		local += "\n" + array
	}
	root, _ := wire["description"].(string)
	for _, line := range strings.Split(root, "\n") {
		if strings.Contains(line, field) {
			local += "\n" + line
		}
	}
	return strings.ToLower(strings.ReplaceAll(local, ",", ""))
}

func requireResearchDescription(t *testing.T, description string, alternatives ...string) {
	t.Helper()
	for _, text := range alternatives {
		if _, err := strconv.Atoi(text); err == nil {
			words := strings.FieldsFunc(description, func(r rune) bool {
				return !unicode.IsLetter(r) && !unicode.IsDigit(r)
			})
			if slices.Contains(words, text) {
				return
			}
			continue
		}
		if strings.Contains(description, text) {
			return
		}
	}
	t.Errorf("generated wire description %q must explain %s", description, strings.Join(alternatives, " or "))
}
