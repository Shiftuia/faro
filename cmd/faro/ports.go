package main

import (
	"context"
	"errors"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/worker"
)

var errUnbuilt = errors.New("faro: the host ports of the worker are not built")

// unbuilt stands in for the worker's host ports until they exist. The broker
// `none` never admits a run, so nothing reaches them; if something does, the call
// fails instead of dereferencing a missing port.
type unbuilt struct{}

func (unbuilt) StartTransientUnit(context.Context, worker.UnitSpec) error { return errUnbuilt }
func (unbuilt) ListJobs(context.Context) ([]worker.UnitJob, error)        { return nil, errUnbuilt }
func (unbuilt) GetUnit(context.Context, string) (worker.Unit, error) {
	return worker.Unit{}, errUnbuilt
}
func (unbuilt) CancelJob(context.Context, int) error   { return errUnbuilt }
func (unbuilt) StopUnit(context.Context, string) error { return errUnbuilt }

func (unbuilt) Identity() (contract.EventPayloadStageRunStartedProcess, error) {
	return contract.EventPayloadStageRunStartedProcess{}, errUnbuilt
}

func (unbuilt) Run(context.Context, worker.Invocation) (worker.InvocationResult, error) {
	return worker.InvocationResult{}, errUnbuilt
}

func instructionsUnbuilt(context.Context, contract.Job) (string, string, error) {
	return "", "", errUnbuilt
}
