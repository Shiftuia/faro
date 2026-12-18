package step10_test

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Shiftuia/faro/acceptance/internal/shipped"
	"github.com/Shiftuia/faro/broker"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
)

func runPreparedResearch(t *testing.T, f runFixture, repo *contract.ConfigReposElem, instructions worker.Instructions,
	payload func(context.Context, *worker.Worker, contract.Job)) contract.TaskDetail {
	t.Helper()
	ctx := withTimeout(t)
	db := migratedResearchDB(t)
	cfg := example[contract.Config](t, "config.example")
	configureRunRoots(&cfg, f)
	local := broker.NewNone()
	rev := contract.GitSHA(strings.Repeat("a", 40))
	task := example[contract.TaskSpec](t, "task-spec.research")
	task.Repos = []contract.TaskRepo{}
	if repo != nil {
		cfg.Repos = []contract.ConfigReposElem{*repo}
		task.Repos = []contract.TaskRepo{{Kind: contract.RepoKindPrimary, RepoID: repo.ID}}
	}
	writer := engine.NewWithBroker(db, cfg, suiteRoles(), fixtureClock, nil, local)
	applyResearch(t, writer, shipped.WorkType(t, "research"))
	reply, err := writer.CreateTask(ctx, contract.Actor{Kind: "human", ID: "reviewer"}, task, contract.SHA256(strings.Repeat("b", 64)))
	must(t, err)
	must(t, writer.Schedule(ctx))
	if instructions == nil {
		instructions = func(context.Context, contract.Job) (string, error) {
			return "Fixture role", nil
		}
	}
	units := &quietUnit{}
	w := containerWorker(f.settings, worker.Dependencies{
		State: writer, Systemd: units, Launcher: local.(broker.Launcher), Process: forbiddenHostProcess{},
		Now: fixtureClock, Build: contract.FaroBuild{Version: "v0.0.0-test", Commit: rev}, Executable: "/fixture/faro", Instructions: instructions, Checkout: pinnedCheckout,
		Repos: shipped.Remotes(cfg),
	})
	units.start = func(ctx context.Context, spec worker.UnitSpec) {
		dir := spec.Launch.Argv[len(spec.Launch.Argv)-1]
		var job contract.Job
		must(t, json.Unmarshal(read(t, filepath.Join(dir, "job.json")), &job))
		payload(ctx, w, job)
	}
	stamp, err := store.CanonicalTS(fixtureClock().Format(time.RFC3339Nano))
	must(t, err)
	must(t, dispatch.Once(ctx, db, stamp, 20, writer.ClaimCommandAttempt, func(cmd contract.CommandRecord, attempt int64) error {
		if cmd.Kind != contract.CommandKindStartJob {
			return nil
		}
		if err := writer.ReconcileCapacity(ctx); err != nil {
			return err
		}
		return w.Handle(ctx, cmd, attempt)
	}))
	detail, found, err := engine.TaskDetail(ctx, db, cfg, contract.Timestamp(stamp), reply.TaskID)
	must(t, err)
	if !found {
		t.Fatal("prepared research task is missing")
	}
	return detail
}

func configureRunRoots(cfg *contract.Config, f runFixture) {
	root := filepath.Dir(string(f.job.Paths.TempRoot))
	cfg.Server.RunRoot = contract.AbsPath(filepath.Join(root, "runs"))
	cfg.Server.WorkspaceRoot = contract.AbsPath(filepath.Join(root, "workspaces"))
	cfg.Server.TempRoot = f.job.Paths.TempRoot
	cfg.Server.CacheRoot = contract.AbsPath(filepath.Join(root, "cache"))
	cfg.Routing.Accounts[0].TokenFile = f.job.Spec.Agent.TokenFile
	cfg.Broker, cfg.Hostres = contract.ConfigBrokerNone, nil
	// The launched image is the configured row the stage names, so the container checks see the fixture's.
	cfg.Images = contract.ConfigImages{"agent": {Ref: image}}
}

type quietUnit struct {
	worker.Systemd
	start func(context.Context, worker.UnitSpec)
}

func (u *quietUnit) StartTransientUnit(ctx context.Context, spec worker.UnitSpec) error {
	u.start(ctx, spec)
	return nil
}

func (*quietUnit) ListJobs(context.Context) ([]worker.UnitJob, error) { return nil, nil }

func (*quietUnit) GetUnit(context.Context, string) (worker.Unit, error) {
	return worker.Unit{State: worker.UnitInactive}, nil
}
