// Package decode holds faro's strict schema-driven decoder registry.
//
// Decode, DecodeWithLimit, DecodeReader, DecodeReaderWithLimit, DecodeReadAnswer, and Decoders
// are the only supported wire entry points for faro messages. The generated model types live in the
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

// boundedDecoder decodes one message of at most maxBytes; history marks a document Faro stored
// in the past (DecodeHistory).
type boundedDecoder func(data []byte, maxBytes int, history bool) (any, error)

func makeBoundedDecoder[T any](schemaKey string) boundedDecoder {
	return func(data []byte, maxBytes int, history bool) (any, error) {
		sch, ok := compiledSchemas[schemaKey]
		if !ok {
			return nil, boundError(fmt.Errorf("unknown schema %s", quoteErrorSegment(schemaKey)))
		}
		v, err := decodeWithSchema[T](sch, data, maxBytes, history)
		if err != nil {
			return nil, err
		}
		return v, nil
	}
}

var staticDecoders = map[string]boundedDecoder{
	// Root object schemas (18)
	"faro/command.v1":               makeBoundedDecoder[contract.CommandRecord]("faro/command.v1"),
	"faro/config.v1":                makeBoundedDecoder[contract.Config]("faro/config.v1"),
	"faro/delivery.v2":              makeBoundedDecoder[contract.DeliveryResult]("faro/delivery.v2"),
	"faro/event.v1":                 makeBoundedDecoder[contract.EventRecord]("faro/event.v1"),
	"faro/gate.v1":                  makeBoundedDecoder[contract.GateRecord]("faro/gate.v1"),
	"faro/job.v1":                   makeBoundedDecoder[contract.Job]("faro/job.v1"),
	"faro/mcp-registry.v1":          makeBoundedDecoder[contract.McpRegistry]("faro/mcp-registry.v1"),
	"faro/model-catalog.v1":         makeBoundedDecoder[contract.ModelCatalog]("faro/model-catalog.v1"),
	"faro/repo-contract.v1":         makeBoundedDecoder[contract.RepoContract]("faro/repo-contract.v1"),
	"faro/result.check.v1":          makeBoundedDecoder[contract.CheckResult]("faro/result.check.v1"),
	"faro/result.integrate.v4":      makeBoundedDecoder[contract.IntegrateResult]("faro/result.integrate.v4"),
	"faro/result.protected-edit.v1": makeBoundedDecoder[contract.ProtectedEditResult]("faro/result.protected-edit.v1"),
	"faro/run-manifest.v1":          makeBoundedDecoder[contract.RunManifest]("faro/run-manifest.v1"),
	"faro/stage-run.v1":             makeBoundedDecoder[contract.StageRunRecord]("faro/stage-run.v1"),
	"faro/task-spec.v1":             makeBoundedDecoder[contract.TaskSpec]("faro/task-spec.v1"),
	"faro/transcript.v1":            makeBoundedDecoder[contract.TranscriptV1JSON]("faro/transcript.v1"),
	"faro/work-type.v2":             makeBoundedDecoder[contract.WorkType]("faro/work-type.v2"),

	// api-read.v1 $defs (14)
	"faro/api-read.v1#/$defs/events_page":         makeBoundedDecoder[contract.EventsPage]("faro/api-read.v1#/$defs/events_page"),
	"faro/api-read.v1#/$defs/health":              makeBoundedDecoder[contract.Health]("faro/api-read.v1#/$defs/health"),
	"faro/api-read.v1#/$defs/insight":             makeBoundedDecoder[contract.Insight]("faro/api-read.v1#/$defs/insight"),
	"faro/api-read.v1#/$defs/maintenance_command": makeBoundedDecoder[contract.MaintenanceCommand]("faro/api-read.v1#/$defs/maintenance_command"),
	"faro/api-read.v1#/$defs/mcp_list":            makeBoundedDecoder[contract.McpList]("faro/api-read.v1#/$defs/mcp_list"),
	"faro/api-read.v1#/$defs/model_list":          makeBoundedDecoder[contract.ModelList]("faro/api-read.v1#/$defs/model_list"),
	"faro/api-read.v1#/$defs/nodes":               makeBoundedDecoder[contract.Nodes]("faro/api-read.v1#/$defs/nodes"),
	"faro/api-read.v1#/$defs/queue":               makeBoundedDecoder[contract.Queue]("faro/api-read.v1#/$defs/queue"),
	"faro/api-read.v1#/$defs/quota":               makeBoundedDecoder[contract.Quota]("faro/api-read.v1#/$defs/quota"),
	"faro/api-read.v1#/$defs/switch_list":         makeBoundedDecoder[contract.SwitchList]("faro/api-read.v1#/$defs/switch_list"),
	"faro/api-read.v1#/$defs/task_detail":         makeBoundedDecoder[contract.TaskDetail]("faro/api-read.v1#/$defs/task_detail"),
	"faro/api-read.v1#/$defs/task_list":           makeBoundedDecoder[contract.TaskList]("faro/api-read.v1#/$defs/task_list"),
	"faro/api-read.v1#/$defs/task_result":         makeBoundedDecoder[contract.TaskResult]("faro/api-read.v1#/$defs/task_result"),
	"faro/api-read.v1#/$defs/work_type_list":      makeBoundedDecoder[contract.WorkTypeList]("faro/api-read.v1#/$defs/work_type_list"),

	// api-write.v1 $defs (11)
	"faro/api-write.v1#/$defs/accepted":            makeBoundedDecoder[contract.Accepted]("faro/api-write.v1#/$defs/accepted"),
	"faro/api-write.v1#/$defs/cancel_request":      makeBoundedDecoder[contract.CancelRequest]("faro/api-write.v1#/$defs/cancel_request"),
	"faro/api-write.v1#/$defs/error":               makeBoundedDecoder[contract.Error]("faro/api-write.v1#/$defs/error"),
	"faro/api-write.v1#/$defs/intake_response":     makeBoundedDecoder[contract.IntakeResponse]("faro/api-write.v1#/$defs/intake_response"),
	"faro/api-write.v1#/$defs/maintenance_request": makeBoundedDecoder[contract.MaintenanceRequest]("faro/api-write.v1#/$defs/maintenance_request"),
	"faro/api-write.v1#/$defs/signed_in_request":   makeBoundedDecoder[contract.SignedInRequest]("faro/api-write.v1#/$defs/signed_in_request"),
	"faro/api-write.v1#/$defs/switch_request":      makeBoundedDecoder[contract.SwitchRequest]("faro/api-write.v1#/$defs/switch_request"),
	"faro/api-write.v1#/$defs/release_request":     makeBoundedDecoder[contract.ReleaseRequest]("faro/api-write.v1#/$defs/release_request"),
	"faro/api-write.v1#/$defs/labels_request":      makeBoundedDecoder[contract.LabelsRequest]("faro/api-write.v1#/$defs/labels_request"),
	"faro/api-write.v1#/$defs/priority_request":    makeBoundedDecoder[contract.PriorityRequest]("faro/api-write.v1#/$defs/priority_request"),
	"faro/api-write.v1#/$defs/archive_request":     makeBoundedDecoder[contract.ArchiveRequest]("faro/api-write.v1#/$defs/archive_request"),
	"faro/api-write.v1#/$defs/resume_request":      makeBoundedDecoder[contract.ResumeRequest]("faro/api-write.v1#/$defs/resume_request"),

	// gate.v1 $defs (1)
	"faro/gate.v1#/$defs/answer_request": makeBoundedDecoder[contract.AnswerRequest]("faro/gate.v1#/$defs/answer_request"),

	// common.v1 broker observation (1)
	"faro/common.v1#/$defs/broker_observation": makeBoundedDecoder[contract.BrokerObservation]("faro/common.v1#/$defs/broker_observation"),

	// common.v1 notification, the agent sink's webhook body (1)
	"faro/common.v1#/$defs/notification": makeBoundedDecoder[contract.Notification]("faro/common.v1#/$defs/notification"),
}

func buildBoundedDecoders() map[string]boundedDecoder {
	out := make(map[string]boundedDecoder, len(staticDecoders)+len(generatedPayloadDecoders))
	maps.Copy(out, staticDecoders)
	for k, v := range generatedPayloadDecoders {
		if _, dup := out[k]; dup {
			panic(fmt.Sprintf("contract/decode: duplicate schema key %q", k))
		}
		out[k] = v
	}
	return out
}

var boundedDecoders = buildBoundedDecoders()

func registeredKeys() []string {
	return slices.Sorted(maps.Keys(boundedDecoders))
}

// Decoders maps each registry key to its strict decoder (cap DefaultMaxMessageBytes).
var Decoders = func() map[string]func([]byte) (any, error) {
	out := make(map[string]func([]byte) (any, error), len(boundedDecoders))
	for key, dec := range boundedDecoders {
		out[key] = func(data []byte) (any, error) { return dec(data, DefaultMaxMessageBytes, false) }
	}
	return out
}()

// Object strictly parses one JSON object of at most DefaultMaxMessageBytes whose
// schema is checked later, numbers kept as written: what an open envelope
// carries, such as the body of a stage result.
func Object(data []byte) (map[string]any, error) {
	out, err := parseStrictObject(data, DefaultMaxMessageBytes)
	if err != nil {
		return nil, boundError(err)
	}
	return out, nil
}

// Decode strictly validates and decodes a faro message against schema using DefaultMaxMessageBytes.
func Decode(schema string, data []byte) (any, error) {
	return DecodeWithLimit(schema, data, DefaultMaxMessageBytes)
}

// DecodeWithLimit decodes with a cap of min(maxBytes, DefaultMaxMessageBytes); maxBytes <= 0 means the default.
// An unknown key is an error.
func DecodeWithLimit(schema string, data []byte, maxBytes int) (any, error) {
	if dec, ok := boundedDecoders[schema]; ok {
		return dec(data, clampMaxBytes(maxBytes), false)
	}
	return nil, boundError(fmt.Errorf("unknown schema %s", quoteErrorSegment(schema)))
}

// MaxReadAnswerBytes is the byte budget of one /v1 read answer, shared by the
// server and the read client. An answer gathers many messages, each of them under
// DefaultMaxMessageBytes, so it has a ceiling of its own.
const MaxReadAnswerBytes = 64 << 20

// readAnswers are the schemas a /v1 read answers with.
var readAnswers = map[string]bool{
	"faro/api-read.v1#/$defs/events_page":         true,
	"faro/api-read.v1#/$defs/health":              true,
	"faro/api-read.v1#/$defs/insight":             true,
	"faro/api-read.v1#/$defs/maintenance_command": true,
	"faro/api-read.v1#/$defs/mcp_list":            true,
	"faro/api-read.v1#/$defs/nodes":               true,
	"faro/api-read.v1#/$defs/queue":               true,
	"faro/api-read.v1#/$defs/quota":               true,
	"faro/api-read.v1#/$defs/switch_list":         true,
	"faro/api-read.v1#/$defs/task_detail":         true,
	"faro/api-read.v1#/$defs/task_list":           true,
	"faro/api-read.v1#/$defs/task_result":         true,
	"faro/api-read.v1#/$defs/work_type_list":      true,
	"faro/stage-run.v1":                           true,
}

// DecodeReadAnswer strictly decodes the answer of a /v1 read, of at most
// MaxReadAnswerBytes. Any other schema is refused, so no inbound message gets the
// larger budget.
func DecodeReadAnswer(schema string, data []byte) (any, error) {
	dec, ok := boundedDecoders[schema]
	if !ok || !readAnswers[schema] {
		return nil, boundError(fmt.Errorf("no read answer has schema %s", quoteErrorSegment(schema)))
	}
	return dec(data, MaxReadAnswerBytes, false)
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
		return nil, boundError(fmt.Errorf("unknown schema %s", quoteErrorSegment(schema)))
	}
	limit := clampMaxBytes(maxBytes)
	data, err := readBounded(r, limit)
	if err != nil {
		return nil, boundError(err)
	}
	return dec(data, limit, false)
}
