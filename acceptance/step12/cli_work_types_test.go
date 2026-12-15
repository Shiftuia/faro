package step12_test

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// typeLine is the line `faro work-type list` prints for the loaded work type
// name: name, vN, status, a colon, the stages in graph order joined by " → ",
// then each bounded edge in declaration order as " ↺ from→to ×bound".
func typeLine(f *fixture, name, status string, stages []string, loops ...string) string {
	line := name + " v" + strconv.Itoa(f.types[contract.Key(name)].Ref.Version) + " " + status + ": " +
		strings.Join(stages, " → ")
	for _, l := range loops {
		line += " ↺ " + l
	}
	return line + "\n"
}

// TestCLIWorkTypeListPrintsOneLinePerType pins AC-3: `faro work-type list`
// sends one GET /v1/work-types with the bearer token and prints one line per
// loaded work type, by name: name, version, status, its stages in graph
// order joined by arrows and its bounded loops with their bounds; nothing on
// stderr, exit 0.
func TestCLIWorkTypeListPrintsOneLinePerType(t *testing.T) {
	f := workTypesFixture(t, 0, func(files map[string][]byte) {
		var lite object
		must(t, json.Unmarshal(files["dev.repo-lite.json"], &lite))
		lite["status"], lite["gaps"] = "preview", []any{"later"}
		files["dev.repo-lite.json"] = []byte(encoded(t, lite))
	})
	l := &loopback{h: f.reads(at(minute))}
	status, out, errOut := run(t, l, token, "work-type", "list")
	want(t, status, 0)
	want(t, errOut, "")
	want(t, len(l.seen), 1)
	want(t, l.seen[0], seen{http.MethodGet, "/v1/work-types", "", "Bearer " + token})
	// One line per loaded declaration in name order; the lines of the four declarations this test shapes are exact.
	checked := map[string]string{
		"agent.run": typeLine(f, "agent.run", "active", []string{"execute"}),
		"dev.repo": typeLine(f, "dev.repo", "active", []string{"write_tests", "implement", "check", "review", "deliver", "integrate",
			"merged_check"},
			"implement→write_tests ×1", "check→implement ×2", "review→implement ×2", "integrate→implement ×1",
			"integrate→merged_check ×3", "merged_check→implement ×1"),
		"dev.repo-lite": typeLine(f, "dev.repo-lite", "preview", []string{"implement", "check", "deliver"}, "check→implement ×2"),
		"research":      typeLine(f, "research", "active", []string{"execute", "deliver"}),
	}
	lines := strings.SplitAfter(out, "\n")
	lines = lines[:len(lines)-1] // SplitAfter leaves the empty tail after the last newline
	names := f.loadedNames()
	if len(lines) != len(names) {
		t.Fatalf("stdout has %d lines for %d loaded work types:\n%s", len(lines), len(names), out)
	}
	for i, name := range names {
		if exact, ok := checked[name]; ok {
			want(t, lines[i], exact)
		} else if !strings.HasPrefix(lines[i], name+" v") {
			t.Errorf("line %d = %q, want the line of %s", i, lines[i], name)
		}
	}
}

// TestCLIWorkTypeListRefusals pins AC-3's failures: a malformed command line
// is a usage error that sends nothing (exit 2); a refused or undecodable
// answer prints nothing on stdout, names the failure on stderr and exits 1.
func TestCLIWorkTypeListRefusals(t *testing.T) {
	f := workTypesFixture(t, 0, nil)
	l := &loopback{h: f.reads(at(minute))}
	for _, args := range [][]string{{"work-type"}, {"work-type", "list", "extra"}, {"work-type", "show"}} {
		l.seen = nil
		status, out, errOut := run(t, l, token, args...)
		want(t, status, 2)
		want(t, out, "")
		want(t, len(l.seen), 0)
		if errOut == "" {
			t.Errorf("%q: a usage error says nothing on stderr", args)
		}
	}

	status, out, errOut := run(t, l, "not-a-client", "work-type", "list")
	want(t, status, 1)
	want(t, out, "")
	shows(t, errOut, "unauthenticated")

	broken := &loopback{h: injected{next: f.reads(at(minute)), target: readOf("/v1/work-types", false),
		answer: undecodable}}
	status, out, errOut = run(t, broken, token, "work-type", "list")
	want(t, status, 1)
	want(t, out, "")
	if errOut == "" {
		t.Error("an undecodable answer says nothing on stderr")
	}
}
