// Package vault is the worker's Deliverer adapter over a vault repo
// (second-brain): a note landed by a plain commit and push, with no working
// tree, reconciled by probing before any retry pushes again (ADR 0032).
package vault

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/gitx"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/prepare"
)

// CheckStage refuses a deliver stage whose params or sources the vault adapter cannot carry: it
// takes no params of its own and renders research results alone.
func (a *Adapter) CheckStage(params contract.StageDeliverParams, sources []contract.OutputContract) error {
	if len(params) > 0 {
		return errors.New("vault: deliver stage params must be empty")
	}
	if len(sources) != 1 || sources[0] != researchSchema {
		return errors.New("vault: deliver stage sources must be exactly " + string(researchSchema))
	}
	return nil
}

// Settings are the adapter's trusted inputs, carried to the unit through its
// environment (ADR 0031): a non-empty CredentialHelper is git's only
// configured credential helper, for a fetch or a push alone.
type Settings struct {
	CredentialHelper string
	GitTimeout       time.Duration
	FetchTimeout     time.Duration
}

// Adapter is the vault Deliverer: every step runs in the target repo's clone,
// with no working tree (its own scratch index stands in for one).
type Adapter struct {
	settings Settings
	// beforePush is called with the 40-hex commit before every push attempt;
	// nil outside tests.
	beforePush func(commit string)
}

// New returns a vault Deliverer over settings.
func New(settings Settings) *Adapter {
	return &Adapter{settings: settings}
}

// intent is the adapter's own durable record of one logical delivery, kept at
// <delivery_dir>/intent.json: the first resolved place and what was last
// committed for it, read before anything is written so that a retry or a
// restart probes before it writes again.
type intent struct {
	Ref         string `json:"ref"`
	ExpectedOld string `json:"expected_old"`
	Commit      string `json:"commit"`
	Blob        string `json:"blob"`
}

// Deliver puts req's result at a path under the target repo's vault contract,
// idempotent per req.Spec.DeliveryDir.
func (a *Adapter) Deliver(ctx context.Context, req worker.DeliverRequest) (worker.DeliverOutcome, error) {
	spec := req.Spec
	clone := string(req.Repo.ClonePath)
	dir := string(spec.DeliveryDir)
	mainBranch := string(req.Repo.MainBranch)

	in, found, err := readIntent(dir)
	if err != nil {
		return worker.DeliverOutcome{}, err
	}

	scratchRef, err := randomRef()
	if err != nil {
		return worker.DeliverOutcome{}, err
	}
	defer a.deleteRef(context.WithoutCancel(ctx), clone, scratchRef)

	tip, class, ferr := a.fetch(ctx, clone, spec.Remote, mainBranch, scratchRef)
	if ferr != nil {
		if class == "" {
			return worker.DeliverOutcome{}, ferr
		}
		return failedOutcome(class), nil
	}

	declared, err := prepare.ReadRepoContract(ctx, a.settings.GitTimeout, req.Repo, contract.GitSHA(tip))
	if err != nil {
		if ctx.Err() != nil {
			return worker.DeliverOutcome{}, ctx.Err()
		}
		return failedOutcome(contract.FailureClassProtocolError), nil
	}
	if declared == nil || declared.Vault == nil {
		return failedOutcome(contract.FailureClassProtocolError), nil
	}

	research, err := decodeResearch(spec)
	if err != nil {
		return failedOutcome(contract.FailureClassProtocolError), nil
	}

	path := in.Ref
	if !found {
		path = notePath(string(declared.Vault.NotesDir), spec)
	}
	if !validRelPath(path) || utf8.RuneCountInString(path) > maxRefRunes {
		return failedOutcome(contract.FailureClassInvalidOutput), nil
	}

	note, problems := renderNote(research, spec, *declared.Vault)
	if len(problems) > 0 {
		return rejectedOutcome(RejectionFrontMatterInvalid, problems), nil
	}

	blob, err := a.hashObject(ctx, clone, req.Scratch, note)
	if err != nil {
		if ctx.Err() != nil {
			return worker.DeliverOutcome{}, ctx.Err()
		}
		return failedOutcome(contract.FailureClassProtocolError), nil
	}

	if found && in.Blob == blob {
		landed, occupiedOther, rerr := a.reconciled(ctx, clone, tip, path, blob, in.Commit)
		if rerr != nil {
			return worker.DeliverOutcome{}, rerr
		}
		switch {
		case landed:
			return deliveredOutcome(path, blob, in.Commit, true), nil
		case occupiedOther:
			return rejectedOutcome(RejectionPathExists, nil), nil
		}
		// Written to intent.json but never confirmed pushed: push it now.
		return a.resolve(ctx, req, clone, spec, mainBranch, scratchRef, dir, path, blob, in.Commit)
	}

	existing, err := a.blobAt(ctx, clone, tip, path)
	if err != nil {
		return worker.DeliverOutcome{}, err
	}
	if existing != "" && existing != blob {
		return rejectedOutcome(RejectionPathExists, nil), nil
	}

	commit, err := a.buildCommit(ctx, clone, req.Scratch, tip, path, blob)
	if err != nil {
		if ctx.Err() != nil {
			return worker.DeliverOutcome{}, ctx.Err()
		}
		return failedOutcome(contract.FailureClassProtocolError), nil
	}
	if err := writeIntent(dir, intent{Ref: path, ExpectedOld: tip, Commit: commit, Blob: blob}); err != nil {
		return worker.DeliverOutcome{}, err
	}
	return a.resolve(ctx, req, clone, spec, mainBranch, scratchRef, dir, path, blob, commit)
}

// resolve pushes commit, retrying on a clean non-fast-forward rejection and
// probing an ambiguous outcome, up to 3 retries (4 attempts in all).
func (a *Adapter) resolve(
	ctx context.Context,
	req worker.DeliverRequest,
	clone string,
	spec contract.DeliverSpec,
	mainBranch, scratchRef, dir, path, blob, commit string,
) (worker.DeliverOutcome, error) {
	for range 4 {
		if a.beforePush != nil {
			a.beforePush(commit)
		}
		out, pushed, err := a.push(ctx, clone, spec.Remote, mainBranch, commit)
		if err != nil {
			return worker.DeliverOutcome{}, err
		}
		if pushed {
			return deliveredOutcome(path, blob, commit, false), nil
		}
		switch {
		case strings.Contains(out, "[rejected]") && strings.Contains(out, "non-fast-forward"):
			newTip, class, ferr := a.fetch(ctx, clone, spec.Remote, mainBranch, scratchRef)
			if ferr != nil {
				if class == "" {
					return worker.DeliverOutcome{}, ferr
				}
				return failedOutcome(class), nil
			}
			newCommit, err := a.buildCommit(ctx, clone, req.Scratch, newTip, path, blob)
			if err != nil {
				if ctx.Err() != nil {
					return worker.DeliverOutcome{}, ctx.Err()
				}
				return failedOutcome(contract.FailureClassProtocolError), nil
			}
			if err := writeIntent(dir, intent{Ref: path, ExpectedOld: newTip, Commit: newCommit, Blob: blob}); err != nil {
				return worker.DeliverOutcome{}, err
			}
			commit = newCommit
		case strings.Contains(out, "[remote rejected]"):
			return rejectedOutcome(RejectionPushRefused, nil), nil
		default:
			newTip, _, ferr := a.fetch(ctx, clone, spec.Remote, mainBranch, scratchRef)
			if ferr != nil {
				if ctx.Err() != nil {
					return worker.DeliverOutcome{}, ctx.Err()
				}
				return failedOutcome(contract.FailureClassUnreconciled), nil
			}
			landed, occupiedOther, rerr := a.reconciled(ctx, clone, newTip, path, blob, commit)
			if rerr != nil {
				return worker.DeliverOutcome{}, rerr
			}
			switch {
			case landed:
				return deliveredOutcome(path, blob, commit, true), nil
			case occupiedOther:
				return rejectedOutcome(RejectionPathExists, nil), nil
			}
			newCommit, err := a.buildCommit(ctx, clone, req.Scratch, newTip, path, blob)
			if err != nil {
				if ctx.Err() != nil {
					return worker.DeliverOutcome{}, ctx.Err()
				}
				return failedOutcome(contract.FailureClassProtocolError), nil
			}
			if err := writeIntent(dir, intent{Ref: path, ExpectedOld: newTip, Commit: newCommit, Blob: blob}); err != nil {
				return worker.DeliverOutcome{}, err
			}
			commit = newCommit
		}
	}
	return rejectedOutcome(RejectionPushRaced, nil), nil
}

// reconciled checks a tip against a built delivery: landed when commit is an
// ancestor of tip or tip:path already holds blob; occupiedOther when path
// holds a different blob. An error here means ctx ended; everything else
// (an ordinary git failure) is reported as the "no" it stands for.
func (a *Adapter) reconciled(ctx context.Context, clone, tip, path, blob, commit string) (landed, occupiedOther bool, err error) {
	if commit != "" {
		ok, err := a.isAncestor(ctx, clone, commit, tip)
		if err != nil {
			return false, false, err
		}
		if ok {
			return true, false, nil
		}
	}
	existing, err := a.blobAt(ctx, clone, tip, path)
	if err != nil {
		return false, false, err
	}
	if existing == blob {
		return true, false, nil
	}
	return false, existing != "", nil
}

// researchSchema is the one agent result schema this adapter renders; any other is a protocol
// error (A-2: the vault adapter decodes its own input with private types, never core's).
const researchSchema = contract.OutputContract("faro/result.research.v2")

// researchResult is the private shape this adapter reads of a research result: only what
// renderNote needs.
type researchResult struct {
	DocumentMD string
	Sources    []researchSource
}

type researchSource struct {
	Kind, Ref, Note string
}

// decodeResearch strict-decodes spec's result body against the one schema this adapter renders;
// any other is a protocol error.
func decodeResearch(spec contract.DeliverSpec) (researchResult, error) {
	if spec.Result.Schema != researchSchema {
		return researchResult{}, errUnsupportedSchema
	}
	raw, err := json.Marshal(spec.Result.Body)
	if err != nil {
		return researchResult{}, err
	}
	body, err := decode.Object(raw)
	if err != nil {
		return researchResult{}, err
	}
	docMD, ok := body["document_md"].(string)
	if !ok {
		return researchResult{}, errUnsupportedSchema
	}
	rawSources, ok := body["sources"].([]any)
	if !ok {
		return researchResult{}, errUnsupportedSchema
	}
	sources := make([]researchSource, 0, len(rawSources))
	for _, item := range rawSources {
		m, ok := item.(map[string]any)
		if !ok {
			return researchResult{}, errUnsupportedSchema
		}
		kind, ok1 := m["kind"].(string)
		ref, ok2 := m["ref"].(string)
		note, ok3 := m["note"].(string)
		if !ok1 || !ok2 || !ok3 {
			return researchResult{}, errUnsupportedSchema
		}
		sources = append(sources, researchSource{Kind: kind, Ref: ref, Note: note})
	}
	return researchResult{DocumentMD: docMD, Sources: sources}, nil
}

var errUnsupportedSchema = errors.New("vault: unsupported deliver spec result schema")

// fetch fetches the remote's main branch into scratchRef and returns its tip.
// An unreachable remote is spawn_error, or git_fetch_timeout past the fetch
// time limit; class is empty and err non-nil only when ctx itself ended.
func (a *Adapter) fetch(ctx context.Context, clone, remote, mainBranch, scratchRef string) (string, contract.FailureClass, error) {
	limited := ctx
	if a.settings.FetchTimeout > 0 {
		var cancel context.CancelFunc
		limited, cancel = context.WithTimeout(ctx, a.settings.FetchTimeout)
		defer cancel()
	}
	_, err := gitx.Run(limited, gitx.Options{Helper: a.settings.CredentialHelper}, clone,
		"fetch", "--quiet", "--no-tags", "--no-recurse-submodules", "--no-write-fetch-head", "--refmap=",
		"--", remote, "+refs/heads/"+mainBranch+":"+scratchRef)
	if err != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		if errors.Is(limited.Err(), context.DeadlineExceeded) {
			return "", contract.FailureClassGitFetchTimeout, err
		}
		return "", contract.FailureClassSpawnError, err
	}
	out, err := gitx.Run(ctx, gitx.Options{Timeout: a.settings.GitTimeout}, clone, "rev-parse", "--verify", scratchRef)
	if err != nil {
		if ctx.Err() != nil {
			return "", "", ctx.Err()
		}
		return "", contract.FailureClassProtocolError, err
	}
	return strings.TrimSpace(string(out)), "", nil
}

// push pushes commit to remote's main branch with --porcelain. pushed is true
// only on a clean, successful update; otherwise out holds the porcelain
// report a caller classifies. err is non-nil only when ctx itself ended.
func (a *Adapter) push(ctx context.Context, clone, remote, mainBranch, commit string) (out string, pushed bool, err error) {
	limited := ctx
	if a.settings.FetchTimeout > 0 {
		var cancel context.CancelFunc
		limited, cancel = context.WithTimeout(ctx, a.settings.FetchTimeout)
		defer cancel()
	}
	raw, runErr := gitx.Run(limited, gitx.Options{Helper: a.settings.CredentialHelper}, clone,
		"push", "--porcelain", "--", remote, commit+":refs/heads/"+mainBranch)
	if ctx.Err() != nil {
		return "", false, ctx.Err()
	}
	return string(raw), runErr == nil, nil
}

// blobAt is the blob tip:path holds, empty when it holds nothing. A failure
// to resolve it, for any reason other than ctx ending, is treated as absence:
// the caller's reconciliation never trusts an ambiguous local read as proof
// of either outcome, only the push and its own later probe do that.
func (a *Adapter) blobAt(ctx context.Context, clone, tip, path string) (string, error) {
	out, err := gitx.Run(ctx, gitx.Options{Timeout: a.settings.GitTimeout}, clone, "rev-parse", "--verify", "-q", tip+":"+path)
	if err != nil {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		return "", nil
	}
	return strings.TrimSpace(string(out)), nil
}

func (a *Adapter) isAncestor(ctx context.Context, clone, commit, tip string) (bool, error) {
	_, err := gitx.Run(ctx, gitx.Options{Timeout: a.settings.GitTimeout}, clone, "merge-base", "--is-ancestor", commit, tip)
	if err == nil {
		return true, nil
	}
	if ctx.Err() != nil {
		return false, ctx.Err()
	}
	return false, nil
}

// hashObject writes note under scratch and hashes it into clone's object
// store, unattached to any ref until buildCommit's tree references it.
func (a *Adapter) hashObject(ctx context.Context, clone, scratch string, note []byte) (string, error) {
	path := filepath.Join(scratch, "note.md")
	if err := os.WriteFile(path, note, 0o600); err != nil {
		return "", err
	}
	out, err := gitx.Run(ctx, gitx.Options{Timeout: a.settings.GitTimeout}, clone, "hash-object", "-w", "--", path)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// buildCommit builds a commit over tip's tree with blob staged at path,
// through a scratch index of its own: no working tree is ever touched.
func (a *Adapter) buildCommit(ctx context.Context, clone, scratch, tip, path, blob string) (string, error) {
	opts := gitx.Options{Timeout: a.settings.GitTimeout, Env: []string{"GIT_INDEX_FILE=" + filepath.Join(scratch, "index")}}
	if _, err := gitx.Run(ctx, opts, clone, "read-tree", tip); err != nil {
		return "", err
	}
	if _, err := gitx.Run(ctx, opts, clone, "update-index", "--add", "--cacheinfo", "100644,"+blob+","+path); err != nil {
		return "", err
	}
	treeOut, err := gitx.Run(ctx, opts, clone, "write-tree")
	if err != nil {
		return "", err
	}
	tree := strings.TrimSpace(string(treeOut))
	commitOut, err := gitx.Run(ctx, opts, clone,
		"-c", "user.name=Faro", "-c", "user.email=faro@localhost",
		"commit-tree", "-p", tip, tree, "-m", "faro: deliver")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(commitOut)), nil
}

// deleteRef removes the scratch ref this Deliver call fetched into, best
// effort: a deliver payload can outlive a daemon restart, so nothing else
// sweeps this namespace.
func (a *Adapter) deleteRef(ctx context.Context, clone, ref string) {
	_, _ = gitx.Run(ctx, gitx.Options{Timeout: a.settings.GitTimeout}, clone, "update-ref", "--no-deref", "-d", ref)
}

func randomRef() (string, error) {
	suffix := make([]byte, 16)
	if _, err := rand.Read(suffix); err != nil {
		return "", err
	}
	return "refs/faro/deliver/" + hex.EncodeToString(suffix), nil
}

func readIntent(dir string) (intent, bool, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "intent.json"))
	if errors.Is(err, os.ErrNotExist) {
		return intent{}, false, nil
	}
	if err != nil {
		return intent{}, false, err
	}
	var in intent
	if err := json.Unmarshal(raw, &in); err != nil {
		return intent{}, false, err
	}
	return in, true, nil
}

// writeIntent durably replaces <dir>/intent.json: a retry or a restart reads
// the first resolved place and what was last committed for it from here,
// before it writes anything itself.
func writeIntent(dir string, in intent) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(in)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".tmp-intent-*")
	if err != nil {
		return err
	}
	if _, err := tmp.Write(raw); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Sync(); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	if err := os.Rename(tmp.Name(), filepath.Join(dir, "intent.json")); err != nil {
		_ = os.Remove(tmp.Name())
		return err
	}
	f, err := os.Open(dir)
	if err != nil {
		return err
	}
	syncErr := f.Sync()
	return errors.Join(syncErr, f.Close())
}

// The vault's declared rejections: the same four it reported under delivery.v1, so a
// failure gate still names the same cause.
const (
	RejectionFrontMatterInvalid contract.Key = "front_matter_invalid"
	RejectionPathExists         contract.Key = "path_exists"
	RejectionPushRaced          contract.Key = "push_raced"
	RejectionPushRefused        contract.Key = "push_refused"
)

// Rejections declares every reason a vault delivery may be rejected for.
func (a *Adapter) Rejections() []contract.Key {
	return []contract.Key{RejectionFrontMatterInvalid, RejectionPathExists, RejectionPushRaced, RejectionPushRefused}
}

func deliveredOutcome(path, blob, commit string, recovered bool) worker.DeliverOutcome {
	return worker.DeliverOutcome{Delivered: &worker.Delivered{
		Ref: path, Commit: contract.GitSHA(commit), Recovered: recovered,
		Detail: contract.DeliveryResultDetail{"blob": blob},
	}}
}

// rejectedOutcome reports why, with problems (front matter's own fields and problems) as detail
// when non-nil, and no detail otherwise.
func rejectedOutcome(why contract.Key, problems []map[string]any) worker.DeliverOutcome {
	var detail contract.DeliveryResultDetail
	if problems != nil {
		detail = contract.DeliveryResultDetail{"front_matter_errors": problems}
	}
	return worker.DeliverOutcome{Rejected: &worker.Rejected{Reason: why, Detail: detail}}
}

func failedOutcome(class contract.FailureClass) worker.DeliverOutcome {
	return worker.DeliverOutcome{Failure: class}
}
