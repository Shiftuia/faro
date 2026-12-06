// Package api serves Faro's /v1 HTTP interface.
package api

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/engine"
	"github.com/Shiftuia/faro/worktype"
)

// write handles one authorized request body and returns the reply with its status.
type write func(ctx context.Context, actor contract.Actor, id contract.UUID, body []byte) (int, any, error)

// NewWriteHandler serves the writes. A caller is the configured client whose
// token digest matches its bearer token; the actor comes from that client alone.
// Each request is authenticated, authorized and schema-validated before the engine
// looks up its idempotency key.
func NewWriteHandler(e *engine.Engine, cfg contract.Config) http.Handler {
	routes := []struct {
		pattern string
		may     contract.ConfigClientsElemMayElem
		handle  write
	}{
		{"POST /v1/tasks", contract.ConfigClientsElemMayElemSubmit, createTask(e)},
		{"POST /v1/tasks/{id}/cancel", contract.ConfigClientsElemMayElemControl, cancelTask(e)},
		{"POST /v1/tasks/{id}/release", contract.ConfigClientsElemMayElemSubmit, releaseTask(e)},
		{"POST /v1/tasks/{id}/labels", contract.ConfigClientsElemMayElemSubmit, labelTask(e)},
		{"POST /v1/tasks/{id}/priority", contract.ConfigClientsElemMayElemSubmit, prioritizeTask(e)},
		{"POST /v1/tasks/{id}/archive", contract.ConfigClientsElemMayElemSubmit, archiveTask(e)},
		{"POST /v1/gates/{id}/answer", contract.ConfigClientsElemMayElemAnswerGates, answerGate(e)},
		{"POST /v1/switches", contract.ConfigClientsElemMayElemControl, setSwitch(e)},
		{"POST /v1/maintenance", contract.ConfigClientsElemMayElemControl, requestMaintenance(e)},
	}
	mux := http.NewServeMux()
	for _, route := range routes {
		mux.HandleFunc(route.pattern, func(w http.ResponseWriter, r *http.Request) {
			client, ok := caller(r, cfg.Clients)
			if !ok {
				fail(w, r, &engine.Refusal{Code: contract.ErrorCodeUnauthenticated, Detail: "a known bearer token is required"})
				return
			}
			if !slices.Contains(client.May, route.may) {
				fail(w, r, &engine.Refusal{Code: contract.ErrorCodeForbidden, Detail: "the client lacks " + string(route.may)})
				return
			}
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, decode.DefaultMaxMessageBytes))
			if err != nil {
				fail(w, r, invalid(errors.New("the request body is unreadable or too large")))
				return
			}
			id := contract.UUID(r.PathValue("id"))
			if strings.HasPrefix(route.pattern, "POST /v1/tasks/{id}/") {
				if id, err = e.ResolveTask(r.Context(), r.PathValue("id")); err != nil {
					fail(w, r, err)
					return
				}
			}
			status, reply, err := route.handle(r.Context(), client.Actor, id, body)
			if err != nil {
				fail(w, r, err)
				return
			}
			respond(w, r, status, reply)
		})
	}
	return mux
}

func createTask(e *engine.Engine) write {
	return func(ctx context.Context, actor contract.Actor, _ contract.UUID, body []byte) (int, any, error) {
		spec, err := request[contract.TaskSpec]("faro/task-spec.v1", body)
		if err != nil {
			return 0, nil, err
		}
		// The hash covers what the caller sent, before alias expansion or defaults.
		canonical, err := worktype.CanonicalJSON(body)
		if err != nil {
			return 0, nil, invalid(err)
		}
		sum := sha256.Sum256(canonical)
		reply, err := e.CreateTask(ctx, actor, spec, contract.SHA256(hex.EncodeToString(sum[:])))
		status := http.StatusOK
		if reply.Created {
			status = http.StatusCreated
		}
		return status, reply, err
	}
}

func cancelTask(e *engine.Engine) write {
	return func(ctx context.Context, actor contract.Actor, id contract.UUID, body []byte) (int, any, error) {
		req, err := request[contract.CancelRequest]("faro/api-write.v1#/$defs/cancel_request", body)
		if err != nil {
			return 0, nil, err
		}
		reply, err := e.CancelTask(ctx, actor, id, req)
		return http.StatusOK, reply, err
	}
}

func releaseTask(e *engine.Engine) write {
	return func(ctx context.Context, actor contract.Actor, id contract.UUID, body []byte) (int, any, error) {
		req, err := request[contract.ReleaseRequest]("faro/api-write.v1#/$defs/release_request", body)
		if err != nil {
			return 0, nil, err
		}
		reply, err := e.ReleaseTask(ctx, actor, id, req)
		return http.StatusOK, reply, err
	}
}

func labelTask(e *engine.Engine) write {
	return func(ctx context.Context, actor contract.Actor, id contract.UUID, body []byte) (int, any, error) {
		req, err := request[contract.LabelsRequest]("faro/api-write.v1#/$defs/labels_request", body)
		if err != nil {
			return 0, nil, err
		}
		reply, err := e.LabelTask(ctx, actor, id, req)
		return http.StatusOK, reply, err
	}
}

func prioritizeTask(e *engine.Engine) write {
	return func(ctx context.Context, actor contract.Actor, id contract.UUID, body []byte) (int, any, error) {
		req, err := request[contract.PriorityRequest]("faro/api-write.v1#/$defs/priority_request", body)
		if err != nil {
			return 0, nil, err
		}
		reply, err := e.PrioritizeTask(ctx, actor, id, req)
		return http.StatusOK, reply, err
	}
}

func archiveTask(e *engine.Engine) write {
	return func(ctx context.Context, actor contract.Actor, id contract.UUID, body []byte) (int, any, error) {
		req, err := request[contract.ArchiveRequest]("faro/api-write.v1#/$defs/archive_request", body)
		if err != nil {
			return 0, nil, err
		}
		reply, err := e.ArchiveTask(ctx, actor, id, req)
		return http.StatusOK, reply, err
	}
}

func answerGate(e *engine.Engine) write {
	return func(ctx context.Context, actor contract.Actor, id contract.UUID, body []byte) (int, any, error) {
		req, err := request[contract.AnswerRequest]("faro/gate.v1#/$defs/answer_request", body)
		if err != nil {
			return 0, nil, err
		}
		reply, err := e.AnswerGate(ctx, actor, id, req)
		return http.StatusOK, reply, err
	}
}

func setSwitch(e *engine.Engine) write {
	return func(ctx context.Context, actor contract.Actor, _ contract.UUID, body []byte) (int, any, error) {
		req, err := request[contract.SwitchRequest]("faro/api-write.v1#/$defs/switch_request", body)
		if err != nil {
			return 0, nil, err
		}
		reply, err := e.SetSwitch(ctx, actor, req)
		return http.StatusOK, reply, err
	}
}

func requestMaintenance(e *engine.Engine) write {
	return func(ctx context.Context, actor contract.Actor, _ contract.UUID, body []byte) (int, any, error) {
		req, err := request[contract.MaintenanceRequest]("faro/api-write.v1#/$defs/maintenance_request", body)
		if err != nil {
			return 0, nil, err
		}
		doc, reused, err := e.RequestMaintenance(ctx, actor, req.Kind)
		if err != nil {
			return 0, nil, err
		}
		status := http.StatusCreated
		if reused {
			status = http.StatusOK
		}
		return status, doc, nil
	}
}

func authenticate(clients []contract.ConfigClientsElem, header string) (contract.ConfigClientsElem, bool) {
	token, ok := strings.CutPrefix(header, "Bearer ")
	if !ok || token == "" {
		return contract.ConfigClientsElem{}, false
	}
	sum := sha256.Sum256([]byte(token))
	digest := []byte(hex.EncodeToString(sum[:]))
	for _, c := range clients {
		if subtle.ConstantTimeCompare(digest, []byte(c.TokenSHA256)) == 1 {
			return c, true
		}
	}
	return contract.ConfigClientsElem{}, false
}

func request[T any](schema string, body []byte) (T, error) {
	var zero T
	v, err := decode.Decode(schema, body)
	if err != nil {
		return zero, invalid(err)
	}
	typed, ok := v.(*T)
	if !ok {
		return zero, errors.New("api: " + schema + ": unexpected decoded type")
	}
	return *typed, nil
}

func invalid(err error) *engine.Refusal {
	return &engine.Refusal{Code: contract.ErrorCodeSchemaInvalid, Detail: err.Error()}
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var refusal *engine.Refusal
	if !errors.As(err, &refusal) {
		slog.ErrorContext(r.Context(), "write failed", "path", r.URL.Path, "error", err)
		refusal = &engine.Refusal{Code: contract.ErrorCodeInternal, Detail: "internal error"}
	}
	details := refusal.Details
	if details == nil {
		details = []contract.ErrorDetailsElem{}
	}
	respond(w, r, status(refusal.Code), contract.Error{
		Schema:  "faro.api.v1.error",
		Code:    refusal.Code,
		Message: refusal.Detail,
		Details: details,
	})
}

// status is api-write.v1 error's x-faro-http-status table.
func status(code contract.ErrorCode) int {
	switch code {
	case contract.ErrorCodeSchemaInvalid, contract.ErrorCodeUnknownWorkType, contract.ErrorCodeUnknownRole,
		contract.ErrorCodeRoleIncompatible, contract.ErrorCodeUnknownRepo, contract.ErrorCodeRepoCount,
		contract.ErrorCodeOptionNotAllowed, contract.ErrorCodeUnknownOption:
		return http.StatusUnprocessableEntity
	case contract.ErrorCodeUnknownTask, contract.ErrorCodeNotFound:
		return http.StatusNotFound
	case contract.ErrorCodeIdempotencyConflict, contract.ErrorCodePaused, contract.ErrorCodeInvalidTransition,
		contract.ErrorCodeGateClosed, contract.ErrorCodeWorkTypePreview:
		return http.StatusConflict
	case contract.ErrorCodeNotAllowedActor, contract.ErrorCodeForbidden:
		return http.StatusForbidden
	case contract.ErrorCodeUnauthenticated:
		return http.StatusUnauthorized
	case contract.ErrorCodeInternal:
		return http.StatusInternalServerError
	default:
		return http.StatusInternalServerError
	}
}

func respond(w http.ResponseWriter, r *http.Request, code int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		slog.WarnContext(r.Context(), "reply not written", "path", r.URL.Path, "error", err)
	}
}
