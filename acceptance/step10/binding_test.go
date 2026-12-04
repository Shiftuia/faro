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
	runtime := configuredContainerRuntime(s)
	deps.AgentRuntime = runtime
	// The one runtime also runs a check run's command; the suite still compiles while worker.Dependencies has no
	// Sandbox, and requireSandbox fails the tests that need one.
	if field := reflect.ValueOf(&deps).Elem().FieldByName("Sandbox"); field.IsValid() &&
		reflect.TypeOf(runtime).AssignableTo(field.Type()) {
		field.Set(reflect.ValueOf(runtime))
	}
	if deps.Runners == nil {
		deps.Runners = map[contract.CLI]worker.Runner{contract.CLISubscription: claudecli.New()}
	}
	return worker.New(deps)
}

// requireSandbox fails a test that runs a check stage while worker.Dependencies has no Sandbox the Podman runtime
// can fill.
func requireSandbox(t *testing.T) {
	t.Helper()
	field, ok := reflect.TypeFor[worker.Dependencies]().FieldByName("Sandbox")
	if !ok || !reflect.TypeFor[*podman.Runtime]().AssignableTo(field.Type) {
		t.Fatal("worker.Dependencies has no Sandbox that *podman.Runtime implements: no check run can execute")
	}
}

func modelProxy(allowed []string, dial func(context.Context, string, string) (net.Conn, error)) http.Handler {
	return podman.ModelProxy(allowed, dial)
}

var pinnedCheckout = prepare.IndependentCheckout(0)
