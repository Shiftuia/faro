package task

import (
	"errors"
	"slices"
	"strconv"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/graph"
)

// integrateMessageMaxRunes is job.v1's bound on an integrate job's commit message.
const integrateMessageMaxRunes = 8192

// buildIntegrateJob builds the repos, workspace kind, integrate spec and dev block of an integrate stage run: the
// commit its input check passed on, diffed from the task's oldest base, and the squash message and task branch the
// landing needs. The run holds the task's repo lease, so a repo has at most one integrate run at a time.
func buildIntegrateJob(
	s State, stageDef contract.WorkTypeStage, env Env,
) ([]contract.JobReposElem, contract.WorkspaceKind, contract.JobSpec, *contract.DevSpec, error) {
	fail := func(msg string) ([]contract.JobReposElem, contract.WorkspaceKind, contract.JobSpec, *contract.DevSpec, error) {
		return nil, "", contract.JobSpec{}, nil, errors.New("task: integrate stage " + string(stageDef.ID) + " " + msg)
	}
	if stageDef.Integrate == nil {
		return fail("has no integrate sub-object")
	}
	taskRec := s.Task.Record
	repos, err := buildJobRepos(taskRec.Spec.Repos, env.Config.Repos)
	if err != nil {
		return nil, "", contract.JobSpec{}, nil, err
	}
	checkRun := latestSucceededAmong(s.Runs, stageDef.InputFrom)
	if checkRun == nil || *checkRun.RoutingKey != contract.StageOutcomePassed || len(repos) != 1 {
		return fail("has no passed check to land")
	}
	commit, _ := (*checkRun.Result)["commit"].(string)
	if commit == "" {
		return fail("input check recorded no commit")
	}
	repos[0].Checkout = &contract.JobReposElemCheckout{
		Commit: contract.GitSHA(commit), FromRun: checkRun.ID, DiffBase: oldestOutputBase(s.Runs),
	}
	imageRef, dev, err := buildCheckToolchain(stageDef.Integrate.Image, env)
	if err != nil {
		return nil, "", contract.JobSpec{}, nil, err
	}
	// The unit payload reads no config (ADR 0031): the remote it lands on travels in the job.
	remote, err := repoRemote(env.Config.Repos, repos[0].RepoID)
	if err != nil {
		return nil, "", contract.JobSpec{}, nil, err
	}
	checkDef, ok := env.Graph.Stage(checkRun.Stage)
	if !ok {
		return fail("input check not in graph")
	}
	spec := contract.JobSpec{Type: contract.JobSpecTypeIntegrate, Integrate: &contract.IntegrateSpec{
		Remote:     remote,
		Check:      contract.CheckSpec{Image: imageRef, Env: []contract.CheckSpecEnvElem{}},
		Message:    integrateMessage(s, checkDef.InputFrom),
		TaskBranch: deliveredBranch(s.Runs),
	}}
	return repos, contract.WorkspaceKindRwMain, spec, dev, nil
}

// integrateMessage is the squash commit's message: the task title, the summary of the newest succeeded run of the
// stages the check reads (the change as delivered) and the task's seq. A summary too long for the job is cut on a
// rune boundary: the message is a record, not an input to any decision.
func integrateMessage(s State, changeStages []contract.Key) string {
	trailer := "faro task #" + strconv.FormatInt(int64(s.Task.Record.Seq), 10)
	msg := s.Task.Record.Spec.Title + "\n\n"
	// A rerun run changed nothing and its summary describes the rerun, not the change.
	changeRuns := slices.DeleteFunc(slices.Clone(s.Runs), func(r Run) bool {
		return r.Record.RoutingKey != nil && *r.Record.RoutingKey == graph.Rerun
	})
	if src := latestSucceededAmong(changeRuns, changeStages); src != nil {
		if summary, _ := (*src.Result)["summary"].(string); summary != "" {
			room := integrateMessageMaxRunes - utf8.RuneCountInString(msg) - utf8.RuneCountInString(trailer) - 2
			msg += string([]rune(summary)[:min(room, utf8.RuneCountInString(summary))]) + "\n\n"
		}
	}
	return msg + trailer
}

// deliveredBranch is the ref of the newest delivered delivery.v2 result: the task's branch in the live_path.
func deliveredBranch(runs []Run) *string {
	if ref, _ := deliveredRef(runs); ref != "" {
		return &ref
	}
	return nil
}

// deliveredRef is the branch and commit of the newest delivered delivery.v2 result, both empty without one.
func deliveredRef(runs []Run) (ref, commit string) {
	for i := len(runs) - 1; i >= 0; i-- {
		rec := runs[i].Record
		if rec.State != contract.StageRunStateSucceeded || rec.ResultSchema == nil || rec.RoutingKey == nil || rec.Result == nil ||
			*rec.ResultSchema != contract.OutputContractFaroDeliveryV2 || *rec.RoutingKey != contract.StageOutcomeDelivered {
			continue
		}
		if ref = stringField(*rec.Result, "ref"); ref != "" {
			return ref, stringField(*rec.Result, "commit")
		}
	}
	return "", ""
}
