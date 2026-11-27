// Package decode holds faro's strict schema-driven decoder registry.
//
// Decode, DecodeWithLimit, DecodeReader, DecodeReaderWithLimit, and Decoders are the only
// supported wire entry points for faro messages. The generated model types live in the
// validator-free leaf package contract and must not be decoded directly from untrusted bytes
// with json.Unmarshal.
package decode

import (
	"fmt"
	"io"
	"maps"
	"slices"

	"github.com/Shiftuia/faro/contract"
)

type boundedDecoder func(data []byte, maxBytes int) (any, error)

func makeBoundedDecoder[T any](schemaKey string) boundedDecoder {
	return func(data []byte, maxBytes int) (any, error) {
		sch, ok := compiledSchemas[schemaKey]
		if !ok {
			return nil, boundError(fmt.Errorf("unknown schema %q", truncateValue(schemaKey)))
		}
		v, err := decodeWithSchema[T](sch, data, maxBytes)
		if err != nil {
			return nil, err
		}
		return v, nil
	}
}

var boundedDecoders = map[string]boundedDecoder{
	// Root object schemas (12)
	"faro/command.v1":         makeBoundedDecoder[contract.CommandRecord]("faro/command.v1"),
	"faro/config.v1":          makeBoundedDecoder[contract.Config]("faro/config.v1"),
	"faro/delivery.v1":        makeBoundedDecoder[contract.DeliveryResult]("faro/delivery.v1"),
	"faro/event.v1":           makeBoundedDecoder[contract.EventRecord]("faro/event.v1"),
	"faro/gate.v1":            makeBoundedDecoder[contract.GateRecord]("faro/gate.v1"),
	"faro/job.v1":             makeBoundedDecoder[contract.Job]("faro/job.v1"),
	"faro/repo-contract.v1":   makeBoundedDecoder[contract.RepoContract]("faro/repo-contract.v1"),
	"faro/result.research.v1": makeBoundedDecoder[contract.ResultResearch]("faro/result.research.v1"),
	"faro/run-manifest.v1":    makeBoundedDecoder[contract.RunManifest]("faro/run-manifest.v1"),
	"faro/stage-run.v1":       makeBoundedDecoder[contract.StageRunRecord]("faro/stage-run.v1"),
	"faro/task-spec.v1":       makeBoundedDecoder[contract.TaskSpec]("faro/task-spec.v1"),
	"faro/work-type.v1":       makeBoundedDecoder[contract.WorkType]("faro/work-type.v1"),

	// api-read.v1 $defs (6)
	"faro/api-read.v1#/$defs/events_page": makeBoundedDecoder[contract.EventsPage]("faro/api-read.v1#/$defs/events_page"),
	"faro/api-read.v1#/$defs/health":      makeBoundedDecoder[contract.Health]("faro/api-read.v1#/$defs/health"),
	"faro/api-read.v1#/$defs/insight":     makeBoundedDecoder[contract.Insight]("faro/api-read.v1#/$defs/insight"),
	"faro/api-read.v1#/$defs/queue":       makeBoundedDecoder[contract.Queue]("faro/api-read.v1#/$defs/queue"),
	"faro/api-read.v1#/$defs/task_detail": makeBoundedDecoder[contract.TaskDetail]("faro/api-read.v1#/$defs/task_detail"),
	"faro/api-read.v1#/$defs/task_list":   makeBoundedDecoder[contract.TaskList]("faro/api-read.v1#/$defs/task_list"),

	// api-write.v1 $defs (5)
	"faro/api-write.v1#/$defs/accepted":        makeBoundedDecoder[contract.Accepted]("faro/api-write.v1#/$defs/accepted"),
	"faro/api-write.v1#/$defs/cancel_request":  makeBoundedDecoder[contract.CancelRequest]("faro/api-write.v1#/$defs/cancel_request"),
	"faro/api-write.v1#/$defs/error":           makeBoundedDecoder[contract.Error]("faro/api-write.v1#/$defs/error"),
	"faro/api-write.v1#/$defs/intake_response": makeBoundedDecoder[contract.IntakeResponse]("faro/api-write.v1#/$defs/intake_response"),
	"faro/api-write.v1#/$defs/switch_request":  makeBoundedDecoder[contract.SwitchRequest]("faro/api-write.v1#/$defs/switch_request"),

	// gate.v1 $defs (1)
	"faro/gate.v1#/$defs/answer_request": makeBoundedDecoder[contract.AnswerRequest]("faro/gate.v1#/$defs/answer_request"),

	// common.v1 hostres request and projections (5)
	"faro/common.v1#/$defs/hostres_event_ref":     makeBoundedDecoder[contract.HostresEventRef]("faro/common.v1#/$defs/hostres_event_ref"),
	"faro/common.v1#/$defs/hostres_lease":         makeBoundedDecoder[contract.HostresLease]("faro/common.v1#/$defs/hostres_lease"),
	"faro/common.v1#/$defs/hostres_lease_ref":     makeBoundedDecoder[contract.HostresLeaseRef]("faro/common.v1#/$defs/hostres_lease_ref"),
	"faro/common.v1#/$defs/hostres_lease_request": makeBoundedDecoder[contract.HostresLeaseRequest]("faro/common.v1#/$defs/hostres_lease_request"),
	"faro/common.v1#/$defs/hostres_wait":          makeBoundedDecoder[contract.HostresWait]("faro/common.v1#/$defs/hostres_wait"),

	// event.v1 payloads (19)
	"faro/event.v1#/$defs/payload/alert_cleared":            makeBoundedDecoder[contract.EventPayloadAlertCleared]("faro/event.v1#/$defs/payload/alert_cleared"),
	"faro/event.v1#/$defs/payload/alert_raised":             makeBoundedDecoder[contract.EventPayloadAlertRaised]("faro/event.v1#/$defs/payload/alert_raised"),
	"faro/event.v1#/$defs/payload/command_finished":         makeBoundedDecoder[contract.EventPayloadCommandFinished]("faro/event.v1#/$defs/payload/command_finished"),
	"faro/event.v1#/$defs/payload/config_applied":           makeBoundedDecoder[contract.EventPayloadConfigApplied]("faro/event.v1#/$defs/payload/config_applied"),
	"faro/event.v1#/$defs/payload/event_rejected":           makeBoundedDecoder[contract.EventPayloadEventRejected]("faro/event.v1#/$defs/payload/event_rejected"),
	"faro/event.v1#/$defs/payload/gate_answered":            makeBoundedDecoder[contract.EventPayloadGateAnswered]("faro/event.v1#/$defs/payload/gate_answered"),
	"faro/event.v1#/$defs/payload/gate_closed":              makeBoundedDecoder[contract.EventPayloadGateClosed]("faro/event.v1#/$defs/payload/gate_closed"),
	"faro/event.v1#/$defs/payload/gate_opened":              makeBoundedDecoder[contract.EventPayloadGateOpened]("faro/event.v1#/$defs/payload/gate_opened"),
	"faro/event.v1#/$defs/payload/hostres_event_imported":   makeBoundedDecoder[contract.EventPayloadHostresEventImported]("faro/event.v1#/$defs/payload/hostres_event_imported"),
	"faro/event.v1#/$defs/payload/stage_run_admitted":       makeBoundedDecoder[contract.EventPayloadStageRunAdmitted]("faro/event.v1#/$defs/payload/stage_run_admitted"),
	"faro/event.v1#/$defs/payload/stage_run_created":        makeBoundedDecoder[contract.EventPayloadStageRunCreated]("faro/event.v1#/$defs/payload/stage_run_created"),
	"faro/event.v1#/$defs/payload/stage_run_ended":          makeBoundedDecoder[contract.EventPayloadStageRunEnded]("faro/event.v1#/$defs/payload/stage_run_ended"),
	"faro/event.v1#/$defs/payload/stage_run_lease_observed": makeBoundedDecoder[contract.EventPayloadStageRunLeaseObserved]("faro/event.v1#/$defs/payload/stage_run_lease_observed"),
	"faro/event.v1#/$defs/payload/stage_run_started":        makeBoundedDecoder[contract.EventPayloadStageRunStarted]("faro/event.v1#/$defs/payload/stage_run_started"),
	"faro/event.v1#/$defs/payload/switch_set":               makeBoundedDecoder[contract.EventPayloadSwitchSet]("faro/event.v1#/$defs/payload/switch_set"),
	"faro/event.v1#/$defs/payload/task_cancelled":           makeBoundedDecoder[contract.EventPayloadTaskCancelled]("faro/event.v1#/$defs/payload/task_cancelled"),
	"faro/event.v1#/$defs/payload/task_claimed":             makeBoundedDecoder[contract.EventPayloadTaskClaimed]("faro/event.v1#/$defs/payload/task_claimed"),
	"faro/event.v1#/$defs/payload/task_state_changed":       makeBoundedDecoder[contract.EventPayloadTaskStateChanged]("faro/event.v1#/$defs/payload/task_state_changed"),
	"faro/event.v1#/$defs/payload/task_submitted":           makeBoundedDecoder[contract.EventPayloadTaskSubmitted]("faro/event.v1#/$defs/payload/task_submitted"),

	// command.v1 payloads (4)
	"faro/command.v1#/$defs/payload/run_maintenance":   makeBoundedDecoder[contract.CommandPayloadRunMaintenance]("faro/command.v1#/$defs/payload/run_maintenance"),
	"faro/command.v1#/$defs/payload/send_notification": makeBoundedDecoder[contract.CommandPayloadSendNotification]("faro/command.v1#/$defs/payload/send_notification"),
	"faro/command.v1#/$defs/payload/start_job":         makeBoundedDecoder[contract.CommandPayloadStartJob]("faro/command.v1#/$defs/payload/start_job"),
	"faro/command.v1#/$defs/payload/stop_job":          makeBoundedDecoder[contract.CommandPayloadStopJob]("faro/command.v1#/$defs/payload/stop_job"),
}

func registeredKeys() []string {
	return slices.Sorted(maps.Keys(boundedDecoders))
}

// Decoders maps each registry key to its strict decoder (cap DefaultMaxMessageBytes).
var Decoders = func() map[string]func([]byte) (any, error) {
	out := make(map[string]func([]byte) (any, error), len(boundedDecoders))
	for key, dec := range boundedDecoders {
		out[key] = func(data []byte) (any, error) { return dec(data, DefaultMaxMessageBytes) }
	}
	return out
}()

// Decode strictly validates and decodes a faro message against schema using DefaultMaxMessageBytes.
func Decode(schema string, data []byte) (any, error) {
	return DecodeWithLimit(schema, data, DefaultMaxMessageBytes)
}

// DecodeWithLimit decodes with a cap of min(maxBytes, DefaultMaxMessageBytes); maxBytes <= 0 means the default.
// An unknown key is an error.
func DecodeWithLimit(schema string, data []byte, maxBytes int) (any, error) {
	if dec, ok := boundedDecoders[schema]; ok {
		return dec(data, maxBytes)
	}
	return nil, boundError(fmt.Errorf("unknown schema %q", truncateValue(schema)))
}

// DecodeReader strictly validates and decodes one faro message from r using DefaultMaxMessageBytes
// without buffering past the cap.
func DecodeReader(schema string, r io.Reader) (any, error) {
	return DecodeReaderWithLimit(schema, r, DefaultMaxMessageBytes)
}

// DecodeReaderWithLimit strictly validates and decodes one faro message from r, reading through
// a bounded reader capped at min(maxBytes, DefaultMaxMessageBytes).
func DecodeReaderWithLimit(schema string, r io.Reader, maxBytes int) (any, error) {
	dec, ok := boundedDecoders[schema]
	if !ok {
		return nil, boundError(fmt.Errorf("unknown schema %q", truncateValue(schema)))
	}
	data, err := readBounded(r, clampMaxBytes(maxBytes))
	if err != nil {
		return nil, boundError(err)
	}
	return dec(data, maxBytes)
}
