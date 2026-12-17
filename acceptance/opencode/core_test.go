package opencode_test

import (
	"slices"
	"testing"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/task"
)

// Pinned pure-core signatures from the design note:
//   - task.CandidatesWithin(cands []contract.Candidate, ceiling *contract.DataUse) (within, above []contract.Candidate)
//   - task.JointDataUse(ceilings []*contract.DataUse) *contract.DataUse
//   - task.LimitResetsAt(cfg contract.Config, route *contract.Route, failure *contract.EventPayloadStageRunEndedFailure, endedAt time.Time) *contract.Timestamp

func du(v contract.DataUse) *contract.DataUse { return &v }

func cand(model string, d *contract.DataUse) contract.Candidate {
	cli := contract.CLISubscription
	if d != nil {
		cli = contract.CLIOpencode
	}
	return contract.Candidate{CLI: cli, Model: contract.Key(model), Effort: contract.EffortHigh, DataUse: d}
}

func candModels(cs []contract.Candidate) []string {
	out := make([]string, 0, len(cs))
	for _, c := range cs {
		out = append(out, string(c.Model))
	}
	return out
}

// AC-2: CandidatesWithin splits candidates into those within ceiling and those above, preserving
// declaration order. Absent data_use (paid) is always within; order is none < retains < trains.
func TestCandidatesWithinEnforcesDataUseOrder(t *testing.T) {
	all := []contract.Candidate{
		cand("m-trains", du(contract.DataUseTrains)),
		cand("m-retains", du(contract.DataUseRetains)),
		cand("m-none", du(contract.DataUseNone)),
		cand("m-paid", nil),
	}
	for _, tc := range []struct {
		name    string
		ceiling *contract.DataUse
		within  []string
		above   []string
	}{
		{"nil-paid-only", nil, []string{"m-paid"}, []string{"m-trains", "m-retains", "m-none"}},
		{"none", du(contract.DataUseNone), []string{"m-none", "m-paid"}, []string{"m-trains", "m-retains"}},
		{"retains", du(contract.DataUseRetains), []string{"m-retains", "m-none", "m-paid"}, []string{"m-trains"}},
		{"trains", du(contract.DataUseTrains), []string{"m-trains", "m-retains", "m-none", "m-paid"}, []string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			within, above := task.CandidatesWithin(all, tc.ceiling)
			if got := candModels(within); !slices.Equal(got, tc.within) {
				t.Errorf("within = %q, want %q", got, tc.within)
			}
			if got := candModels(above); !slices.Equal(got, tc.above) {
				t.Errorf("above = %q, want %q", got, tc.above)
			}
		})
	}
}

// AC-2: JointDataUse reduces per-repo ceilings to the strictest one; empty and any nil fail closed
// to nil (paid routes only).
func TestJointDataUsePicksStrictestCeiling(t *testing.T) {
	for _, tc := range []struct {
		name     string
		ceilings []*contract.DataUse
		want     *contract.DataUse
	}{
		{"empty", nil, nil},
		{"single-nil", []*contract.DataUse{nil}, nil},
		{"single-none", []*contract.DataUse{du(contract.DataUseNone)}, du(contract.DataUseNone)},
		{"single-trains", []*contract.DataUse{du(contract.DataUseTrains)}, du(contract.DataUseTrains)},
		{"none-and-trains", []*contract.DataUse{du(contract.DataUseTrains), du(contract.DataUseNone)}, du(contract.DataUseNone)},
		{"retains-and-trains", []*contract.DataUse{du(contract.DataUseTrains), du(contract.DataUseRetains)}, du(contract.DataUseRetains)},
		{"none-and-nil", []*contract.DataUse{du(contract.DataUseNone), nil}, nil},
		{"nil-and-trains", []*contract.DataUse{nil, du(contract.DataUseTrains)}, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := task.JointDataUse(tc.ceilings)
			switch {
			case tc.want == nil && got != nil:
				t.Errorf("JointDataUse = %q, want nil", *got)
			case tc.want != nil && (got == nil || *got != *tc.want):
				t.Errorf("JointDataUse = %v, want %q", got, *tc.want)
			}
		})
	}
}

// AC-3: LimitResetsAt returns the failure's stated resets_at when present, else endedAt plus the
// account's limit_reset_after_min, else nil.
func TestLimitResetsAtAppliesAccountDefaultWindow(t *testing.T) {
	mins := 180
	cfg := contract.Config{
		Routing: contract.ConfigRouting{
			Accounts: []contract.Account{
				{ID: "oc-default", CLI: contract.CLIOpencode, Enabled: true, LimitResetAfterMin: &mins},
				{ID: "oc-plain", CLI: contract.CLIOpencode, Enabled: true},
			},
		},
	}
	endedAt := time.Date(2026, 12, 17, 10, 0, 0, 0, time.UTC)
	stated := contract.Timestamp("2026-12-18T00:00:00Z")
	routeDefault := &contract.Route{AccountID: "oc-default", CLI: contract.CLIOpencode, Model: freeModel, Effort: contract.EffortHigh}
	routePlain := &contract.Route{AccountID: "oc-plain", CLI: contract.CLIOpencode, Model: freeModel, Effort: contract.EffortHigh}
	routeUnknown := &contract.Route{AccountID: "ghost", CLI: contract.CLIOpencode, Model: freeModel, Effort: contract.EffortHigh}

	for _, tc := range []struct {
		name    string
		route   *contract.Route
		failure *contract.EventPayloadStageRunEndedFailure
		want    string
	}{
		{"stated-wins", routeDefault, &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassLimit, ResetsAt: &stated}, "2026-12-18T00:00:00Z"},
		{"default-window", routeDefault, &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassLimit}, "2026-12-17T13:00:00Z"},
		{"no-default-window", routePlain, &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassLimit}, ""},
		{"unknown-account", routeUnknown, &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassLimit}, ""},
		{"nil-route", nil, &contract.EventPayloadStageRunEndedFailure{Class: contract.FailureClassLimit}, ""},
		{"nil-failure", routeDefault, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := task.LimitResetsAt(cfg, tc.route, tc.failure, endedAt)
			if tc.want == "" {
				if got != nil {
					t.Errorf("LimitResetsAt = %q, want nil", *got)
				}
				return
			}
			if got == nil {
				t.Fatalf("LimitResetsAt = nil, want %s", tc.want)
			}
			gotT, err := time.Parse(time.RFC3339Nano, string(*got))
			must(t, err)
			wantT, err := time.Parse(time.RFC3339Nano, tc.want)
			must(t, err)
			if !gotT.Equal(wantT) {
				t.Errorf("LimitResetsAt = %s, want %s", *got, tc.want)
			}
		})
	}
}

// AC-2: task.CheckRole refuses a role whose default_model declares data_use so a role default can
// never dead-end a repo without a ceiling.
func TestCheckRoleRefusesDefaultModelWithDataUse(t *testing.T) {
	cfg := contract.Config{
		Routing: contract.ConfigRouting{
			Accounts: []contract.Account{
				{ID: "sub-a", CLI: contract.CLISubscription, Enabled: true},
				{ID: "oc-a", CLI: contract.CLIOpencode, Enabled: true},
			},
		},
	}
	ro := []contract.Permission{contract.PermissionRo}
	roles := map[string]contract.RoleBridge{
		"paid-default": {
			PermissionCeiling: ro,
			WorkTypes:         []contract.Key{"research"},
			DefaultModel:      &contract.Candidate{CLI: contract.CLISubscription, Model: "primary-model", Effort: contract.EffortHigh},
		},
		"free-default": {
			PermissionCeiling: ro,
			WorkTypes:         []contract.Key{"research"},
			DefaultModel:      &contract.Candidate{CLI: contract.CLIOpencode, Model: freeModel, Effort: contract.EffortHigh, DataUse: du(contract.DataUseNone)},
		},
	}
	if got := task.CheckRole(cfg, roles, "paid-default", "research"); got != nil {
		t.Errorf("paid default_model refused: %+v", got)
	}
	ref := task.CheckRole(cfg, roles, "free-default", "research")
	if ref == nil || ref.Code != contract.ErrorCodeRoleIncompatible {
		t.Errorf("free default_model = %+v, want role_incompatible refusal", ref)
	}
}
