package task

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

// agentBody is the body of the agent's own result: the result itself, or the result member of faro's protected-edit
// result, which keeps what the agent reported whole.
func agentBody(res contract.EventPayloadStageRunEndedResult) map[string]any {
	if inner, ok := res.Body["result"].(map[string]any); ok && res.Schema == contract.OutputContractFaroResultProtectedEditV1 {
		return inner
	}
	return res.Body
}

// FoundSpec is one task to file: its spec, and the identity of the item it comes from. The writer derives the
// spec's idempotency key from the parent and Identity (core hashes nothing: its dependencies stay IO-free).
type FoundSpec struct {
	Spec     contract.TaskSpec
	Identity string
}

// FoundSpecs are the backlog tasks an accepted stage result asks faro to file: one per found item of its body and
// one per distinct non-blocking review finding, each a spec of the parent's work type left unreleased at p3.
// A result without a found member (a schema released before found items) asks for none. The key of a spec is
// derived from the parent and the item alone, so a retried run or a later run of the task that reports the item
// again names the same key and the writer files it once. An item's title or brief past the cap of the field faro
// copies it into is clipped, never refused (a brief keeps a marker naming the run whose stored result holds all of
// it); an item whose text still breaks the task spec's own rules is left out, and must not roll back the run's end.
func FoundSpecs(parent contract.TaskRecord, run contract.UUID, res contract.EventPayloadStageRunEndedResult, repoKnown func(contract.Key) bool) []FoundSpec {
	body := agentBody(res)
	items, ok := body["found"].([]any)
	if !ok {
		return nil
	}
	primary := primaryRepo(parent.Spec)
	var specs []FoundSpec
	seen := map[string]bool{}
	add := func(identity, title, brief, repo string, tier contract.Tier, kind string) {
		repoID := contract.Key(repo)
		title, brief = clipRunes(title, titleMaxRunes), clipBrief(brief, run)
		if repo != "" && !repoKnown(repoID) {
			// An item the owner can still read is better than one lost: it lands in the parent's repo, naming the repo it meant.
			brief += "\n\nThe finder named repo " + repo + ", which is not configured."
			repoID = ""
		}
		if repoID == "" {
			repoID = primary
		}
		identity += "\x00" + string(repoID)
		// The spec is checked as it will be filed, with a key standing in for the one the writer derives.
		spec := foundSpec(parent, title, brief, repoID, tier, kind)
		if validateTaskSpecEnums(spec) != nil || seen[identity] {
			return
		}
		seen[identity] = true
		specs = append(specs, FoundSpec{Spec: spec, Identity: identity})
	}
	for _, raw := range items {
		m, _ := raw.(map[string]any)
		title, brief, repo := str(m, "title"), str(m, "brief"), str(m, "repo")
		add("item\x00"+repo+"\x00"+title, title, brief, repo, contract.Tier(str(m, "tier")), str(m, "kind"))
	}
	findings, _ := body["findings"].([]any)
	for _, raw := range findings {
		m, _ := raw.(map[string]any)
		if str(m, "severity") != "non_blocking" {
			continue
		}
		path, message := str(m, "path"), str(m, "message")
		where := path + ":" + lineOf(m["line"])
		// The line drifts as implement edits the file; the path and the words name the finding.
		add("finding\x00"+path+"\x00"+message, oneLine(path+": "+message, 200), where+": "+message, "", contract.TierS, "debt")
	}
	return specs
}

// titleMaxRunes and foundBriefMaxRunes are the caps of a filed task's title (task-spec.v1) and of the part of a found
// brief faro copies whole.
const (
	titleMaxRunes      = 200
	foundBriefMaxRunes = 4000
)

// clipBrief is brief whole up to foundBriefMaxRunes, else its first foundBriefMaxRunes runes and a marker naming run,
// whose stored result keeps all of it.
func clipBrief(brief string, run contract.UUID) string {
	if utf8.RuneCountInString(brief) <= foundBriefMaxRunes {
		return brief
	}
	return clipRunes(brief, foundBriefMaxRunes) + "\n\n[Cut at " + strconv.Itoa(foundBriefMaxRunes) +
		" characters by faro; the whole text is in the stored result of stage run " + string(run) + ".]"
}

// clipRunes is s cut to n runes.
func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n])
}

// FlakySpecs are the backlog tasks a landing asks faro to file for the flaky tests the task's recheck runs named: one
// per distinct test, "flaky: <test>", a defect at tier S in the parent's repo whose brief is the recheck's evidence.
// Only an integrate result that landed asks for any, so a task that never lands files none (work-types-and-roles:
// "Recheck").
func FlakySpecs(parent contract.TaskRecord, runs []Run, res contract.EventPayloadStageRunEndedResult) []FoundSpec {
	if res.Schema != contract.OutputContractFaroResultIntegrateV3 || res.RoutingKey != contract.StageOutcomeLanded {
		return nil
	}
	var specs []FoundSpec
	seen := map[string]bool{}
	for _, r := range runs {
		rec := r.Record
		if rec.State != contract.StageRunStateSucceeded || rec.RoutingKey == nil || *rec.RoutingKey != recheckOutcome || rec.Result == nil {
			continue
		}
		body, _ := (*rec.Result)[string(recheckOutcome)].(map[string]any)
		tests, _ := body["tests"].([]any)
		evidence := str(body, "evidence")
		for _, raw := range tests {
			test, _ := raw.(string)
			if test == "" || seen[test] {
				continue
			}
			seen[test] = true
			brief := "Flaky test: " + test + "\n\nA failed check passed on a rerun of the same tree.\n\nEvidence:\n" + clipBrief(evidence, rec.ID)
			spec := foundSpec(parent, clipRunes("flaky: "+oneLine(test, titleMaxRunes), titleMaxRunes), brief, primaryRepo(parent.Spec), contract.TierS, "defect")
			if validateTaskSpecEnums(spec) == nil {
				specs = append(specs, FoundSpec{Spec: spec, Identity: "flaky\x00" + test})
			}
		}
	}
	return specs
}

func foundSpec(parent contract.TaskRecord, title, brief string, repo contract.Key, tier contract.Tier, kind string) contract.TaskSpec {
	seq := strconv.FormatInt(int64(parent.Seq), 10)
	release := false
	return contract.TaskSpec{
		Schema:         "faro.task-spec.v1",
		IdempotencyKey: "-",
		Title:          title,
		BriefMD:        brief + "\n\nFiled by faro from the work of task #" + seq + " (" + parent.Spec.Title + ").",
		WorkType:       parent.Spec.WorkType,
		Acceptance:     []contract.AcceptanceItem{{N: 1, Text: "The brief's finding is resolved and the repository's own check passes."}},
		Repos:          []contract.TaskRepo{{RepoID: repo, Kind: contract.RepoKindPrimary}},
		PriorityClass:  contract.PriorityClassP3,
		Tier:           tier,
		Release:        &release,
		Labels:         []contract.TaskLabel{contract.TaskLabel("found-by-" + seq), contract.TaskLabel(kind)},
	}
}

func primaryRepo(spec contract.TaskSpec) contract.Key {
	for _, r := range spec.Repos {
		if r.Kind == contract.RepoKindPrimary {
			return r.RepoID
		}
	}
	return ""
}

// lineOf is a finding's line as the body holds it: a json.Number (a Stringer; core imports no encoding/json) when decoded strictly, a float64 otherwise.
func lineOf(v any) string {
	switch n := v.(type) {
	case interface{ String() string }:
		return n.String()
	case float64:
		return strconv.FormatFloat(n, 'f', -1, 64)
	}
	return "0"
}

func str(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

// oneLine is s as a title of at most limit runes: its first non-empty line, control characters as spaces.
func oneLine(s string, limit int) string {
	for line := range strings.SplitSeq(s, "\n") {
		line = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) {
				return ' '
			}
			return r
		}, line)
		if line = strings.TrimSpace(line); line != "" {
			if utf8.RuneCountInString(line) > limit {
				return string([]rune(line)[:limit])
			}
			return line
		}
	}
	return ""
}
