package main

import (
	"fmt"
	"os"
	"slices"

	"github.com/Shiftuia/faro/adapters/agycli"
	"github.com/Shiftuia/faro/adapters/claudecli"
	"github.com/Shiftuia/faro/adapters/codexcli"
	"github.com/Shiftuia/faro/adapters/opencodecli"
	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/pricing"
	"github.com/Shiftuia/faro/core/quota"
	"github.com/Shiftuia/faro/transcripts"
	"github.com/Shiftuia/faro/worker"
)

// buildRunners is the payload's one registry of Runner adapters by route cli
// (ADR 0030), for both faro serve and faro worker exec.
func buildRunners() map[contract.CLI]worker.Runner {
	return map[contract.CLI]worker.Runner{
		contract.CLISubscription: claudecli.New(),
		contract.CLICodex:        codexcli.New(),
		contract.CLIAgy:          buildAgyRunner(),
		contract.CLIOpencode:     opencodecli.New(),
	}
}

// buildAgyRunner is the agy runner with the usage lookup of the agy FARO_AGY names, none without
// one.
func buildAgyRunner() *agycli.Runner {
	if path := os.Getenv(agyEnv); path != "" {
		return agycli.NewWithUsage(agycli.NewUsageProbeAt(path))
	}
	return agycli.New()
}

// buildNormalizers is the registry of transcript normalizers by route cli: one adapter per CLI that has one,
// beside its runner (ADR 0035). A CLI with no entry has its transcripts kept native only.
func buildNormalizers() map[contract.CLI]transcripts.Normalizer {
	return map[contract.CLI]transcripts.Normalizer{
		contract.CLISubscription: claudecli.Normalizer{},
		contract.CLICodex:        codexcli.Normalizer{},
		contract.CLIAgy:          agycli.Normalizer{},
	}
}

// buildUsageProbers is the registry of the CLIs that can report an account's usage without a model turn. A CLI
// with no entry keeps its turn observations alone.
func buildUsageProbers() map[contract.CLI]quota.Prober {
	return map[contract.CLI]quota.Prober{contract.CLIAgy: agycli.NewUsageProbe()}
}

// checkRunners refuses at startup an account whose cli names no runner in
// runners, and validates every other account's token file, a disabled one
// included, through that runner (ADR 0029, ADR 0030), and its mcp_home where it
// names one (ADR 0038), before this process opens its database or any listener.
// The error never names the token value.
func checkRunners(cfg contract.Config, runners map[contract.CLI]worker.Runner) error {
	for i, a := range cfg.Routing.Accounts {
		runner, ok := runners[a.CLI]
		if !ok {
			return fmt.Errorf("config: routing.accounts[%d].cli: no runner for %q", i, a.CLI)
		}
		if _, err := runner.Secrets(string(a.TokenFile)); err != nil {
			return fmt.Errorf("config: routing.accounts[%d].token_file: %w", i, err)
		}
		if a.McpHome != nil {
			if err := worker.CheckMCPHome(string(*a.McpHome)); err != nil {
				return fmt.Errorf("config: routing.accounts[%d].mcp_home: %w", i, err)
			}
		}
	}
	return nil
}

// checkRouteFamilies refuses a routing candidate of a model outside the families its CLI's runner serves. A model
// the catalog does not hold has no family to show, so a runner that serves some alone refuses it too.
func checkRouteFamilies(cfg contract.Config, models pricing.Catalog, runners map[contract.CLI]worker.Runner) error {
	for i, row := range cfg.Routing.Table {
		for _, c := range row.Candidates {
			limited, ok := runners[c.CLI].(worker.FamilyRunner)
			if !ok {
				continue
			}
			served := limited.ServesFamilies()
			family, known := models.Family(c.Model)
			if known && slices.Contains(served, family) {
				continue
			}
			is := "is not in the model catalog"
			if known {
				is = fmt.Sprintf("is of family %q", family)
			}
			return fmt.Errorf("config: routing.table[%d] candidate cli %q model %q %s; the cli serves families %q",
				i, c.CLI, c.Model, is, served)
		}
	}
	return nil
}
