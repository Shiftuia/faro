package step10_test

import (
	"context"
	"net"
	"net/http"

	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/prepare"
)

const productionBinding = true

func containerWorker(s containerSettings, deps worker.Dependencies) *worker.Worker {
	deps.AgentRuntime = podman.New(podman.Settings{
		Executable: s.executable, InstanceID: s.instanceID,
		ProxySocket: s.proxySocket, VerifyPlacement: s.verifyPlacement,
	})
	return worker.New(deps)
}

func modelProxy(allowed []string, dial func(context.Context, string, string) (net.Conn, error)) http.Handler {
	return podman.ModelProxy(allowed, dial)
}

var pinnedCheckout = prepare.IndependentCheckout(0)
