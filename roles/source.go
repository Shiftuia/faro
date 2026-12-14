package roles

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	osexec "os/exec"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Shiftuia/faro/contract"
)

// fetchEvery bounds how often Source asks the remote: a push is used by the next stage within this long.
const fetchEvery = time.Minute

// Source is the agent-skills port of the engine: faro's own clone of the repository, fetched at most once a
// minute, and the bridge of every valid role at the commit agent_skills.ref names. It never fetches inside a
// container, and a failing fetch keeps what it last read; the job records the commit, so a run stays reproducible.
type Source struct {
	current func() contract.Config
	now     func() time.Time

	mu        sync.Mutex
	loaded    bool
	ref       contract.Key
	fetchedAt time.Time
	failing   bool
	commit    contract.GitSHA
	bridges   map[string]contract.RoleBridge
}

// NewSource is a Source over the clone cfg names, read from current each time so a reload's ref is the next
// ask's.
func NewSource(current func() contract.Config, now func() time.Time) *Source {
	return &Source{current: current, now: now}
}

// Current is the commit agent_skills.ref names now and the bridge of every role whose role.yaml is valid
// there, as copies the caller may change. A fetch that fails is logged once and never an error; an error is
// only a ref the clone cannot resolve before anything was ever read.
func (s *Source) Current(ctx context.Context) (contract.GitSHA, map[string]contract.RoleBridge, error) {
	cfg := s.current()
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	if !s.loaded || s.ref != cfg.AgentSkills.Ref || now.Sub(s.fetchedAt) >= fetchEvery {
		if err := s.refresh(ctx, cfg, now); err != nil {
			return "", nil, err
		}
	}
	return s.commit, cloneBridges(s.bridges), nil
}

// refresh fetches the clone, resolves the ref and, when the commit moved, reads every role's bridge there. Once
// anything was read, a failure of any step keeps it: a hiccup of the remote or a ref the clone cannot resolve
// must not stop work that is already taken.
func (s *Source) refresh(ctx context.Context, cfg contract.Config, now time.Time) error {
	ref := string(cfg.AgentSkills.Ref)
	repo, err := checkInputs(cfg, ref)
	if err != nil {
		return err
	}
	s.fetchedAt, s.ref = now, cfg.AgentSkills.Ref
	// The fetch has its own bound: a stalled remote must leave the local reads below their whole budget, so they
	// fall back to the last fetched commit.
	if err := fetch(ctx, repo, fetchBound(cfg)); err != nil {
		if !s.failing {
			slog.WarnContext(ctx, "agent_skills_fetch_failed", "error", err.Error())
		}
		s.failing = true
	} else {
		s.failing = false
	}
	gitCtx, cancel := gitBound(ctx, cfg)
	defer cancel()
	commit, err := resolveRef(gitCtx, repo, ref)
	if err == nil && s.loaded && s.commit == contract.GitSHA(commit) {
		return nil
	}
	var bridges map[string]contract.RoleBridge
	if err == nil {
		bridges, err = readBridges(gitCtx, repo, commit)
	}
	switch {
	case err == nil:
		s.loaded, s.commit, s.bridges = true, contract.GitSHA(commit), bridges
	case !s.loaded:
		return err
	default:
		slog.WarnContext(ctx, "agent_skills_unreadable", "error", err.Error())
	}
	return nil
}

// resolveRef is the commit ref names after a fetch: a branch of the clone's origin as the fetch left it, else
// the ref as given (a commit, a tag, or a clone with no origin).
func resolveRef(ctx context.Context, repo, ref string) (string, error) {
	if commit, err := resolveCommit(ctx, repo, "refs/remotes/origin/"+ref); err == nil {
		return commit, nil
	}
	return resolveCommit(ctx, repo, ref)
}

// readBridges is the bridge of every role under roles/ whose role.yaml is valid at commit. A directory with no
// role.yaml (roles/shared) is no role, and a broken manifest leaves only its own role out.
func readBridges(ctx context.Context, repo, commit string) (map[string]contract.RoleBridge, error) {
	out, err := runGit(ctx, repo, "ls-tree", "-r", "--name-only", "-z", commit, "roles/")
	if err != nil {
		return nil, fmt.Errorf("roles: list roles at %s: %w", commit, err)
	}
	bridges := map[string]contract.RoleBridge{}
	for _, file := range strings.Split(string(out), "\x00") {
		id, found := strings.CutSuffix(strings.TrimPrefix(file, "roles/"), "/role.yaml")
		if !found || !validRoleSegment(id) {
			continue
		}
		m, err := readManifest(ctx, repo, commit, id)
		if err != nil {
			slog.WarnContext(ctx, "agent_skills_role_skipped", "role", id, "commit", commit, "error", err.Error())
			continue
		}
		bridges[id] = m.bridge()
	}
	return bridges, nil
}

// fetchBound is timeouts.git_fetch_s, else the local git bound when it is unset.
func fetchBound(cfg contract.Config) time.Duration {
	if cfg.Timeouts.GitFetchS > 0 {
		return time.Duration(cfg.Timeouts.GitFetchS) * time.Second
	}
	return time.Duration(cfg.Timeouts.GitS) * time.Second
}

// fetch is a plain git fetch of the clone's remotes under the process's own git configuration, which holds
// the credentials the clone was made with; it never prompts. A timeout ends git by SIGTERM so it frees its ref
// locks.
func fetch(ctx context.Context, repo string, bound time.Duration) error {
	ctx, cancel := context.WithTimeout(ctx, bound)
	defer cancel()
	cmd := osexec.CommandContext(ctx, "git", "-c", "core.hooksPath=/dev/null", "fetch", "--quiet")
	cmd.Dir = repo
	cmd.Env = append(cmd.Environ(), "GIT_TERMINAL_PROMPT=0")
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 5 * time.Second
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return errors.New("git fetch: " + err.Error() + ": " + strings.TrimSpace(stderr.String()))
	}
	return nil
}

func cloneBridges(in map[string]contract.RoleBridge) map[string]contract.RoleBridge {
	out := make(map[string]contract.RoleBridge, len(in))
	for _, id := range slices.Sorted(maps.Keys(in)) {
		out[id] = cloneBridge(in[id])
	}
	return out
}
