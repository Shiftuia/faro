package main

import (
	"context"
	"errors"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

var errUnbuilt = errors.New("faro: the host ports of the worker are not built")

// unbuilt stands in for the worker's service manager until it exists. The broker
// `none` never admits a run, so nothing reaches it; if something does, the call
// fails instead of dereferencing a missing port.
type unbuilt struct{}

func (unbuilt) StartTransientUnit(context.Context, worker.UnitSpec) error { return errUnbuilt }
func (unbuilt) ListJobs(context.Context) ([]worker.UnitJob, error)        { return nil, errUnbuilt }
func (unbuilt) GetUnit(context.Context, string) (worker.Unit, error) {
	return worker.Unit{}, errUnbuilt
}
func (unbuilt) CancelJob(context.Context, int) error   { return errUnbuilt }
func (unbuilt) StopUnit(context.Context, string) error { return errUnbuilt }

func instructionsUnbuilt(context.Context, contract.Job) (string, string, error) {
	return "", "", errUnbuilt
}
