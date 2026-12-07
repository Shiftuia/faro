package step12_test

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

const schemaSwitches = "faro/api-read.v1#/$defs/switch_list"

// switchesFixture adds to the shipped config a second subscription account, spare, and a codex
// account, codex-a, so every switch kind has a real subject.
func switchesFixture(t *testing.T) *fixture {
	t.Helper()
	cfg := withGateActors(t, example[contract.Config](t, "config.example"), []string{"reviewer"}, []string{"reviewer"})
	spare := cfg.Routing.Accounts[0]
	spare.ID, spare.TokenFile = "spare", "/home/fixture/.config/faro/accounts/spare.token"
	codex := contract.Account{ID: "codex-a", CLI: contract.CLICodex, Enabled: true, MaxConcurrent: 1,
		TokenFile: "/home/fixture/.config/faro/codex/codex-a/auth.json"}
	cfg.Routing.Accounts = append(cfg.Routing.Accounts, spare, codex)
	return setupWithDeclarations(t, cfg, map[string][]byte{"research.json": shipped.WorkType(t, "research")})
}

// waitOf is the first wait of kind among waits, or nil.
func waitOf(t *testing.T, waits any, kind string) object {
	t.Helper()
	for _, w := range list(t, waits) {
		if w.(object)["kind"] == kind {
			return w.(object)
		}
	}
	return nil
}

func strs(t *testing.T, v any) []string {
	t.Helper()
	var out []string
	for _, s := range list(t, v) {
		out = append(out, s.(string))
	}
	return out
}

// Task 1142 AC-2. Switching an account off never stops the run already on it (no stop command,
// the run keeps running); new work on it waits account_off naming the account, and waits for the
// busy account again once it is back on.
func TestAccountOffLeavesItsRunningRunAlone(t *testing.T) {
	r := newHaltRig(t)
	r.now = instant(minute)
	post(t, r.writes(), "/v1/switches", switchBody("off-primary", "account_off", 1, "primary-account", "shared with a session"), http.StatusOK)
	must(t, r.e.Schedule(t.Context()))
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE kind='stop_job'"), 0)
	want(t, scalar[string](t, r.f.peer, "SELECT state||'/'||coalesce(stop_cause,'') FROM stage_runs WHERE id=?", r.run), "running/")

	second := submit(t, r.writes(), "off-second")
	must(t, r.e.Schedule(t.Context()))
	reads := r.f.reads(func() time.Time { return r.now })
	w := waitOf(t, read(t, reads, "/v1/tasks/"+string(second), schemaTask)["waits"], "account_off")
	if w == nil {
		t.Fatal("new work for the only account, switched off, shows no account_off wait")
	}
	want(t, strings.Join(strs(t, w["accounts"]), ","), "primary-account")
	want(t, scalar[int](t, r.f.peer, "SELECT count(*) FROM outbox WHERE kind='start_job'"), 1)

	post(t, r.writes(), "/v1/switches", switchBody("on-primary", "account_off", 0, "primary-account", "session over"), http.StatusOK)
	must(t, r.e.Schedule(t.Context()))
	detail := read(t, reads, "/v1/tasks/"+string(second), schemaTask)
	if waitOf(t, detail["waits"], "account_off") != nil || waitOf(t, detail["waits"], "account_busy") == nil {
		t.Fatalf("back on, the account is busy with the running run, not off: %v", detail["waits"])
	}
	want(t, scalar[string](t, r.f.peer, "SELECT state FROM stage_runs WHERE id=?", r.run), "running")
}

// Task 1142 AC-2/AC-3. POST /v1/switches carries the new level and kinds: pause takes 2;
// account_off must name a configured account and cli_off a cli some account uses, the global kinds
// take no subject, the off kinds only 0 or 1, each refusal 422 schema_invalid with no switch
// stored; the idempotency key covers the subject.
func TestSwitchWritesNameKnownSubjects(t *testing.T) {
	f := switchesFixture(t)
	w := f.writes(f.engine(at(epoch)))
	stored := func() int { return total(t, f, "switches") }
	before := stored()
	for name, body := range map[string]object{
		"unknown account":         switchBody("bad-1", "account_off", 1, "nobody", "typo"),
		"cli no account uses":     switchBody("bad-2", "cli_off", 1, "gemini", "typo"),
		"account_off, no subject": switchBody("bad-3", "account_off", 1, "", "forgot"),
		"cli_off, no subject":     switchBody("bad-4", "cli_off", 1, "", "forgot"),
		"pause with a subject":    switchBody("bad-5", "pause", 2, "spare", "scoped halt"),
		"account_off value 2":     switchBody("bad-6", "account_off", 2, "spare", "too much"),
		"pause 3":                 switchBody("bad-7", "pause", 3, "", "beyond halt"),
	} {
		t.Run(name, func(t *testing.T) {
			want(t, post(t, w, "/v1/switches", body, http.StatusUnprocessableEntity)["code"], any("schema_invalid"))
			want(t, stored(), before)
		})
	}
	for _, body := range []object{
		switchBody("ok-halt", "pause", 2, "", "stop everything"),
		switchBody("ok-account", "account_off", 1, "spare", "shared"),
		switchBody("ok-cli", "cli_off", 1, "codex", "outage"),
	} {
		post(t, w, "/v1/switches", body, http.StatusOK)
	}
	want(t, stored(), before+3)
	replay := post(t, w, "/v1/switches", switchBody("ok-account", "account_off", 1, "spare", "shared"), http.StatusOK)
	want(t, replay["replayed"], any(true))
	want(t, post(t, w, "/v1/switches", switchBody("ok-account", "account_off", 1, "primary-account", "shared"), http.StatusConflict)["code"],
		any("idempotency_conflict"))
	want(t, stored(), before+3)
}

// Task 1142 AC-2. GET /v1/switches lists every switch in effect with its subject, value, actor,
// reason and expiry, in switch_kind then subject order, leaving out a switch back at its default;
// /v1/queue carries the halt (only at pause 2), the off clis and each account's switched_off.
func TestReadsShowTheOwnerSwitches(t *testing.T) {
	f := switchesFixture(t)
	w := f.writes(f.engine(at(epoch)))
	reads := f.reads(at(minute))
	empty := read(t, reads, "/v1/switches", schemaSwitches)
	want(t, encoded(t, empty["switches"]), "[]")
	q := read(t, reads, "/v1/queue", schemaQueue)
	want(t, q["halt"], nil)
	want(t, encoded(t, q["clis_off"]), "[]")
	for _, a := range list(t, q["accounts"]) {
		want(t, a.(object)["switched_off"], any(false))
	}

	post(t, w, "/v1/switches", switchBody("s-1", "cli_off", 1, "codex", "codex outage"), http.StatusOK)
	post(t, w, "/v1/switches", switchBody("s-2", "account_off", 1, "spare", "spare is shared"), http.StatusOK)
	post(t, w, "/v1/switches", switchBody("s-3", "account_off", 1, "primary-account", "brief"), http.StatusOK)
	post(t, w, "/v1/switches", switchBody("s-4", "account_off", 0, "primary-account", "brief over"), http.StatusOK)
	post(t, w, "/v1/switches", switchBody("s-5", "pause", 1, "", "drain"), http.StatusOK)
	want(t, read(t, reads, "/v1/queue", schemaQueue)["halt"], nil)
	halt := switchBody("s-6", "pause", 2, "", "runaway spend")
	halt["expires_at"] = gateTime
	post(t, w, "/v1/switches", halt, http.StatusOK)

	got := list(t, read(t, reads, "/v1/switches", schemaSwitches)["switches"])
	var rows []string
	for _, s := range got {
		e := s.(object)
		subject, _ := e["subject"].(string)
		actor := e["actor"].(object)
		expires := "never"
		if e["expires_at"] != nil {
			sameInstant(t, e["expires_at"], instant(gateTime))
			expires = "gateTime"
		}
		rows = append(rows, strings.Join([]string{e["kind"].(string), subject, encoded(t, e["value"]),
			actor["kind"].(string) + ":" + actor["id"].(string), e["reason"].(string), expires}, "|"))
	}
	want(t, strings.Join(rows, "\n"), strings.Join([]string{
		"pause||2|human:reviewer|runaway spend|gateTime",
		"account_off|spare|1|human:reviewer|spare is shared|never",
		"cli_off|codex|1|human:reviewer|codex outage|never",
	}, "\n"))

	q = read(t, reads, "/v1/queue", schemaQueue)
	h, ok := q["halt"].(object)
	if !ok {
		t.Fatalf("queue halt is %v while pause is 2", q["halt"])
	}
	want(t, h["switch_id"], got[0].(object)["switch_id"])
	want(t, h["reason"], any("runaway spend"))
	want(t, encoded(t, q["clis_off"]), `["codex"]`)
	off := map[string]any{}
	for _, a := range list(t, q["accounts"]) {
		off[a.(object)["account_id"].(string)] = a.(object)["switched_off"]
	}
	want(t, encoded(t, off), encoded(t, map[string]any{"codex-a": true, "primary-account": false, "spare": true}))

	post(t, w, "/v1/switches", switchBody("s-7", "pause", 0, "", "all clear"), http.StatusOK)
	want(t, read(t, reads, "/v1/queue", schemaQueue)["halt"], nil)
	after := list(t, read(t, reads, "/v1/switches", schemaSwitches)["switches"])
	if slices.ContainsFunc(after, func(s any) bool { return s.(object)["kind"] == "pause" }) {
		t.Fatalf("a cleared pause is still listed: %v", after)
	}
}

// writeAndRead serves the write routes on POST and the read routes otherwise, as faro serve does.
type writeAndRead struct{ w, r http.Handler }

func (h writeAndRead) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodPost {
		h.w.ServeHTTP(w, r)
		return
	}
	h.r.ServeHTTP(w, r)
}

// Task 1142 AC-2. The CLI shortcuts set and clear each switch through POST /v1/switches
// (printing the server's answer), `switch list` prints GET /v1/switches unchanged, a usage error
// sends nothing and exits 2, and a refused subject exits 1 naming the code.
func TestCLIOwnerSwitchShortcuts(t *testing.T) {
	f := switchesFixture(t)
	reads := f.reads(at(minute))
	l := &loopback{h: writeAndRead{w: f.writes(f.engine(at(epoch))), r: reads}}
	listed := func() []string {
		var out []string
		for _, s := range list(t, read(t, reads, "/v1/switches", schemaSwitches)["switches"]) {
			e := s.(object)
			subject, _ := e["subject"].(string)
			out = append(out, e["kind"].(string)+"/"+subject+"/"+encoded(t, e["value"])+"/"+e["reason"].(string))
		}
		return out
	}
	for _, c := range []struct {
		args []string
		want []string
	}{
		{[]string{"halt", "on", "--reason", "runaway spend"}, []string{"pause//2/runaway spend"}},
		{[]string{"account", "off", "spare", "--reason", "shared"}, []string{"pause//2/runaway spend", "account_off/spare/1/shared"}},
		{[]string{"cli", "off", "codex", "--reason", "outage"},
			[]string{"pause//2/runaway spend", "account_off/spare/1/shared", "cli_off/codex/1/outage"}},
		{[]string{"halt", "off"}, []string{"account_off/spare/1/shared", "cli_off/codex/1/outage"}},
		{[]string{"account", "on", "spare"}, []string{"cli_off/codex/1/outage"}},
		{[]string{"cli", "on", "codex"}, nil},
	} {
		l.seen = nil
		status, out, errOut := run(t, l, token, c.args...)
		if status != 0 || errOut != "" {
			t.Fatalf("faro %s: status %d, stderr %q", strings.Join(c.args, " "), status, errOut)
		}
		want(t, len(l.seen), 1)
		want(t, l.seen[0].method+" "+l.seen[0].path, "POST /v1/switches")
		if _, err := decodeAccepted(out); err != nil {
			t.Fatalf("faro %s printed %q: %v", strings.Join(c.args, " "), out, err)
		}
		want(t, strings.Join(listed(), "\n"), strings.Join(c.want, "\n"))
	}

	run(t, l, token, "account", "off", "spare", "--reason", "shared")
	l.seen = nil
	status, out, errOut := run(t, l, token, "switch", "list")
	want(t, status, 0)
	want(t, errOut, "")
	want(t, len(l.seen), 1)
	want(t, l.seen[0].method+" "+l.seen[0].path, "GET /v1/switches")
	want(t, canon(t, []byte(out)), canon(t, get(t, reads, "/v1/switches", token).Body.Bytes()))

	for _, args := range [][]string{
		{"halt"}, {"halt", "on"}, {"halt", "maybe"}, {"account", "off"}, {"account", "off", "spare"},
		{"account", "pause", "spare"}, {"cli", "off"}, {"cli", "off", "codex", "--reason", ""}, {"switch", "flip"},
	} {
		l.seen = nil
		status, _, errOut := run(t, l, token, args...)
		if status != 2 || errOut == "" || len(l.seen) != 0 {
			t.Errorf("faro %s: status %d, stderr %q, %d requests; want a usage error sending nothing",
				strings.Join(args, " "), status, errOut, len(l.seen))
		}
	}
	status, _, errOut = run(t, l, token, "account", "off", "nobody", "--reason", "typo")
	want(t, status, 1)
	want(t, strings.Contains(errOut, "schema_invalid"), true)
}

// decodeAccepted decodes a write's printed answer.
func decodeAccepted(out string) (any, error) {
	return decode.Decode("faro/api-write.v1#/$defs/accepted", []byte(out))
}

// Task 1142 AC-2. The screen's header carries a loud HALTED banner while pause is 2 and an `off`
// chip on each switched-off account, and neither once cleared.
func TestUIShowsHaltAndOffAccounts(t *testing.T) {
	f := setup(t)
	idle := f.cfg.Routing.Accounts[0]
	idle.ID = "idle"
	f.cfg.Routing.Accounts = append(f.cfg.Routing.Accounts, idle)
	w := f.writes(f.engine(at(epoch)))
	header := func() string {
		return byID(t, page(t, f.screen(at(minute)), "/ui/", http.StatusOK), "health")
	}
	offChips := func(h, account string) int {
		n := 0
		for _, c := range accountChips(h, account) {
			if startOf(t, c).hasClass("chip-off") && slices.Contains(strings.Fields(visible(c)), "off") {
				n++
			}
		}
		return n
	}
	h := header()
	want(t, len(withClass(h, "halted")), 0)
	want(t, offChips(h, "primary-account")+offChips(h, "idle"), 0)

	post(t, w, "/v1/switches", switchBody("ui-halt", "pause", 2, "", "runaway spend"), http.StatusOK)
	post(t, w, "/v1/switches", switchBody("ui-off", "account_off", 1, "idle", "shared"), http.StatusOK)
	h = header()
	banners := withClass(h, "halted")
	want(t, len(banners), 1)
	shows(t, visible(banners[0]), "HALTED")
	want(t, offChips(h, "idle"), 1)
	want(t, offChips(h, "primary-account"), 0)

	post(t, w, "/v1/switches", switchBody("ui-clear", "pause", 0, "", "all clear"), http.StatusOK)
	post(t, w, "/v1/switches", switchBody("ui-on", "account_off", 0, "idle", "back"), http.StatusOK)
	h = header()
	want(t, len(withClass(h, "halted")), 0)
	want(t, offChips(h, "idle"), 0)
}
