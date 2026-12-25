package ui

import (
	"net/http"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

const schemaWorkTypes = "faro/api-read.v1#/$defs/work_type_list"

// workTypesView is the Pipelines page: one block per loaded work type, or the
// one error of a read that did not become a usable list.
type workTypesView struct {
	Error string
	Rows  []pipelineView
}

type pipelineView struct {
	Name, Summary, Version, Status string
	Open, Total                    int
	Preview                        bool
	// Gates and Outcomes are the details' lists, each empty when the type has none.
	Gates, Outcomes string
	Stages          []stageBox
	// Loops read "from → to ≤max", one per bounded edge to a stage.
	Loops []string
}

// stageBox is one stage of the strip. An agent stage has a role, permissions and Routes; an
// agent-less one has Runs, what it runs ("you" for a human stage). A field with nothing to say is empty and not drawn.
type stageBox struct {
	ID, Role, Permissions, Runs, CPU string
	Routes                           []routeView
}

// routeView is one model the router tries for a stage, on one account. Reason is why that account
// cannot take a run now (its row's state on the screen), empty while it can.
type routeView struct {
	Model, Account, Reason string
	Fallback               bool
}

// workTypes renders /ui/work-types from the work-type read, and the queue and quota reads that own
// the accounts' state.
func (s *server) workTypes(w http.ResponseWriter, r *http.Request) {
	auth := authHeader(r)
	list, fail := fetch[contract.WorkTypeList](r.Context(), s.reads, auth, "/v1/work-types", schemaWorkTypes)
	switch {
	case fail == nil:
		var reads screenReads
		reads.queue, reads.queueFail = fetch[contract.Queue](r.Context(), s.reads, auth, "/v1/queue", schemaQueue)
		reads.quota, reads.quotaFail = fetch[contract.Quota](r.Context(), s.reads, auth, "/v1/quota", schemaQuota)
		s.renderPage(w, r, "work_types.html", buildWorkTypes(list, unusableAccounts(reads)))
	case isAuthFailure(fail.status):
		s.smallStatus(w, r, fail.status)
	default:
		s.renderPage(w, r, "work_types.html", workTypesView{Error: fail.message})
	}
}

// unusableAccounts maps each account the router cannot use now (switched off, signed out or at its
// limit) to the reason it cannot be used; an account whose state is unknown is not in it.
func unusableAccounts(reads screenReads) map[string]string {
	out := map[string]string{}
	if reads.queueFail != nil {
		return out
	}
	now := screenNow(reads)
	for _, a := range reads.queue.Accounts {
		switch v := accountViewOf(a, reads, now); v.Class {
		case "off", "signed-out":
			out[v.ID] = v.State
		case "limit":
			out[v.ID] = "limit reached until " + v.Until.Text
		}
	}
	return out
}

func buildWorkTypes(list contract.WorkTypeList, unusable map[string]string) workTypesView {
	rows := make([]pipelineView, len(list.Items))
	for i, it := range list.Items {
		rows[i] = pipelineView{
			Name: string(it.Name), Summary: it.Summary, Version: itoa(it.Version), Status: string(it.Status),
			Open: it.Tasks.Open, Total: it.Tasks.Total, Preview: it.Status == contract.WorkTypeEntryStatusPreview,
			Outcomes: joinWords(it.TerminalOutcomes),
		}
		var gates []contract.GateKind
		for _, st := range it.Stages {
			rows[i].Stages = append(rows[i].Stages, buildStageBox(st, unusable))
			for _, g := range st.GateKinds {
				if !slices.Contains(gates, g) {
					gates = append(gates, g)
				}
			}
		}
		slices.Sort(gates)
		rows[i].Gates = joinWords(gates)
		for _, e := range it.Edges {
			if e.MaxTraversals != nil && e.To.Stage != nil {
				rows[i].Loops = append(rows[i].Loops, string(e.From)+" → "+string(*e.To.Stage)+" ≤"+itoa(*e.MaxTraversals))
			}
		}
	}
	// Active types come first; the read's name order holds within each group.
	slices.SortStableFunc(rows, func(a, b pipelineView) int {
		if a.Preview == b.Preview {
			return 0
		}
		if a.Preview {
			return 1
		}
		return -1
	})
	return workTypesView{Rows: rows}
}

func buildStageBox(st contract.WorkTypeEntryStage, unusable map[string]string) stageBox {
	b := stageBox{ID: string(st.ID), Permissions: joinWords(st.Permissions)}
	if st.Role != nil {
		b.Role = string(*st.Role)
	}
	switch {
	case st.Kind == contract.StageKindHuman:
		b.Runs = "you"
	case st.Kind == contract.StageKindExecute:
	case st.Kind == contract.StageKindCheck:
		b.Runs = "repo check"
	case st.Kind == contract.StageKindIntegrate:
		b.Runs = "merge"
	case st.DeliverTarget != nil:
		b.Runs = string(*st.DeliverTarget)
	}
	if b.Runs != "" && st.Capacity != nil {
		b.CPU = itoa(st.Capacity.CPUTokens) + " cpu"
	}
	for i, r := range st.Routes {
		b.Routes = append(b.Routes, routeView{
			Model: string(r.Model), Account: string(r.AccountID), Reason: unusable[string(r.AccountID)], Fallback: i > 0,
		})
	}
	return b
}

func joinWords[T ~string](items []T) string {
	words := make([]string, len(items))
	for i, it := range items {
		words[i] = string(it)
	}
	return strings.Join(words, ", ")
}
