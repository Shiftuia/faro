package step7_test

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
)

// INV-21: a detected broker history regression fails closed. The adapter
// raises one broker_contract alert about the host and stops: no reservation is
// settled, released or replaced, no session is opened, no grant handed off and
// no event imported, so every run keeps its state and waits.
func TestHistoryRegressionFailsClosed(t *testing.T) {
	for _, trigger := range []string{
		"cursor-unknown", "changed-instance-lower-rev", "recorded-lease-missing", "recorded-session-missing",
		"recorded-lease-wrong-session", "recorded-lease-wrong-request",
	} {
		t.Run(trigger, func(t *testing.T) {
			scenario(t, func(t *testing.T, b *lab) {
				b.ttl = 12
				b.establish()
				const retiredSecret = "cccccccccccccccccccccccccccccccc"
				retired := id(13)
				saved := sessions{Current: session{old, secret}, Retiring: []session{{retired, retiredSecret}}}
				must(t, os.WriteFile(string(b.cfg.Hostres.SessionsFile), []byte(encode(t, saved)), 0600))

				holding, queued, intent := b.prepare("holding"), b.prepare("queued"), b.prepare("intent")
				b.seedView(holding, 50, "granted", 7)
				b.reportStarted(t, holding)
				b.seedView(queued, 51, "queued", 4)
				exec(t, b.peer, `UPDATE stage_runs SET broker_ref=json_set(broker_ref,'$.session_id',?,'$.view.session_id',?) WHERE id=?`,
					retired, retired, *queued.StageRunID)
				exec(t, b.peer, "UPDATE broker_cursor SET seq=21 WHERE host_id=?", host)

				b.start()
				stream, poll := b.next(events), b.poll(50)
				b.poll(51)
				b.handle(intent)
				post := b.next(submit)
				b.checkSubmit(post, intent, old, secret)
				opens := b.opens

				switch trigger {
				case "cursor-unknown":
					stream.json(t, http.StatusGone, "error", object{"code": "cursor_unknown", "message": "restored"})
				case "changed-instance-lower-rev":
					nextInstance := id(21)
					b.health["instance_id"], b.status["instance_id"] = nextInstance, nextInstance
					frame := info(22)
					frame["instance_id"] = nextInstance
					stream.stream(t, frame)
					b.waitFor("new instance cursor", func() bool { return b.cursor() == "22" })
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
				b.waitFor("broker_contract alert about the host", func() bool {
					return value[int](t, b.peer, `SELECT count(*) FROM alerts WHERE kind='broker_contract' AND subject=?
 AND cleared_event_id IS NULL`, host) == 1
				})
				cursor := b.cursor()

				if _, err := b.service.Room(b.ctx); !errors.Is(err, broker.ErrUnavailable) {
					t.Fatalf("a halted adapter answered the host's room (%v), want it unknown", err)
				}

				// A grant answered after the regression is not handed off.
				post.json(t, http.StatusCreated, "lease", b.view(intent, 52, old, "granted", 1))
				b.stopped(opens)

				equal(t, b.cursor(), cursor)
				equal(t, value[int](t, b.peer, "SELECT count(*) FROM alerts WHERE kind='broker_contract'"), 1)
				equal(t, b.lostRuns(), 0)
				equal(t, b.state(holding), "running/-")
				equal(t, b.projection(holding), "held/7")
				equal(t, b.state(queued), "starting/-")
				equal(t, b.projection(queued), "waiting/4")
				equal(t, b.state(intent), "starting/-")
				equal(t, b.projection(intent), "-")
				_, err := os.Stat(filepath.Join(runDir(intent), "lease.json"))
				equal(t, errors.Is(err, os.ErrNotExist), true)
				equal(t, value[int](t, b.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job'"), 0)
				equal(t, value[int](t, b.peer, "SELECT count(*) FROM stage_runs"), 3)
				equal(t, encode(t, b.sessions(t)), encode(t, saved))
			})
		})
	}
}

// INV-21: the halt also ends what is already on the wire. A submit, a release,
// a lookup in a retired session and a lease read that reached the broker
// before the regression are cancelled, and from the regression on no request
// carrying a session secret reaches the broker.
func TestHistoryRegressionCancelsInFlightRequests(t *testing.T) {
	scenario(t, func(t *testing.T, b *lab) {
		b.ttl = 12
		b.establish()
		const retiredSecret = "cccccccccccccccccccccccccccccccc"
		retired := id(13)
		saved := sessions{Current: session{old, secret}, Retiring: []session{{retired, retiredSecret}}}
		must(t, os.WriteFile(string(b.cfg.Hostres.SessionsFile), []byte(encode(t, saved)), 0600))

		releasing, looking, starting := b.prepare("releasing"), b.prepare("looking"), b.prepare("starting")
		b.seedView(releasing, 51, "granted", 7)
		b.intent(looking, retired)

		b.start()
		stream, read := b.next(events), b.poll(51)
		b.handle(b.cancelTask(releasing))
		release := b.next(leasePath(51) + "/release")
		b.handle(b.cancelTask(looking))
		lookup := b.nextWhere("lookup in the retired session", func(c *call) bool {
			return c.req.URL.Path == "/v1/sessions/"+retired+"/lease"
		})
		b.handle(starting)
		post := b.next(submit)
		b.checkSubmit(post, starting, old, secret)
		opens, before := b.opens, len(b.calls)
		cursor := b.cursor()

		stream.json(t, http.StatusGone, "error", object{"code": "cursor_unknown", "message": "restored"})
		// No virtual time passes here, so no request deadline can be what ends
		// the requests: only the halt can.
		b.pump()
		equal(t, value[int](t, b.peer, `SELECT count(*) FROM alerts WHERE kind='broker_contract' AND subject=?
 AND cleared_event_id IS NULL`, host), 1)
		for name, c := range map[string]*call{"submit": post, "release": release, "lookup": lookup, "lease read": read} {
			if c.req.Context().Err() == nil {
				t.Errorf("the %s sent before the regression is still in flight after it", name)
			}
		}
		b.stopped(opens)

		for _, c := range b.calls[before:] {
			if c.req.Header.Get("Authorization") != "" {
				t.Errorf("%s %s carried a session secret after the regression", c.req.Method, c.req.URL.Path)
			}
		}
		equal(t, b.cursor(), cursor)
		equal(t, value[int](t, b.peer, "SELECT count(*) FROM alerts WHERE kind='broker_contract'"), 1)
		equal(t, b.lostRuns(), 0)
		equal(t, b.state(releasing), "stopping/-")
		equal(t, b.projection(releasing), "held/7")
		equal(t, b.state(looking), "stopping/-")
		equal(t, b.state(starting), "starting/-")
		_, err := os.Stat(filepath.Join(runDir(starting), "lease.json"))
		equal(t, errors.Is(err, os.ErrNotExist), true)
		equal(t, encode(t, b.sessions(t)), encode(t, saved))
	})
}

// stopped lets heartbeats, watcher turns and reconnects come due, feeding a
// warning to any event stream still open, and checks that the adapter opened no
// session, sent no new submit and imported nothing.
func (b *lab) stopped(opens int) {
	t := b.t
	t.Helper()
	submits := b.count(submit)
	for range 4 {
		advance(8 * time.Second)
		b.pump()
		for _, c := range b.calls {
			if !c.taken && c.req.Context().Err() == nil && c.req.URL.Path == events {
				c.taken = true
				frame := warning(30)
				frame["instance_id"] = b.health["instance_id"]
				c.stream(t, frame)
			}
		}
	}
	b.pump()
	equal(t, b.opens, opens)
	equal(t, b.count(submit), submits)
	equal(t, b.imports(), 0)
}

func (b *lab) lostRuns() int {
	return value[int](b.t, b.peer, `SELECT count(*) FROM stage_runs
 WHERE (state='stopping' AND stop_cause='capacity_lost') OR (state='failed' AND failure_class='capacity_lost')`)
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
