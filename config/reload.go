package config

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"

	"github.com/Shiftuia/faro/contract"
)

// takeLive copies the only parts of the configuration a running daemon applies: the routing (accounts,
// the routing table and the review candidates in it), the roles' rw_allowed and the agent-skills ref
// the roles are read at, since a role added on a new commit must be usable. Every other section is
// bound at start into a listener, the database, an adapter, a checkout or a loop, or is read from a
// copy a consumer keeps, so it needs a restart (task 20274): a section added to the schema is
// restart-only until it is named here.
func takeLive(from contract.Config, to *contract.Config) {
	to.Routing, to.Roles, to.AgentSkills.Ref = from.Routing, from.Roles, from.AgentSkills.Ref
}

// Reload is running with the live parts of next, plus the dotted names of the fields outside them
// where next differs from started (the file the process started on, before roots were resolved, so a
// resolved path never reads as a change). A section that is a table is named by its differing keys
// (server.unix_socket), any other by its own name.
func Reload(started, running, next contract.Config) (contract.Config, []string, error) {
	held := started
	takeLive(next, &held)
	was, err := toTree(held)
	if err != nil {
		return contract.Config{}, nil, err
	}
	now, err := toTree(next)
	if err != nil {
		return contract.Config{}, nil, err
	}
	// held differs from next only outside the live parts, so every difference is one to report.
	var changed []string
	// An optional table the file dropped is a key only was holds.
	keys := maps.Clone(now)
	maps.Copy(keys, was)
	for _, key := range slices.Sorted(maps.Keys(keys)) {
		changed = append(changed, diff(key, was[key], now[key])...)
	}
	takeLive(next, &running)
	slices.Sort(changed)
	return running, changed, nil
}

func toTree(cfg contract.Config) (map[string]any, error) {
	raw, err := json.Marshal(cfg)
	if err != nil {
		return nil, err
	}
	var tree map[string]any
	return tree, json.Unmarshal(raw, &tree)
}

func diff(path string, was, now any) []string {
	if reflect.DeepEqual(was, now) {
		return nil
	}
	wasTable, wasOK := was.(map[string]any)
	nowTable, nowOK := now.(map[string]any)
	if !wasOK || !nowOK {
		return []string{path}
	}
	var out []string
	for _, key := range slices.Sorted(maps.Keys(wasTable)) {
		out = append(out, diff(path+"."+key, wasTable[key], nowTable[key])...)
	}
	for _, key := range slices.Sorted(maps.Keys(nowTable)) {
		if _, seen := wasTable[key]; !seen {
			out = append(out, path+"."+key)
		}
	}
	return out
}
