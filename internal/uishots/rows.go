package uishots

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/Shiftuia/faro/contract"
	corequota "github.com/Shiftuia/faro/core/quota"
	"github.com/Shiftuia/faro/store"
)

// Fixed identity ranges: events, tasks, runs and gates never share a number.
const (
	taskBase  = 0x100
	runBase   = 0x200
	gateBase  = 0x300
	ownerBase = 0x400
	eventBase = 0x1000
)

// rows writes the fixture through the store's own typed queries, in one transaction, with one running counter for
// event numbers and fixed identities for everything else.
type rows struct {
	ctx    context.Context
	q      *store.Queries
	ref    contract.WorkTypeRef
	events int
	runs   int
}

func (r *rows) event(minute int, kind contract.EventKind, task, run *contract.UUID, key string, payload any) (id contract.UUID, seq int64, err error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", 0, err
	}
	r.events++
	id = uid(eventBase + r.events)
	p := store.InsertEventParams{
		ID: string(id), Ts: stamp(minute), Kind: string(kind), ActorKind: "human", ActorID: "owner", PayloadJson: string(raw),
		TaskID: nullable(task), StageRunID: nullable(run),
	}
	if kind != contract.EventKindTaskSubmitted {
		p.ActorKind, p.ActorID = "system", "faro"
	}
	if key != "" {
		p.IdempotencyKey = sql.NullString{String: key, Valid: true}
	}
	seq, err = r.q.InsertEvent(r.ctx, p)
	return id, seq, err
}

func nullable(id *contract.UUID) sql.NullString {
	if id == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: string(*id), Valid: true}
}

func text(s string) sql.NullString { return sql.NullString{String: s, Valid: s != ""} }

// task submits one dev.repo task at the given minute and returns its identity and its submit event's seq.
func (r *rows) task(n, minute int, title, state, stage string) (contract.UUID, int64, error) {
	id := uid(taskBase + n)
	spec := contract.TaskSpec{
		Schema: "faro.task-spec.v1", IdempotencyKey: contract.IdempotencyKey(id), Title: title, WorkType: r.ref.Name,
		BriefMD:       "Fixture brief for the screenshots: nothing reads it.",
		Acceptance:    []contract.AcceptanceItem{{N: 1, Text: "The page lays out at every viewport."}},
		Repos:         []contract.TaskRepo{{RepoID: "faro", Kind: contract.RepoKindPrimary}},
		PriorityClass: contract.PriorityClassP2, Tier: contract.TierM,
	}
	raw, err := json.Marshal(spec)
	if err != nil {
		return "", 0, err
	}
	sum := sha256.Sum256(raw)
	digest := contract.SHA256(hex.EncodeToString(sum[:]))
	_, seq, err := r.event(minute, contract.EventKindTaskSubmitted, &id, nil, string(id), contract.EventPayloadTaskSubmitted{
		Spec: spec, SubmitSHA256: digest, WorkType: r.ref,
	})
	if err != nil {
		return "", 0, err
	}
	at := stamp(minute)
	return id, seq, r.q.InsertTask(r.ctx, store.InsertTaskParams{
		ID: string(id), Seq: seq, SourceKind: "human", SourceID: "owner", IdempotencyKey: string(id),
		SubmitSha256: string(digest), SpecJson: string(raw), Title: title, WorkTypeSha256: string(r.ref.SHA256),
		PriorityClass: "p2", Tier: "M", PrimaryRepo: text("faro"), State: state, CurrentStage: text(stage),
		EnqueuedAt: at, EnqueueSeq: seq, CreatedAt: at, UpdatedAt: at, NotifyOnEnd: 1,
	})
}

// run creates one stage run of a task and returns its identity; the caller fills in what makes it running or ended.
func (r *rows) run(minute int, task contract.UUID, stage string, attempt int) (contract.UUID, error) {
	r.runs++
	id := uid(runBase + r.runs)
	payload := contract.EventPayloadStageRunCreated{Stage: contract.Key(stage), Kind: "execute", Attempt: attempt}
	_, seq, err := r.event(minute, contract.EventKindStageRunCreated, &task, &id, "", payload)
	if err != nil {
		return "", err
	}
	return id, r.q.InsertStageRun(r.ctx, store.InsertStageRunParams{
		ID: string(id), TaskID: string(task), Stage: stage, Kind: "execute", Attempt: int64(attempt), State: "waiting",
		CreatedSeq: seq, Role: text("dev"), CreatedAt: stamp(minute),
	})
}

// startedRun is the update every run that has been routed to an account and started shares.
func startedRun(id contract.UUID, account string, minute int) store.UpdateStageRunParams {
	n := string(id)
	return store.UpdateStageRunParams{
		ID: n, State: "running", ResolvedCli: text("subscription"), ResolvedModel: text("sonnet"), ResolvedEffort: text("high"),
		AccountID: text(account), RouteSource: text("routing_table"), StartedAt: text(stamp(minute)),
		Unit: text("faro-run-" + n + ".service"), RunDir: text("/fixture/run/" + n), WorkspacePath: text("/fixture/work/" + n),
		TempDir: text("/fixture/tmp/" + n),
	}
}

// seedRows writes every row of the fixture and fills in fx.
func seedRows(ctx context.Context, conn *sql.DB, fx *Fixture, ref contract.WorkTypeRef) error {
	return inTx(ctx, conn, func(tx *sql.Tx) error {
		r := &rows{ctx: ctx, q: store.New(tx), ref: ref}
		if err := r.recent(fx); err != nil {
			return fmt.Errorf("recent: %w", err)
		}
		if err := r.probes(); err != nil {
			return fmt.Errorf("probes: %w", err)
		}
		if err := r.accounts(); err != nil {
			return fmt.Errorf("accounts: %w", err)
		}
		if err := r.running(fx); err != nil {
			return fmt.Errorf("running: %w", err)
		}
		if err := r.gated(fx); err != nil {
			return fmt.Errorf("gated: %w", err)
		}
		return r.queued(fx)
	})
}

func (r *rows) queued(fx *Fixture) error {
	id, _, err := r.task(3, 40, "Queued: add the owner screen's keyboard shortcuts", "queued", "")
	fx.Queued = id
	return err
}

// running is a task in its implement stage whose run reported usage, so Now shows model, account and cost. Its first
// attempt stopped at its account's limit and left a partial commit, which the run now running continues from.
func (r *rows) running(fx *Fixture) error {
	id, _, err := r.task(1, 20, "Running: lay out the owner screen so long task titles wrap instead of widening the tables", "running", "implement")
	if err != nil {
		return err
	}
	if err := r.limited(id); err != nil {
		return err
	}
	run, err := r.run(23, id, "implement", 2)
	if err != nil {
		return err
	}
	if _, err := r.q.UpdateStageRun(r.ctx, startedRun(run, "alpha", 24)); err != nil {
		return err
	}
	evt := uid(eventBase + r.events)
	fx.Running = id
	return r.q.InsertInvocation(r.ctx, store.InsertInvocationParams{
		StageRunID: string(run), N: 1, Kind: "initial", StartedAt: stamp(22), ModelReported: text("sonnet"), InputTokens: 12000,
		OutputTokens: 3400, CacheReadTokens: 80000, CacheWriteTokens: 9000, CostUsd: text("0.91"),
		StdoutSha256: string(digest("out")), StderrSha256: string(digest("err")), EventID: string(evt),
	})
}

// limited is the task's first implement attempt: failed(limit) on account epsilon with a partial commit on its own out ref.
func (r *rows) limited(task contract.UUID) error {
	run, err := r.run(21, task, "implement", 1)
	if err != nil {
		return err
	}
	partial, err := json.Marshal(contract.PartialOutput{
		RepoID: "faro", Base: "0a1b2c3d4e5f60718293a4b5c6d7e8f901234567", Commit: "5e1f0c2d3a4b5c6d7e8f90a1b2c3d4e5f6a7b8c9",
		Ref: "refs/faro/out/" + strings.ReplaceAll(string(run), "-", ""),
	})
	if err != nil {
		return err
	}
	ended := startedRun(run, "epsilon", 22)
	ended.State, ended.EndedAt = "failed", text(stamp(23))
	ended.FailureClass, ended.FailureSignature = text("limit"), text(string(digest("limit")))
	ended.PartialOutputJson = text(string(partial))
	_, err = r.q.UpdateStageRun(r.ctx, ended)
	return err
}

func digest(s string) contract.SHA256 {
	sum := sha256.Sum256([]byte(s))
	return contract.SHA256(hex.EncodeToString(sum[:]))
}

// gated is a blocked task whose last run failed and whose failure gate waits for the owner.
func (r *rows) gated(fx *Fixture) error {
	id, _, err := r.task(2, 30, "Gated: the check failed twice and waits for an owner decision on the next step", "blocked", "implement")
	if err != nil {
		return err
	}
	run, err := r.run(31, id, "implement", 1)
	if err != nil {
		return err
	}
	failed := startedRun(run, "epsilon", 32)
	failed.State, failed.EndedAt = "failed", text(stamp(35))
	failed.FailureClass, failed.FailureSignature = text("transient"), text(string(digest("signature")))
	if _, err := r.q.UpdateStageRun(r.ctx, failed); err != nil {
		return err
	}
	gate := uid(gateBase + 1)
	class, signature := contract.FailureClassTransient, digest("signature")
	context := contract.Context{Source: contract.ContextSourceRetryLadder, FailureClass: &class, FailureSignature: &signature, StageRunID: &run}
	options := []contract.Option{
		{ID: "cancel", Label: "Cancel", Effect: contract.GateEffectCancel},
		{ID: "retry", Label: "Retry", Effect: contract.GateEffectResume},
	}
	actors := []contract.ActorName{"owner"}
	question := "implement failed twice with transient."
	opened, _, err := r.event(36, contract.EventKindGateOpened, &id, &run, "", contract.EventPayloadGateOpened{
		GateID: gate, Kind: contract.GateKindFailure, Options: options, Context: context, AllowedActors: actors,
		DefaultOption: "cancel", Question: question,
	})
	if err != nil {
		return err
	}
	fx.Gated = id
	return r.insertGate(gate, id, run, options, actors, context, question, opened)
}

func (r *rows) insertGate(gate, task, run contract.UUID, options []contract.Option, actors []contract.ActorName,
	context contract.Context, question string, opened contract.UUID,
) error {
	o, err := json.Marshal(options)
	if err != nil {
		return err
	}
	a, err := json.Marshal(actors)
	if err != nil {
		return err
	}
	c, err := json.Marshal(context)
	if err != nil {
		return err
	}
	return r.q.InsertGate(r.ctx, store.InsertGateParams{
		ID: string(gate), TaskID: string(task), StageRunID: text(string(run)), Kind: "failure", State: "open", Question: question,
		OptionsJson: string(o), DefaultOption: "cancel", AllowedActorsJson: string(a), ContextJson: string(c),
		OpenedEventID: string(opened), OpenedAt: stamp(36), NotesJson: "[]",
	})
}

// windows is what the CLI's stream last said about two usage windows.
const windows = `[{"window":"five_hour","status":"allowed","resets_at":"2027-01-01T14:00:00Z"},` +
	`{"window":"seven_day","status":"allowed_warning","resets_at":"2027-01-05T09:00:00Z"}]`

// quota is the same two windows, and the Opus week, as each subscription account's current quota, with the share of each used.
var quota = []struct {
	name, status, resets string
	used                 float64
}{
	{"five_hour", "allowed", "2027-01-01T14:00:00.000000000Z", 37.5},
	{"seven_day", "allowed_warning", "2027-01-05T09:00:00.000000000Z", 81},
	{"seven_day_opus", "allowed", "2027-01-05T09:00:00.000000000Z", 12.5},
}

// probedAt is the minute of every probe: after the last succeeded run ends (minute 129).
const probedAt = 130

// probed is what a usage probe of beta learned in two pools of its own: one blocked until its weekly reset with its
// five-hour window not applying, one in use. It stresses the pool lines of the owner screen.
var probed = []struct {
	pool, name, status, resets string
	used                       sql.NullFloat64
}{
	{"gemini", "weekly", "rejected", "2027-01-06T17:07:23.000000000Z", sql.NullFloat64{Float64: 100, Valid: true}},
	{"gemini", "5h", "allowed", "", sql.NullFloat64{}},
	{"3p", "weekly", "allowed", "2027-01-05T13:24:18.000000000Z", sql.NullFloat64{Float64: 17.3, Valid: true}},
	{"3p", "5h", "allowed", "", sql.NullFloat64{Float64: 0, Valid: true}},
}

// probes stores the probed windows as beta's current quota, observed after the last turn that succeeded on any account, which would otherwise supersede a rejection.
func (r *rows) probes() error {
	for _, w := range probed {
		if err := r.q.UpsertQuotaWindow(r.ctx, store.UpsertQuotaWindowParams{
			AccountID: "beta", Pool: w.pool, WindowName: w.name, Status: text(w.status), UsedPct: w.used,
			ResetsAt: text(w.resets), ObservedAt: stamp(probedAt), Source: "probe",
		}); err != nil {
			return err
		}
	}
	return nil
}

// otherAccounts is what usage probes of the remaining accounts learned. faro serve reads the wall clock while the seed
// sits at epoch, so a block that holds ends in 2027 and epsilon's ended in the seeded past.
var otherAccounts = []struct {
	account, pool, name, status, resets string
	used                                float64
}{
	{"gamma", "default", "five_hour", "allowed", "2027-01-01T14:00:00.000000000Z", 22},
	{"gamma", "default", "seven_day", "allowed", "2027-01-05T09:00:00.000000000Z", 41},
	{"delta", "gemini", "weekly", "rejected", "2027-01-03T08:00:00.000000000Z", 100},
	{"delta", "3p", "weekly", "rejected", "2027-01-03T08:00:00.000000000Z", 100},
	{"epsilon", "default", "five_hour", "rejected", "2026-12-01T10:00:00.000000000Z", 100},
	{"zeta", "default", "five_hour", "allowed", "2027-01-01T14:00:00.000000000Z", 64},
	{"iota", "default", "seven_day", "allowed", "2027-01-05T09:00:00.000000000Z", 64},
	{"kappa", "default", "five_hour", "allowed", "2027-01-01T14:00:00.000000000Z", 35},
	{"kappa", "default", "seven_day", "allowed", "2027-01-05T09:00:00.000000000Z", 60},
}

// genericBlocks are the generic `limit` blocks stored with no share: kappa holds one still ahead beside its two
// windows, gamma one that passed before the screen clock.
var genericBlocks = []struct {
	account, status, resets string
}{
	{"kappa", "rejected", "2027-01-01T15:00:00.000000000Z"},
	{"gamma", "rejected", "2026-12-01T10:00:00.000000000Z"},
}

// accounts stores those probes, switches zeta off and signs eta out.
func (r *rows) accounts() error {
	for _, w := range otherAccounts {
		if err := r.q.UpsertQuotaWindow(r.ctx, store.UpsertQuotaWindowParams{
			AccountID: w.account, Pool: w.pool, WindowName: w.name, Status: text(w.status),
			UsedPct: sql.NullFloat64{Float64: w.used, Valid: true}, ResetsAt: text(w.resets), ObservedAt: stamp(probedAt), Source: "probe",
		}); err != nil {
			return err
		}
	}
	for _, w := range genericBlocks {
		if err := r.q.UpsertQuotaWindow(r.ctx, store.UpsertQuotaWindowParams{
			AccountID: w.account, Pool: "default", WindowName: corequota.GenericBlockWindow, Status: text(w.status),
			ResetsAt: text(w.resets), ObservedAt: stamp(probedAt), Source: "probe",
		}); err != nil {
			return err
		}
	}
	one := 1
	set := contract.EventPayloadSwitchSet{
		Cause: contract.EventPayloadSwitchSetCauseOperator, Kind: contract.SwitchKindAccountOff, Reason: "fixture",
		Subject: new(contract.Key("zeta")), SwitchID: uid(ownerBase), Value: &one,
	}
	evt, _, err := r.event(126, contract.EventKindSwitchSet, nil, nil, "", set)
	if err != nil {
		return err
	}
	if err := r.q.InsertSwitch(r.ctx, store.InsertSwitchParams{
		ID: string(set.SwitchID), Kind: string(set.Kind), Subject: "zeta", ValueInt: sql.NullInt64{Int64: 1, Valid: true},
		Cause: string(set.Cause), ActorKind: "human", ActorID: "owner", Reason: string(set.Reason), CreatedAt: stamp(126),
		SetEventID: string(evt),
	}); err != nil {
		return err
	}
	raised := contract.EventPayloadAlertRaised{
		AlertID: uid(ownerBase + 1), Kind: contract.AlertKindAccountSignedOut, Subject: "eta",
		Severity: contract.EventPayloadAlertRaisedSeverityAlert,
	}
	evt, _, err = r.event(127, contract.EventKindAlertRaised, nil, nil, "", raised)
	if err != nil {
		return err
	}
	return r.q.InsertAlert(r.ctx, store.InsertAlertParams{
		ID: string(raised.AlertID), Kind: string(raised.Kind), Subject: raised.Subject, Severity: string(raised.Severity),
		RaisedEventID: string(evt),
	})
}

// recent closes recentTasks tasks, each with a title and a delivery ref long enough to stress a table cell and one
// succeeded run on one of the two accounts, each of which reports its limit windows.
func (r *rows) recent(fx *Fixture) error {
	for i := range recentTasks {
		title := fmt.Sprintf("Recent %02d: keep the owner screen readable when a task title runs past one hundred characters "+
			"and its inbox reference is longer still", i)
		id, seq, err := r.task(10+i, 100+i, title, "running", "deliver")
		if err != nil {
			return err
		}
		account := []string{"alpha", "epsilon"}[i%2]
		run, err := r.run(100+i, id, "implement", 1)
		if err != nil {
			return err
		}
		ended := startedRun(run, account, 100+i)
		ended.State, ended.EndedAt, ended.RunningS = "succeeded", text(stamp(110+i)), 600
		ended.ResultSchema, ended.RoutingKey = text("faro/result.implement.v6"), text("done")
		ended.ResultJson = text(`{"status":"done","title":"fixture","summary":"fixture","changes_md":"fixture","checks":[],"question":null,"test_wrong":null,"found":[]}`)
		ended.LimitWindowsJson = text(windows)
		if _, err := r.q.UpdateStageRun(r.ctx, ended); err != nil {
			return err
		}
		// A priced turn, so the accounts' 24 h cost is not zero where the read clock sits in the fixture's day.
		if err := r.q.InsertInvocation(r.ctx, store.InsertInvocationParams{
			StageRunID: string(run), N: 1, Kind: "initial", StartedAt: stamp(100 + i), EndedAt: text(stamp(110 + i)),
			ModelReported: text("sonnet"), InputTokens: 9000, OutputTokens: 2000, CostUsd: text("0.75"),
			StdoutSha256: string(digest("out")), StderrSha256: string(digest("err")), EventID: string(uid(eventBase + r.events)),
		}); err != nil {
			return err
		}
		for _, w := range quota {
			if err := r.q.UpsertQuotaWindow(r.ctx, store.UpsertQuotaWindowParams{
				AccountID: account, Pool: "default", WindowName: w.name, Status: text(w.status),
				UsedPct: sql.NullFloat64{Float64: w.used, Valid: true}, ResetsAt: text(w.resets),
				ObservedAt: stamp(110 + i), Source: "turn", StageRunID: text(string(run)),
			}); err != nil {
				return err
			}
		}
		ref := fmt.Sprintf("inbox/%s@%040x", filepath.Join("projects", "faro", "reviews", "2026-12-01-long-directory-name-for-layout-checks", fmt.Sprintf("note-%02d.md", i)), i+1)
		outcome, err := json.Marshal(contract.Outcome{Code: "checked", DeliveryRef: &ref})
		if err != nil {
			return err
		}
		closed := stamp(120 + i)
		if _, err := r.q.UpdateTask(r.ctx, store.UpdateTaskParams{
			ID: string(id), State: "done", OutcomeCode: text("checked"), OutcomeJson: text(string(outcome)),
			EnqueuedAt: stamp(100 + i), EnqueueSeq: seq, UpdatedAt: closed, ClosedAt: text(closed),
			PriorityClass: "p2", WorkTypeSha256: string(r.ref.SHA256),
		}); err != nil {
			return err
		}
		fx.Recent = append(fx.Recent, id)
	}
	return nil
}
