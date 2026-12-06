package ui

import (
	"net/http"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

const schemaWorkTypes = "faro/api-read.v1#/$defs/work_type_list"

// none is shown where a stage has no role, model or permission.
const none = "—"

// workTypesView is the Pipelines page: one row per loaded work type, or the
// one error of a read that did not become a usable list.
type workTypesView struct {
	Error string
	Rows  []workTypeRow
}

type workTypeRow struct {
	Name, Summary, Version, Status string
	Open, Total                    int
	// Circles are the stages in graph order, all neutral: a declaration has no run.
	Circles []circleView
	// Pipeline is the stage ids joined, the pipeline column's sort value: near-identical
	// pipelines sort next to each other.
	Pipeline string
	Loops    []string
	Stages   []stageDetail
}

type stageDetail struct{ ID, Kind, Role, Permissions, Model, Gates string }

// workTypes renders /ui/work-types from the one work-type read.
func (s *server) workTypes(w http.ResponseWriter, r *http.Request) {
	list, fail := fetch[contract.WorkTypeList](r.Context(), s.reads, authHeader(r), "/v1/work-types", schemaWorkTypes)
	switch {
	case fail == nil:
		s.renderPage(w, r, "work_types.html", buildWorkTypes(list))
	case isAuthFailure(fail.status):
		s.smallStatus(w, r, fail.status)
	default:
		s.renderPage(w, r, "work_types.html", workTypesView{Error: fail.message})
	}
}

func buildWorkTypes(list contract.WorkTypeList) workTypesView {
	rows := make([]workTypeRow, len(list.Items))
	for i, it := range list.Items {
		row := workTypeRow{
			Name: string(it.Name), Summary: it.Summary, Version: itoa(it.Version), Status: string(it.Status),
			Open: it.Tasks.Open, Total: it.Tasks.Total,
		}
		ids := make([]string, len(it.Stages))
		for j, st := range it.Stages {
			ids[j] = string(st.ID)
			row.Circles = append(row.Circles, circleView{State: "pending", Title: ids[j], Label: ids[j]})
			row.Stages = append(row.Stages, buildStageDetail(st))
		}
		row.Pipeline = strings.Join(ids, ">")
		for _, e := range it.Edges {
			if e.MaxTraversals != nil && e.To.Stage != nil {
				row.Loops = append(row.Loops, "↺ "+string(e.From)+"→"+string(*e.To.Stage)+" ×"+itoa(*e.MaxTraversals))
			}
		}
		rows[i] = row
	}
	return workTypesView{Rows: rows}
}

func buildStageDetail(st contract.WorkTypeEntryStage) stageDetail {
	d := stageDetail{ID: string(st.ID), Kind: string(st.Kind), Role: none, Permissions: none, Model: none, Gates: none}
	if st.Role != nil {
		d.Role = string(*st.Role)
	}
	if st.Model != nil {
		d.Model = string(*st.Model)
	}
	d.Permissions = joinOrNone(st.Permissions)
	d.Gates = joinOrNone(st.GateKinds)
	return d
}

func joinOrNone[T ~string](items []T) string {
	if len(items) == 0 {
		return none
	}
	words := make([]string, len(items))
	for i, it := range items {
		words[i] = string(it)
	}
	return strings.Join(words, ", ")
}
