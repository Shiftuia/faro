package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker/prepare"
)

// StageAdapter holds what differs between the stage kinds of a job. A new kind
// needs one.
type StageAdapter interface {
	// Prompt assembles what the stage's CLI reads, nil for a stage without one.
	// pins is the job's own Prepare, by repo id: a resumed or retried run gets
	// a new Prepare and new pins. patch is an ro-main review job's diff, else nil.
	Prompt(ctx context.Context, job contract.Job, instructions Instructions, pins prepare.Pins, patch *reviewDiff) ([]byte, error)
	// Kind is the kind of the job's first invocation.
	Kind(job contract.Job) (contract.InvocationKind, error)
}

// Instructions resolves the pinned role text of an agent job.
type Instructions func(ctx context.Context, job contract.Job) (role string, err error)

// adapterFor returns the adapter of a job whose spec matches its kind.
func adapterFor(job contract.Job) (StageAdapter, error) {
	switch job.Kind {
	case contract.StageKindExecute:
		if job.Spec.Agent == nil || job.Spec.Deliver != nil {
			return nil, errors.New("worker: an execute job needs an agent spec alone")
		}
		return agentStage{}, nil
	case contract.StageKindDeliver:
		if job.Spec.Deliver == nil || job.Spec.Agent != nil {
			return nil, errors.New("worker: a deliver job needs a deliver spec alone")
		}
		return deliverStage{}, nil
	case contract.StageKindCheck:
		if job.Spec.Check == nil || job.Spec.Agent != nil || job.Spec.Deliver != nil {
			return nil, errors.New("worker: a check job needs a check spec alone")
		}
		return checkStage{}, nil
	case contract.StageKindIntegrate:
		if job.Spec.Integrate == nil || job.Spec.Agent != nil || job.Spec.Deliver != nil || job.Spec.Check != nil {
			return nil, errors.New("worker: an integrate job needs an integrate spec alone")
		}
		return integrateStage{}, nil
	case contract.StageKindHuman:
		return nil, errors.New("worker: a human stage has no job")
	default:
		return nil, errors.New("worker: unknown stage kind " + string(job.Kind))
	}
}

// agentStage runs a CLI agent under a role.
type agentStage struct{}

// Prompt keeps one order: the stage preamble, the role's instructions, the
// stage's, the task with its acceptance criteria, the typed stage inputs and,
// for a job with repos, the commit each one is pinned to.
func (agentStage) Prompt(ctx context.Context, job contract.Job, instructions Instructions, pins prepare.Pins, patch *reviewDiff) ([]byte, error) {
	agent := job.Spec.Agent
	role, err := instructions(ctx, job)
	if err != nil {
		return nil, fmt.Errorf("worker: instructions of role %s: %w", agent.Role, err)
	}
	inputs, err := encode(agent.Inputs)
	if err != nil {
		return nil, err
	}
	permissions := make([]string, 0, len(agent.Permissions))
	for _, p := range agent.Permissions {
		permissions = append(permissions, string(p))
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# Stage %s\n\nWork type %s, version %d, attempt %d. Permissions: %s.\n",
		job.Stage, agent.WorkType.Name, agent.WorkType.Version, job.Attempt, strings.Join(permissions, ", "))
	fmt.Fprintf(&b, "Finish with exactly one result that satisfies the output contract %s.\n\n", agent.Result.ID)
	fmt.Fprintf(&b, "%s\n\n%s\n\n", role, agent.Guidance)
	fmt.Fprintf(&b, "# Task %d: %s\n\n%s\n\n", agent.Task.Seq, agent.Task.Title, agent.Task.BriefMD)
	if len(agent.Task.Inputs) > 0 {
		// Absolute, so the turn reads them whatever its working directory is.
		b.WriteString("## Input files\n\nThe task's files are read-only:\n\n")
		for _, in := range agent.Task.Inputs {
			fmt.Fprintf(&b, "- `%s` (%d bytes)\n", filepath.Join(string(job.Paths.Workspace), inputsDir, string(in.Name)), in.SizeBytes)
		}
		b.WriteString("\n")
	}
	if w := job.Paths.Workdir; w != nil {
		fmt.Fprintf(&b, "## Working folder\n\nYou work in `%s`, writable. What you leave there stays there, however this run ends.\n\n", w.Path)
	}
	b.WriteString("## Acceptance criteria\n\n")
	for _, item := range agent.Task.Acceptance {
		fmt.Fprintf(&b, "AC-%d: %s\n", item.N, item.Text)
	}
	review := isReviewJob(job)
	omittedInputs := 0
	if review {
		inputs, omittedInputs = clipBytes(inputs, stageInputsCap)
	}
	fmt.Fprintf(&b, "\n## Stage inputs\n\n```json\n%s\n```\n", inputs)
	if omittedInputs > 0 {
		fmt.Fprintf(&b, "\nThe stage inputs stop above; the last %d bytes are omitted for size.\n", omittedInputs)
	}
	// The JSON above escapes the detail's quotes and line breaks; the agent reads it here as written.
	if detail := agent.Inputs.PreviousFailureDetail; detail != nil {
		fmt.Fprintf(&b, "\n## Previous failure detail\n\nThe previous run of this stage ended naming:\n\n%s\n", *detail)
	}
	if len(job.Repos) > 0 {
		b.WriteString("\n## Repositories\n\n")
		for _, repo := range job.Repos {
			mount := "`.`"
			if len(job.Repos) > 1 {
				mount = "`" + string(repo.RepoID) + "/`"
			}
			pin := pins[repo.RepoID]
			fmt.Fprintf(&b, "- `%s` at `%s` (branch `%s`), mounted at %s; cite as `%s@%s:<path>:<line>`.\n",
				repo.RepoID, pin, repo.MainBranch, mount, repo.RepoID, pin)
		}
	}
	if job.Dev != nil {
		if err := devPrompt(&b, job, pins); err != nil {
			return nil, err
		}
	}
	if review {
		if err := reviewPrompt(&b, job, patch); err != nil {
			return nil, err
		}
	}
	return []byte(b.String()), nil
}

// stageInputsCap is the most bytes of a review prompt's stage inputs: a stage result body has no
// size of its own in the job contract, and left whole it could take the room of the patch.
const stageInputsCap = 200_000

// isReviewJob is whether job is an ro-main run of one repo with a checkout: the review prompt's shape.
func isReviewJob(job contract.Job) bool {
	return job.WorkspaceKind == contract.WorkspaceKindRoMain && len(job.Repos) == 1 && job.Repos[0].Checkout != nil
}

// clipBytes is b cut to at most limit bytes at a character boundary, and the bytes cut.
func clipBytes(b []byte, limit int) ([]byte, int) {
	if len(b) <= limit {
		return b, 0
	}
	cut := limit
	for cut > 0 && !utf8.RuneStart(b[cut]) {
		cut--
	}
	return b[:cut], len(b) - cut
}

// reviewPrompt renders an ro-main job's checkout: the commit, the run whose output it is, the
// diff_base the change is reviewed against, the severity rubric and, when Prepare read one, the
// patch between them, budgeted to what is left of reviewInputBudget after the prompt so far and the
// fence, and fenced so that a backtick run inside it cannot close the fence (agent-turns: "What the
// review prompt names"). A later round (a checkout with a delta_base) names its narrowed question
// and carries the delta first, the whole patch after it labelled context only. The fence of the
// whole patch is never shorter than the budgeted one's: every path of the budgeted patch is in the
// whole. A prompt whose other parts leave no room for the patch names it omitted, and one still
// over the budget is refused: the reviewer CLI would refuse it on every try.
func reviewPrompt(b *strings.Builder, job contract.Job, diff *reviewDiff) error {
	co := job.Repos[0].Checkout
	diffBase := "none"
	if co.DiffBase != nil {
		diffBase = string(*co.DiffBase)
	}
	fmt.Fprintf(b, "\n## Review\n\nYour checkout is read-only at commit `%s`, run %s's recorded output. Review its change against `%s`, the diff base.\n",
		co.Commit, co.FromRun, diffBase)
	b.WriteString("\nA finding is `blocking` only when merging the change as it is would be wrong with what ships: an input beyond realistic shipped sizes or configurations (say a note of 200,000 bytes, or a limit no configuration reaches) or a chain of unlikely events is `non_blocking`.\n")
	delta := co.DeltaBase != nil && diff != nil && diff.delta != nil
	if delta {
		fmt.Fprintf(b, "\nThis is a later round. Judge only whether the earlier round's blocking findings (stage input `previous_review`) are fixed, and whether the delta since commit `%s`, the one that round read, breaks an acceptance criterion or the shipped behaviour. A hypothetical edge case anywhere else, the delta's own code included, is `non_blocking` or goes in `found`. The stage inputs' test_weakening and the symptom-patch rule still apply to the delta: an unreasoned weakening, a weakened test the criteria need, or a symptom patch in it is blocking.\n", *co.DeltaBase)
		if err := writePatch(b, diff.delta, "\nThe delta, `git diff --no-renames <delta base> <commit>`, is what this round judges:\n", noticeReserve); err != nil {
			return err
		}
		if diff.text != "" {
			// What the delta leaves must still hold the heading and the omission notice of the whole patch.
			if err := writePatch(b, diff, "\nThe whole change from the diff base follows as context only; it is not what this round judges:\n", 0); err != nil {
				return err
			}
		}
	} else if diff != nil && diff.text != "" {
		if err := writePatch(b, diff, "", 0); err != nil {
			return err
		}
	}
	if b.Len() > reviewInputBudget {
		return fmt.Errorf("worker: review prompt is %d bytes, over the %d-byte budget: %w", b.Len(), reviewInputBudget, prepare.ErrDevSettings)
	}
	return nil
}

// writePatch writes intro, then d fenced, budgeted to what is left of reviewInputBudget less spare, or says it
// is omitted when that leaves no room. An empty d is named empty.
func writePatch(b *strings.Builder, d *reviewDiff, intro string, spare int) error {
	b.WriteString(intro)
	if d.text == "" {
		b.WriteString("\nIt is empty.\n")
		return nil
	}
	const frame = len("\n diff\n\n\n")
	room := reviewInputBudget - b.Len() - 2*len(patchFence(d.text)) - frame - spare
	if room <= noticeReserve {
		b.WriteString("\nThe patch is omitted for size: the rest of this prompt leaves no room for it; read the change from the checkout.\n")
		return nil
	}
	patch, err := d.within(room)
	if err != nil {
		return err
	}
	f := patchFence(patch)
	fmt.Fprintf(b, "\n%s diff\n%s\n%s\n", f, patch, f)
	return nil
}

// patchFence is a run of backticks one longer than the longest run patch itself holds, at least
// three, so a Markdown code fence around patch can never close early.
func patchFence(patch string) string {
	longest, run := 0, 0
	for _, r := range patch {
		if r == '`' {
			run++
			if run > longest {
				longest = run
			}
			continue
		}
		run = 0
	}
	n := longest + 1
	if n < 3 {
		n = 3
	}
	return strings.Repeat("`", n)
}

// devPrompt renders an rw-main job's checkout, its protected paths and its check, from the
// published job alone. The checkout's commit and source name the run its output continues
// (checkout.from_run), else the task's base branch, else the main branch; the check argv is one
// compact JSON array, never joined with spaces.
func devPrompt(b *strings.Builder, job contract.Job, pins prepare.Pins) error {
	repo := job.Repos[0]
	commit := pins[repo.RepoID]
	var source string
	k := continuationOf(repo)
	switch {
	case k != nil:
		source = "the partial commit run " + string(repo.Checkout.FromRun) + " left when it stopped before it finished"
	case repo.Checkout != nil:
		source = "the run " + string(repo.Checkout.FromRun) + "'s recorded output"
	case repo.BaseBranch != nil:
		source = "the base branch " + string(*repo.BaseBranch)
	default:
		source = "the main branch " + string(repo.MainBranch)
	}
	fmt.Fprintf(b, "\n## Checkout\n\nYour checkout is at commit `%s`, from %s. The whole checkout, its own `.git` included, is writable.\n", commit, source)
	if k != nil {
		fmt.Fprintf(b, "\n## Continuation\n\nRun %s of this stage on %s/%s %s Your checkout holds its partial commit `%s`, cut from `%s` (`git diff %s HEAD` shows it). Continue the stopped work; check what is done before redoing it.\n",
			repo.Checkout.FromRun, k.CLI, k.Model, whyStopped(k), commit, k.Base, k.Base)
	}
	b.WriteString("\n## Protected paths\n\nChanging any of these paths fails the run:\n\n")
	for _, p := range job.Dev.Protected {
		fmt.Fprintf(b, "- `%s`\n", p)
	}
	if len(job.Dev.ProtectedExact) > 0 {
		b.WriteString("\n## Protected outputs\n\nAn earlier run's output changed these paths; changing any of them also fails the run:\n\n")
		for _, p := range job.Dev.ProtectedExact {
			fmt.Fprintf(b, "- `%s`\n", p)
		}
	}
	if len(job.Dev.CheckArgv) > 0 {
		argv, err := json.Marshal(job.Dev.CheckArgv)
		if err != nil {
			return err
		}
		// Who runs it is said here: an agent that takes the check for its own duty spends its wall budget on it.
		fmt.Fprintf(b, "\n## Check\n\nThe repository's own check: `%s`.\n\nFaro runs this command itself in the check stage after this stage ends, in a clean container, and its result decides the task; this stage does not need to run it in full. Run the narrowest tests that cover your change, using the repository's own fast loop as its AGENTS.md describes.\n", argv)
	}
	return nil
}

// whyStopped is the continuation section's account of how the run it continues ended: stopped midway, or, when
// the owner ruled on its protected edits, with that verdict (task 70469). The checkout the prompt describes is the
// partial with the verdict executed (settleProtected).
func whyStopped(k *contract.JobReposElemCheckoutContinuation) string {
	if k.Protected == nil {
		return "stopped before it finished."
	}
	paths := make([]string, len(k.Protected.Paths))
	for i, p := range k.Protected.Paths {
		paths[i] = "`" + string(p) + "`"
	}
	list := strings.Join(paths, ", ")
	if k.Protected.Verdict == contract.JobReposElemCheckoutContinuationProtectedVerdictApprove {
		return "finished its work but edited protected paths (" + list + "). The owner accepted those edits as their own: they are part of your start, never your change."
	}
	return "finished its work but edited protected paths (" + list + "). The owner rejected those edits: your checkout has them reverted, the owner's reason is in gate_answer, and you finish without them."
}

func (agentStage) Kind(job contract.Job) (contract.InvocationKind, error) {
	switch mode := job.Spec.Agent.Session.Mode; mode {
	case contract.AgentSpecSessionModeNew:
		return contract.InvocationKindInitial, nil
	case contract.AgentSpecSessionModeResume:
		return contract.InvocationKindResume, nil
	default:
		return "", errors.New("worker: unknown session mode " + string(mode))
	}
}

// deliverStage delivers an earlier result; it reads no prompt.
type deliverStage struct{}

func (deliverStage) Prompt(context.Context, contract.Job, Instructions, prepare.Pins, *reviewDiff) ([]byte, error) {
	return nil, nil
}

func (deliverStage) Kind(contract.Job) (contract.InvocationKind, error) {
	return contract.InvocationKindInitial, nil
}

// checkStage runs the repo contract's own check once; it reads no prompt.
type checkStage struct{}

func (checkStage) Prompt(context.Context, contract.Job, Instructions, prepare.Pins, *reviewDiff) ([]byte, error) {
	return nil, nil
}

func (checkStage) Kind(contract.Job) (contract.InvocationKind, error) {
	return contract.InvocationKindInitial, nil
}

// integrateStage lands a checked change on the main branch; it reads no prompt.
type integrateStage struct{}

func (integrateStage) Prompt(context.Context, contract.Job, Instructions, prepare.Pins, *reviewDiff) ([]byte, error) {
	return nil, nil
}

func (integrateStage) Kind(contract.Job) (contract.InvocationKind, error) {
	return contract.InvocationKindInitial, nil
}
