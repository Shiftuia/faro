// Package queue implements Faro's pure unified scheduler and wait-reason evaluator.
package queue

import (
	"cmp"
	"errors"
	"maps"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/ops"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/core/task"
)

const switchSlotsMax = 64

var queueActor = contract.Actor{Kind: contract.ActorKindSystem, ID: "core/queue"}

// Task is one queued task candidate in Snapshot.
type Task struct {
	ID            contract.UUID
	EnqueueSeq    contract.Seq
	EnqueuedAt    contract.Timestamp
	PriorityClass contract.PriorityClass
	WorkType      contract.Key
	Stage         contract.Key
	Role          contract.Key
	Tier          contract.Tier
	// ModelDataUse is the task's data-use ceiling, snapshotted at intake or release; nil allows paid routes
	// only (ADR 0037).
	ModelDataUse *contract.DataUse
	// Model is the task's request for the model an execute run uses; nil for a claim and for a stage that takes
	// none. A waiting run it names waits for that model, never for another.
	Model *contract.ModelRequest
}

// Run is one active stage run in Snapshot.
type Run struct {
	Task       Task
	Kind       contract.StageKind
	State      contract.ActiveStageRunState
	Attempt    int
	CreatedSeq contract.Seq
	CreatedAt  contract.Timestamp
	Route      *contract.Route
	RetryAfter *contract.Timestamp
	// Avoid names the accounts a limit just stopped this stage on: a fresh route skips them while
	// another remains, so a limited account is not asked again.
	Avoid []contract.Key
	// Refused names the candidates whose CLI refused their model or effort on this stage: a fresh route skips them.
	Refused []contract.Candidate
	RepoID  contract.Key // requested or held repo lease the stage declares, any kind; empty when it declares none
	// Capacity is the latest observed status of the run's reservation, nil before
	// the first one, and RequestPending marks a request not answered yet.
	Capacity       *contract.BrokerStatus
	RequestPending bool
	// Need is a check run's whole need, its stage's capacity row, and Placement where it runs once it is not
	// waiting (the host or a node id; empty when no node was configured when it was admitted).
	Need      Need
	Placement contract.Key
	// Batch is the landing batch the run rides, empty for none, and LandingRepo the repo a batched run lands into when
	// its stage holds no lease on it.
	Batch       contract.UUID
	LandingRepo contract.Key
}

// GateDeadline mirrors an open gate row for deadline evaluation.
type GateDeadline struct {
	ID            contract.UUID
	TaskID        contract.UUID
	Kind          contract.GateKind
	DefaultOption contract.Key
	Deadline      *contract.Timestamp
	OpenedSeq     contract.Seq
}

// Snapshot is the read-only input state evaluated by Evaluate.
type Snapshot struct {
	Now    contract.Timestamp
	Config contract.Config
	// Roles is the bridge of every role agent-skills holds at the commit the engine read for this evaluation.
	Roles map[string]contract.RoleBridge
	// Models is the model catalog in force: it resolves a model request and the CLIs' spellings of a model.
	Models    pricing.Catalog
	Queued    []Task
	Runs      map[contract.UUID]Run // active stage runs keyed by run ID
	Switches  []ops.Switch
	OpenGates []GateDeadline
	// CacheTrimActive is GC's exclusive module-cache-trim window (run-isolation: "GC bounds the
	// module caches"): no waiting execute or check run is admitted while it holds, so none can
	// start writing into a cache GC is measuring or removing.
	CacheTrimActive bool
	// SignedOut are the accounts whose login expired (an open account_signed_out alert): the router skips them
	// as it skips an account switched off, until the owner signs them in.
	SignedOut []contract.Key
	// PlaceableNodes are the configured nodes that take a check now, as their health owner says; a node not
	// listed takes none. It matters only when Config has nodes.
	PlaceableNodes []contract.Key
	// HostRoom is what a request for the host's capacity made now would find free, nil while nobody knows.
	HostRoom *contract.CapacityRow
}

// Decision is the next event proposed by Evaluate (stamped with ID and Seq by the writer).
type Decision = task.Input

// WaitMap holds blocking wait reasons keyed by task ID (queued tasks) or stage-run ID (waiting runs).
type WaitMap map[contract.UUID][]contract.Wait

type indexedRun struct {
	id         contract.UUID
	run        Run
	enqueuedAt time.Time
	createdAt  time.Time
	retryAfter *time.Time
}

type parsedGate struct {
	gate     GateDeadline
	deadline *time.Time
}

type workKind int

const (
	workClaim workKind = iota
	workAdmitExecute
	workAdmitDeliver
	workAdmitCheck
)

type workItem struct {
	kind         workKind
	entityID     contract.UUID
	task         Task
	enqueuedAt   time.Time
	run          *indexedRun
	effPriority  int
	directWaits  []contract.Wait
	routeOptions []routeOption
	// skippedAbove are the candidates the task's data-use ceiling kept routing from walking, in order.
	skippedAbove []contract.Candidate
}

// Evaluate computes the next scheduling or deadline decision and live waits from a read-only snapshot.
func Evaluate(s Snapshot) (*Decision, WaitMap, error) {
	now, switches, gates, runs, accountsByID, err := parseAndValidate(s)
	if err != nil {
		return nil, nil, err
	}
	nowTS := formatUTC(now)

	st := activeSwitchState(switches, s.Config.Limits.AgentSlots, s.SignedOut)
	effectiveSlots := st.slots
	agentHolders, accountHolders, repoHolders, runOrder := collectHolders(runs)

	held, batches := landingTurns(s)
	items, err := buildWorkItems(s, now, runs, held, accountsByID, st, agentHolders, accountHolders, repoHolders, runOrder)
	if err != nil {
		return nil, nil, err
	}

	waits, workDecision := selectWorkAndWaits(items, s.Config, switches, now, nowTS, effectiveSlots, agentHolders, accountHolders, repoHolders,
		newCheckPlacer(s, runs))
	maps.Copy(waits, held)
	nameBatch(workDecision, batches)
	if err := addBrokerWaits(waits, runs); err != nil {
		return nil, nil, err
	}

	if d := nextSwitchExpiry(switches, now, nowTS); d != nil {
		return d, waits, nil
	}
	// An open gate stays open while the halt holds: its timed default cancels the task without the owner,
	// and fires once the halt clears.
	if st.halt == nil {
		if d := nextGateDeadline(gates, now, nowTS); d != nil {
			return d, waits, nil
		}
	}
	return workDecision, waits, nil
}

// addBrokerWaits says why an admitted run does not proceed: its request is not
// answered, or the broker queues it. The adapter's live sample is not part of a
// snapshot, so it stays null.
func addBrokerWaits(waits WaitMap, runs []indexedRun) error {
	for _, r := range runs {
		starting := false
		switch r.run.State {
		case contract.ActiveStageRunStateStarting:
			starting = true
		case contract.ActiveStageRunStateStopping:
		case contract.ActiveStageRunStateWaiting, contract.ActiveStageRunStateRunning:
			continue
		}
		var kind contract.WaitKind
		if r.run.Capacity == nil {
			if r.run.RequestPending {
				kind = contract.WaitKindBrokerUnavailable
			}
		} else {
			switch *r.run.Capacity {
			case contract.BrokerStatusWaiting:
				if starting {
					kind = contract.WaitKindBrokerWaiting
				}
			case contract.BrokerStatusHeld, contract.BrokerStatusLost, contract.BrokerStatusEnded:
			default:
				return errors.New("queue: unknown broker status " + string(*r.run.Capacity))
			}
		}
		if kind != "" {
			waits[r.id] = []contract.Wait{{Kind: kind, Holders: []contract.UUID{}}}
		}
	}
	return nil
}

func parseAndValidate(s Snapshot) (
	time.Time,
	[]parsedSwitch,
	[]parsedGate,
	[]indexedRun,
	map[contract.Key]contract.Account,
	error,
) {
	now, err := parseUTC(s.Now)
	if err != nil {
		return time.Time{}, nil, nil, nil, nil, err
	}
	accountsByID, err := validateConfig(s.Config)
	if err != nil {
		return time.Time{}, nil, nil, nil, nil, err
	}
	switches, err := parseSwitches(s.Switches)
	if err != nil {
		return time.Time{}, nil, nil, nil, nil, err
	}
	gates, err := parseGates(s.OpenGates)
	if err != nil {
		return time.Time{}, nil, nil, nil, nil, err
	}
	runs, err := parseRuns(s.Runs)
	if err != nil {
		return time.Time{}, nil, nil, nil, nil, err
	}
	return now, switches, gates, runs, accountsByID, nil
}

func validateConfig(cfg contract.Config) (map[contract.Key]contract.Account, error) {
	if cfg.Limits.AgentSlots < 1 || cfg.Limits.AgentSlots > switchSlotsMax {
		return nil, errors.New("queue: config limits.agent_slots out of range")
	}
	if cfg.Limits.AgingS < 1 {
		return nil, errors.New("queue: config limits.aging_s must be >= 1")
	}
	accounts := make(map[contract.Key]contract.Account, len(cfg.Routing.Accounts))
	for _, a := range cfg.Routing.Accounts {
		if a.ID == "" {
			return nil, errors.New("queue: account with empty id")
		}
		if _, dup := accounts[a.ID]; dup {
			return nil, errors.New("queue: duplicate account id " + string(a.ID))
		}
		if !validCLI(a.CLI) {
			return nil, errors.New("queue: unknown account cli " + string(a.CLI))
		}
		if a.MaxConcurrent < 1 {
			return nil, errors.New("queue: account max_concurrent must be >= 1")
		}
		accounts[a.ID] = a
	}
	type rowKey struct{ wt, stage, tier string }
	seenRows := make(map[rowKey]bool, len(cfg.Routing.Table))
	for _, row := range cfg.Routing.Table {
		rk := rowKey{wt: row.WorkType, stage: row.Stage, tier: row.Tier}
		if seenRows[rk] {
			return nil, errors.New("queue: duplicate routing table row")
		}
		seenRows[rk] = true
		if row.Tier != "*" && !validTier(contract.Tier(row.Tier)) {
			return nil, errors.New("queue: unknown routing table tier " + row.Tier)
		}
		if len(row.Candidates) == 0 {
			return nil, errors.New("queue: routing table row has no candidates")
		}
		for _, c := range row.Candidates {
			if err := validateCandidate(c); err != nil {
				return nil, err
			}
		}
	}
	return accounts, nil
}

func parseSwitches(in []ops.Switch) ([]parsedSwitch, error) {
	out := make([]parsedSwitch, 0, len(in))
	type switchKey struct {
		kind    contract.SwitchKind
		subject string
	}
	active := make(map[switchKey]bool)
	for _, sw := range in {
		if !ops.ValidSwitch(sw.Kind, sw.Subject, sw.Value) {
			return nil, errors.New("queue: invalid switch " + string(sw.Kind))
		}
		createdAt, err := parseUTC(sw.CreatedAt)
		if err != nil {
			return nil, err
		}
		var expiresAt *time.Time
		if sw.ExpiresAt != nil {
			t, err := parseUTC(*sw.ExpiresAt)
			if err != nil {
				return nil, err
			}
			expiresAt = &t
		}
		var superseded *time.Time
		if sw.SupersededAt != nil {
			t, err := parseUTC(*sw.SupersededAt)
			if err != nil {
				return nil, err
			}
			if t.Before(createdAt) {
				return nil, errors.New("queue: switch superseded_at before created_at")
			}
			superseded = &t
		} else {
			key := switchKey{sw.Kind, sw.Subject}
			if active[key] {
				return nil, errors.New("queue: multiple active switches for kind " + string(sw.Kind))
			}
			active[key] = true
		}
		out = append(out, parsedSwitch{sw: sw, createdAt: createdAt, expiresAt: expiresAt, superseded: superseded})
	}
	slices.SortFunc(out, func(a, b parsedSwitch) int {
		return cmp.Or(cmp.Compare(a.sw.SetSeq, b.sw.SetSeq), cmp.Compare(a.sw.ID, b.sw.ID))
	})
	return out, nil
}

func parseGates(in []GateDeadline) ([]parsedGate, error) {
	out := make([]parsedGate, 0, len(in))
	for _, g := range in {
		if !validGateKind(g.Kind) {
			return nil, errors.New("queue: unknown gate kind " + string(g.Kind))
		}
		var dl *time.Time
		// R-8: a failure gate waits for an allowed actor; a deadline an older
		// binary once stored on one decides nothing here.
		if g.Deadline != nil && g.Kind != contract.GateKindFailure {
			if !isAutoApplicableGateDefault(g.Kind, g.DefaultOption) {
				return nil, errors.New("queue: gate deadline set on non-stopping default option")
			}
			t, err := parseUTC(*g.Deadline)
			if err != nil {
				return nil, err
			}
			dl = &t
		}
		out = append(out, parsedGate{gate: g, deadline: dl})
	}
	slices.SortFunc(out, func(a, b parsedGate) int {
		return cmp.Or(cmp.Compare(a.gate.OpenedSeq, b.gate.OpenedSeq), cmp.Compare(a.gate.ID, b.gate.ID))
	})
	return out, nil
}

func parseRuns(in map[contract.UUID]Run) ([]indexedRun, error) {
	ids := make([]contract.UUID, 0, len(in))
	for runID := range in {
		ids = append(ids, runID)
	}
	slices.Sort(ids)
	out := make([]indexedRun, 0, len(in))
	for _, runID := range ids {
		r := in[runID]
		if !validStageKind(r.Kind) {
			return nil, errors.New("queue: unknown stage kind " + string(r.Kind))
		}
		if !validActiveStageRunState(r.State) {
			return nil, errors.New("queue: unknown active stage run state " + string(r.State))
		}
		enqueuedAt, err := validateTaskMeta(r.Task)
		if err != nil {
			return nil, err
		}
		createdAt, err := parseUTC(r.CreatedAt)
		if err != nil {
			return nil, err
		}
		var retryAfter *time.Time
		if r.RetryAfter != nil {
			t, err := parseUTC(*r.RetryAfter)
			if err != nil {
				return nil, err
			}
			retryAfter = &t
		}
		if err := validateRunFields(r); err != nil {
			return nil, err
		}
		out = append(out, indexedRun{
			id:         runID,
			run:        r,
			enqueuedAt: enqueuedAt,
			createdAt:  createdAt,
			retryAfter: retryAfter,
		})
	}
	slices.SortFunc(out, func(a, b indexedRun) int {
		return cmp.Or(cmp.Compare(a.run.CreatedSeq, b.run.CreatedSeq), cmp.Compare(a.id, b.id))
	})
	return out, nil
}

func validateRunFields(r Run) error {
	switch r.Kind {
	case contract.StageKindExecute:
		if r.Route != nil {
			if err := validateRouteEnums(*r.Route); err != nil {
				return err
			}
		} else if r.State != contract.ActiveStageRunStateWaiting {
			return errors.New("queue: active non-waiting execute run missing route")
		} else if r.RetryAfter != nil {
			return errors.New("queue: waiting execute backoff retry missing pinned route")
		}
	case contract.StageKindDeliver, contract.StageKindIntegrate:
		if r.Route != nil {
			return errors.New("queue: " + string(r.Kind) + " run must not carry route")
		}
		if r.RepoID == "" {
			return errors.New("queue: " + string(r.Kind) + " run missing repo_id")
		}
	case contract.StageKindHuman:
		return errors.New("queue: a human stage has no run")
	case contract.StageKindCheck:
		if r.Route != nil {
			return errors.New("queue: check run must not carry route")
		}
		if r.Batch != "" && r.landingRepo() == "" {
			return errors.New("queue: batched check run missing its landing repo")
		}
	}
	return nil
}

func validateTaskMeta(t Task) (time.Time, error) {
	if !validPriorityClass(t.PriorityClass) {
		return time.Time{}, errors.New("queue: unknown priority class " + string(t.PriorityClass))
	}
	if !validTier(t.Tier) {
		return time.Time{}, errors.New("queue: unknown tier " + string(t.Tier))
	}
	if t.Stage == "" {
		return time.Time{}, errors.New("queue: task missing stage")
	}
	return parseUTC(t.EnqueuedAt)
}

// switchState is what the active switches decide for one evaluation.
type switchState struct {
	slots int
	// pause is the active pause level 1 row (the drain), halt the level 2 row: either holds back every
	// claim and admission, only the halt also stops the running runs.
	pause, halt *parsedSwitch
	// off holds the accounts switched off by account_off and the clis switched off by cli_off.
	offAccounts, offCLIs map[string]bool
	// signedOut holds the accounts that are signed out.
	signedOut map[contract.Key]bool
}

func activeSwitchState(switches []parsedSwitch, configSlots int, signedOut []contract.Key) switchState {
	st := switchState{slots: configSlots, offAccounts: map[string]bool{}, offCLIs: map[string]bool{}, signedOut: map[contract.Key]bool{}}
	for _, id := range signedOut {
		st.signedOut[id] = true
	}
	for i := range switches {
		ps := &switches[i]
		if ps.superseded != nil {
			continue
		}
		switch ps.sw.Kind {
		case contract.SwitchKindAgentSlots:
			if ps.sw.Value != nil {
				st.slots = *ps.sw.Value
			}
		case contract.SwitchKindPause:
			switch *ps.sw.Value {
			case 1:
				st.pause = ps
			case 2:
				st.halt = ps
			}
		case contract.SwitchKindAccountOff:
			st.offAccounts[ps.sw.Subject] = *ps.sw.Value == 1
		case contract.SwitchKindCLIOff:
			st.offCLIs[ps.sw.Subject] = *ps.sw.Value == 1
		}
	}
	return st
}

// off reports whether the router must not use the account.
func (st switchState) off(a contract.Account) bool {
	return st.offAccounts[string(a.ID)] || st.offCLIs[string(a.CLI)]
}

// holdWait is the paused or halted wait the switch's holder shows.
func holdWait(kind contract.WaitKind, ps *parsedSwitch) contract.Wait {
	var until *contract.Timestamp
	if ps.expiresAt != nil {
		ts := formatUTC(*ps.expiresAt)
		until = &ts
	}
	return contract.Wait{Kind: kind, SwitchID: ptr(ps.sw.ID), Until: until, Holders: []contract.UUID{}}
}

func collectHolders(runs []indexedRun) (
	[]contract.UUID,
	map[contract.Key][]contract.UUID,
	map[contract.Key][]contract.UUID,
	map[contract.UUID]int,
) {
	var agentHolders []contract.UUID
	accountHolders := make(map[contract.Key][]contract.UUID)
	repoHolders := make(map[contract.Key][]contract.UUID)
	runOrder := make(map[contract.UUID]int, len(runs))
	for i, ir := range runs {
		runOrder[ir.id] = i
		if ir.run.State == contract.ActiveStageRunStateWaiting {
			continue
		}
		if ir.run.Kind == contract.StageKindExecute {
			agentHolders = append(agentHolders, ir.id)
			if ir.run.Route != nil {
				acctID := ir.run.Route.AccountID
				accountHolders[acctID] = append(accountHolders[acctID], ir.id)
			}
		}
		if ir.run.RepoID != "" {
			repoHolders[ir.run.RepoID] = append(repoHolders[ir.run.RepoID], ir.id)
		}
	}
	return agentHolders, accountHolders, repoHolders, runOrder
}

func buildWorkItems(
	s Snapshot,
	now time.Time,
	runs []indexedRun,
	held WaitMap,
	accountsByID map[contract.Key]contract.Account,
	st switchState,
	agentHolders []contract.UUID,
	accountHolders map[contract.Key][]contract.UUID,
	repoHolders map[contract.Key][]contract.UUID,
	runOrder map[contract.UUID]int,
) ([]workItem, error) {
	items := make([]workItem, 0, len(s.Queued)+len(runs))
	seenQueued := make(map[contract.UUID]bool, len(s.Queued))
	for _, q := range s.Queued {
		if q.ID == "" {
			return nil, errors.New("queue: queued task missing id")
		}
		if seenQueued[q.ID] {
			return nil, errors.New("queue: duplicate queued task id " + string(q.ID))
		}
		seenQueued[q.ID] = true
		enqAt, err := validateTaskMeta(q)
		if err != nil {
			return nil, err
		}
		var waits []contract.Wait
		switch {
		case st.halt != nil:
			waits = append(waits, holdWait(contract.WaitKindHalted, st.halt))
		case st.pause != nil:
			waits = append(waits, holdWait(contract.WaitKindPaused, st.pause))
		}
		if len(agentHolders) >= st.slots {
			waits = append(waits, contract.Wait{
				Kind:    contract.WaitKindAgentSlots,
				Holders: nonNilClone(agentHolders),
			})
		}
		items = append(items, workItem{
			kind:        workClaim,
			entityID:    q.ID,
			task:        q,
			enqueuedAt:  enqAt,
			effPriority: effectivePriorityRank(q.PriorityClass, enqAt, now, s.Config.Limits.AgingS),
			directWaits: waits,
		})
	}
	for i := range runs {
		ir := &runs[i]
		if ir.run.State != contract.ActiveStageRunStateWaiting || held[ir.id] != nil {
			continue
		}
		if s.CacheTrimActive && (ir.run.Kind == contract.StageKindExecute || ir.run.Kind == contract.StageKindCheck ||
			ir.run.Kind == contract.StageKindIntegrate) {
			continue
		}
		item, err := buildWaitingRunItem(s.Config, s.Roles, s.Models, now, ir, accountsByID, st, agentHolders, accountHolders, repoHolders, runOrder)
		if errors.Is(err, errRoleUnusable) {
			continue // a role main no longer offers holds its run back; it must never stop the others
		}
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	slices.SortFunc(items, compareWorkItems)
	return items, nil
}

func buildWaitingRunItem(
	cfg contract.Config,
	roles map[string]contract.RoleBridge,
	models pricing.Catalog,
	now time.Time,
	ir *indexedRun,
	accountsByID map[contract.Key]contract.Account,
	st switchState,
	agentHolders []contract.UUID,
	accountHolders map[contract.Key][]contract.UUID,
	repoHolders map[contract.Key][]contract.UUID,
	runOrder map[contract.UUID]int,
) (workItem, error) {
	item := workItem{
		entityID:    ir.id,
		task:        ir.run.Task,
		enqueuedAt:  ir.enqueuedAt,
		run:         ir,
		effPriority: effectivePriorityRank(ir.run.Task.PriorityClass, ir.enqueuedAt, now, cfg.Limits.AgingS),
	}
	var waits []contract.Wait
	roleUnusable := false
	switch {
	case st.halt != nil:
		waits = append(waits, holdWait(contract.WaitKindHalted, st.halt))
	case st.pause != nil:
		waits = append(waits, holdWait(contract.WaitKindPaused, st.pause))
	}
	switch ir.run.Kind {
	case contract.StageKindExecute:
		item.kind = workAdmitExecute
		if len(agentHolders) >= st.slots {
			waits = append(waits, contract.Wait{
				Kind:    contract.WaitKindAgentSlots,
				Holders: nonNilClone(agentHolders),
			})
		}
		res, err := resolveExecuteRoute(cfg, roles, models, accountsByID, st, accountHolders, runOrder, ir.run)
		if errors.Is(err, errRoleUnusable) {
			// No route waits for a role main no longer offers; what else holds the run (a halt, a backoff) still shows.
			roleUnusable = true
			break
		}
		if err != nil {
			return workItem{}, err
		}
		item.routeOptions = res.options
		item.skippedAbove = res.above
		// A run that routes by a request names the model it waits for.
		var model *contract.Key
		if req := ir.run.Task.Model; req != nil {
			model = &req.ID
		}
		switch {
		case res.chosen != nil:
		case res.unroutable:
			waits = append(waits, contract.Wait{Kind: contract.WaitKindModelUnroutable, Model: model, Holders: []contract.UUID{}})
		case len(res.busy) == 0 && len(res.off)+len(res.signedOut) > 0:
			if len(res.off) > 0 {
				waits = append(waits, contract.Wait{Kind: contract.WaitKindAccountOff, Accounts: res.off, Model: model, Holders: []contract.UUID{}})
			}
			if len(res.signedOut) > 0 {
				waits = append(waits, contract.Wait{Kind: contract.WaitKindAccountSignedOut, Accounts: res.signedOut, Model: model, Holders: []contract.UUID{}})
			}
		default:
			waits = append(waits, contract.Wait{
				Kind:    contract.WaitKindAccountBusy,
				Model:   model,
				Holders: nonNilClone(res.busy),
			})
		}
	case contract.StageKindDeliver, contract.StageKindIntegrate:
		// Admitted by the repo lease alone: at most one such run per repo, whichever of the two kinds it is.
		item.kind = workAdmitDeliver
	case contract.StageKindCheck:
		item.kind = workAdmitCheck
	case contract.StageKindHuman:
		return workItem{}, errors.New("queue: a human stage has no run")
	}
	if ir.retryAfter != nil && now.Before(*ir.retryAfter) {
		ts := formatUTC(*ir.retryAfter)
		waits = append(waits, contract.Wait{
			Kind:    contract.WaitKindRetryBackoff,
			Until:   &ts,
			Holders: []contract.UUID{},
		})
	}
	if ir.run.RepoID != "" {
		if holders := repoHolders[ir.run.RepoID]; len(holders) > 0 {
			waits = append(waits, contract.Wait{
				Kind:    contract.WaitKindRepoLease,
				Holders: nonNilClone(holders),
			})
		}
	}
	if roleUnusable && len(waits) == 0 {
		return workItem{}, errRoleUnusable
	}
	item.directWaits = waits
	return item, nil
}

func compareWorkItems(a, b workItem) int {
	var aSeq, bSeq contract.Seq
	if a.run != nil {
		aSeq = a.run.run.CreatedSeq
	}
	if b.run != nil {
		bSeq = b.run.run.CreatedSeq
	}
	return cmp.Or(
		cmp.Compare(a.effPriority, b.effPriority),
		cmp.Compare(a.task.EnqueueSeq, b.task.EnqueueSeq),
		cmp.Compare(aSeq, bSeq),
		cmp.Compare(a.entityID, b.entityID),
	)
}

func selectWorkAndWaits(
	items []workItem,
	cfg contract.Config,
	switches []parsedSwitch,
	now time.Time,
	nowTS contract.Timestamp,
	effectiveSlots int,
	agentHolders []contract.UUID,
	accountHolders map[contract.Key][]contract.UUID,
	repoHolders map[contract.Key][]contract.UUID,
	checks *checkPlacer,
) (WaitMap, *Decision) {
	waits := make(WaitMap)
	remAgentSlots := max(effectiveSlots-len(agentHolders), 0)
	remAcctSlots := make(map[contract.Key]int, len(cfg.Routing.Accounts))
	for _, a := range cfg.Routing.Accounts {
		remAcctSlots[a.ID] = max(a.MaxConcurrent-len(accountHolders[a.ID]), 0)
	}
	remRepoFree := make(map[contract.Key]bool)
	agentRank := 0
	repoRank := make(map[contract.Key]int)

	var winner *Decision
	for _, item := range items {
		if len(item.directWaits) > 0 {
			waits[item.entityID] = item.directWaits
			continue
		}
		switch item.kind {
		case workClaim:
			agentRank++
			if remAgentSlots > 0 {
				remAgentSlots--
				if winner == nil {
					winner = buildClaimDecision(item, switches, now, nowTS)
				}
			} else {
				waits[item.entityID] = []contract.Wait{priorityWait(agentRank)}
			}
		case workAdmitExecute:
			agentRank++
			route := pickVirtualRoute(item.routeOptions, item.task.Model, remAcctSlots)
			repoID := item.run.run.RepoID
			repoFree := true
			if repoID != "" {
				free, initialized := remRepoFree[repoID]
				if !initialized {
					free = len(repoHolders[repoID]) == 0
				}
				repoFree = free
			}
			if remAgentSlots > 0 && route != nil && repoFree {
				remAgentSlots--
				remAcctSlots[route.AccountID]--
				if repoID != "" {
					remRepoFree[repoID] = false
				}
				if winner == nil {
					winner = buildAdmitDecision(item, route, "", now, nowTS)
				}
			} else {
				waits[item.entityID] = []contract.Wait{priorityWait(agentRank)}
			}
		case workAdmitCheck:
			// A check holds no route, account or repo lease (work-types-and-roles: "The check
			// stage"); it is admitted once an executor has room for it, and waits here until then.
			placement := checks.place(item.run.run.Need)
			if placement == "" {
				waits[item.entityID] = []contract.Wait{checks.wait()}
				continue
			}
			if winner == nil {
				winner = buildAdmitDecision(item, nil, placement, now, nowTS)
			}
		case workAdmitDeliver:
			repoID := item.run.run.RepoID
			repoRank[repoID]++
			free, initialized := remRepoFree[repoID]
			if !initialized {
				free = len(repoHolders[repoID]) == 0
			}
			if free {
				remRepoFree[repoID] = false
				if winner == nil {
					winner = buildAdmitDecision(item, nil, "", now, nowTS)
				}
			} else {
				waits[item.entityID] = []contract.Wait{priorityWait(repoRank[repoID])}
			}
		}
	}
	return waits, winner
}

func priorityWait(pos int) contract.Wait {
	return contract.Wait{
		Kind:     contract.WaitKindPriority,
		Position: ptr(pos),
		Holders:  []contract.UUID{},
	}
}

func buildClaimDecision(item workItem, switches []parsedSwitch, now time.Time, nowTS contract.Timestamp) *Decision {
	waitedS, split := claimWaitSplit(switches, item.enqueuedAt, now)
	return &Decision{
		Event: contract.EventRecord{
			Schema: "faro.event.v1",
			Ts:     nowTS,
			Kind:   contract.EventKindTaskClaimed,
			TaskID: ptr(item.task.ID),
			Actor:  queueActor,
		},
		Payload: contract.EventPayloadTaskClaimed{
			Stage:   item.task.Stage,
			WaitedS: waitedS,
			Wait:    split,
		},
	}
}

func buildAdmitDecision(item workItem, route *contract.Route, placement contract.Key, now time.Time, nowTS contract.Timestamp) *Decision {
	waitedS, split := admitWaitSplit(item.run.createdAt, item.run.retryAfter, now)
	var repoLease *contract.EventPayloadStageRunAdmittedRepoLease
	if item.run.run.RepoID != "" {
		repoLease = &contract.EventPayloadStageRunAdmittedRepoLease{RepoID: item.run.run.RepoID}
	}
	var where *contract.Key
	if placement != "" {
		where = &placement
	}
	return &Decision{
		Event: contract.EventRecord{
			Schema:     "faro.event.v1",
			Ts:         nowTS,
			Kind:       contract.EventKindStageRunAdmitted,
			TaskID:     ptr(item.task.ID),
			StageRunID: ptr(item.run.id),
			Actor:      queueActor,
		},
		Payload: contract.EventPayloadStageRunAdmitted{
			Route:     route,
			RepoLease: repoLease,
			// The skip is recorded only when something was skipped: an absent member means none.
			SkippedAboveDataUse: item.skippedAbove,
			Placement:           where,
			WaitedS:             waitedS,
			Wait:                split,
		},
	}
}

// nameBatch puts on an integrate carrier's admission the batch it carries.
func nameBatch(d *Decision, batches map[contract.UUID]*contract.LandingBatch) {
	if d == nil || d.Event.StageRunID == nil {
		return
	}
	if p, ok := d.Payload.(contract.EventPayloadStageRunAdmitted); ok {
		p.Batch = batches[*d.Event.StageRunID]
		d.Payload = p
	}
}

func nextSwitchExpiry(switches []parsedSwitch, now time.Time, nowTS contract.Timestamp) *Decision {
	for _, ps := range switches {
		if ps.superseded != nil || ps.expiresAt == nil || now.Before(*ps.expiresAt) {
			continue
		}
		var defaultVal *int
		var subject *contract.Key
		switch ps.sw.Kind {
		case contract.SwitchKindPause:
			defaultVal = ptr(0)
		case contract.SwitchKindAgentSlots:
			defaultVal = nil
		case contract.SwitchKindAccountOff, contract.SwitchKindCLIOff:
			defaultVal, subject = ptr(0), ptr(contract.Key(ps.sw.Subject))
		}
		return &Decision{
			Event: contract.EventRecord{
				Schema: "faro.event.v1",
				Ts:     nowTS,
				Kind:   contract.EventKindSwitchSet,
				Actor:  queueActor,
			},
			Payload: contract.EventPayloadSwitchSet{
				Kind:          ps.sw.Kind,
				Subject:       subject,
				Value:         defaultVal,
				Reason:        "expired",
				Cause:         contract.EventPayloadSwitchSetCauseExpired,
				ExpiresSetSeq: ptr(ps.sw.SetSeq),
			},
		}
	}
	return nil
}

func nextGateDeadline(gates []parsedGate, now time.Time, nowTS contract.Timestamp) *Decision {
	for _, pg := range gates {
		if pg.deadline == nil || now.Before(*pg.deadline) {
			continue
		}
		return &Decision{
			Event: contract.EventRecord{
				Schema: "faro.event.v1",
				Ts:     nowTS,
				Kind:   contract.EventKindGateAnswered,
				TaskID: ptr(pg.gate.TaskID),
				Actor:  queueActor,
			},
			Payload: contract.EventPayloadGateAnswered{
				GateID: pg.gate.ID,
				Option: pg.gate.DefaultOption,
			},
		}
	}
	return nil
}

func isAutoApplicableGateDefault(kind contract.GateKind, defOpt contract.Key) bool {
	if defOpt != contract.Key(contract.AutoDefaultOptionCancel) {
		return false
	}
	spec, ok := contract.GateKindTable(kind)
	if !ok {
		return false
	}
	for _, fo := range spec.FixedOptions {
		if fo.ID == defOpt {
			return fo.Effect == contract.GateEffectCancel && !fo.NeedsExtendBudgetS
		}
	}
	return false
}

func validGateKind(k contract.GateKind) bool {
	switch k {
	case contract.GateKindDecision, contract.GateKindFailure, contract.GateKindAction:
		return true
	default:
		return false
	}
}

func validStageKind(k contract.StageKind) bool {
	switch k {
	case contract.StageKindExecute, contract.StageKindDeliver, contract.StageKindCheck, contract.StageKindIntegrate:
		return true
	case contract.StageKindHuman:
		return false // a human stage has no run
	default:
		return false
	}
}

func validActiveStageRunState(s contract.ActiveStageRunState) bool {
	switch s {
	case contract.ActiveStageRunStateWaiting, contract.ActiveStageRunStateStarting,
		contract.ActiveStageRunStateRunning, contract.ActiveStageRunStateStopping:
		return true
	default:
		return false
	}
}

func validPriorityClass(p contract.PriorityClass) bool {
	switch p {
	case contract.PriorityClassP1, contract.PriorityClassP2, contract.PriorityClassP3:
		return true
	default:
		return false
	}
}

func validTier(t contract.Tier) bool {
	switch t {
	case contract.TierS, contract.TierM, contract.TierL:
		return true
	default:
		return false
	}
}

// validCLI enforces common.v1 $defs/cli: open, the key rule applies. Whether
// c has a runner is config's job.
func validCLI(c contract.CLI) bool {
	return validKey(string(c))
}

// validEffort enforces common.v1 $defs/effort: open, the key rule applies.
// Whether e is one this build knows is config's job.
func validEffort(e contract.Effort) bool {
	return validKey(string(e))
}

// validKey enforces common.v1 $defs/key: 1..64 valid UTF-8 runes with no
// ASCII whitespace or control bytes (0x00..0x20, 0x7F), checked byte by byte
// (no regex, INV-2).
func validKey(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 64 {
		return false
	}
	for i := range len(s) {
		b := s[i]
		if b <= 0x20 || b == 0x7f {
			return false
		}
	}
	return true
}

func validRouteSource(s contract.RouteSource) bool {
	switch s {
	case contract.RouteSourceRoleDefault, contract.RouteSourceRoutingTable, contract.RouteSourceResume:
		return true
	default:
		return false
	}
}

func validateCandidate(c contract.Candidate) error {
	if !validCLI(c.CLI) {
		return errors.New("queue: unknown candidate cli " + string(c.CLI))
	}
	if !validEffort(c.Effort) {
		return errors.New("queue: unknown candidate effort " + string(c.Effort))
	}
	if c.Model == "" {
		return errors.New("queue: candidate missing model")
	}
	return nil
}

func validateRouteEnums(r contract.Route) error {
	if !validCLI(r.CLI) {
		return errors.New("queue: unknown route cli " + string(r.CLI))
	}
	if !validEffort(r.Effort) {
		return errors.New("queue: unknown route effort " + string(r.Effort))
	}
	if !validRouteSource(r.Source) {
		return errors.New("queue: unknown route source " + string(r.Source))
	}
	if r.AccountID == "" || r.Model == "" {
		return errors.New("queue: route missing account_id or model")
	}
	return nil
}

func nonNilClone(in []contract.UUID) []contract.UUID {
	if len(in) == 0 {
		return []contract.UUID{}
	}
	return slices.Clone(in)
}

func ptr[T any](v T) *T { return &v }
