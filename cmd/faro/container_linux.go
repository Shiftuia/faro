//go:build linux

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/http"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/adapters/systemd"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worker"
)

// hostPorts builds the daemon's own worker ports: the user-systemd service
// manager, given the trusted settings every unit it starts also needs
// explicitly, and the per-run rootless container isolation this process
// itself uses only for startup sweep and stop: the
// daemon never runs an agent turn itself, so its own Runtime needs no
// placement verifier. Broker none never admits a run, so nothing reaches
// either port: the unbuilt stub keeps serve to reads and intake alone.
func hostPorts(cfg contract.Config) (worker.Systemd, worker.AgentRuntime, error) {
	if cfg.Broker == contract.ConfigBrokerNone {
		return unbuilt{}, nil, nil
	}
	image, socket, instance, deployment, err := isolationSettings(cfg)
	if err != nil {
		return nil, nil, err
	}
	env := map[string]string{
		agentImageEnv: image, modelProxySocketEnv: socket,
		daemonInstanceEnv: string(instance), deploymentIDEnv: string(deployment),
		gitSEnv: strconv.Itoa(cfg.Timeouts.GitS), gitFetchSEnv: strconv.Itoa(cfg.Timeouts.GitFetchS),
	}
	if cfg.Git != nil {
		env[gitCredentialHelperEnv] = cfg.Git.CredentialHelper
	}
	runtime := podman.New(podman.Settings{
		Image: image, ProxySocket: socket, InstanceID: instance, DeploymentID: deployment,
	})
	// A count of seconds time.Duration cannot hold would wrap: silently
	// negative, or small and positive, either way no longer the deadline
	// every call this port makes was bound to.
	const maxSystemdS = math.MaxInt64 / int64(time.Second)
	if int64(cfg.Timeouts.SystemdS) > maxSystemdS {
		return nil, nil, fmt.Errorf("faro: timeouts.systemd_s = %d exceeds the maximum %d", cfg.Timeouts.SystemdS, maxSystemdS)
	}
	timeout := time.Duration(cfg.Timeouts.SystemdS) * time.Second
	return systemd.New(env, timeout), runtime, nil
}

// isolationSettings reads and verifies the daemon's own trusted settings:
// its agent image explicitly and its model proxy socket path (the daemon
// binds and creates this one itself; serveModelProxy verifies it), its own
// fresh instance id, and the data directory's persisted deployment id.
func isolationSettings(cfg contract.Config) (image, socket string, instance, deployment contract.UUID, err error) {
	image = os.Getenv(agentImageEnv)
	if err = verifyAgentImage(image); err != nil {
		return
	}
	socket = os.Getenv(modelProxySocketEnv)
	if socket == "" {
		err = fmt.Errorf("faro: %s is required", modelProxySocketEnv)
		return
	}
	instance = uuidv7(time.Now())
	deployment, err = readOrCreateDeploymentID(string(cfg.Server.DataDir))
	return
}

// agentContainerRuntime builds the unit payload's own per-run container
// isolation (ADR 0026): the trusted settings it was given
// explicitly, and this process's own verified lease-unit cgroup, read from
// the kernel rather than trusted from any config or environment claim
// alone: its cgroup's own last two path components must be exactly the
// grant's own lease.json slice and this run's own unit name, never merely a
// cgroup that looks like some lease unit's.
func agentContainerRuntime(runDir string) (worker.AgentRuntime, error) {
	image := os.Getenv(agentImageEnv)
	if err := verifyAgentImage(image); err != nil {
		return nil, err
	}
	socket := os.Getenv(modelProxySocketEnv)
	if err := verifyModelProxySocket(socket); err != nil {
		return nil, err
	}
	// Every input below is a prerequisite of a verified placement, and a
	// missing or malformed one refuses the same way an unplaced cgroup does:
	// none of them alone, and no environment claim, ever stands for it.
	stageRunID, jobErr := readJobStageRunID(runDir)
	slice, leaseErr := readGrantedSlice(runDir)
	proc := os.DirFS("/proc")
	unitCgroup, cgroupErr := podman.CurrentCgroup(proc)
	switch {
	case jobErr != nil:
		return nil, fmt.Errorf("faro: no verified lease-unit cgroup placement: %w", jobErr)
	case leaseErr != nil:
		return nil, fmt.Errorf("faro: no verified lease-unit cgroup placement: %w", leaseErr)
	case cgroupErr != nil || !exactLeasePlacement(unitCgroup, slice, leaseUnitName(stageRunID)):
		return nil, fmt.Errorf("faro: no verified lease-unit cgroup placement: %v", cgroupErr)
	}
	instance := contract.UUID(os.Getenv(daemonInstanceEnv))
	if !isUUID(string(instance)) {
		return nil, fmt.Errorf("faro: %s names a malformed daemon instance id", daemonInstanceEnv)
	}
	deployment := contract.UUID(os.Getenv(deploymentIDEnv))
	if !isUUID(string(deployment)) {
		return nil, fmt.Errorf("faro: %s names a malformed deployment id", deploymentIDEnv)
	}
	return podman.New(podman.Settings{
		Image: image, ProxySocket: socket, InstanceID: instance, DeploymentID: deployment,
		VerifyPlacement: podman.LeasePlacementVerifier(proc, unitCgroup),
	}), nil
}

// readJobStageRunID is runDir's own job.json stage run id: the kernel truth
// a placement check is compared against, never the environment's own claim.
func readJobStageRunID(runDir string) (contract.UUID, error) {
	raw, err := os.ReadFile(path.Join(runDir, "job.json"))
	if err != nil {
		return "", err
	}
	var job struct {
		StageRunID contract.UUID `json:"stage_run_id"`
	}
	if err := json.Unmarshal(raw, &job); err != nil {
		return "", err
	}
	if !isUUID(string(job.StageRunID)) {
		return "", errors.New("job names a malformed stage run id")
	}
	return job.StageRunID, nil
}

// readGrantedSlice is runDir's own lease.json slice: the grant handoff this
// run's unit was actually started under, never an environment variable's own
// claim of it.
func readGrantedSlice(runDir string) (string, error) {
	raw, err := os.ReadFile(path.Join(runDir, "lease.json"))
	if err != nil {
		return "", err
	}
	var ref struct {
		Slice *string `json:"slice"`
	}
	if err := json.Unmarshal(raw, &ref); err != nil {
		return "", err
	}
	if ref.Slice == nil || *ref.Slice == "" {
		return "", errors.New("lease.json names no granted slice")
	}
	return *ref.Slice, nil
}

// leaseUnitName is the lease unit name of a stage run, "faro-R<32 hex>.service"
// (worker's own unitName): this process is its unit's main process, so its
// own cgroup must end in exactly this name directly under the granted slice.
func leaseUnitName(run contract.UUID) string {
	return "faro-R" + strings.ReplaceAll(string(run), "-", "") + ".service"
}

// exactLeasePlacement reports a cgroup whose last two path components are
// exactly slice then unit, placed there directly by the service manager: not
// merely contained somewhere under slice, and not under any other slice,
// whatever an environment variable claims.
func exactLeasePlacement(cgroup, slice, unit string) bool {
	if cgroup == "" || cgroup == "/" || slice == "" {
		return false
	}
	parts := strings.Split(strings.Trim(cgroup, "/"), "/")
	return len(parts) >= 2 && parts[len(parts)-1] == unit && parts[len(parts)-2] == slice
}

// modelProxyAllowlist is the restricted proxy's exact allowed CONNECT
// targets: the model API and the OAuth token refresh host (Faro status,
// "the restricted proxy carries model API and OAuth refresh traffic").
var modelProxyAllowlist = []string{"api.anthropic.com", "platform.claude.com"}

// serveModelProxy binds and serves podman.ModelProxy on the configured
// socket: the daemon's own trusted boundary between a container's mounted
// Unix socket and the model API and OAuth hosts, nothing else.
func serveModelProxy() serving {
	return func(ctx context.Context, _ *engine.Engine) (loop, error) {
		socket := os.Getenv(modelProxySocketEnv)
		if socket == "" {
			return nil, fmt.Errorf("faro: %s is required", modelProxySocketEnv)
		}
		local, err := listenUnix(socket)
		if err != nil {
			return nil, err
		}
		dial := func(ctx context.Context, network, address string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, network, address)
		}
		server := &http.Server{Handler: podman.ModelProxy(modelProxyAllowlist, dial), ReadHeaderTimeout: 10 * time.Second}
		return func(ctx context.Context) error {
			return serveBound(ctx, []bound{{server: server, listener: local.UnixListener, socket: local}})
		}, nil
	}
}
