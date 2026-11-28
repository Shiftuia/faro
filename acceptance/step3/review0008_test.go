package step3_test

// Amendment 3g (brief docs/archive/plan/f3-03g-amend-and-fix.md, verification 0008): R4-1 … R4-6.
//
// R4-1: option pairing and the agent default are structured members of gate.v1 x-faro-gate-kinds; nothing is read
// from `note` text and no `<…>` sentinel names a member. gateKinds below is the one reader of that table in these
// tests; the shape it reads is README rule 5 ("x-faro-gate-kinds shape").

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

// gkOption is one fixed option of a gate kind, in contract order.
type gkOption struct {
	id, effect, label string
	requires          []string
}

// gkSpec is one gate kind of x-faro-gate-kinds.
type gkSpec struct {
	actors       []string // sorted
	agentDefault bool
	deflt        string // "" when agentDefault
	agentEffect  string // "" when the kind takes no agent options
	options      []gkOption
}

var (
	gkKindMembers   = []string{"actors", "agent_default", "agent_options", "deadline", "default", "options"}
	gkOptionMembers = []string{"effect", "label", "note", "requires"}
	gkAgentMembers  = []string{"effect", "note"}
)

// orderedKeys returns the member names of a JSON object in document order.
func orderedKeys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	dec := json.NewDecoder(bytes.NewReader(raw))
	if tok, err := dec.Token(); err != nil || tok != json.Delim('{') {
		t.Fatalf("not a JSON object: %s", raw)
	}
	var keys []string
	for dec.More() {
		tok, err := dec.Token()
		if err != nil {
			t.Fatal(err)
		}
		keys = append(keys, tok.(string))
		var skip json.RawMessage
		if err := dec.Decode(&skip); err != nil {
			t.Fatal(err)
		}
	}
	return keys
}

func rawMembers(t *testing.T, raw json.RawMessage, what string) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("%s is not an object: %v", what, err)
	}
	return m
}

func unknownMembers(m map[string]json.RawMessage, known []string) []string {
	var out []string
	for k := range m {
		if !slices.Contains(known, k) {
			out = append(out, k)
		}
	}
	slices.Sort(out)
	return out
}

// gateKinds reads x-faro-gate-kinds by its structured members only (no note text, no sentinels) and fails the test
// when a required member is missing or has the wrong type.
func gateKinds(t *testing.T) map[string]gkSpec {
	t.Helper()
	file := rawMembers(t, readFile(t, filepath.Join(contractsDir, "gate.v1.json")), "gate.v1.json")
	kinds := rawMembers(t, file["x-faro-gate-kinds"], "x-faro-gate-kinds")
	out := map[string]gkSpec{}
	for kind, raw := range kinds {
		m := rawMembers(t, raw, kind)
		var spec gkSpec
		if err := json.Unmarshal(m["actors"], &spec.actors); err != nil || len(spec.actors) == 0 {
			t.Fatalf("x-faro-gate-kinds.%s.actors: %v", kind, err)
		}
		slices.Sort(spec.actors)
		if err := json.Unmarshal(m["agent_default"], &spec.agentDefault); err != nil || m["agent_default"] == nil {
			t.Fatalf("x-faro-gate-kinds.%s.agent_default must be a boolean (R4-1): %v", kind, err)
		}
		if d, ok := m["default"]; ok {
			if err := json.Unmarshal(d, &spec.deflt); err != nil {
				t.Fatalf("x-faro-gate-kinds.%s.default must be an option id: %v", kind, err)
			}
		}
		if a, ok := m["agent_options"]; ok {
			var ao struct {
				Effect string `json:"effect"`
			}
			if err := json.Unmarshal(a, &ao); err != nil || ao.Effect == "" {
				t.Fatalf("x-faro-gate-kinds.%s.agent_options.effect: %v", kind, err)
			}
			spec.agentEffect = ao.Effect
		}
		opts := rawMembers(t, m["options"], kind+".options")
		for _, id := range orderedKeys(t, m["options"]) {
			var o struct {
				Effect   string   `json:"effect"`
				Label    string   `json:"label"`
				Requires []string `json:"requires"`
			}
			if err := json.Unmarshal(opts[id], &o); err != nil {
				t.Fatalf("x-faro-gate-kinds.%s.options.%s: %v", kind, id, err)
			}
			spec.options = append(spec.options, gkOption{id: id, effect: o.Effect, label: o.Label, requires: o.Requires})
		}
		out[kind] = spec
	}
	return out
}

func (s gkSpec) option(id string) (gkOption, bool) {
	for _, o := range s.options {
		if o.id == id {
			return o, true
		}
	}
	return gkOption{}, false
}

// TestR41GateKindsAreStructured — R4-1: the table has only known members, every kind says agent_default as a
// boolean, a default exists iff agent_default is false and names a fixed option, agent options are a member (not a
// `<…>` sentinel) iff agent_default is true, every option has an effect of the contract and a label of 1..200, and
// `requires` names only answer values gate.answered carries. The failure options are listed in the order of
// options_failure.
func TestR41GateKindsAreStructured(t *testing.T) {
	file := rawMembers(t, readFile(t, filepath.Join(contractsDir, "gate.v1.json")), "gate.v1.json")
	if bytes.Contains(file["x-faro-gate-kinds"], []byte(`"<`)) {
		t.Error("x-faro-gate-kinds still has a <…> sentinel member or value (R4-1)")
	}
	effects := schemaEnum(t, "common.v1.json", "$defs", "gate_effect")
	answerValues := []string{}
	for name := range dig(schemaJSON(t, "event.v1.json"), "$defs", "payload", "gate_answered", "properties").(map[string]any) {
		if name != "gate_id" && name != "option" && name != "reason" {
			answerValues = append(answerValues, name)
		}
	}
	kinds := rawMembers(t, file["x-faro-gate-kinds"], "x-faro-gate-kinds")
	for kind, raw := range kinds {
		m := rawMembers(t, raw, kind)
		if u := unknownMembers(m, gkKindMembers); len(u) > 0 {
			t.Errorf("x-faro-gate-kinds.%s has unknown members %v", kind, u)
		}
		if a, ok := m["agent_options"]; ok {
			if u := unknownMembers(rawMembers(t, a, kind+".agent_options"), gkAgentMembers); len(u) > 0 {
				t.Errorf("x-faro-gate-kinds.%s.agent_options has unknown members %v", kind, u)
			}
		}
		for id, o := range rawMembers(t, m["options"], kind+".options") {
			if u := unknownMembers(rawMembers(t, o, id), gkOptionMembers); len(u) > 0 {
				t.Errorf("x-faro-gate-kinds.%s.options.%s has unknown members %v", kind, id, u)
			}
		}
	}
	specs := gateKinds(t)
	for _, k := range schemaEnum(t, "common.v1.json", "$defs", "gate_kind") {
		s, ok := specs[k]
		if !ok {
			t.Errorf("gate kind %s has no x-faro-gate-kinds entry", k)
			continue
		}
		if s.agentDefault == (s.deflt != "") {
			t.Errorf("%s: agent_default %v with default %q; a default exists iff agent_default is false", k, s.agentDefault, s.deflt)
		}
		if _, ok := s.option(s.deflt); s.deflt != "" && !ok {
			t.Errorf("%s: default %q is not a fixed option", k, s.deflt)
		}
		if s.agentDefault != (s.agentEffect != "") {
			t.Errorf("%s: agent_options must be present iff agent_default is true", k)
		}
		if s.agentEffect != "" && !slices.Contains(effects, s.agentEffect) {
			t.Errorf("%s: agent option effect %q is not a gate_effect", k, s.agentEffect)
		}
		for _, o := range s.options {
			if !slices.Contains(effects, o.effect) {
				t.Errorf("%s.%s: effect %q is not a gate_effect", k, o.id, o.effect)
			}
			if n := utf8.RuneCountInString(o.label); n < 1 || n > 200 {
				t.Errorf("%s.%s: label %q must be 1..200 characters (common.v1 label; R4-6)", k, o.id, o.label)
			}
			for _, r := range o.requires {
				if !slices.Contains(answerValues, r) {
					t.Errorf("%s.%s requires %q, which gate.answered does not carry", k, o.id, r)
				}
			}
		}
	}
	var ids []string
	for _, o := range specs["failure"].options {
		ids = append(ids, o.id)
	}
	if want := schemaEnumOrdered(t, "gate.v1.json", "$defs", "options_failure"); !slices.Equal(ids, want) {
		t.Errorf("failure options in contract order %v; options_failure lists %v", ids, want)
	}
	if o, _ := specs["failure"].option("extend_budget"); !slices.Equal(o.requires, []string{"extend_budget_s"}) {
		t.Errorf("failure.options.extend_budget.requires = %v, want [extend_budget_s] (R4-1)", o.requires)
	}
}

// schemaEnumOrdered returns a string enum in document order.
func schemaEnumOrdered(t *testing.T, file string, path ...string) []string {
	t.Helper()
	list, _ := dig(schemaJSON(t, file), path...).(map[string]any)["enum"].([]any)
	var out []string
	for _, v := range list {
		out = append(out, v.(string))
	}
	return out
}

// TestR41GeneratorReadsStructureNotProse — R4-1, the counterexample of verification 0008: in a copy of the tree,
// rewording a note leaves the generated code (comments aside) unchanged, dropping `requires` changes it, and an
// unknown member makes `make contracts` fail. Skipped with -short.
func TestR41GeneratorReadsStructureNotProse(t *testing.T) {
	if testing.Short() {
		t.Skip("runs make contracts in copies of the tree; skipped with -short")
	}
	gateKinds(t) // the structured members must exist before they can be edited
	gate := readFile(t, filepath.Join(contractsDir, "gate.v1.json"))
	base := generatedCode(t, gate, true)
	gateMembers := rawMembers(t, gate, "gate.v1.json")
	kindMembers := rawMembers(t, gateMembers["x-faro-gate-kinds"], "x-faro-gate-kinds")
	optionOrder := make(map[string][]string, len(kindMembers))
	for kind, raw := range kindMembers {
		if options := rawMembers(t, raw, kind)["options"]; options != nil {
			optionOrder[kind] = orderedKeys(t, options)
		}
	}
	edit := func(f func(kinds map[string]any)) []byte {
		var g map[string]any
		if err := json.Unmarshal(gate, &g); err != nil {
			t.Fatal(err)
		}
		kinds := g["x-faro-gate-kinds"].(map[string]any)
		f(kinds)
		// JSON marshaling sorts map keys. Encode each option table in document order.
		for kind, ids := range optionOrder {
			members := kinds[kind].(map[string]any)
			options := members["options"].(map[string]any)
			var table bytes.Buffer
			table.WriteByte('{')
			for i, id := range ids {
				if i > 0 {
					table.WriteByte(',')
				}
				table.Write(mustJSON(t, id))
				table.WriteByte(':')
				table.Write(mustJSON(t, options[id]))
			}
			table.WriteByte('}')
			members["options"] = json.RawMessage(table.Bytes())
		}
		return mustJSON(t, g)
	}
	opt := func(k map[string]any, kind, id string) map[string]any {
		return k[kind].(map[string]any)["options"].(map[string]any)[id].(map[string]any)
	}
	reworded := edit(func(k map[string]any) {
		opt(k, "failure", "extend_budget")["note"] = "never needs extend_budget_s; needs an amount"
		opt(k, "failure", "retry")["note"] = "needs extend_budget_s"
	})
	if got := generatedCode(t, reworded, true); !bytes.Equal(got, base) {
		t.Error("rewording a note changed the generated code: the generator reads prose (R4-1)")
	}
	dropped := edit(func(k map[string]any) { delete(opt(k, "failure", "extend_budget"), "requires") })
	if got := generatedCode(t, dropped, true); bytes.Equal(got, base) {
		t.Error("dropping failure.options.extend_budget.requires did not change the generated code")
	}
	for name, f := range map[string]func(k map[string]any){
		"option member":          func(k map[string]any) { opt(k, "failure", "retry")["needs"] = []any{"extend_budget_s"} },
		"kind member":            func(k map[string]any) { k["failure"].(map[string]any)["default_when"] = "always" },
		"requires value":         func(k map[string]any) { opt(k, "failure", "extend_budget")["requires"] = []any{"budget"} },
		"agent default":          func(k map[string]any) { k["decision"].(map[string]any)["agent_default"] = "yes" },
		"agent member":           func(k map[string]any) { k["decision"].(map[string]any)["agent_options"].(map[string]any)["max"] = 3 },
		"effect not in the enum": func(k map[string]any) { opt(k, "failure", "retry")["effect"] = "approve" },
	} {
		if generatedCode(t, edit(f), false) != nil {
			t.Errorf("make contracts accepts an unknown or ill-typed %s in x-faro-gate-kinds (fail closed, R4-1)", name)
		}
	}
}

// generatedCode runs make contracts in a copy of the tracked tree with gate.v1.json replaced and returns the
// generated Go files that mention x-faro-gate-kinds, without comment lines; nil if make contracts fails (then
// mustSucceed fails the test).
func generatedCode(t *testing.T, gate []byte, mustSucceed bool) []byte {
	t.Helper()
	dir := copyTree(t)
	if err := os.WriteFile(filepath.Join(dir, "contracts", "gate.v1.json"), gate, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("make", "-s", "contracts")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off", "GOTOOLCHAIN=local")
	if out, err := cmd.CombinedOutput(); err != nil {
		if mustSucceed {
			t.Fatalf("make contracts: %v\n%s", err, out)
		}
		return nil
	}
	var b bytes.Buffer
	for _, sub := range []string{"contract", "core/task", "core/graph"} {
		entries, _ := os.ReadDir(filepath.Join(dir, sub))
		for _, e := range entries {
			src, err := os.ReadFile(filepath.Join(dir, sub, e.Name()))
			if err != nil || !strings.HasSuffix(e.Name(), ".go") || !bytes.Contains(src, []byte("x-faro-gate-kinds")) ||
				!bytes.HasPrefix(src, []byte("// Code generated")) {
				continue
			}
			for _, line := range strings.Split(string(src), "\n") {
				if !strings.HasPrefix(strings.TrimSpace(line), "//") {
					b.WriteString(line + "\n")
				}
			}
		}
	}
	if b.Len() == 0 {
		t.Fatal("make contracts generated no file that holds x-faro-gate-kinds")
	}
	return b.Bytes()
}

// copyTree copies the tracked files of the repository into a temporary directory.
func copyTree(t *testing.T) string {
	t.Helper()
	root, err := filepath.Abs(repoRoot)
	if err != nil {
		t.Fatal(err)
	}
	ls := exec.Command("git", "ls-files", "-z", "--cached")
	ls.Dir = root
	listing, err := ls.Output()
	if err != nil {
		t.Skipf("git ls-files: %v", err)
	}
	dir := t.TempDir()
	for _, rel := range strings.Split(string(listing), "\x00") {
		if rel == "" {
			continue
		}
		src := filepath.Join(root, filepath.FromSlash(rel))
		info, err := os.Lstat(src)
		if errors.Is(err, fs.ErrNotExist) || err == nil && !info.Mode().IsRegular() {
			continue
		}
		in, err := os.Open(src)
		if err != nil {
			t.Fatal(err)
		}
		dst := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			t.Fatal(err)
		}
		out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, info.Mode().Perm())
		if err != nil {
			t.Fatal(err)
		}
		_, cerr := io.Copy(out, in)
		_ = in.Close()
		if err := errors.Join(cerr, out.Close()); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// TestR42AgentOptionIDsAreKeys — R4-2: an agent option id must satisfy the common.v1 key rule (no whitespace or
// control characters, checked by a byte loop) besides its length, else the invalid_output path; lengths count
// characters, not bytes (Cyrillic boundaries for labels, ids and the question).
func TestR42AgentOptionIDsAreKeys(t *testing.T) {
	cyr := func(n int) string { return strings.Repeat("д", n) }
	good := map[string]map[string]any{
		"cyrillic id":         blockedBody("Какой?", "да", [2]string{"да", "Да"}),
		"punctuation in id":   blockedBody("Which?", "go-ahead.v1_x", [2]string{"go-ahead.v1_x", "Go"}),
		"label of 200 (2 B)":  blockedBody("Which?", "a", [2]string{"a", cyr(200)}),
		"id of 64 (2 B)":      blockedBody("Which?", cyr(64), [2]string{cyr(64), "A"}),
		"question 4000 (2 B)": blockedBody(cyr(4000), "a", [2]string{"a", "A"}),
	}
	for name, body := range good {
		t.Run("accepted/"+name, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			res := w.accept(w.endedWith(run, contract.OutputContractFaroResultResearchV1, contract.StageOutcomeBlocked, body))
			if g := derivedOf[contract.EventPayloadGateOpened](res.out); len(g) != 1 || g[0].Kind != contract.GateKindDecision {
				t.Fatalf("want a decision gate, got %s", describe(res.in, res.out))
			}
		})
	}
	bad := map[string]map[string]any{
		"space":               blockedBody("Which?", "go ahead", [2]string{"go ahead", "Go"}),
		"leading space":       blockedBody("Which?", " a", [2]string{" a", "A"}),
		"trailing space":      blockedBody("Which?", "a ", [2]string{"a ", "A"}),
		"tab":                 blockedBody("Which?", "a\tb", [2]string{"a\tb", "A"}),
		"newline":             blockedBody("Which?", "a\nb", [2]string{"a\nb", "A"}),
		"carriage return":     blockedBody("Which?", "a\rb", [2]string{"a\rb", "A"}),
		"vertical tab":        blockedBody("Which?", "a\vb", [2]string{"a\vb", "A"}),
		"form feed":           blockedBody("Which?", "a\fb", [2]string{"a\fb", "A"}),
		"bell":                blockedBody("Which?", "a\x07", [2]string{"a\x07", "A"}),
		"nul":                 blockedBody("Which?", "a\x00", [2]string{"a\x00", "A"}),
		"delete":              blockedBody("Which?", "a\x7f", [2]string{"a\x7f", "A"}),
		"bad id, good other":  blockedBody("Which?", "ok", [2]string{"ok", "OK"}, [2]string{"not ok", "No"}),
		"label of 201 (2 B)":  blockedBody("Which?", "a", [2]string{"a", cyr(201)}),
		"id of 65 (2 B)":      blockedBody("Which?", cyr(65), [2]string{cyr(65), "A"}),
		"question 4001 (2 B)": blockedBody(cyr(4001), "a", [2]string{"a", "A"}),
	}
	for name, body := range bad {
		t.Run("invalid_output/"+name, func(t *testing.T) {
			w := newWorld(t)
			run := w.toRunning()
			res := w.accept(w.endedWith(run, contract.OutputContractFaroResultResearchV1, contract.StageOutcomeBlocked, body))
			mustInvalidOutputPath(t, w, res, run)
		})
	}
}

// TestR43AgentOptionCannotTakeAFixedID — R4-3: an agent option whose id is a fixed option id of the decision kind
// (from x-faro-gate-kinds, e.g. cancel) is the invalid_output path; the agent's option is never silently replaced.
func TestR43AgentOptionCannotTakeAFixedID(t *testing.T) {
	fixed := gateKinds(t)["decision"].options
	if len(fixed) == 0 {
		t.Fatal("x-faro-gate-kinds.decision has no fixed option; the test proves nothing")
	}
	for _, o := range fixed {
		for _, asDefault := range []bool{false, true} {
			deflt := "keep"
			if asDefault {
				deflt = o.id
			}
			w := newWorld(t)
			run := w.toRunning()
			body := blockedBody("Which?", deflt, [2]string{"keep", "Keep"}, [2]string{o.id, "The agent's own " + o.id})
			res := w.accept(w.endedWith(run, contract.OutputContractFaroResultResearchV1, contract.StageOutcomeBlocked, body))
			mustInvalidOutputPath(t, w, res, run)
		}
	}
}

// TestR44LimitNeedsAFutureReset — R4-4: a limit failure is a protocol_error unless resets_at > ts; one second after
// ts is the first reset that retries.
func TestR44LimitNeedsAFutureReset(t *testing.T) {
	for _, d := range []time.Duration{0, -time.Second, -5 * time.Hour} {
		w := newWorld(t)
		run := w.toRunning()
		sig := w.sig()
		res := w.accept(w.endedFail(run, contract.FailureClassLimit, sig, ptr(w.now.Add(d))))
		mustFailureGate(t, w, res, run, contract.FailureClassProtocolError, sig)
		if c := w.run(run).FailureClass; c == nil || *c != contract.FailureClassProtocolError {
			t.Fatalf("resets_at = ts%+v: stored failure_class %v, want protocol_error", d, c)
		}
	}
	w := newWorld(t)
	run := w.toRunning()
	res := w.accept(w.endedFail(run, contract.FailureClassLimit, w.sig(), ptr(w.now.Add(time.Second))))
	mustRetry(t, w, res, run, contract.FailureClassLimit, retryWant{attempt: 2, retryAfter: dur(time.Second), resumedFrom: true})
}

// TestR45UnknownResumedFromFailsClosed — R4-5: admitting a run whose resumed_from names no run of the task is an
// error with task.Output{} (checked by the oracle), whatever route the admit carries; no route is pinned by default.
func TestR45UnknownResumedFromFailsClosed(t *testing.T) {
	for _, route := range []string{"same", "other", "none"} {
		w := newWorld(t)
		r1 := w.toRunning()
		w.accept(w.endedFail(r1, contract.FailureClassLimit, w.sig(), ptr(w.now.Add(time.Hour))))
		r2 := w.last()
		w.advance(2 * time.Hour)
		w.state.Runs[len(w.state.Runs)-1].Record.ResumedFrom = ptr(uuid7(nsRunRnd, 9))
		in := w.admitted(r2, false)
		p := in.Payload.(contract.EventPayloadStageRunAdmitted)
		switch route {
		case "other":
			r := *p.Route
			r.AccountID = "claude-team"
			p.Route = &r
		case "none":
			p.Route = nil
		}
		in.Payload = p
		if r := w.try(in); r.err == nil {
			t.Errorf("route %s: admit of a run resumed from an unknown run gave no error (%s)", route, describe(r.in, r.out))
		}
	}
}

// TestR46FailureOptionsFollowTheContract — R4-6: a failure gate lists exactly the contract's fixed options, in
// contract order, with the contract's labels and effects (nothing invented); its default is the contract's.
func TestR46FailureOptionsFollowTheContract(t *testing.T) {
	spec := gateKinds(t)["failure"]
	var want []contract.Option
	for _, o := range spec.options {
		want = append(want, contract.Option{ID: contract.Key(o.id), Label: contract.Label(o.label), Effect: contract.GateEffect(o.effect)})
	}
	for name, end := range map[string]func(w *world) result{
		"ladder": func(w *world) result {
			r := w.toRunning()
			return w.accept(w.endedFail(r, contract.FailureClassAuth, w.sig(), nil))
		},
		"deliver": func(w *world) result {
			_, d := w.toDeliverRunning()
			return w.accept(w.endedOK(d, contract.StageOutcomeRejected))
		},
	} {
		w := newWorld(t)
		res := end(w)
		g := derivedOf[contract.EventPayloadGateOpened](res.out)
		if len(g) != 1 || !jsonEqual(t, g[0].Options, want) || string(g[0].DefaultOption) != spec.deflt {
			t.Errorf("%s: failure gate options %s default %v; the contract gives %s default %s", name,
				mustJSON(t, g), g, mustJSON(t, want), spec.deflt)
		}
	}
	spec = gateKinds(t)["decision"]
	w := newWorld(t)
	r := w.toRunning()
	res := w.accept(w.endedOK(r, contract.StageOutcomeBlocked))
	g := derivedOf[contract.EventPayloadGateOpened](res.out)[0]
	fixed := g.Options[len(g.Options)-len(spec.options):]
	for i, o := range spec.options {
		if string(fixed[i].ID) != o.id || string(fixed[i].Label) != o.label || string(fixed[i].Effect) != o.effect {
			t.Errorf("decision gate fixed option %d = %+v; the contract gives %+v (after the agent's options)", i, fixed[i], o)
		}
	}
}
