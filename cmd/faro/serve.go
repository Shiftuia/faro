package main

import (
	"context"
	"database/sql"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/daemon"
	"github.com/Shiftuia/faro/db"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/roles"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/transcripts"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/prepare"
	"golang.org/x/sys/unix"
)

// codeSchemaInvalid is the stable code of a configuration, role or declaration
// that fails validation.
const codeSchemaInvalid = "schema_invalid"

// codedError carries the stable code a refusal is reported under.
type codedError struct {
	code string
	err  error
}

func (e *codedError) Error() string { return e.err.Error() }
func (e *codedError) Unwrap() error { return e.err }

// configPath is the TOML file both the daemon and the local client read.
func configPath() (string, error) {
	if path := os.Getenv("FARO_CONFIG"); path != "" {
		return path, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("no FARO_CONFIG and no home directory: %w", err)
	}
	return filepath.Join(home, ".config", "faro", "config.toml"), nil
}

// serve holds the process lock, validates the configuration, the pinned roles and
// the store, and then runs the daemon with its listeners until ctx ends. Every
// refusal comes before the first change to the database or the socket path.
func serve(ctx context.Context) error {
	path, err := configPath()
	if err != nil {
		return err
	}
	// One snapshot of the file decides the lock and the whole configuration, so a
	// replacement published meanwhile cannot split the two.
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("faro: read %s: %w", path, err)
	}
	paths, err := readServerPaths(path, data)
	if err != nil {
		return err
	}
	lock, err := acquireLock(paths.lock)
	if err != nil {
		return err
	}
	defer lock.release()

	ok, err := validateServe(ctx, path, data)
	if err != nil {
		return err
	}
	cfg, types, runners, sinks := ok.cfg, ok.types, ok.runners, ok.sinks
	systemdPort, agentRuntime, executable := ok.systemd, ok.agentRuntime, ok.executable

	// Another configuration may name another lock file and still the same data
	// directory or socket, so those are held too before anything is changed.
	owned, err := lockResources(cfg)
	if err != nil {
		return err
	}
	defer owned.release()

	reload := newReloader(path, cfg, data)
	cfg, err = config.ResolveRoots(cfg)
	if err != nil {
		return err
	}
	db, reader, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	defer func() { _ = reader.Close() }()

	// The agent-skills port every engine of this process reads, over the live configuration so a reload's ref
	// is the next stage's.
	skills := roles.NewSource(reload.config(cfg), time.Now)
	deps := worker.Dependencies{
		Systemd: systemdPort, AgentRuntime: agentRuntime, Process: worker.HostProcess{}, Runners: runners,
		Normalizers:  buildNormalizers(),
		Instructions: instructionsFor(reload.config(cfg), string(cfg.AgentSkills.Path)),
		Now:          time.Now, Build: build(),
		Transcripts: transcripts.New(string(cfg.Server.TranscriptsDir)),
	}
	deps.Executable = executable
	bodies := make([]engine.WorkTypeBody, 0, len(types))
	for _, t := range types {
		bodies = append(bodies, engine.WorkTypeBody{Ref: t.Ref, JSON: t.JSON, Schemas: t.Schemas})
	}
	// The startup integrity check (INV-23) comes before any write; only then do
	// the build's reference rows register, before the recovery runDaemon's own
	// writer performs needs any of them.
	if err := checkStartupIntegrity(ctx, db, cfg, ok.registry); err != nil {
		return err
	}
	if err := registerVocabulary(ctx, db, cfg, skills, bodies); err != nil {
		return err
	}
	started := time.Now()
	open := func(ctx context.Context, writer *engine.Engine) (daemon.Loop, error) {
		handler := routes(
			api.NewReadHandlerWith(reader, cfg, api.ReadDeps{Host: hostFacts(cfg, started, reload.health(cfg)), Nodes: writer.NodeBook, Config: writer.Config, Catalog: reload.catalog(ok.catalog), MCP: reload.mcp(ok.registry), Roles: skills}),
			api.NewWriteHandler(writer, cfg),
		)
		servers, err := listeners(cfg, handler)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context) error { return serveBound(ctx, servers) }, nil
	}
	opens := []daemon.Serving{reload.serving(ok.catalog, ok.registry), open, notifyServing(db, cfg, sinks, deps.Now), usageServing()}
	if len(cfg.Nodes) > 0 {
		opens = append(opens, nodeServing())
	}
	transport, err := hostresTransport(cfg)
	if err != nil {
		return err
	}
	return runDaemon(ctx, db, cfg, skills, transport, deps, opens...)
}

// checkHostresExecutable refuses at startup through the broker adapter's own
// resolution (ADR 0031), before this process opens its database or any
// listener. Skipped where no unit will ever carry that launcher: broker
// none, or a platform with no systemd port built.
func checkHostresExecutable(cfg contract.Config, systemdPort worker.Systemd) error {
	if _, stub := systemdPort.(unbuilt); stub || cfg.Broker != contract.ConfigBrokerHostres {
		return nil
	}
	_, err := hostres.ResolveExecutable(cfg)
	return err
}

// checkConfiguredImages refuses at startup, before this process opens its database or any
// listener (INV-3), a daemon with a broker whose configured image row cannot be verified present
// on the host, naming its key and ref; Faro never pulls or builds one. A broker none daemon
// probes nothing, since it never starts a container.
func checkConfiguredImages(ctx context.Context, cfg contract.Config) error {
	if cfg.Broker == contract.ConfigBrokerNone {
		return nil
	}
	return podman.VerifyImages(ctx, "", cfg.Images)
}

// checkStageNeeds refuses at startup, before this process opens its database or any listener
// (INV-3), a stage whose declared needs this build cannot carry: a deliver stage naming no key of
// deliverers, or whose Deliverer refuses its params or the result schemas of the stages its
// input_from lists; an agent stage's workspace kind refusing its params; a check stage's
// non-empty params; and, on any stage kind, a from-config repo_lease naming a repo the config
// does not hold. deliverers is the one registry buildDeliverers returns, so an adapter added
// there is admitted here with nothing else to keep in step (ADR 0030).
func checkStageNeeds(cfg contract.Config, types []config.WorkType, deliverers map[contract.Key]worker.Deliverer) error {
	configuredRepos := make(map[contract.Key]bool, len(cfg.Repos))
	reposByID := make(map[contract.Key]contract.ConfigReposElem, len(cfg.Repos))
	for _, r := range cfg.Repos {
		configuredRepos[r.ID] = true
		reposByID[r.ID] = r
	}
	for _, t := range types {
		if t.Decl.Status == contract.WorkTypeStatusPreview {
			continue
		}
		byID := make(map[contract.Key]contract.WorkTypeStage, len(t.Decl.Stages))
		for _, s := range t.Decl.Stages {
			byID[s.ID] = s
		}
		for _, s := range t.Decl.Stages {
			if s.RepoLease != nil && s.RepoLease.From == contract.StageRepoLeaseFromConfig &&
				s.RepoLease.RepoID != nil && !configuredRepos[*s.RepoLease.RepoID] {
				return fmt.Errorf("faro: work type %q stage %q leases unconfigured repo %q",
					t.Ref.Name, s.ID, *s.RepoLease.RepoID)
			}
			if s.Agent != nil {
				for _, kind := range []*contract.WorkspaceKind{s.Agent.Workspace.Zero, s.Agent.Workspace.One, s.Agent.Workspace.Many} {
					if kind == nil {
						continue
					}
					if err := prepare.CheckParams(*kind, s.Agent.Params); err != nil {
						return fmt.Errorf("faro: work type %q stage %q: %w", t.Ref.Name, s.ID, err)
					}
				}
			}
			if s.Check != nil && len(s.Check.Params) > 0 {
				return fmt.Errorf("faro: work type %q stage %q: check takes no params", t.Ref.Name, s.ID)
			}
			if s.Integrate != nil && len(s.Integrate.Params) > 0 {
				return fmt.Errorf("faro: work type %q stage %q: integrate takes no params", t.Ref.Name, s.ID)
			}
			if s.Deliver == nil {
				continue
			}
			deliverer, ok := deliverers[s.Deliver.Target]
			if !ok {
				return fmt.Errorf("faro: work type %q stage %q names unbuilt deliver target %q",
					t.Ref.Name, s.ID, s.Deliver.Target)
			}
			sources := make([]contract.OutputContract, 0, len(s.InputFrom))
			for _, from := range s.InputFrom {
				src, ok := byID[from]
				switch {
				case !ok:
					continue
				case src.Agent != nil:
					sources = append(sources, src.Agent.ResultSchema)
				case src.Check != nil:
					sources = append(sources, contract.OutputContractFaroResultCheckV1)
				}
			}
			if err := deliverer.CheckStage(s.Deliver.Params, sources); err != nil {
				return fmt.Errorf("faro: work type %q stage %q: %w", t.Ref.Name, s.ID, err)
			}
			if checker, ok := deliverer.(worker.RepoChecker); ok {
				for _, repo := range leasableRepos(s.RepoLease, reposByID, cfg.Repos) {
					if err := checker.CheckRepo(repo); err != nil {
						return fmt.Errorf("faro: work type %q stage %q repo %q: %w", t.Ref.Name, s.ID, repo.ID, err)
					}
				}
			}
		}
	}
	return nil
}

// leasableRepos is the configured repo (or repos) an active deliver stage's repo_lease may hand a
// job: the one named repo for a config lease, or every configured repo for a task_primary lease,
// since any of them could be the task's primary.
func leasableRepos(
	lease *contract.StageRepoLease, byID map[contract.Key]contract.ConfigReposElem, all []contract.ConfigReposElem,
) []contract.ConfigReposElem {
	if lease == nil {
		return nil
	}
	switch lease.From {
	case contract.StageRepoLeaseFromConfig:
		if lease.RepoID == nil {
			return nil
		}
		if repo, ok := byID[*lease.RepoID]; ok {
			return []contract.ConfigReposElem{repo}
		}
		return nil
	case contract.StageRepoLeaseFromTaskPrimary:
		return all
	default:
		return nil
	}
}

// resolveOwnExecutable finds this process's own executable path (ADR 0031):
// the daemon resolves and validates it before opening its database or any
// listener, so a resolution error, or a relative or empty path, refuses
// startup rather than entrust worker units to an unresolved path later.
func resolveOwnExecutable() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", fmt.Errorf("faro: resolve own executable: %w", err)
	}
	if exe == "" || !filepath.IsAbs(exe) {
		return "", fmt.Errorf("faro: own executable path %q is not absolute", exe)
	}
	return exe, nil
}

// hostresTransport is the real HTTP transport that reaches the broker named
// by cfg.Hostres.Endpoint: for a unix endpoint, one that dials its
// socket; for an http endpoint, the Go default. Nil only when
// broker hostres is never used.
func hostresTransport(cfg contract.Config) (http.RoundTripper, error) {
	if cfg.Hostres == nil {
		return http.DefaultTransport, nil
	}
	endpoint := string(cfg.Hostres.Endpoint)
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("faro: hostres.endpoint: %w", err)
	}
	switch u.Scheme {
	case "unix":
		socket := u.Path
		return &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		}}, nil
	case "http":
		return http.DefaultTransport, nil
	default:
		return nil, fmt.Errorf("faro: hostres.endpoint: unsupported scheme %q", u.Scheme)
	}
}

// openStore opens the writer's database, creating and migrating it when it is
// new, and a read-only handle on the same file for the read handlers.
func openStore(ctx context.Context, cfg contract.Config) (writer, reader *sql.DB, err error) {
	file := filepath.Join(string(cfg.Server.DataDir), "faro.db")
	writer, err = store.OpenWriter(ctx, file)
	if err != nil {
		return nil, nil, err
	}
	if err := store.Migrate(ctx, writer, db.Migrations(), string(cfg.Maintenance.BackupDir)); err != nil {
		_ = writer.Close()
		return nil, nil, err
	}
	reader, err = store.OpenReader(ctx, file)
	if err != nil {
		_ = writer.Close()
		return nil, nil, err
	}
	return writer, reader, nil
}

// listeners binds the optional TCP address first and then the configured Unix
// socket, so a TCP failure leaves a stale socket as it was. A failure leaves
// nothing bound.
// listenTCP is the TCP bind; a test replaces it to observe the address the daemon asks for.
var listenTCP = net.Listen

func listeners(cfg contract.Config, handler http.Handler) ([]bound, error) {
	var servers []bound
	if listen := cfg.Server.HTTPListen; listen != nil {
		host := listen.Host
		if host == "localhost" {
			host = "127.0.0.1"
		}
		address := net.JoinHostPort(host, strconv.Itoa(listen.Port))
		remote, err := listenTCP("tcp", address)
		if err != nil {
			return nil, fmt.Errorf("listen on %s: %w", address, err)
		}
		servers = append(servers, bound{server: tcpServer(handler), listener: remote})
	}
	local, err := listenUnix(string(cfg.Server.UnixSocket))
	if err != nil {
		closeAll(servers)
		return nil, err
	}
	actor := defaultOwnerActor
	if cfg.Owner != nil {
		actor = cfg.Owner.Actor
	}
	return append(servers, bound{server: unixServer(handler, actor), listener: local.UnixListener, socket: local}), nil
}

// checkPlaintextListen refuses a TCP address that is not loopback: the built-in
// listener speaks plain HTTP, so a bearer token must not cross a network on it.
func checkPlaintextListen(cfg contract.Config) error {
	listen := cfg.Server.HTTPListen
	if listen == nil {
		return nil
	}
	if listen.Host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(listen.Host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("server.http_listen host %q is not loopback: the built-in listener is plaintext HTTP; "+
			"put TLS in front of a loopback address", listen.Host)
	}
	return nil
}

const zeroRevision = "0000000000000000000000000000000000000000"

// build is the identity of this binary: its main module version as built (a tag, a pseudo-version, either with
// +dirty, or (devel)) and the commit it was built from, zeros when the build recorded none.
func build() contract.FaroBuild {
	out := contract.FaroBuild{Version: "(devel)", Commit: zeroRevision}
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return out
	}
	if v := info.Main.Version; v != "" {
		out.Version = v
	}
	modified := false
	for _, setting := range info.Settings {
		switch {
		case setting.Key == "vcs.revision" && len(setting.Value) == len(zeroRevision):
			out.Commit = contract.GitSHA(setting.Value)
		case setting.Key == "vcs.modified":
			modified = setting.Value == "true"
		}
	}
	if modified && out.Version != "(devel)" && !strings.HasSuffix(out.Version, "+dirty") {
		out.Version += "+dirty"
	}
	// The schema bounds the version; a longer one is cut rather than refused, as it only labels the build.
	out.Version = out.Version[:min(len(out.Version), maxBuildVersionBytes)]
	return out
}

// maxBuildVersionBytes is faro_build.version's length bound in common.v1.
const maxBuildVersionBytes = 128

// hostFacts answers what /v1/health asks of the host. The broker none is always
// reachable and compatible; no runner CLI is wired yet.
func hostFacts(cfg contract.Config, started time.Time, configFacts func() (contract.HealthConfig, error)) func(context.Context) (api.HostFacts, error) {
	since := contract.Timestamp(started.UTC().Format("2006-01-02T15:04:05.000000000Z"))
	return func(context.Context) (api.HostFacts, error) {
		var stat unix.Statfs_t
		if err := unix.Statfs(string(cfg.Server.RunRoot), &stat); err != nil {
			return api.HostFacts{}, fmt.Errorf("free space of the run root: %w", err)
		}
		config, err := configFacts()
		if err != nil {
			return api.HostFacts{}, err
		}
		free := min(uint64(stat.Bavail)*uint64(stat.Bsize)>>20, uint64(1<<31-1))
		return api.HostFacts{
			Revision: build().Commit,
			Broker: contract.HealthBroker{
				Compatible: true, Reachable: true, Health: ptr(contract.HealthBrokerHealthOk), Since: since,
			},
			Runners: []contract.HealthRunnersElem{},
			Disk:    contract.HealthDisk{RunRootFreeMiB: int(free)},
			Config:  config,
		}, nil
	}
}

func ptr[T any](v T) *T { return &v }

// instructionsFor is the worker's Instructions over the role manifests of the configuration in force and
// agent-skills repository. Each job resolves its role and its selected skills
// at its own job.Spec.Agent.AgentSkillsCommit, never this daemon's own startup
// ref, which may have moved since the job was created: a pending job a
// restart carries forward still prepares at the commit its report recorded,
// and loads only its own role there, its bridge from that commit's role.yaml. The stage's own guidance is the job's own
// Spec.Agent.Guidance, from its pinned declaration, carried in the start job
// (so a declaration bump cannot fail Prepare for want of a binary that knows
// it). That commit's root `skills.yaml` registry installs the role's
// selected skill trees into the run's own per-run CLI config directory,
// `<run dir>/cli/skills`, never the checkout (ADR 0029), before the baseline
// snapshot.
func instructionsFor(current func() contract.Config, repo string) worker.Instructions {
	return func(ctx context.Context, job contract.Job) (string, error) {
		agent := job.Spec.Agent
		role, commit, err := roles.LoadRole(ctx, current(), string(agent.AgentSkillsCommit), string(agent.Role), string(agent.WorkType.Name))
		if err != nil {
			return "", err
		}
		for _, p := range agent.Permissions {
			if !slices.Contains(role.Bridge.PermissionCeiling, p) {
				return "", fmt.Errorf("role %s's ceiling lacks permission %s of its stage", agent.Role, p)
			}
		}
		cliDir := filepath.Join(string(job.Paths.RunDir), "cli")
		if err := roles.InstallSkills(ctx, repo, commit, role, cliDir); err != nil {
			return "", err
		}
		return string(role.Instructions), nil
	}
}
