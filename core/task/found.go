package task

import (
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
)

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
// again names the same key and the writer files it once. An item whose text breaks the task spec's own rules is
// left out: the result schema bounds it, so only a schema that drifted could produce one, and it must not roll
// back the run's end.
func FoundSpecs(parent contract.TaskRecord, res contract.EventPayloadStageRunEndedResult, repoKnown func(contract.Key) bool) []FoundSpec {
	items, ok := res.Body["found"].([]any)
	if !ok {
		return nil
	}
	primary := primaryRepo(parent.Spec)
	var specs []FoundSpec
	seen := map[string]bool{}
	add := func(identity, title, brief, repo string, tier contract.Tier, kind string) {
		repoID := contract.Key(repo)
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
	findings, _ := res.Body["findings"].([]any)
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
