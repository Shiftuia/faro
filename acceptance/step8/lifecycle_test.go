package step8_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Shiftuia/faro/contract"
)

// Run the same worker and dispatch lifecycle under every broker. The
// hostres transport checks for a committed engine request before accepting
// the submit. The worker receives the adapter only as a broker launcher.
func TestWorkerLifecycleAcrossBrokers(t *testing.T) {
	for _, mode := range []string{"hostres", "fake", "none"} {
		t.Run(mode, func(t *testing.T) {
			scenario(t, mode, func(b *lab) {
				task := b.intake("shared-worker-lifecycle")
				j := b.start(task, "execute")
				s := b.started(j, false, true, 1)
				if s.BrokerRef == nil {
					t.Fatal("started lost the reservation")
				}
				jobOnDisk := read(t, b.file(j, "job.json"))
				equalJSON(t, jobOnDisk, encode(t, j))
				tempName := filepath.Base(string(*s.TempDir))
				want(t, filepath.Dir(string(*s.TempDir)), string(j.Paths.TempRoot))
				if len(tempName) != 9 || tempName[0] != 't' || strings.Trim(tempName[1:], "0123456789abcdef") != "" {
					t.Fatalf("invalid temp directory name %q", tempName)
				}
				prompt := string(read(t, b.file(j, "prompt.md")))
				first := strings.Index(prompt, roleText)
				if first <= 0 || strings.TrimSpace(prompt[:first]) == "" {
					t.Fatal("prompt omitted the stage preamble before role instructions")
				}
				offset := 0
				for _, part := range []string{roleText, stageText, j.Spec.Agent.Task.BriefMD, "AC-1", j.Spec.Agent.Task.Acceptance[0].Text} {
					position := strings.Index(prompt[offset:], part)
					if position < 0 {
						t.Fatalf("prompt is missing ordered part %q", part)
					}
					offset += position + len(part)
				}
				if b.server != nil {
					want(t, len(b.server.submissions()), 1)
					b.server.setBeforeRelease(func() {
						want(t, b.units.live(unitName(j)), false)
					})
				}
				b.finish(j)
				b.terminal(j, "succeeded", "")
				b.settled(j, "released")
				committed := b.started(j, false, true, 1)
				equalJSON(t, encode(t, committed.BrokerRef), encode(t, s.BrokerRef))
				b.hasResult(j)
				b.manifest(j, "succeeded")
				b.logs(j)
				if b.server != nil {
					b.server.setBeforeRelease(nil)
				}

				deliver := b.start(task, "deliver")
				want(t, deliver.ResourceProfile, contract.ResourceClassLight)
				b.started(deliver, false, true, 1)
				b.cancel(task)
				b.finish(deliver)
				b.cancelled(deliver, "succeeded", "", 2)
				b.settled(deliver, "released")
				b.manifest(deliver, "succeeded")
				want(t, b.process.count(), 1)
				want(t, b.deliverer.memory.Writes(), 1)
				counts := b.units.callCounts()
				want(t, counts.starts, 2)
				want(t, counts.maxLive, 1)
			})
		})
	}
}

// An interruptible cancellation reaches StopUnit, then settles through the
// same broker and dispatcher in all three configurations.
func TestWorkerStopsAcrossBrokers(t *testing.T) {
	for _, mode := range []string{"hostres", "fake", "none"} {
		t.Run(mode, func(t *testing.T) {
			scenario(t, mode, func(b *lab) {
				j := b.start(b.intake("shared-interrupt"), "execute")
				b.started(j, false, true, 1)
				b.cancel(j.TaskID)
				b.stopping(j, "cancel")
				b.stop(j)
				b.until("unit received stop", func() bool { return b.units.stopped(j) })
				b.noEnd(j)
				b.interrupt(j)
				b.cancelled(j, "stopped", "", 1)
				b.settled(j, "released")
				want(t, b.process.count(), 1)
			})
		})
	}
}

func (b *lab) logs(j contract.Job) {
	b.t.Helper()
	for _, log := range []struct{ name, data string }{{"stdout", stdout}, {"stderr", stderr}} {
		path := b.file(j, "inv-1."+log.name)
		want(b.t, string(read(b.t, path)), log.data)
		info, err := os.Stat(path)
		must(b.t, err)
		want(b.t, info.Mode().Perm(), os.FileMode(0600))
	}
	m := parse[contract.RunManifest](b.t, read(b.t, b.file(j, "manifest.json")))
	want(b.t, len(m.StageRun.Invocations), 1)
	inv := m.StageRun.Invocations[0]
	equalJSON(b.t, encode(b.t, inv.Usage), encode(b.t, processUsage))
	want(b.t, inv.ModelReported != nil, true)
	want(b.t, *inv.ModelReported, reportedModel)
	want(b.t, int(inv.Stdout.Bytes), len(stdout))
	want(b.t, int(inv.Stderr.Bytes), len(stderr))
	want(b.t, inv.Stdout.SHA256, hash([]byte(stdout)))
	want(b.t, inv.Stderr.SHA256, hash([]byte(stderr)))
	raw := string(read(b.t, b.file(j, "manifest.json")))
	for _, text := range []string{roleText, stageText, strings.TrimSpace(stdout), strings.TrimSpace(stderr)} {
		if strings.Contains(raw, text) {
			b.t.Fatalf("manifest embeds message text %q", text)
		}
	}
}

// An escalated child uses its persisted typed escalation input in Prepare
// and that same prompt enters the process port.
func TestEscalatedChildPromptCarriesTypedInput(t *testing.T) {
	scenarioWithEscalation(t, func(b *lab) {
		parent := b.intake("parent-escalates")
		j := b.start(parent, "execute")
		b.started(j, false, true, 1)
		b.finish(j)
		b.terminal(j, "succeeded", "")
		want(t, scalar[string](t, b.peer, "SELECT state FROM tasks WHERE id=?", parent), "escalated")
		child := scalar[contract.UUID](t, b.peer, "SELECT id FROM tasks WHERE parent_task_id=?", parent)
		escalation := scalar[string](t, b.peer, "SELECT json_extract(spec_json,'$.escalation') FROM tasks WHERE id=?", child)
		j = b.start(child, "execute")
		b.started(j, false, true, 1)
		prompt := string(read(t, b.file(j, "prompt.md")))
		if !containsJSON(t, prompt, escalation) {
			t.Fatal("child prompt omitted spec.escalation with the full typed last result")
		}
		b.finish(j)
		b.terminal(j, "succeeded", "")
	})
}

func containsJSON(t *testing.T, text, expected string) bool {
	t.Helper()
	want := string(encode(t, parse[any](t, []byte(expected))))
	for i, char := range text {
		if char != '{' {
			continue
		}
		var decoded any
		if err := json.NewDecoder(strings.NewReader(text[i:])).Decode(&decoded); err == nil && string(encode(t, decoded)) == want {
			return true
		}
	}
	return false
}
