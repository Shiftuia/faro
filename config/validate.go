package config

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worktype"
)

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
	if err := validateTokenFiles(cfg); err != nil {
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
	return validateWallBudgets(cfg.Limits.WallBudgetS)
}

// secondsOverflowsDuration reports a count of seconds that converting to a
// time.Duration in nanoseconds would wrap: silently negative, or small and
// positive, either way no longer the deadline it named (K-94).
func secondsOverflowsDuration(seconds int) bool {
	const maximum = math.MaxInt64 / int64(time.Second)
	return int64(seconds) > maximum
}

// validateGitCredentialHelper requires git.credential_helper, when configured,
// to start with an absolute executable path (ADR 0031, AC-1): a relative one
// would resolve against whatever directory git happens to run in.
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
// own calls with no real deadline, or the wrong one (K-94).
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

// oauthTokenKey is the one line a token file holds, "<oauthTokenKey>=<value>".
const oauthTokenKey = "CLAUDE_CODE_OAUTH_TOKEN"

// validateTokenFiles requires every account's token_file, a disabled
// account's included, to be an existing owner-only 0600 regular file, never
// a symlink, holding exactly one CLAUDE_CODE_OAUTH_TOKEN=<value> line with a
// value that carries no surrounding whitespace (ADR 0029). The token value
// is read here but never named in an error.
func validateTokenFiles(cfg contract.Config) error {
	for i, a := range cfg.Routing.Accounts {
		if err := validateTokenFile(string(a.TokenFile)); err != nil {
			return fmt.Errorf("config: routing.accounts[%d].token_file: %w", i, err)
		}
	}
	return nil
}

func validateTokenFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil {
		return errors.New("token_file " + path + " does not exist")
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return errors.New("token_file " + path + " is a symlink")
	}
	if !info.Mode().IsRegular() {
		return errors.New("token_file " + path + " is not a regular file")
	}
	if info.Mode().Perm() != 0o600 {
		return errors.New("token_file " + path + " must be mode 0600")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return errors.New("token_file " + path + " cannot be read")
	}
	content := strings.TrimSuffix(string(raw), "\n")
	if content == "" || strings.Contains(content, "\n") {
		return errors.New("token_file " + path + " must hold exactly one line")
	}
	key, value, ok := strings.Cut(content, "=")
	if !ok || key != oauthTokenKey || value == "" || strings.TrimSpace(value) != value {
		return errors.New("token_file " + path + " must hold " + oauthTokenKey + "=<value>")
	}
	return nil
}

func validateIdentities(cfg contract.Config) error {
	if !validKey(string(cfg.AgentSkills.Ref)) {
		return fmt.Errorf("config: invalid agent_skills.ref %q", cfg.AgentSkills.Ref)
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
	wtStages := make(map[string]map[string]bool, len(decls))
	allStages := make(map[string]bool)
	for _, d := range decls {
		stages := make(map[string]bool, len(d.Decl.Stages))
		for _, s := range d.Decl.Stages {
			stages[string(s.ID)] = true
			allStages[string(s.ID)] = true
		}
		wtStages[string(d.Ref.Name)] = stages
	}

	enabledCLI := make(map[contract.CLI]bool)
	accountCLI := make(map[contract.CLI]bool)
	for _, a := range cfg.Routing.Accounts {
		accountCLI[a.CLI] = true
		if a.Enabled {
			enabledCLI[a.CLI] = true
		}
	}

	for _, roleID := range slices.Sorted(maps.Keys(cfg.Roles)) {
		if !validKey(roleID) {
			return fmt.Errorf("config: invalid role id %q", roleID)
		}
		bridge := cfg.Roles[roleID]
		for _, wt := range bridge.WorkTypes {
			if !validKey(string(wt)) {
				return fmt.Errorf("config: role %q has invalid work type %q", roleID, wt)
			}
			if _, ok := wtStages[string(wt)]; !ok {
				return fmt.Errorf("config: role %q names unknown work type %q", roleID, wt)
			}
		}
		if bridge.DefaultModel != nil {
			if !validKey(string(bridge.DefaultModel.Model)) {
				return fmt.Errorf("config: role %q has invalid default_model.model %q", roleID, bridge.DefaultModel.Model)
			}
			if !enabledCLI[bridge.DefaultModel.CLI] {
				return fmt.Errorf("config: role %q default_model cli %q has no enabled account", roleID, bridge.DefaultModel.CLI)
			}
		}
	}

	if err := validateStageRoles(cfg, decls); err != nil {
		return err
	}

	return validateRoutingTable(cfg.Routing.Table, wtStages, allStages, accountCLI, enabledCLI)
}

// validateStageRoles requires every role a stage declares to have a bridge that
// lists the declaring work type, so a run never inherits a role it cannot use.
func validateStageRoles(cfg contract.Config, decls []worktype.Declaration) error {
	for _, d := range decls {
		for _, s := range d.Decl.Stages {
			if s.Role == nil {
				continue
			}
			bridge, ok := cfg.Roles[string(*s.Role)]
			if !ok {
				return fmt.Errorf("config: work type %q stage %q names unconfigured role %q", d.Ref.Name, s.ID, *s.Role)
			}
			if !slices.ContainsFunc(bridge.WorkTypes, func(wt contract.Key) bool { return string(wt) == string(d.Ref.Name) }) {
				return fmt.Errorf("config: work type %q stage %q role %q does not list that work type", d.Ref.Name, s.ID, *s.Role)
			}
		}
	}
	return nil
}

func validateRoutingTable(
	table []contract.ConfigRoutingTableElem,
	wtStages map[string]map[string]bool,
	allStages map[string]bool,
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
			candidateCLI[c.CLI] = true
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
