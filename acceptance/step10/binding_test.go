package step10_test

import (
	"reflect"
	"testing"

	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/adapters/podman"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
	"github.com/Shiftuia/faro/worker/prepare"
)

func configuredContainerRuntime(s containerSettings) *podman.Runtime {
	return podman.New(podman.Settings{Executable: s.executable, VerifyPlacement: s.verifyPlacement, Environ: s.environ})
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

var pinnedCheckout = prepare.IndependentCheckout(0)
