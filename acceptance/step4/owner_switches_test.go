package step4_test

import (
	"slices"
	"testing"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/core/queue"
	"github.com/Shiftuia/faro/core/task"
)

// subjectSwitch is an operator account_off or cli_off write naming its subject.
func subjectSwitch(seq int, ts contract.Timestamp, kind contract.SwitchKind, subject string, value int, expires *contract.Timestamp) task.Input {
	in := switchSet(seq, ts, kind, ptr(value), expires)
	p := in.Payload.(contract.EventPayloadSwitchSet)
	p.Subject = ptr(contract.Key(subject))
	in.Payload = p
	return in
}

// offRouting has the owner's multi-account wiring: two codex accounts tried first, then the
// subscription account, every stage on one row with the codex candidate before the subscription one.
func offRouting(t *testing.T) queue.Snapshot {
	t.Helper()
	s := snapshot(t)
	s.Config.Limits.AgentSlots = 8
	primary := s.Config.Routing.Accounts[0]
	codex := func(name string) contract.Account {
		return contract.Account{ID: contract.Key(name), CLI: contract.CLICodex, Enabled: true, MaxConcurrent: 2,
			TokenFile: contract.AbsPath("/accounts/" + name + "/auth.json")}
	}
	s.Config.Routing.Accounts = []contract.Account{primary, codex("codex-a"), codex("codex-b")}
	s.Config.Routing.Table = []contract.ConfigRoutingTableElem{{WorkType: "*", Stage: "*", Tier: "*",
		Candidates: []contract.Candidate{
			{CLI: contract.CLICodex, Model: "gpt-5.2-codex", Effort: "high"},
			{CLI: "subscription", Model: "primary-model", Effort: "high"},
		}}}
	return s
}

func admittedRoute(t *testing.T, s queue.Snapshot, r queue.Run, runID contract.UUID) contract.Route {
	t.Helper()
	d, waits := evaluate(t, s)
	decision(t, d, waits, "stage_run.admitted", r.Task.ID, &runID)
	p := d.Payload.(contract.EventPayloadStageRunAdmitted)
	if p.Route == nil {
		t.Fatal("execute admission without a route")
	}
	return *p.Route
}

// Task 1142 AC-2. An account switched off, or every account of a cli switched off, is unavailable
// to the router: the run takes the next account of the same candidate, then the next candidate,
// in their configured order; switching an account back on makes it the first choice again.
func TestAccountAndCLISwitchesFallThroughTheCandidates(t *testing.T) {
	for _, tc := range []struct {
		name string
		off  [][3]any // kind, subject, value in write order
		want string   // cli/account/model
	}{
		{"nothing off", nil, "codex/codex-a/gpt-5.2-codex"},
		{"first account off", [][3]any{{"account_off", "codex-a", 1}}, "codex/codex-b/gpt-5.2-codex"},
		{"both codex accounts off", [][3]any{{"account_off", "codex-a", 1}, {"account_off", "codex-b", 1}},
			"subscription/primary-account/primary-model"},
		{"codex cli off", [][3]any{{"cli_off", "codex", 1}}, "subscription/primary-account/primary-model"},
		{"another cli off", [][3]any{{"cli_off", "subscription", 1}}, "codex/codex-a/gpt-5.2-codex"},
		{"account off then on", [][3]any{{"account_off", "codex-a", 1}, {"account_off", "codex-b", 1},
			{"account_off", "codex-a", 0}}, "codex/codex-a/gpt-5.2-codex"},
		{"cli off then on", [][3]any{{"cli_off", "codex", 1}, {"cli_off", "codex", 0}}, "codex/codex-a/gpt-5.2-codex"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := offRouting(t)
			for i, sw := range tc.off {
				setSwitch(t, &s, subjectSwitch(700+i, at(i), contract.SwitchKind(sw[0].(string)), sw[1].(string), sw[2].(int), nil))
			}
			r := run(1, "execute", "waiting")
			s.Runs[id(1)] = r
			got := admittedRoute(t, s, r, id(1))
			equal(t, "route", string(got.CLI)+"/"+string(got.AccountID)+"/"+string(got.Model), tc.want)
			equal(t, "route source", got.Source, contract.RouteSourceRoutingTable)
		})
	}
}

// Task 1142 AC-2. With no candidate account available the run waits account_off naming the
// switched-off accounts, not account_busy; an available account that is only full is still
// account_busy.
func TestEveryAccountOffWaitsAccountOff(t *testing.T) {
	s := offRouting(t)
	setSwitch(t, &s, subjectSwitch(710, at(0), "cli_off", "codex", 1, nil))
	setSwitch(t, &s, subjectSwitch(711, at(1), "account_off", "primary-account", 1, nil))
	r := run(1, "execute", "waiting")
	s.Runs[id(1)] = r
	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("admitted with every account off: %+v", d)
	}
	w := waitFor(t, waits, id(1), "account_off")
	equal(t, "switched-off accounts in candidate then config order", w.Accounts,
		[]contract.Key{"codex-a", "codex-b", "primary-account"})
	if slices.ContainsFunc(waits[id(1)], func(w contract.Wait) bool { return w.Kind == "account_busy" }) {
		t.Fatalf("an off account is not a busy one: %v", waits[id(1)])
	}

	// The subscription account back on but full: the run waits for its holder.
	setSwitch(t, &s, subjectSwitch(712, at(2), "account_off", "primary-account", 0, nil))
	s.Config.Routing.Accounts[0].MaxConcurrent = 1
	holder := run(2, "execute", "running")
	s.Runs[id(2)] = holder
	d, waits = evaluate(t, s)
	if d != nil {
		t.Fatalf("admitted past a full account: %+v", d)
	}
	equal(t, "busy holders", waitFor(t, waits, id(1), "account_busy").Holders, []contract.UUID{id(2)})
	if slices.ContainsFunc(waits[id(1)], func(w contract.Wait) bool { return w.Kind == "account_off" }) {
		t.Fatalf("an available account is not off: %v", waits[id(1)])
	}
}

// Task 1142 AC-2. A retry pinned to an account that is switched off is neither moved nor an
// evaluation error: it waits account_off naming that account until the account is back on.
func TestPinnedRetryOnAnOffAccountWaits(t *testing.T) {
	s := offRouting(t)
	r := run(1, "execute", "waiting")
	r.Attempt, r.RetryAfter = 2, ptr(at(30))
	r.Route = &contract.Route{AccountID: "codex-a", CLI: contract.CLICodex, Model: "gpt-5.2-codex", Effort: "high", Source: "routing_table"}
	s.Runs[id(1)] = r
	setSwitch(t, &s, subjectSwitch(720, at(0), "account_off", "codex-a", 1, nil))
	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("pinned retry admitted on an off account: %+v", d)
	}
	equal(t, "pinned account named", waitFor(t, waits, id(1), "account_off").Accounts, []contract.Key{"codex-a"})
	setSwitch(t, &s, subjectSwitch(721, at(1), "account_off", "codex-a", 0, nil))
	equal(t, "pinned account kept", admittedRoute(t, s, r, id(1)).AccountID, contract.Key("codex-a"))
}

// Task 1142 AC-2. A switch on one subject never touches another subject's switch, and an
// account_off with expires_at expires back to on for that subject alone.
func TestAccountOffExpiresForItsSubject(t *testing.T) {
	s := offRouting(t)
	setSwitch(t, &s, subjectSwitch(730, at(0), "account_off", "codex-a", 1, ptr(at(3600))))
	setSwitch(t, &s, subjectSwitch(731, at(1), "account_off", "codex-b", 1, nil))
	r := run(1, "execute", "waiting")
	s.Runs[id(1)] = r
	equal(t, "both codex accounts off", admittedRoute(t, s, r, id(1)).AccountID, contract.Key("primary-account"))

	s.Now = at(3600)
	in := expiry(t, s, 732, 730, "account_off", ptr(0))
	equal(t, "expired subject", in.Payload.(contract.EventPayloadSwitchSet).Subject, ptr(contract.Key("codex-a")))
	out := applyOps(t, ops.State{Switches: s.Switches}, in, s.Config, &ids{42000})
	requireAccepted(t, out)
	s.Switches = out.State.Switches
	equal(t, "codex-a back after its expiry, codex-b still off", admittedRoute(t, s, r, id(1)).AccountID, contract.Key("codex-a"))
}

// Task 1142 AC-1/AC-2. Values and subjects of the switch kinds: pause takes 0..2 and no subject;
// account_off and cli_off take 0 or 1 and need a subject.
func TestSwitchSubjectsAndValues(t *testing.T) {
	cfg := offRouting(t).Config
	accepted := []task.Input{
		switchSet(740, at(0), "pause", ptr(2), nil),
		subjectSwitch(741, at(0), "account_off", "codex-a", 1, nil),
		subjectSwitch(742, at(0), "cli_off", "codex", 1, nil),
		subjectSwitch(743, at(0), "account_off", "codex-a", 0, nil),
	}
	state := ops.State{}
	for _, in := range accepted {
		out := applyOps(t, state, in, cfg, &ids{43000})
		requireAccepted(t, out)
		state = out.State
	}
	before := encoded(t, state)
	noSubject := switchSet(750, at(1), "account_off", ptr(1), nil)
	pauseSubject := switchSet(751, at(1), "pause", ptr(2), nil)
	p := pauseSubject.Payload.(contract.EventPayloadSwitchSet)
	p.Subject = ptr(contract.Key("codex-a"))
	pauseSubject.Payload = p
	for name, in := range map[string]task.Input{
		"account_off without subject": noSubject,
		"cli_off without subject":     switchSet(752, at(1), "cli_off", ptr(1), nil),
		"pause with a subject":        pauseSubject,
		"account_off value 2":         subjectSwitch(753, at(1), "account_off", "codex-a", 2, nil),
		"cli_off null value": func() task.Input {
			in := subjectSwitch(754, at(1), "cli_off", "codex", 1, nil)
			p := in.Payload.(contract.EventPayloadSwitchSet)
			p.Value = nil
			in.Payload = p
			return in
		}(),
	} {
		t.Run(name, func(t *testing.T) {
			out, err := ops.Apply(state, in, nil, cfg, &ids{44000})
			equal(t, "state argument", encoded(t, state), before)
			requireSchemaInvalid(t, state, out, err)
		})
	}
}

// Task 1142 AC-1. While pause is 2 nothing starts: a queued task is not claimed and no waiting
// run of any kind is admitted, each showing a halted wait naming the switch; pause 1, the drain
// (task 25576), admits none of them either, each showing a paused wait, and clearing it resumes both.
func TestHaltWithholdsEveryClaimAndAdmission(t *testing.T) {
	s := snapshot(t)
	s.Config.Limits.AgentSlots = 8
	q := candidate(1, 1, "p1")
	s.Queued = []queue.Task{q}
	runs := []contract.UUID{id(2), id(3), id(4)}
	s.Runs[id(2)], s.Runs[id(3)], s.Runs[id(4)] = run(2, "execute", "waiting"), run(3, "check", "waiting"), run(4, "deliver", "waiting")
	halt := switchSet(760, at(0), "pause", ptr(2), ptr(at(7200)))
	setSwitch(t, &s, halt)
	d, waits := evaluate(t, s)
	if d != nil {
		t.Fatalf("started work while halted: %+v", d)
	}
	for _, entity := range append([]contract.UUID{q.ID}, runs...) {
		w := waitFor(t, waits, entity, "halted")
		equal(t, "halting switch", w.SwitchID, ptr(halt.Payload.(contract.EventPayloadSwitchSet).SwitchID))
		equal(t, "halt expiry", w.Until, ptr(at(7200)))
	}

	drain := switchSet(761, at(1), "pause", ptr(1), nil)
	setSwitch(t, &s, drain)
	d, waits = evaluate(t, s)
	if d != nil {
		t.Fatalf("started work while draining: %+v", d)
	}
	for _, entity := range append([]contract.UUID{q.ID}, runs...) {
		w := waitFor(t, waits, entity, "paused")
		equal(t, "draining switch", w.SwitchID, ptr(drain.Payload.(contract.EventPayloadSwitchSet).SwitchID))
		equal(t, "first wait under the drain", waits[entity][0].Kind, contract.WaitKind("paused"))
	}

	setSwitch(t, &s, switchSet(762, at(2), "pause", ptr(0), nil))
	s.Runs = map[contract.UUID]queue.Run{}
	d, waits = evaluate(t, s)
	decision(t, d, waits, "task.claimed", q.ID, nil)
}
