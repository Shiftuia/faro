package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/Shiftuia/faro/adapters/claude"
	"github.com/Shiftuia/faro/adapters/hostres"
	"github.com/Shiftuia/faro/api"
	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/roles"
	"github.com/Shiftuia/faro/store"
	"github.com/Shiftuia/faro/worker"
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

	cfg, types, err := config.LoadDataWithTypes(path, data)
	if err != nil {
		return &codedError{codeSchemaInvalid, err}
	}
	if err := checkAccountTokenFiles(cfg); err != nil {
		return &codedError{codeSchemaInvalid, err}
	}
	deliverers, err := buildDeliverers()
	if err != nil {
		return &codedError{codeSchemaInvalid, err}
	}
	if err := checkDeliverDeclarations(cfg, types, deliverers); err != nil {
		return &codedError{codeSchemaInvalid, err}
	}
	if err := checkPlaintextListen(cfg); err != nil {
		return err
	}
	// Another configuration may name another lock file and still the same data
	// directory or socket, so those are held too before anything is changed.
	owned, err := lockResources(cfg)
	if err != nil {
		return err
	}
	defer owned.release()
	set, err := roles.Load(ctx, cfg, string(cfg.AgentSkills.Ref))
	if err != nil {
		return &codedError{codeSchemaInvalid, err}
	}
	if cfg.Broker != contract.ConfigBrokerNone && cfg.Broker != contract.ConfigBrokerHostres {
		return errors.New("faro: cannot serve with broker " + string(cfg.Broker) +
			": only none and hostres are built")
	}
	systemdPort, agentRuntime, err := hostPorts(cfg)
	if err != nil {
		return err
	}
	if err := checkHostresExecutable(cfg, systemdPort); err != nil {
		return err
	}
	executable, err := resolveOwnExecutable()
	if err != nil {
		return err
	}

	if err := os.MkdirAll(string(cfg.Server.RunRoot), 0o700); err != nil {
		return fmt.Errorf("create run root: %w", err)
	}
	db, reader, err := openStore(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	defer func() { _ = reader.Close() }()

	deps := worker.Dependencies{
		Systemd: systemdPort, AgentRuntime: agentRuntime, Process: claude.New(),
		Instructions: instructionsFor(cfg, string(cfg.AgentSkills.Path)),
		Now:          time.Now, Revision: revision(),
	}
	deps.Executable = executable
	bodies := make([]engine.WorkTypeBody, 0, len(types))
	for _, t := range types {
		bodies = append(bodies, engine.WorkTypeBody{Ref: t.Ref, JSON: t.JSON})
	}
	started := time.Now()
	open := func(ctx context.Context, writer *engine.Engine) (loop, error) {
		if err := writer.ApplyConfig(ctx, revision(), bodies); err != nil {
			return nil, err
		}
		handler := routes(
			api.NewReadHandlerWith(reader, cfg, api.ReadDeps{Host: hostFacts(cfg, started)}),
			api.NewWriteHandler(writer, cfg),
		)
		servers, err := listeners(cfg, handler)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context) error { return serveBound(ctx, servers) }, nil
	}
	opens := []serving{open}
	if agentRuntime != nil {
		// The trusted boundary between a container's mounted socket and the
		// model API and OAuth hosts exists only where containers can run.
		opens = append(opens, serveModelProxy())
	}
	transport, err := hostresTransport(cfg)
	if err != nil {
		return err
	}
	return runDaemon(ctx, db, cfg, contract.GitSHA(set.Commit), transport, deps, opens...)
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

// checkDeliverDeclarations refuses at startup a deliver stage whose
// deliver_target names no key of deliverers, or whose deliver_repo names no
// configured repo, before this process opens its database or any listener
// (INV-3): a runtime protocol_error is the last resort, never the first
// check. deliverers is the one registry buildDeliverers returns, so an
// adapter added there is admitted here with nothing else to keep in step
// (ADR 0030).
func checkDeliverDeclarations(cfg contract.Config, types []config.WorkType, deliverers map[contract.Key]worker.Deliverer) error {
	configuredRepos := make(map[contract.Key]bool, len(cfg.Repos))
	for _, r := range cfg.Repos {
		configuredRepos[r.ID] = true
	}
	for _, t := range types {
		for _, s := range t.Decl.Stages {
			if s.Kind != contract.StageKindDeliver {
				continue
			}
			if s.Params.DeliverTarget != nil {
				if _, ok := deliverers[*s.Params.DeliverTarget]; !ok {
					return fmt.Errorf("faro: work type %q stage %q names unbuilt deliver_target %q",
						t.Ref.Name, s.ID, *s.Params.DeliverTarget)
				}
			}
			if s.Params.DeliverRepo != nil && !configuredRepos[*s.Params.DeliverRepo] {
				return fmt.Errorf("faro: work type %q stage %q names unconfigured deliver_repo %q",
					t.Ref.Name, s.ID, *s.Params.DeliverRepo)
			}
		}
	}
	return nil
}

// checkAccountTokenFiles validates every account's token file, a disabled
// one included, through the runner's own check (ADR 0029, ADR 0030) before
// this process opens its database or any listener. The error never names
// the token value.
func checkAccountTokenFiles(cfg contract.Config) error {
	for i, a := range cfg.Routing.Accounts {
		if _, err := claude.Secrets(string(a.TokenFile)); err != nil {
			return fmt.Errorf("config: routing.accounts[%d].token_file: %w", i, err)
		}
	}
	return nil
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
	if err := store.MigrateUp(ctx, writer); err != nil {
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
func listeners(cfg contract.Config, handler http.Handler) ([]bound, error) {
	var servers []bound
	if listen := cfg.Server.HTTPListen; listen != nil {
		host := listen.Host
		if host == "localhost" {
			host = "127.0.0.1"
		}
		address := net.JoinHostPort(host, strconv.Itoa(listen.Port))
		remote, err := net.Listen("tcp", address)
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

// revision is the commit this binary was built from, or zeros when the build
// recorded none.
func revision() contract.GitSHA {
	info, ok := debug.ReadBuildInfo()
	if ok {
		for _, setting := range info.Settings {
			if setting.Key == "vcs.revision" && len(setting.Value) == len(zeroRevision) {
				return contract.GitSHA(setting.Value)
			}
		}
	}
	return zeroRevision
}

// hostFacts answers what /v1/health asks of the host. The broker none is always
// reachable and compatible; no runner CLI is wired yet.
func hostFacts(cfg contract.Config, started time.Time) func(context.Context) (api.HostFacts, error) {
	since := contract.Timestamp(started.UTC().Format("2006-01-02T15:04:05.000000000Z"))
	return func(context.Context) (api.HostFacts, error) {
		var stat unix.Statfs_t
		if err := unix.Statfs(string(cfg.Server.RunRoot), &stat); err != nil {
			return api.HostFacts{}, fmt.Errorf("free space of the run root: %w", err)
		}
		free := min(uint64(stat.Bavail)*uint64(stat.Bsize)>>20, uint64(1<<31-1))
		return api.HostFacts{
			Revision: revision(),
			Broker: contract.HealthBroker{
				Compatible: true, Reachable: true, Health: ptr(contract.HealthBrokerHealthOk), Since: since,
			},
			Runners: []contract.HealthRunnersElem{},
			Disk:    contract.HealthDisk{RunRootFreeMiB: int(free)},
		}, nil
	}
}

func ptr[T any](v T) *T { return &v }

// stageInstructionKey identifies one declared stage whose agent prompt needs
// guidance of its own, after its role's instructions.
type stageInstructionKey struct {
	workType string
	version  int
	stage    string
}

// stageInstructions holds every (work type, version, stage) tuple's own
// guidance text. A tuple missing here has none written for it yet, and
// Prepare must fail rather than let every stage repeat one generic preamble
// (INV-3).
var stageInstructions = map[stageInstructionKey]string{
	{workType: "research", version: 3, stage: "execute"}: "Investigate the task's acceptance criteria offline and finish with " +
		"exactly one result that satisfies the execute stage's output contract, within the permissions this run was granted.",
}

// stageInstructionsFor looks up the guidance text of one declared stage,
// failing closed on a tuple nothing has written guidance for.
func stageInstructionsFor(workType string, version int, stage string) (string, error) {
	text, ok := stageInstructions[stageInstructionKey{workType: workType, version: version, stage: stage}]
	if !ok {
		return "", fmt.Errorf("faro: no stage guidance for work type %q version %d stage %q", workType, version, stage)
	}
	return text, nil
}

// instructionsFor is the worker's Instructions over cfg's role manifests and
// agent-skills repository. Each job resolves its role, its selected skills
// and its stage guidance at its own job.Spec.Agent.AgentSkillsCommit, never
// this daemon's own startup ref, which may have moved since the job was
// created: a pending job a restart carries forward still prepares at
// the commit its report recorded, and loads only its own role there, never
// one a config.toml names only later. The stage lookup
// is checked first, before any skill ever reaches the workspace, so an
// unknown (work_type, version, stage) tuple fails Prepare before InstallSkills
// writes anything there. That commit's root
// `skills.yaml` registry installs the role's selected skill trees into the
// run's own per-run CLI config directory, `<run dir>/cli/skills`, never the
// checkout (ADR 0029), before the baseline snapshot.
func instructionsFor(cfg contract.Config, repo string) worker.Instructions {
	return func(ctx context.Context, job contract.Job) (string, string, error) {
		agent := job.Spec.Agent
		stage, err := stageInstructionsFor(string(agent.WorkType.Name), agent.WorkType.Version, string(job.Stage))
		if err != nil {
			return "", "", err
		}
		role, commit, err := roles.LoadRole(ctx, cfg, string(agent.AgentSkillsCommit), string(agent.Role), string(agent.WorkType.Name))
		if err != nil {
			return "", "", err
		}
		cliDir := filepath.Join(string(job.Paths.RunDir), "cli")
		if err := roles.InstallSkills(ctx, repo, commit, role, cliDir); err != nil {
			return "", "", err
		}
		return string(role.Instructions), stage, nil
	}
}
