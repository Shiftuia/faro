package step10_test

// A harvest's secret refusal names each finding's file, line and rule on the run's end and on the failure gate it
// opens, and the secret's bytes nowhere Faro writes: seen 2026-12-10 on video-studio task 6340, whose end named
// nothing, so the owner re-ran gitleaks by hand to find a false positive.
//
// `rw_harvest_secret_test.go` (task 6424) leaks task 6340's false positive through the real gitleaks: the worker's end
// names each finding as a validator error `{path: file, keyword: secret, start_line, rule_id}`, the failure gate holds
// them in `context.secret_findings` and names them in its question, and no digest appears in the reports, stored
// events, gates, runs, outbox, run directory or log; `devOutcome.db` is the writer's database.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

// leakFile is where task 6340's agent wrote the false positive.
const leakFile = "studio/tests/fixtures/faro-v0.44.0/SOURCE.json"

// leakSource is task 6340's false positive: sha256 digests keyed by file paths containing "api", which gitleaks'
// generic-api-key rule reports on lines 8 to 10. The digests are computed here, so this source holds none of them;
// it returns the file and its digests.
func leakSource() (string, []string) {
	var b strings.Builder
	b.WriteString("{\n  \"source\": \"faro\",\n  \"version\": \"v0.44.0\",\n" +
		"  \"commit\": \"fbf2168a3d9671446a1184c7ed4bbc82beb54e75\",\n  \"generated\": \"2026-12-10\",\n" +
		"  \"note\": \"digests of the copied files\",\n  \"files\": {\n")
	names := []string{"api/openapi.yaml", "api_client.go", "apikey_test.go"}
	digests := make([]string, len(names))
	for i, name := range names {
		sum := sha256.Sum256([]byte("fixture bytes of " + name))
		digests[i] = hex.EncodeToString(sum[:])
		sep := ","
		if i == len(names)-1 {
			sep = ""
		}
		fmt.Fprintf(&b, "    %q: %q%s\n", name, digests[i], sep)
	}
	b.WriteString("  }\n}\n")
	return b.String(), digests
}

func TestRwSecretRefusalNamesFileLineAndRuleOnTheEndAndTheGate(t *testing.T) {
	withAdapter(t, func(t *testing.T) {
		logs := &warnings{}
		previous := slog.Default()
		slog.SetDefault(slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
		t.Cleanup(func() { slog.SetDefault(previous) })
		repo := devFixtureRepo(t)
		gitPath := lookGit(t)
		f := preparedRun(t)
		withGit(t, f, gitPath)
		source, digests := leakSource()
		ends := &endRecorder{}
		out := runDev(t, f, devRun{repo: repo, memMiB: 4096,
			state: func(s worker.State) worker.State { ends.State = s; return ends },
			edit: func(t *testing.T, ws string) {
				writeTree(t, ws, map[string]string{leakFile: source, "notes/change.txt": "the agent's work\n"})
			}})
		runs := out.detail.StageRuns
		if len(runs) == 0 || runs[0].State != contract.StageRunStateFailed ||
			optional(runs[0].FailureClass) != string(contract.FailureClassSecretInOutput) {
			t.Fatalf("runs %q, want the first failed(secret_in_output)", ended(runs))
		}
		findings := []contract.SecretFinding{
			{File: leakFile, StartLine: 8, RuleID: "generic-api-key"},
			{File: leakFile, StartLine: 9, RuleID: "generic-api-key"},
			{File: leakFile, StartLine: 10, RuleID: "generic-api-key"},
		}

		failure := ends.failureOf(t, runs[0].ID)
		if got := secretErrors(failure.ValidatorErrors); !slices.Equal(got, findings) {
			t.Errorf("the run's end reported validator errors %s, want one {path, keyword secret, start_line, rule_id} per %+v",
				describeErrors(failure.ValidatorErrors), findings)
		}

		gate := openFailureGate(out.detail)
		if gate == nil || gate.Context.FailureClass == nil || *gate.Context.FailureClass != contract.FailureClassSecretInOutput {
			t.Fatalf("gates %+v, want an open failure gate on secret_in_output", out.detail.Gates)
		}
		if !slices.Equal(gate.Context.SecretFindings, findings) {
			t.Errorf("gate context findings %+v, want %+v", gate.Context.SecretFindings, findings)
		}
		for _, f := range findings {
			if at := f.File + ":" + strconv.Itoa(f.StartLine); !strings.Contains(gate.Question, at) {
				t.Errorf("gate question %q does not name %s", gate.Question, at)
			}
		}
		if !strings.Contains(gate.Question, "generic-api-key") {
			t.Errorf("gate question %q does not name the rule generic-api-key", gate.Question)
		}

		noSecretIn(t, digests, out, ends, logs)
	})
}

// secretErrors reads the secret findings a failure's validator errors carry, nil for an error that is no finding.
func secretErrors(errs []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) []contract.SecretFinding {
	var out []contract.SecretFinding
	for _, e := range errs {
		if e.Keyword != "secret" || e.StartLine == nil || e.RuleID == nil {
			return nil
		}
		out = append(out, contract.SecretFinding{File: e.Path, StartLine: *e.StartLine, RuleID: *e.RuleID})
	}
	return out
}

func describeErrors(errs []contract.EventPayloadStageRunEndedFailureValidatorErrorsElem) string {
	raw, err := json.Marshal(errs)
	if err != nil {
		return err.Error()
	}
	return string(raw)
}

// noSecretIn requires none of secrets in anything Faro wrote about the run: the worker's reports, every stored event,
// gate and stage run, every file in the run directory and every log record.
func noSecretIn(t *testing.T, secrets []string, out devOutcome, ends *endRecorder, logs *warnings) {
	t.Helper()
	where := map[string]string{}
	reports, err := json.Marshal(ends.ends)
	must(t, err)
	where["the worker's reports"] = string(reports)
	detail, err := json.Marshal(out.detail)
	must(t, err)
	where["the task detail"] = string(detail)
	for name, query := range map[string]string{
		"stored events": "SELECT payload_json FROM events",
		"stored gates":  "SELECT question || context_json FROM gates",
		"stored runs":   "SELECT coalesce(result_json, '') || coalesce(failure_signature, '') FROM stage_runs",
		"the outbox":    "SELECT payload_json FROM outbox",
	} {
		rows, err := out.db.QueryContext(t.Context(), query)
		must(t, err)
		var b strings.Builder
		for rows.Next() {
			var text string
			must(t, rows.Scan(&text))
			b.WriteString(text)
		}
		must(t, rows.Err())
		must(t, rows.Close())
		where[name] = b.String()
	}
	runDir := string(out.published.Paths.RunDir)
	must(t, filepath.WalkDir(runDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		where["run file "+path] = string(raw)
		return nil
	}))
	logs.mu.Lock()
	where["the log"] = logs.out.String()
	logs.mu.Unlock()
	for name, text := range where {
		for _, secret := range secrets {
			if strings.Contains(text, secret) {
				t.Errorf("%s holds the secret %s…", name, secret[:8])
			}
		}
	}
}
