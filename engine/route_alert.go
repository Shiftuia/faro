package engine

import (
	"context"
	"fmt"
	"strings"
	"unicode"

	"github.com/Shiftuia/faro/contract"
)

// routeSubject names the (cli, model) pair one route_incompatible alert is about.
func routeSubject(cli contract.CLI, model contract.Key) string {
	return string(cli) + "/" + string(model)
}

// watchRoute runs in the transaction of an accepted end: a refused route raises the one alert of its (cli, model),
// and a success of the pair clears it. It switches nothing off; the retry ladder handles the run.
func (w *writer) watchRoute(ctx context.Context, route *contract.Route, ended contract.EventPayloadStageRunEnded) error {
	if route == nil {
		return nil
	}
	subject := routeSubject(route.CLI, route.Model)
	switch {
	case ended.State == contract.TerminalStageRunStateSucceeded:
		return w.clearAlert(ctx, contract.AlertKindRouteIncompatible, subject)
	case ended.State == contract.TerminalStageRunStateFailed && ended.Failure != nil &&
		ended.Failure.Class == contract.FailureClassRouteIncompatible:
		detail := routeDetail(route, ended.Failure.Detail)
		return w.raiseAlert(ctx, contract.AlertKindRouteIncompatible, subject, &detail)
	}
	return nil
}

// routeDetail says which account and effort were refused, and the CLI's own words, on one line: core/ops refuses a
// control character, and a refused raise would lose the alert without a trace.
func routeDetail(route *contract.Route, said *string) string {
	detail := "account " + string(route.AccountID) + ", effort " + string(route.Effort)
	if said != nil && *said != "" {
		detail += ": " + *said
	}
	return strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, detail)
}

// clearRetiredRoutes clears the alert of each pair no routing candidate of the configuration in force names: such a
// pair never succeeds again to clear it, and no API does.
func (w *writer) clearRetiredRoutes(ctx context.Context) error {
	routed := map[string]bool{}
	for _, row := range w.cfg.Routing.Table {
		for _, c := range row.Candidates {
			routed[routeSubject(c.CLI, c.Model)] = true
		}
	}
	rows, err := w.q.OpenAlerts(ctx)
	if err != nil {
		return fmt.Errorf("engine: open alerts: %w", err)
	}
	for _, r := range rows {
		if r.Kind != string(contract.AlertKindRouteIncompatible) || routed[r.Subject] {
			continue
		}
		if err := w.clearAlert(ctx, contract.AlertKindRouteIncompatible, r.Subject); err != nil {
			return err
		}
	}
	return nil
}
