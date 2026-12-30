package main

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/Shiftuia/faro/config"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/mcp"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/dispatch"
	"github.com/Shiftuia/faro/roles"
	"github.com/Shiftuia/faro/worker"
)

// validated is everything serve's own pre-database checks resolve, so serve runs them once and
// carries the result into the daemon it starts; faro config validate runs the same checks alone
// and keeps none of it.
type validated struct {
	cfg          contract.Config
	types        []config.WorkType
	catalog      pricing.Catalog
	registry     mcp.Registry
	runners      map[contract.CLI]worker.Runner
	sinks        dispatch.Sinks
	systemd      worker.Systemd
	agentRuntime worker.AgentRuntime
	executable   string
}

// validateServe runs, in order, every check faro serve makes before opening its database: load,
// runners, the MCP registry, deliverers, stage needs, the listener, the notifier, roles and their skills at the pin, the broker
// choice, host ports, the hostres executable, the image probes and the own executable. It takes
// no lock and creates no directory, database, broker connection or listener; a missing image is
// probed only when cfg configures a broker, as serve does.
func validateServe(ctx context.Context, path string, data []byte) (validated, error) {
	return validateServeAs(ctx, path, data, nil)
}

// validateServeAs is validateServe where merge, when not nil, replaces the decoded file before
// anything is checked against it, the loader's own checks included: a reload passes the merge of
// the running configuration and the file's live parts, so what is validated is what the daemon
// will run.
func validateServeAs(ctx context.Context, path string, data []byte, merge func(contract.Config) (contract.Config, error)) (validated, error) {
	cfg, types, err := config.LoadDataWithTypesAs(path, data, merge)
	if err != nil {
		return validated{}, &codedError{codeSchemaInvalid, err}
	}
	catalog, err := loadCatalog(cfg)
	if err != nil {
		return validated{}, &codedError{codeSchemaInvalid, err}
	}
	if err := config.CheckRouteEfforts(cfg, catalog); err != nil {
		return validated{}, &codedError{codeSchemaInvalid, err}
	}
	runners := buildRunners()
	if err := checkRunners(cfg, runners); err != nil {
		return validated{}, &codedError{codeSchemaInvalid, err}
	}
	if err := checkRouteFamilies(cfg, catalog, runners); err != nil {
		return validated{}, &codedError{codeSchemaInvalid, err}
	}
	registry, err := loadMCPRegistry(cfg, runners)
	if err != nil {
		return validated{}, &codedError{codeSchemaInvalid, err}
	}
	deliverers, err := buildDeliverers()
	if err != nil {
		return validated{}, &codedError{codeSchemaInvalid, err}
	}
	if err := checkStageNeeds(cfg, types, deliverers); err != nil {
		return validated{}, &codedError{codeSchemaInvalid, err}
	}
	if err := checkPlaintextListen(cfg); err != nil {
		return validated{}, err
	}
	// The one read of each sink's secret, before anything else here writes: a webhook_url_file
	// or secret_file replaced after this check cannot split what was validated from what is
	// dispatched through.
	chatNotifier, err := buildNotifier(cfg)
	if err != nil {
		return validated{}, err
	}
	agentNotifier, err := buildAgentNotifier(cfg)
	if err != nil {
		return validated{}, err
	}
	// Roles are agent-skills' and move with main: only that the clone resolves the ref is the owner's to
	// get right before start, read-only and offline; each role is judged when a task takes it.
	if err := roles.CheckRef(ctx, cfg); err != nil {
		return validated{}, &codedError{codeSchemaInvalid, err}
	}
	if cfg.Broker != contract.ConfigBrokerNone && cfg.Broker != contract.ConfigBrokerHostres {
		return validated{}, errors.New("faro: cannot serve with broker " + string(cfg.Broker) +
			": only none and hostres are built")
	}
	systemdPort, agentRuntime, err := hostPorts(cfg)
	if err != nil {
		return validated{}, err
	}
	if err := checkHostresExecutable(cfg, systemdPort); err != nil {
		return validated{}, err
	}
	if err := checkConfiguredImages(ctx, cfg); err != nil {
		return validated{}, err
	}
	executable, err := resolveOwnExecutable()
	if err != nil {
		return validated{}, err
	}
	return validated{
		cfg: cfg, types: types, catalog: catalog, registry: registry, runners: runners, sinks: dispatch.Sinks{Chat: chatNotifier, Agent: agentNotifier},
		systemd: systemdPort, agentRuntime: agentRuntime, executable: executable,
	}, nil
}

// loadCatalog reads the model catalog the configuration names; none named is the empty catalog, whose every
// estimate is null and names its model unresolved.
func loadCatalog(cfg contract.Config) (pricing.Catalog, error) {
	if cfg.ModelCatalogFile == nil {
		return pricing.Catalog{}, nil
	}
	return config.LoadModelCatalog(string(*cfg.ModelCatalogFile))
}

// runConfigValidate is faro config validate [path]: path, else FARO_CONFIG, else serve's default.
// It prints ok and exits 0 when serve would start on this config, or serve's own refusal on
// stderr and exits 1; it takes no lock and writes nothing. It runs readServerPaths before
// validateServe, in serve's own order, so a malformed file or a bad server path refuses with
// serve's exact message instead of one validateServe would form differently.
func runConfigValidate(args []string) int {
	if len(args) > 1 {
		printHelp(os.Stderr)
		return 2
	}
	path := ""
	if len(args) == 1 {
		path = args[0]
	}
	if path == "" {
		var err error
		path, err = configPath()
		if err != nil {
			_, _ = fmt.Fprintln(os.Stderr, err)
			return 1
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "faro: read %s: %v\n", path, err)
		return 1
	}
	if _, err := readServerPaths(path, data); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	if _, err := validateServe(context.Background(), path, data); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err.Error())
		return 1
	}
	_, _ = fmt.Fprintln(os.Stdout, "ok")
	return 0
}
