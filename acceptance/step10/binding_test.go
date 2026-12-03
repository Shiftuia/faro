package step10_test

import (
	"context"
	"net"
	"net/http"
	"reflect"
	"testing"

	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/prepare"
)

func configuredContainerRuntime(s containerSettings) *podman.Runtime {
	settings := podman.Settings{
		Executable: s.executable, InstanceID: s.instanceID,
		ProxySocket: s.proxySocket, VerifyPlacement: s.verifyPlacement,
	}
	// The pre-implementation suite still compiles while the deployment setting is absent.
	if field := reflect.ValueOf(&settings).Elem().FieldByName("DeploymentID"); field.IsValid() {
		field.SetString(string(s.deploymentID))
	}
	// Likewise the run's own model proxy settings (X-49); requireRunProxySettings
	// fails the tests that need them while they are absent.
	if s.proxyDial != nil {
		setSetting(&settings, "ProxyDial", s.proxyDial)
		setSetting(&settings, "ProxyAllowed", s.proxyAllowed)
	}
	return podman.New(settings)
}

func setSetting(settings *podman.Settings, name string, value any) {
	field := reflect.ValueOf(settings).Elem().FieldByName(name)
	if v := reflect.ValueOf(value); field.IsValid() && v.Type().AssignableTo(field.Type()) {
		field.Set(v)
	}
}

// requireRunProxySettings fails a test whose runtime must serve its run's own
// model proxy, while podman.Settings cannot carry the proxy's dialer and
// allowlist.
func requireRunProxySettings(t *testing.T) {
	t.Helper()
	settings := reflect.TypeFor[podman.Settings]()
	dial, hasDial := settings.FieldByName("ProxyDial")
	allowed, hasAllowed := settings.FieldByName("ProxyAllowed")
	if !hasDial || !hasAllowed ||
		dial.Type != reflect.TypeFor[func(context.Context, string, string) (net.Conn, error)]() ||
		allowed.Type != reflect.TypeFor[[]string]() {
		t.Fatal("podman.Settings has no ProxyDial func(ctx, network, address) (net.Conn, error) and ProxyAllowed []string: " +
			"the payload cannot serve its run's own model proxy")
	}
}

func containerWorker(s containerSettings, deps worker.Dependencies) *worker.Worker {
	deps.AgentRuntime = configuredContainerRuntime(s)
	if deps.Runners == nil {
		deps.Runners = map[contract.CLI]worker.Runner{contract.CLISubscription: claudecli.New()}
	}
	return worker.New(deps)
}

func modelProxy(allowed []string, dial func(context.Context, string, string) (net.Conn, error)) http.Handler {
	return podman.ModelProxy(allowed, dial)
}

var pinnedCheckout = prepare.IndependentCheckout(0)
