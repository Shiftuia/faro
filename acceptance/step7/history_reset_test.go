package step7_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	wire "github.com/Shiftuia/hostres/contractv1"
	"modernc.org/sqlite"
)

// INV-21
func TestHistoryRollbackLosesEveryLease(t *testing.T) {
	for _, trigger := range []string{
		"cursor-unknown", "changed-instance-lower-rev", "recorded-lease-missing", "recorded-session-missing",
		"recorded-lease-wrong-session", "recorded-lease-wrong-request",
	} {
		t.Run(trigger, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.traceHistory = true
				b.ttl = 12
				b.establish()
				const retiredSecret = "cccccccccccccccccccccccccccccccc"
				retired := id(13)
				saved := sessions{Current: session{old, secret}, Retiring: []session{{retired, retiredSecret}}}
				must(t, os.WriteFile(string(b.cfg.Hostres.SessionsFile), []byte(encode(t, saved)), 0600))

				holding, queued, intent := b.prepare("holding"), b.prepare("queued"), b.prepare("intent")
				affected := []contract.CommandRecord{holding, queued, intent}
				b.seedView(holding, 50, "granted", 0, 7)
				b.reportStarted(t, holding)
				b.seedView(queued, 51, "queued", 0, 4)
				exec(t, b.peer, `UPDATE stage_runs SET broker_ref=json_set(broker_ref,'$.session_id',?,'$.view.session_id',?) WHERE id=?`,
					retired, retired, *queued.StageRunID)
				exec(t, b.peer, "UPDATE broker_cursor SET seq=21 WHERE host_id=?", host)

				b.start()
				stream, poll := b.next(events), b.poll(50)
				equal(t, stream.req.URL.Query().Get("since"), "21")
				equal(t, stream.req.URL.Query().Get("instance"), instance)
				equal(t, poll.req.URL.Query().Get("since_rev"), "7")
				equal(t, b.poll(51).req.Header.Get("Authorization"), "Bearer "+retiredSecret)
				done := b.handle(intent)
				post := b.next(submit)
				b.checkSubmit(post, intent, old, secret)
				lateGrant := encode(t, b.view(intent, 52, old, "granted", 99))
				_, err := wire.Decode("lease.schema.json", []byte(lateGrant))
				must(t, err)

				// The response headers have arrived, but the old grant body is
				// still in flight when the unrelated rollback signal commits.
				reader, writer := io.Pipe()
				defer func() { _ = writer.Close(); _ = reader.Close() }()
				post.answer <- reply{code: http.StatusCreated, kind: "application/json", stream: reader}
				b.pump()
				equal(t, b.lostRuns(), 0)
				equal(t, b.projection(queued), "waiting/4")
				equal(t, b.projection(intent), "-")
				equal(t, b.resetAlerts(), 0)
				b.auditResetCommits(t, len(affected))

				switch trigger {
				case "cursor-unknown":
					stream.json(t, http.StatusGone, "error", object{"code": "cursor_unknown", "message": "restored"})
				case "changed-instance-lower-rev":
					nextInstance := id(21)
					b.health["instance_id"], b.status["instance_id"] = nextInstance, nextInstance
					frame := info(22)
					frame["instance_id"] = nextInstance
					stream.stream(t, frame)
					b.waitFor("new instance cursor", func() bool { return b.cursor() == "0/22" })
					poll.json(t, http.StatusOK, "lease", b.view(holding, 50, old, "granted", 2))
				case "recorded-lease-missing":
					poll.unknown(t)
				case "recorded-lease-wrong-session":
					poll.json(t, http.StatusOK, "lease", b.view(holding, 50, retired, "granted", 8))
				case "recorded-lease-wrong-request":
					view := b.view(holding, 50, old, "granted", 8)
					view["request"] = b.expectedSubmit(intent)
					poll.json(t, http.StatusOK, "lease", view)
				case "recorded-session-missing":
					b.holdHeartbeat = true
					b.next("/v1/sessions/"+old+"/heartbeat").json(t, http.StatusNotFound, "error",
						object{"code": "unknown_session", "message": "recorded session missing"})
					b.holdHeartbeat = false
				}

				// Fail promptly on the old reconciliation behavior, which only
				// advanced the generation and continued using old references.
				b.waitFor("history generation increment", func() bool { return b.historyGen() > 0 })
				equal(t, b.historyGen(), 1)
				equal(t, b.lostRuns(), len(affected))
				equal(t, b.state(holding), "stopping/-") // Its unit is still live.
				b.waitFor("fresh session and reset alert", func() bool {
					return b.opens == 2 && b.sessions(t).Current == (session{fresh, nextSecret}) && b.resetAlerts() == 1
				})
				reconnected := b.nextWhere("stream after rollback", func(c *call) bool {
					return c.gen == 1 && c.req.URL.Path == events
				})
				equal(t, reconnected.req.URL.Query().Get("since"), "0")

				before := b.projection(intent)
				written := make(chan error, 1)
				go func() {
					_, err := io.WriteString(writer, lateGrant)
					_ = writer.Close()
					written <- err
				}()
				b.noHandoff(done)
				if err := <-written; !errors.Is(err, io.ErrClosedPipe) {
					must(t, err)
				}
				equal(t, b.projection(intent), before)
				_, err = os.Stat(runDir(intent) + "/lease.json")
				equal(t, errors.Is(err, os.ErrNotExist), true)

				b.finishLostRuns(affected)
				b.stop()
				b.start()
				b.next(events)
				equal(t, b.sessions(t).Current, session{fresh, nextSecret})
				for range 2 {
					must(t, b.engine.Schedule(t.Context()))
				}
				retries := b.claimResetCommands(t, contract.CommandKindStartJob)
				equal(t, len(retries), len(affected))
				retry := retries[0]
				must(t, os.MkdirAll(runDir(retry), 0700))
				must(t, os.WriteFile(runDir(retry)+"/job.json", []byte(encode(t, retry.Payload["job"])), 0600))
				b.handle(retry)
				post = b.next(submit)
				b.checkSubmit(post, retry, fresh, nextSecret)

				time.Sleep(8 * time.Second) // Span heartbeat and watcher turns.
				b.pump()
				b.checkNoAbandonedRequests(affected, retired, retiredSecret)
				equal(t, b.historyGen(), 1)
				equal(t, b.resetAlerts(), 1)
			})
		})
	}
}

func (b *lab) historyGen() int {
	return value[int](b.t, b.peer, "SELECT history_gen FROM broker_cursor WHERE host_id=?", host)
}

func (b *lab) lostRuns() int {
	return value[int](b.t, b.peer, `SELECT count(*) FROM stage_runs
 WHERE (state='stopping' AND stop_cause='capacity_lost') OR (state='failed' AND failure_class='capacity_lost')`)
}

func (b *lab) resetAlerts() int {
	return value[int](b.t, b.peer, "SELECT count(*) FROM alerts WHERE kind='broker_history_reset'")
}

func (f *fixture) auditResetCommits(t *testing.T, affected int) {
	t.Helper()
	conn, err := f.db.Conn(t.Context())
	must(t, err)
	must(t, conn.Raw(func(raw any) error {
		// At each writer COMMIT, the peer sees the preceding committed
		// snapshot. Catch partial effects regardless of write order.
		return raw.(sqlite.AuthorizerRegisterer).RegisterAuthorizer(func(action sqlite.AuthorizerActionCode, op, _, _, _ string) sqlite.AuthorizerReturnCode {
			if action == sqlite.AuthTransaction && op == "COMMIT" {
				var gen, lost int
				err := f.peer.QueryRowContext(context.WithoutCancel(t.Context()), `SELECT history_gen, (SELECT count(*) FROM stage_runs
 WHERE (state='stopping' AND stop_cause='capacity_lost') OR (state='failed' AND failure_class='capacity_lost'))
 FROM broker_cursor WHERE host_id=?`, host).Scan(&gen, &lost)
				if err != nil || (gen == 0 && lost != 0) || (gen == 1 && lost != affected) {
					t.Errorf("partial history reset became visible: generation=%d lost=%d err=%v", gen, lost, err)
				}
			}
			return sqlite.AuthorizerOK
		})
	}))
	must(t, conn.Close())
}

func (f *fixture) reportStarted(t *testing.T, cmd contract.CommandRecord) {
	t.Helper()
	start := example[contract.EventRecord](t, "event.stage-run-started")
	start.TaskID, start.StageRunID, start.CausationID = cmd.TaskID, cmd.StageRunID, &cmd.ID
	start.Ts = contract.Timestamp(time.Now().UTC().Format(time.RFC3339Nano))
	job := cmd.Payload["job"].(object)
	start.Payload["session_id"] = job["spec"].(object)["agent"].(object)["session"].(object)["session_id"]
	start.Payload["run_dir"] = "runs/" + filepath.Base(runDir(cmd))
	start.Payload["unit"] = "faro-R" + filepath.Base(runDir(cmd)) + ".service"
	start.Payload["workspace_path"] = job["paths"].(object)["workspace"]
	start.Payload["temp_dir"] = job["paths"].(object)["temp_dir"]
	var ref json.RawMessage
	must(t, json.Unmarshal([]byte(value[string](t, f.peer, "SELECT broker_ref FROM stage_runs WHERE id=?", *cmd.StageRunID)), &ref))
	start.Payload["broker_ref"] = ref
	must(t, f.engine.Submit(t.Context(), start))
	equal(t, f.state(t, cmd), "running/-")
}

func (f *fixture) claimResetCommands(t *testing.T, kind contract.CommandKind) []contract.CommandRecord {
	t.Helper()
	var commands []contract.CommandRecord
	must(t, dispatch.Once(t.Context(), f.db, "9999-12-31T23:59:59.999999999Z", 32, f.engine.ClaimCommandAttempt,
		func(cmd contract.CommandRecord, _ int64) error {
			if cmd.Kind == kind {
				commands = append(commands, cmd)
			}
			return nil
		}))
	return commands
}

func (b *lab) finishLostRuns(affected []contract.CommandRecord) {
	t := b.t
	t.Helper()
	for _, stop := range b.claimResetCommands(t, contract.CommandKindStopJob) {
		done := b.handle(stop)
		b.waitFor("stop with abandoned lease", func() bool {
			select {
			case result := <-done:
				must(t, result.err)
				return true
			default:
				return false
			}
		})
		b.reportCapacityLost(t, stop)
	}
	for _, cmd := range affected {
		equal(t, b.state(cmd), "failed/capacity_lost")
		if count := value[int](t, b.peer, "SELECT count(*) FROM outbox WHERE stage_run_id=? AND kind='stop_job'", *cmd.StageRunID); count > 1 {
			t.Errorf("run %s received %d stop commands", *cmd.StageRunID, count)
		}
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM stage_runs WHERE task_id=?", *cmd.TaskID), 2)
		equal(t, value[int](t, b.peer, `SELECT count(*) FROM stage_runs r JOIN events e ON e.seq=r.created_seq
 WHERE r.task_id=? AND r.stage='execute' AND r.attempt=2
 AND json_extract(e.payload_json,'$.inputs.previous_failure')='capacity_lost'`, *cmd.TaskID), 1)
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM gates WHERE task_id=?", *cmd.TaskID), 0)
	}
}

func (b *lab) checkNoAbandonedRequests(affected []contract.CommandRecord, retired, retiredSecret string) {
	t := b.t
	t.Helper()
	for _, call := range b.calls {
		if call.gen == 0 {
			continue
		}
		target := call.req.URL.RequestURI()
		auth := call.req.Header.Get("Authorization")
		if auth == "Bearer "+secret || auth == "Bearer "+retiredSecret ||
			strings.Contains(target, old) || strings.Contains(target, retired) ||
			strings.Contains(target, id(50)) || strings.Contains(target, id(51)) || strings.Contains(target, id(52)) {
			t.Errorf("after reset sent %s %s using abandoned broker state", call.req.Method, target)
		}
		for _, cmd := range affected {
			if strings.Contains(target, string(cmd.ID)) || strings.Contains(call.body, string(cmd.ID)) {
				t.Errorf("after reset sent %s %s using abandoned request %s", call.req.Method, target, cmd.ID)
			}
		}
	}
}

func (f *fixture) reportCapacityLost(t *testing.T, stop contract.CommandRecord) {
	t.Helper()
	// Model the worker confirming inactivity and reporting lease loss.
	f.reportQuiesced(t, stop)
	end := example[contract.EventRecord](t, "event.stage-run-ended-failed-limit")
	end.TaskID, end.StageRunID, end.CausationID = stop.TaskID, stop.StageRunID, &stop.ID
	end.Ts = contract.Timestamp(time.Now().UTC().Format(time.RFC3339Nano))
	end.Payload["running_s"], end.Payload["invocations"], end.Payload["transcript"] = 0, []object{}, nil
	failure := end.Payload["failure"].(object)
	failure["class"], failure["error_code"], failure["http_status"], failure["resets_at"], failure["exit_code"] =
		"capacity_lost", nil, nil, nil, nil
	must(t, f.engine.Submit(t.Context(), end))
	must(t, f.engine.Submit(t.Context(), end))
}
