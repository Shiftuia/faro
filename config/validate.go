package config

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/worktype"
)

// ErrGitReadTokenFile marks dev.git_read_token_file failing its checks at load: missing, not a
// regular file, empty, or readable by the group or others (store-and-startup: "Dev container
// facts checked at load"). Matched by errors.Is; no message built around it ever holds the
// file's content.
var ErrGitReadTokenFile = errors.New("config: dev.git_read_token_file is unusable")

func validAbsPath(p contract.AbsPath) bool {
	s := string(p)
	if len(s) == 0 || len(s) > 4096 || !utf8.ValidString(s) {
		return false
	}
	for i := range len(s) {
		if s[i] < 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return filepath.IsAbs(s) && filepath.Clean(s) == s
}

func validKey(s string) bool {
	if !utf8.ValidString(s) {
		return false
	}
	n := utf8.RuneCountInString(s)
	if n < 1 || n > 64 {
		return false
	}
	for i := range len(s) {
		if s[i] <= 0x20 || s[i] == 0x7f {
			return false
		}
	}
	return true
}

func validLowerHex64(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func validateSemantics(cfg contract.Config) error {
	if err := validatePaths(cfg); err != nil {
		return err
	}
	if err := validateIdentities(cfg); err != nil {
		return err
	}
	if err := validateGitCredentialHelper(cfg.Git); err != nil {
		return err
	}
	if err := validateGitFetchTimeout(cfg.Timeouts.GitFetchS); err != nil {
		return err
	}
	if err := validateSystemdTimeout(cfg.Timeouts.SystemdS); err != nil {
		return err
	}
	if err := validateNotify(cfg.Notify); err != nil {
		return err
	}
	if err := validateDevFacts(cfg); err != nil {
		return err
	}
	if err := validateNodes(cfg); err != nil {
		return err
	}
	if err := validateCheckExecutors(cfg); err != nil {
		return err
	}
	if err := validateWorkdirRoots(cfg); err != nil {
		return err
	}
	return validateWallBudgets(cfg.Limits.WallBudgetS)
}

// validateRepoCheckSize bounds a repo's own check size by the check capacity row, so a repo can only ask for less
// than the default and the row stays the one ceiling.
func validateRepoCheckSize(capacity contract.ConfigCapacity, r contract.ConfigReposElem) error {
	if r.CheckCPUTokens == nil && r.CheckMemMiB == nil {
		return nil
	}
	row, ok := capacity[node.CheckCapacity]
	if !ok {
		return fmt.Errorf("config: repo %q sets a check size and needs a [capacity.%s] row", r.ID, node.CheckCapacity)
	}
	if r.CheckCPUTokens != nil && *r.CheckCPUTokens > row.CPUTokens {
		return fmt.Errorf("config: repo %q check_cpu_tokens %d exceeds [capacity.%s] cpu_tokens %d", r.ID, *r.CheckCPUTokens, node.CheckCapacity, row.CPUTokens)
	}
	if r.CheckMemMiB != nil && *r.CheckMemMiB > row.MemMiB {
		return fmt.Errorf("config: repo %q check_mem_mib %d exceeds [capacity.%s] mem_mib %d", r.ID, *r.CheckMemMiB, node.CheckCapacity, row.MemMiB)
	}
	return nil
}

// validateNodes checks the `[[nodes]]` rows: ids are unique and never the host's own placement, each ssh alias
// follows the key rule (it reaches a command line, so it holds no whitespace), and a config with nodes names the
// host's share of a check placed on one.
func validateNodes(cfg contract.Config) error {
	seen := make(map[contract.Key]bool, len(cfg.Nodes))
	for _, n := range cfg.Nodes {
		switch {
		case n.ID == node.Host:
			return fmt.Errorf("config: nodes id %q is the host's own placement", n.ID)
		case seen[n.ID]:
			return fmt.Errorf("config: duplicate nodes id %q", n.ID)
		case !validKey(string(n.Ssh)):
			return fmt.Errorf("config: nodes %q has an invalid ssh alias %q", n.ID, n.Ssh)
		}
		seen[n.ID] = true
	}
	if _, ok := cfg.Capacity[node.RemoteCheckCapacity]; len(cfg.Nodes) > 0 && !ok {
		return fmt.Errorf("config: nodes need a [capacity.%s] row, the host's share of a check placed on one", node.RemoteCheckCapacity)
	}
	return nil
}

// validateCheckExecutors requires a stated preference order to name the host and every node exactly once, so that no
// executor drops out of placement unnoticed.
func validateCheckExecutors(cfg contract.Config) error {
	if cfg.CheckExecutors == nil {
		return nil
	}
	left := map[contract.Key]bool{node.Host: true}
	for _, n := range cfg.Nodes {
		left[n.ID] = true
	}
	for _, id := range cfg.CheckExecutors {
		if !left[id] {
			return fmt.Errorf("config: check_executors names %q, which is no executor or is named twice", id)
		}
		delete(left, id)
	}
	if len(left) > 0 {
		return fmt.Errorf("config: check_executors leaves out %q", slices.Sorted(maps.Keys(left)))
	}
	return nil
}

// validateDevFacts checks [dev]'s host facts and every [images.<key>] row's caches and
// private_env (store-and-startup: "Dev container facts checked at load"): a configured token
// file is a non-empty regular file with no group or other permission bit; git_read_url is plain
// https with no user, query or fragment; a private prefix holds no comma or whitespace; each caches
// env and private_env are environment variable names.
func validateDevFacts(cfg contract.Config) error {
	if !validAbsPath(cfg.Server.CacheRoot) {
		return fmt.Errorf("config: invalid absolute path for server.cache_root: %q", cfg.Server.CacheRoot)
	}
	if cfg.Dev.GitReadTokenFile != nil {
		path := *cfg.Dev.GitReadTokenFile
		if !validAbsPath(path) {
			return fmt.Errorf("config: invalid absolute path for dev.git_read_token_file: %q", path)
		}
		if err := checkGitReadTokenFile(path); err != nil {
			return err
		}
	}
	if !validGitReadURL(cfg.Dev.GitReadURL) {
		return fmt.Errorf("config: dev.git_read_url must be plain https with no user, query or fragment")
	}
	for _, p := range cfg.Dev.PrivateModulePrefixes {
		if hasCommaOrWhitespace(p) {
			return fmt.Errorf("config: dev.private_module_prefixes entry %q holds a comma or whitespace", p)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(cfg.Images)) {
		row := cfg.Images[key]
		if err := validCaches(key, row); err != nil {
			return err
		}
		if row.PrivateEnv != nil && !validEnvVarName(*row.PrivateEnv) {
			return fmt.Errorf("config: images.%s.private_env %q is not a valid environment variable name", key, *row.PrivateEnv)
		}
		if err := validThreadEnv(key, row); err != nil {
			return err
		}
		if err := validateMounts(key, row, cfg.Server.StateDir); err != nil {
			return err
		}
	}
	return nil
}

// genericThreadVars are the variables every dev launch sets from the lease (worker/prepare owns
// the values), so a row's thread_env may not set them again.
var genericThreadVars = []string{"HOSTRES_CPU", "OMP_NUM_THREADS", "OPENBLAS_NUM_THREADS", "MKL_NUM_THREADS", "NUMEXPR_MAX_THREADS"}

// validThreadEnv requires a row's thread_env names to be valid, each once, none a generic thread
// variable or the row's own caches env or private_env, and no value to hold NUL.
func validThreadEnv(key string, row contract.ImageRow) error {
	seen := map[string]bool{}
	for _, e := range row.ThreadEnv {
		switch {
		case !validEnvVarName(e.Name):
			return fmt.Errorf("config: images.%s.thread_env name %q is not a valid environment variable name", key, e.Name)
		case seen[e.Name]:
			return fmt.Errorf("config: images.%s.thread_env names %s twice", key, e.Name)
		case slices.Contains(genericThreadVars, e.Name):
			return fmt.Errorf("config: images.%s.thread_env %s is set by every dev container already", key, e.Name)
		case row.PrivateEnv != nil && e.Name == *row.PrivateEnv,
			slices.ContainsFunc(row.Caches, func(c contract.ToolchainCache) bool { return c.Env == e.Name }):
			return fmt.Errorf("config: images.%s.thread_env %s is the row's caches env or private_env", key, e.Name)
		case strings.ContainsRune(e.Value, 0):
			return fmt.Errorf("config: images.%s.thread_env %s value holds NUL", key, e.Name)
		}
		seen[e.Name] = true
	}
	return nil
}

// validCaches requires a row's caches to name valid variables, each env and each dir once, no env
// one the lease or the row sets otherwise, each dir one path component free of podman's --volume
// separators, and a row with caches to be keyed by one path component. A mount's env is checked
// from the mount side (validMountEnv).
func validCaches(key string, row contract.ImageRow) error {
	if len(row.Caches) > 0 && !validCacheKey(key) {
		return fmt.Errorf("config: images.%s.caches names caches but the key is not one path component", key)
	}
	envs, dirs := map[string]bool{}, map[string]bool{}
	for _, c := range row.Caches {
		switch {
		case !validEnvVarName(c.Env):
			return fmt.Errorf("config: images.%s.caches env %q is not a valid environment variable name", key, c.Env)
		case envs[c.Env]:
			return fmt.Errorf("config: images.%s.caches names env %s twice", key, c.Env)
		case slices.Contains(genericThreadVars, c.Env):
			return fmt.Errorf("config: images.%s.caches env %s is set by every dev container already", key, c.Env)
		case row.PrivateEnv != nil && c.Env == *row.PrivateEnv:
			return fmt.Errorf("config: images.%s.caches env %s is the row's private_env", key, c.Env)
		case slices.ContainsFunc(row.ThreadEnv, func(e contract.ThreadEnvVar) bool { return e.Name == c.Env }):
			return fmt.Errorf("config: images.%s.caches env %s is set by the row's thread_env", key, c.Env)
		case !validCacheKey(c.Dir) || strings.ContainsAny(c.Dir, ":,"):
			return fmt.Errorf("config: images.%s.caches dir %q is not one path component free of ':' and ','", key, c.Dir)
		case dirs[c.Dir]:
			return fmt.Errorf("config: images.%s.caches names dir %s twice", key, c.Dir)
		}
		envs[c.Env], dirs[c.Dir] = true, true
	}
	return nil
}

// validCacheKey requires a cache's row key and dir to hold one path component: no
// path separator and neither "." nor "..", so its cache lies as <cache_root>/<key>, never beside,
// above or inside another row's (ADR: "One directory per cache key").
func validCacheKey(key string) bool {
	return key != "." && key != ".." && !strings.ContainsRune(key, '/')
}

// checkGitReadTokenFile requires path to be a regular file, not empty, with no group or other
// permission bit; it reads the file once to confirm it opens and keeps nothing of its content.
func checkGitReadTokenFile(path contract.AbsPath) error {
	info, err := os.Lstat(string(path))
	if err != nil {
		return fmt.Errorf("config: dev.git_read_token_file %q: %w", path, ErrGitReadTokenFile)
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("config: dev.git_read_token_file %q is not a regular file: %w", path, ErrGitReadTokenFile)
	}
	if info.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("config: dev.git_read_token_file %q is readable beyond its owner: %w", path, ErrGitReadTokenFile)
	}
	if info.Size() == 0 {
		return fmt.Errorf("config: dev.git_read_token_file %q is empty: %w", path, ErrGitReadTokenFile)
	}
	if _, err := os.ReadFile(string(path)); err != nil {
		return fmt.Errorf("config: dev.git_read_token_file %q: %w", path, ErrGitReadTokenFile)
	}
	return nil
}

// validGitReadURL enforces config.v1's dev.git_read_url: plain https with a host, no user, query
// or fragment (net/url, no regex).
func validGitReadURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil && u.RawQuery == "" && u.Fragment == ""
}

// hasCommaOrWhitespace reports a comma or ASCII whitespace byte in s, which a comma-joined
// GOPRIVATE-style value could not carry (a byte loop, INV-2).
func hasCommaOrWhitespace(s string) bool {
	for i := range len(s) {
		switch s[i] {
		case ',', ' ', '\t', '\n', '\r', '\v', '\f':
			return true
		}
	}
	return false
}

// validEnvVarName enforces config.v1's caches env and private_env: ASCII letters, digits and
// underscore, not starting with a digit (a byte loop, INV-2, as worker/prepare's own env name
// rule does for a repo contract's [dev.check] env).
func validEnvVarName(s string) bool {
	if s == "" {
		return false
	}
	for i := range len(s) {
		c := s[i]
		switch {
		case c >= 'A' && c <= 'Z', c >= 'a' && c <= 'z', c == '_':
		case c >= '0' && c <= '9' && i > 0:
		default:
			return false
		}
	}
	return true
}

// secondsOverflowsDuration reports a count of seconds that converting to a
// time.Duration in nanoseconds would wrap: silently negative, or small and
// positive, either way no longer the deadline it named.
func secondsOverflowsDuration(seconds int) bool {
	const maximum = math.MaxInt64 / int64(time.Second)
	return int64(seconds) > maximum
}

// validateGitCredentialHelper requires git.credential_helper, when configured,
// to start with an absolute executable path (ADR 0031): a relative one would
// resolve against whatever directory git happens to run in.
func validateGitCredentialHelper(g *contract.ConfigGit) error {
	if g == nil {
		return nil
	}
	command, _, _ := strings.Cut(g.CredentialHelper, " ")
	if !filepath.IsAbs(command) {
		return fmt.Errorf("config: git.credential_helper %q must start with an absolute path", g.CredentialHelper)
	}
	return nil
}

// validateGitFetchTimeout refuses seconds a time.Duration cannot hold: wrapped
// negative, they would leave a fetch without a time limit.
func validateGitFetchTimeout(seconds int) error {
	if secondsOverflowsDuration(seconds) {
		return fmt.Errorf("config: timeouts.git_fetch_s = %d exceeds the maximum %d", seconds, math.MaxInt64/int64(time.Second))
	}
	return nil
}

// validateSystemdTimeout refuses seconds a time.Duration cannot hold: wrapped
// negative or small and positive, they would leave the systemd D-Bus port's
// own calls with no real deadline, or the wrong one.
func validateSystemdTimeout(seconds int) error {
	if secondsOverflowsDuration(seconds) {
		return fmt.Errorf("config: timeouts.systemd_s = %d exceeds the maximum %d", seconds, math.MaxInt64/int64(time.Second))
	}
	return nil
}

// MaxWallBudgetS bounds a tier wall budget. A budget is also the longest time a
// run asks its broker to hold capacity, so each broker adapter must take at
// least this much.
const MaxWallBudgetS = 604800

func validateWallBudgets(b contract.ConfigLimitsWallBudgetS) error {
	for _, tier := range []struct {
		name string
		v    int
	}{{"S", b.S}, {"M", b.M}, {"L", b.L}} {
		if tier.v > MaxWallBudgetS {
			return fmt.Errorf("config: limits.wall_budget_s.%s = %d exceeds the maximum %d", tier.name, tier.v, MaxWallBudgetS)
		}
	}
	return nil
}

// validateNotify requires notify.target and its adapter to be both set or
// both null: a target without an adapter would queue messages nothing sends,
// and an adapter without a target would never be given one. It also checks
// the optional agent sink: an absolute http(s) URL, an absolute secret_file,
// and a target distinct from the chat sink's.
func validateNotify(n contract.ConfigNotify) error {
	if (n.Target != nil) != (n.Discord != nil) {
		return fmt.Errorf("config: notify.target and an adapter must both be set or both be null")
	}
	if n.Discord != nil {
		if err := validateDigestSlot(*n.Discord); err != nil {
			return err
		}
	}
	if n.Agent == nil {
		return nil
	}
	if u, err := url.Parse(n.Agent.URL); err != nil || !u.IsAbs() || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		return fmt.Errorf("config: notify.agent.url %q is not an absolute http(s) address with a host", n.Agent.URL)
	}
	if !validAbsPath(n.Agent.SecretFile) {
		return fmt.Errorf("config: invalid absolute path for notify.agent.secret_file: %q", n.Agent.SecretFile)
	}
	if n.Target != nil && n.Agent.Target == *n.Target {
		return fmt.Errorf("config: notify.agent.target %q must differ from notify.target", n.Agent.Target)
	}
	return nil
}

// validateDigestSlot refuses a digest_at that is no 24-hour HH:MM and a timezone the host cannot load: the
// schema only bounds their length, and a slot the writer cannot read would silently never fire.
func validateDigestSlot(d contract.ConfigNotifyDiscord) error {
	// An empty slot or zone is unset, which a decoded file never is (the schema defaults them).
	if _, _, ok := contract.ParseDigestAt(d.DigestAt); !ok && d.DigestAt != "" {
		return fmt.Errorf("config: notify.discord.digest_at %q is not an HH:MM time of day", d.DigestAt)
	}
	if _, err := time.LoadLocation(d.Timezone); d.Timezone != "" && (err != nil || d.Timezone == "Local") {
		return fmt.Errorf("config: notify.discord.timezone %q is not an IANA time zone", d.Timezone)
	}
	return nil
}

func validatePaths(cfg contract.Config) error {
	type absPath struct {
		field string
		path  contract.AbsPath
	}
	named := []absPath{
		{"server.data_dir", cfg.Server.DataDir},
		{"server.state_dir", cfg.Server.StateDir},
		{"server.run_root", cfg.Server.RunRoot},
		{"server.workspace_root", cfg.Server.WorkspaceRoot},
		{"server.temp_root", cfg.Server.TempRoot},
		{"server.transcripts_dir", cfg.Server.TranscriptsDir},
		{"server.unix_socket", cfg.Server.UnixSocket},
		{"server.lock_file", cfg.Server.LockFile},
		{"work_types_dir", cfg.WorkTypesDir},
		{"agent_skills.path", cfg.AgentSkills.Path},
		{"maintenance.backup_dir", cfg.Maintenance.BackupDir},
	}
	if h := cfg.Hostres; h != nil {
		named = append(named,
			absPath{"hostres.tenant_token_file", h.TenantTokenFile},
			absPath{"hostres.sessions_file", h.SessionsFile})
		if h.Executable != nil {
			named = append(named, absPath{"hostres.executable", *h.Executable})
		}
		if unixPath, ok := strings.CutPrefix(string(h.Endpoint), "unix://"); ok && !validAbsPath(contract.AbsPath(unixPath)) {
			return fmt.Errorf("config: invalid hostres unix endpoint path: %q", h.Endpoint)
		}
	}
	for _, item := range named {
		if !validAbsPath(item.path) {
			return fmt.Errorf("config: invalid absolute path for %s: %q", item.field, item.path)
		}
	}
	if cfg.Notify.Discord != nil && !validAbsPath(cfg.Notify.Discord.WebhookURLFile) {
		return fmt.Errorf("config: invalid absolute path for notify.discord.webhook_url_file: %q", cfg.Notify.Discord.WebhookURLFile)
	}
	for i, r := range cfg.Repos {
		if !validAbsPath(r.Path) {
			return fmt.Errorf("config: invalid absolute path for repos[%d].path: %q", i, r.Path)
		}
		if r.LivePath != nil && !validAbsPath(*r.LivePath) {
			return fmt.Errorf("config: invalid absolute path for repos[%d].live_path: %q", i, *r.LivePath)
		}
	}
	for i, a := range cfg.Routing.Accounts {
		if !validAbsPath(a.TokenFile) {
			return fmt.Errorf("config: invalid absolute path for routing.accounts[%d].token_file: %q", i, a.TokenFile)
		}
	}
	return nil
}

func validateIdentities(cfg contract.Config) error {
	if !validKey(string(cfg.AgentSkills.Ref)) {
		return fmt.Errorf("config: invalid agent_skills.ref %q", cfg.AgentSkills.Ref)
	}
	for _, id := range cfg.Roles.RwAllowed {
		if !validKey(string(id)) {
			return fmt.Errorf("config: invalid roles.rw_allowed entry %q", id)
		}
	}
	seenRepos := make(map[contract.Key]bool, len(cfg.Repos))
	for _, r := range cfg.Repos {
		if !validKey(string(r.ID)) {
			return fmt.Errorf("config: invalid repo id %q", r.ID)
		}
		// A glob would turn the fetch refspec into a wildcard.
		if !validKey(string(r.MainBranch)) || strings.ContainsAny(string(r.MainBranch), "*?[") {
			return fmt.Errorf("config: invalid main_branch %q for repo %q", r.MainBranch, r.ID)
		}
		if seenRepos[r.ID] {
			return fmt.Errorf("config: duplicate repo id %q", r.ID)
		}
		seenRepos[r.ID] = true
		if err := validateRepoCheckSize(cfg.Capacity, r); err != nil {
			return err
		}
	}
	seenAccounts := make(map[contract.Key]bool, len(cfg.Routing.Accounts))
	for _, a := range cfg.Routing.Accounts {
		if !validKey(string(a.ID)) {
			return fmt.Errorf("config: invalid account id %q", a.ID)
		}
		if seenAccounts[a.ID] {
			return fmt.Errorf("config: duplicate account id %q", a.ID)
		}
		seenAccounts[a.ID] = true
	}
	seenClients := make(map[contract.Key]bool, len(cfg.Clients))
	// The bearer token identifies the actor, so each digest belongs to one client.
	digestOwner := make(map[contract.SHA256]contract.Key, len(cfg.Clients))
	for _, c := range cfg.Clients {
		if !validKey(string(c.Name)) {
			return fmt.Errorf("config: invalid client name %q", c.Name)
		}
		if seenClients[c.Name] {
			return fmt.Errorf("config: duplicate client name %q", c.Name)
		}
		seenClients[c.Name] = true
		if !validLowerHex64(string(c.TokenSHA256)) {
			return fmt.Errorf("config: invalid token_sha256 for client %q", c.Name)
		}
		if other, dup := digestOwner[c.TokenSHA256]; dup {
			return fmt.Errorf("config: clients %q and %q share one token_sha256", other, c.Name)
		}
		digestOwner[c.TokenSHA256] = c.Name
	}
	return nil
}

func validateRolesAndRouting(cfg contract.Config, decls []worktype.Declaration) error {
	// A preview's name and stages are known to config like any declaration's, so a role bridge
	// or routing row may name them before it turns active; only the coverage requirement below
	// (every tier routed, since a preview never runs) skips a preview's stages.
	wtStages := make(map[string]map[string]bool, len(decls))
	allStages := make(map[string]bool)
	previewWT := make(map[string]bool, len(decls))
	for _, d := range decls {
		stages := make(map[string]bool, len(d.Decl.Stages))
		for _, s := range d.Decl.Stages {
			stages[string(s.ID)] = true
			allStages[string(s.ID)] = true
		}
		wtStages[string(d.Ref.Name)] = stages
		if d.Decl.Status == contract.WorkTypeStatusPreview {
			previewWT[string(d.Ref.Name)] = true
		}
	}

	enabledCLI := make(map[contract.CLI]bool)
	accountCLI := make(map[contract.CLI]bool)
	for _, a := range cfg.Routing.Accounts {
		accountCLI[a.CLI] = true
		if a.Enabled {
			enabledCLI[a.CLI] = true
		}
	}

	return validateRoutingTable(cfg.Routing.Table, wtStages, allStages, previewWT, accountCLI, enabledCLI)
}

// validateStageNeeds requires every declared capacity and image key to name a config row, every
// capacity and image row (named by a stage or not) to have a key following the key rule and, for an
// image, a digest-pinned reference. A role's ceiling is checked where the role is read (intake and
// prepare), since its bridge is agent-skills' and moves with main.
func validateStageNeeds(cfg contract.Config, decls []worktype.Declaration) error {
	if err := validateCapacityAndImageRows(cfg); err != nil {
		return err
	}
	for _, d := range decls {
		if d.Decl.Status == contract.WorkTypeStatusPreview {
			continue
		}
		for _, s := range d.Decl.Stages {
			if err := validateStageCapacityAndImage(cfg, d, s); err != nil {
				return err
			}
		}
	}
	return nil
}

// validateOutcomeRules requires every execute stage of a declaration config loads as active to declare a rule for
// each outcome of its result schema, and each rule of an rw-main stage its tree policy, so no run of it is judged by a
// default. The loader leaves this to config: a declaration stored before outcome rules existed still loads for history.
func validateOutcomeRules(decls []worktype.Declaration) error {
	for _, d := range decls {
		if d.Decl.Status == contract.WorkTypeStatusPreview {
			continue
		}
		for _, s := range d.Decl.Stages {
			if s.Agent == nil {
				continue
			}
			if len(s.Agent.Outcomes) == 0 {
				return fmt.Errorf("config: work type %q execute stage %q declares no outcomes", d.Ref.Name, s.ID)
			}
			res, _ := d.Graph.Result(s.ID)
			rwMain := s.Agent.Workspace.One != nil && *s.Agent.Workspace.One == contract.WorkspaceKindRwMain
			for _, outcome := range res.RoutingKeys {
				rule, ok := s.Agent.Outcomes[string(outcome)]
				switch {
				case !ok:
					return fmt.Errorf("config: work type %q execute stage %q declares no rule for outcome %q", d.Ref.Name, s.ID, outcome)
				case rwMain && rule.TreePolicy == nil:
					return fmt.Errorf("config: work type %q execute stage %q outcome %q declares no tree_policy", d.Ref.Name, s.ID, outcome)
				}
			}
		}
	}
	return nil
}

// validateCapacityAndImageRows checks every `[capacity.*]` and `[images.*]` row, named by a stage or
// not: a key breaking the key rule, or an image reference not pinned by digest, fails the load before
// any declaration is consulted.
func validateCapacityAndImageRows(cfg contract.Config) error {
	for _, key := range slices.Sorted(maps.Keys(cfg.Capacity)) {
		if !validKey(key) {
			return fmt.Errorf("config: invalid capacity key %q", key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(cfg.Images)) {
		if !validKey(key) {
			return fmt.Errorf("config: invalid image key %q", key)
		}
		row := cfg.Images[key]
		if !validImageDigestRef(row.Ref) {
			return fmt.Errorf("config: images.%s.ref %q is not pinned by digest", key, row.Ref)
		}
		if row.CheckRef != nil && !validImageDigestRef(*row.CheckRef) {
			return fmt.Errorf("config: images.%s.check_ref %q is not pinned by digest", key, *row.CheckRef)
		}
	}
	return nil
}

// validateStageCapacityAndImage requires one stage's declared capacity and (for an agent stage) image
// key to each name a config row.
func validateStageCapacityAndImage(cfg contract.Config, d worktype.Declaration, s contract.WorkTypeStage) error {
	if s.Kind == contract.StageKindHuman {
		return nil // it runs nothing, so it names neither
	}
	if _, ok := cfg.Capacity[string(s.Capacity)]; !ok {
		return fmt.Errorf("config: work type %q stage %q names unconfigured capacity key %q", d.Ref.Name, s.ID, s.Capacity)
	}
	if s.Check != nil && s.Check.Image != worktype.ReservedToolchainImageKey {
		if _, ok := cfg.Images[string(s.Check.Image)]; !ok {
			return fmt.Errorf("config: work type %q stage %q names unconfigured image key %q", d.Ref.Name, s.ID, s.Check.Image)
		}
	}
	if s.Agent == nil {
		return nil
	}
	if s.Agent.Image != worktype.ReservedToolchainImageKey {
		if _, ok := cfg.Images[string(s.Agent.Image)]; !ok {
			return fmt.Errorf("config: work type %q stage %q names unconfigured image key %q", d.Ref.Name, s.ID, s.Agent.Image)
		}
	}
	return nil
}

// The defaults of [harvest]'s own limits and free-space floor, applied to a zero or absent field
// (run-isolation: "Config's [harvest] table").
const (
	defaultMaxChangedFiles = 400
	defaultMaxChangedBytes = 8388608
	defaultMaxFileBytes    = 2097152
	defaultMinFreeMiB      = 2048
)

// defaultHarvest fills cfg.Harvest's zero or absent fields with their defaults.
func defaultHarvest(cfg contract.Config) contract.Config {
	if cfg.Harvest == nil {
		return cfg
	}
	h := *cfg.Harvest
	if h.MaxChangedFiles == 0 {
		h.MaxChangedFiles = defaultMaxChangedFiles
	}
	if h.MaxChangedBytes == 0 {
		h.MaxChangedBytes = defaultMaxChangedBytes
	}
	if h.MaxFileBytes == 0 {
		h.MaxFileBytes = defaultMaxFileBytes
	}
	if h.MinFreeMiB == 0 {
		h.MinFreeMiB = defaultMinFreeMiB
	}
	cfg.Harvest = &h
	return cfg
}

// requireHarvestSettings refuses config without [harvest] or [git].author for an active
// declaration's stage holding permission rw, naming the stage and whichever is missing or
// invalid: harvest.gitleaks must be an abs_path and git.author a git_identity, checked here, at
// config load, as common.v1's git_identity describes.
func requireHarvestSettings(cfg contract.Config, decls []worktype.Declaration) error {
	for _, d := range decls {
		if d.Decl.Status == contract.WorkTypeStatusPreview {
			continue
		}
		for _, s := range d.Decl.Stages {
			if s.Agent == nil || !slices.Contains(s.Agent.Permissions, contract.PermissionRw) {
				continue
			}
			if cfg.Harvest == nil {
				return fmt.Errorf("config: work type %q stage %q needs harvest, which config does not configure", d.Ref.Name, s.ID)
			}
			if !validAbsPath(cfg.Harvest.Gitleaks) {
				return fmt.Errorf("config: work type %q stage %q names a harvest.gitleaks that is not an absolute, clean path: %q",
					d.Ref.Name, s.ID, cfg.Harvest.Gitleaks)
			}
			if cfg.Git == nil || cfg.Git.Author == nil {
				return fmt.Errorf("config: work type %q stage %q needs author, which config does not configure", d.Ref.Name, s.ID)
			}
			if !validGitIdentity(*cfg.Git.Author) {
				return fmt.Errorf("config: work type %q stage %q names a git.author holding <, >, NUL or a line break", d.Ref.Name, s.ID)
			}
		}
	}
	return nil
}

// validGitIdentity requires neither member of id to hold '<', '>', NUL or a line break
// (common.v1's git_identity: either would let a forged trailer or header escape the commit
// metadata it is placed in).
func validGitIdentity(id contract.GitIdentity) bool {
	const delimiters = "<>\r\n\x00"
	return !strings.ContainsAny(id.Name, delimiters) && !strings.ContainsAny(id.Email, delimiters)
}

// validImageDigestRef enforces config.v1 image_row.ref and check_ref: <name>@sha256:<64 lowercase hex>.
func validImageDigestRef(ref string) bool {
	name, digest, ok := strings.Cut(ref, "@sha256:")
	return ok && name != "" && validLowerHex64(digest)
}

func validateRoutingTable(
	table []contract.ConfigRoutingTableElem,
	wtStages map[string]map[string]bool,
	allStages map[string]bool,
	previewWT map[string]bool,
	accountCLI, enabledCLI map[contract.CLI]bool,
) error {
	seenTriple := make(map[[3]string]bool, len(table))
	candidateCLI := make(map[contract.CLI]bool)
	hasFallback := false

	for i, row := range table {
		if row.WorkType != "*" {
			if !validKey(row.WorkType) {
				return fmt.Errorf("config: routing.table[%d] invalid work_type %q", i, row.WorkType)
			}
			if _, ok := wtStages[row.WorkType]; !ok {
				return fmt.Errorf("config: routing.table[%d] unknown work_type %q", i, row.WorkType)
			}
		}
		if row.Stage != "*" {
			if !validKey(row.Stage) {
				return fmt.Errorf("config: routing.table[%d] invalid stage %q", i, row.Stage)
			}
			if row.WorkType != "*" {
				if !wtStages[row.WorkType][row.Stage] {
					return fmt.Errorf("config: routing.table[%d] unknown stage %q for work_type %q", i, row.Stage, row.WorkType)
				}
			} else if !allStages[row.Stage] {
				return fmt.Errorf("config: routing.table[%d] unknown stage %q", i, row.Stage)
			}
		}
		triple := [3]string{row.WorkType, row.Stage, row.Tier}
		if seenTriple[triple] {
			return fmt.Errorf("config: duplicate routing selector (%s, %s, %s)", row.WorkType, row.Stage, row.Tier)
		}
		seenTriple[triple] = true
		if triple == [3]string{"*", "*", "*"} {
			hasFallback = true
		}
		for _, c := range row.Candidates {
			if !validKey(string(c.Model)) {
				return fmt.Errorf("config: routing.table[%d] invalid candidate model %q", i, c.Model)
			}
			if !enabledCLI[c.CLI] {
				return fmt.Errorf("config: routing.table[%d] candidate cli %q has no enabled account", i, c.CLI)
			}
			if !slices.Contains(contract.KnownEffortValues, c.Effort) {
				return fmt.Errorf("config: routing.table[%d] candidate effort %q is not one this build knows", i, c.Effort)
			}
			candidateCLI[c.CLI] = true
		}
		// A repo without a ceiling takes paid routes only: a row of third-party terms alone would leave it no route (ADR 0037).
		if !slices.ContainsFunc(row.Candidates, func(c contract.Candidate) bool { return c.DataUse == nil }) {
			return fmt.Errorf("config: routing.table[%d] has no candidate without data_use", i)
		}
	}
	if !hasFallback {
		return fmt.Errorf("config: routing.table missing required fallback (*, *, *) row")
	}
	for cli := range accountCLI {
		if !candidateCLI[cli] {
			return fmt.Errorf("config: account cli %q has no routing.table candidate", cli)
		}
	}

	tiers := []contract.Tier{contract.TierS, contract.TierM, contract.TierL}
	for _, wt := range slices.Sorted(maps.Keys(wtStages)) {
		if previewWT[wt] {
			continue
		}
		for _, stage := range slices.Sorted(maps.Keys(wtStages[wt])) {
			for _, tier := range tiers {
				if err := checkUniqueRoutingMatch(table, wt, stage, string(tier)); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func checkUniqueRoutingMatch(table []contract.ConfigRoutingTableElem, wt, stage, tier string) error {
	bestSpec := -1
	bestCount := 0
	for _, row := range table {
		wExact, wMatch := matchSelector(row.WorkType, wt)
		sExact, sMatch := matchSelector(row.Stage, stage)
		tExact, tMatch := matchSelector(row.Tier, tier)
		if !wMatch || !sMatch || !tMatch {
			continue
		}
		spec := wExact + sExact + tExact
		if spec > bestSpec {
			bestSpec = spec
			bestCount = 1
		} else if spec == bestSpec {
			bestCount++
		}
	}
	if bestCount != 1 {
		return fmt.Errorf("config: routing table ambiguous for (%s, %s, %s): %d tied rows at specificity %d", wt, stage, tier, bestCount, bestSpec)
	}
	return nil
}

func matchSelector(pattern, value string) (exact int, matched bool) {
	if pattern == "*" {
		return 0, true
	}
	if pattern == value {
		return 1, true
	}
	return 0, false
}

// CheckRouteEfforts refuses a routing candidate pinning an effort its (cli, model) does not take. It runs after
// Load, which does not read the model catalog.
func CheckRouteEfforts(cfg contract.Config, models pricing.Catalog) error {
	for i, row := range cfg.Routing.Table {
		for _, c := range row.Candidates {
			if !models.Accepts(c.CLI, c.Model, c.Effort) {
				return fmt.Errorf("config: routing.table[%d] candidate cli %q model %q does not take effort %q (model catalog); pin effort \"none\" or one it takes",
					i, c.CLI, c.Model, c.Effort)
			}
		}
	}
	return nil
}
