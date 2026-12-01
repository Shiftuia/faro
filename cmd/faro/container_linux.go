//go:build linux

package main

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"os"
	"path"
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
// itself uses only for startup sweep and stop (step 10b AC-3, AC-4): the
// daemon never runs an agent turn itself, so its own Runtime needs no
// placement verifier. Broker none never admits a run, so nothing reaches
// either port: the unbuilt stub keeps serve to reads and intake alone,
// exactly as before step 10b.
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
	}
	runtime := podman.New(podman.Settings{
		Image: image, ProxySocket: socket, InstanceID: instance, DeploymentID: deployment,
	})
	return systemd.New(env), runtime, nil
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
// isolation (ADR 0026, step 10b AC-3): the trusted settings it was given
// explicitly, and this process's own verified lease-unit cgroup, read from
// the kernel rather than trusted from any config alone (K-90).
func agentContainerRuntime() (worker.AgentRuntime, error) {
	image := os.Getenv(agentImageEnv)
	if err := verifyAgentImage(image); err != nil {
		return nil, err
	}
	socket := os.Getenv(modelProxySocketEnv)
	if err := verifyModelProxySocket(socket); err != nil {
		return nil, err
	}
	proc := os.DirFS("/proc")
	unitCgroup, err := podman.CurrentCgroup(proc)
	if err != nil || !grantedLeaseUnit(unitCgroup) {
		return nil, fmt.Errorf("faro: no verified lease-unit cgroup placement: %v", err)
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

// grantedLeaseUnit reports a cgroup path whose final component is a faro
// stage-run unit's own name, "faro-R<32 hex>.service" (worker.unitName):
// this process is its unit's main process, so its own cgroup is that unit's,
// never a value a config alone names.
func grantedLeaseUnit(cgroup string) bool {
	if cgroup == "" || cgroup == "/" {
		return false
	}
	_, last := path.Split(cgroup)
	if !strings.HasSuffix(last, ".service") {
		return false
	}
	hex := strings.TrimSuffix(strings.TrimPrefix(last, "faro-R"), ".service")
	return strings.HasPrefix(last, "faro-R") && len(hex) == 32 && isLowerHex(hex)
}

// modelProxyAllowlist is the restricted proxy's exact allowed CONNECT
// targets: the model API and the OAuth token refresh host (Faro status,
// "the restricted proxy carries model API and OAuth refresh traffic").
var modelProxyAllowlist = []string{"api.anthropic.com", "console.anthropic.com"}

// serveModelProxy binds and serves podman.ModelProxy on the configured
// socket: the daemon's own trusted boundary between a container's mounted
// Unix socket and the model API and OAuth hosts, nothing else (step 10b
// AC-2).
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
