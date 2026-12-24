package step9_test

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/runnertest"
)

// A streamed stderr still contributes its last non-blank line, even when the
// worker wrote the bytes straight to the run directory.
func TestFailureDetailIncludesOnlyTheLastNonblankStderrLine(t *testing.T) {
	requireLinuxRunner(t)
	withProductionRunner(t, func(t *testing.T) {
		p := claudeTurn(t, runnertest.Truncate)
		p.code = 3
		p.stderr = []byte("earlier warning\nconnection closed by peer Bearer tiny.key\n \t\n")
		f := fakeClaude(t, p)
		cmd, job := jobFixture(t, f, 1)
		_, state, _ := runWorker(t, f, cmd, job, &unitFake{})
		checkOutcome(t, job, state.end, contract.FailureClassProtocolError)
		checkReason(t, state.end.Failure, 3)
		detail := *state.end.Failure.Detail
		if strings.Count(detail, "connection closed by peer") != 1 || strings.Contains(detail, "earlier warning") ||
			strings.Contains(detail, "tiny.key") || !strings.Contains(detail, "[redacted]") {
			t.Error("expected the last non-blank stderr line exactly once alongside the classifier reason")
		}
	})
}

// Supply a raw diagnosis at the process boundary, independently of what any
// particular CLI can fit into a terminal event.
type diagnosticProcess struct {
	worker.Process
	detail string
}

func (p diagnosticProcess) Run(ctx context.Context, in worker.Invocation) (worker.InvocationResult, error) {
	got, err := p.Process.Run(ctx, in)
	if got.Failure != nil {
		got.Failure.Detail = &p.detail
	}
	return got, err
}

func TestCollectionAndRestartRedactBeforeValidatingTheFailure(t *testing.T) {
	requireLinuxRunner(t)
	const mcp = "fixture-short"
	const marker = "[redacted]"
	for _, tc := range []struct {
		name, raw, want string
	}{
		{"job credential", "server refused " + mcp, "server refused " + marker},
		{"bearer", "denied Bearer tiny.key", "denied Bearer " + marker},
		{"address", "unknown user@example.invalid", "unknown " + marker},
		{"token run", "invalid (abcdefghi0123456789_-+=~)", "invalid (" + marker + ")"},
		{"short label", "retry abcdefghijklmnopqrstuv1", "retry abcdefghijklmnopqrstuv1"},
		{"controls", "closed\nby\tpeer\x01again", "closed by peer again"},
		{"redact before cut", strings.Repeat("界", 980) + " abcdefghi0123456789_-+=~" + strings.Repeat("界", 995),
			strings.Repeat("界", 980) + " " + marker + strings.Repeat("界", 9)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := fakeClaude(t, claudeTurn(t, runnertest.Auth))
			cmd, job := jobFixture(t, f, 1)
			path := filepath.Join(f.root, "notes.token")
			write(t, path, []byte(mcp))
			tokenFile := contract.AbsPath(path)
			job.Spec.Agent.McpServers = []contract.AgentSpecMcpServersElem{{
				Name: "notes", URL: "http://host.containers.internal:8790/mcp", TokenFile: &tokenFile,
			}, {
				Name: "library", URL: "http://host.containers.internal:8791/mcp",
			}}
			units := &unitFake{}
			process := diagnosticProcess{Process: bind().process, detail: tc.raw}
			w, state, start := startWorkerWithProcess(t, f, cmd, job, units, process)
			must(t, w.Handle(f.testContext(t), start, 1))
			must(t, units.err)
			// Replay the same exit evidence through the inactive-unit drain path.
			drain := &unitFake{view: worker.Unit{State: worker.UnitInactive}}
			restarted, recovered, again := startWorker(t, f, cmd, job, drain)
			must(t, restarted.Handle(f.testContext(t), again, 2))
			eq(t, "restart drained previous unit", drain.stops, 1)
			f.count(t, 1)
			for where, end := range map[string]contract.EventPayloadStageRunEnded{"collection": state.end, "drain": recovered.end} {
				checkOutcome(t, job, end, contract.FailureClassAuth)
				eq(t, "reported invocation count", len(end.Invocations), 1)
				d := end.Failure.Detail
				if d == nil || !utf8.ValidString(*d) || strings.ContainsFunc(*d, unicode.IsControl) || *d != tc.want {
					t.Errorf("%s did not preserve the bounded, redacted diagnosis", where)
				}
			}
		})
	}
}
