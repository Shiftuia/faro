package step10_test

import (
	"context"
	"net"
	"net/http"
	"reflect"

	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/worker"
)

func configuredContainerRuntime(s containerSettings) *podman.Runtime {
	settings := podman.Settings{
		Executable: s.executable, Image: s.image, InstanceID: s.instanceID,
		ProxySocket: s.proxySocket, VerifyPlacement: s.verifyPlacement,
	}
	// The pre-implementation suite still compiles while the deployment setting is absent.
	if field := reflect.ValueOf(&settings).Elem().FieldByName("DeploymentID"); field.IsValid() {
		field.SetString(string(s.deploymentID))
	}
	return podman.New(settings)
}

func containerWorker(s containerSettings, deps worker.Dependencies) *worker.Worker {
	deps.AgentRuntime = configuredContainerRuntime(s)
	return worker.New(deps)
}

func modelProxy(allowed []string, dial func(context.Context, string, string) (net.Conn, error)) http.Handler {
	return podman.ModelProxy(allowed, dial)
}

var pinnedCheckout = worker.IndependentCheckout(0)
