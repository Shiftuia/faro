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
		// own lets a client holding submit alone use the route on a task it submitted itself.
		own    bool
		handle write
	}{
		{"POST /v1/tasks", contract.ConfigClientsElemMayElemSubmit, false, createTask(e)},
		{"POST /v1/tasks/{id}/cancel", contract.ConfigClientsElemMayElemControl, true, cancelTask(e)},
		{"POST /v1/tasks/{id}/release", contract.ConfigClientsElemMayElemSubmit, false, releaseTask(e)},
		{"POST /v1/tasks/{id}/labels", contract.ConfigClientsElemMayElemSubmit, false, labelTask(e)},
		{"POST /v1/tasks/{id}/priority", contract.ConfigClientsElemMayElemSubmit, false, prioritizeTask(e)},
		{"POST /v1/tasks/{id}/archive", contract.ConfigClientsElemMayElemSubmit, false, archiveTask(e)},
		{"POST /v1/tasks/{id}/resume", contract.ConfigClientsElemMayElemSubmit, false, resumeTask(e)},
		{"POST /v1/gates/{id}/answer", contract.ConfigClientsElemMayElemAnswerGates, false, answerGate(e)},
		{"POST /v1/switches", contract.ConfigClientsElemMayElemControl, false, setSwitch(e)},
		{"POST /v1/quota/{account}/signed-in", contract.ConfigClientsElemMayElemControl, false, signIn(e)},
		{"POST /v1/maintenance", contract.ConfigClientsElemMayElemControl, false, requestMaintenance(e)},
	}
	mux := http.NewServeMux()
	for _, route := range routes {
		mux.HandleFunc(route.pattern, func(w http.ResponseWriter, r *http.Request) {
			client, ok := caller(r, cfg.Clients)
			if !ok {
				fail(w, r, &engine.Refusal{Code: contract.ErrorCodeUnauthenticated, Detail: "a known bearer token is required"})
				return
			}
			allowed := slices.Contains(client.May, route.may)
			if !allowed && (!route.own || !slices.Contains(client.May, contract.ConfigClientsElemMayElemSubmit)) {
				fail(w, r, &engine.Refusal{Code: contract.ErrorCodeForbidden, Detail: "the client lacks " + string(route.may)})
				return
			}
			if route.pattern == createPattern && isMultipart(r) {
				status, reply, err := createTaskWithInputs(e, cfg.Server.RunRoot)(w, r, client.Actor)
				if err != nil {
					fail(w, r, err)
					return
				}
				respond(w, r, status, reply)
				return
			}
			body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, decode.DefaultMaxMessageBytes))
			if err != nil {
				fail(w, r, invalid(errors.New("the request body is unreadable or too large")))
				return
			}
			id := contract.UUID(r.PathValue("id"))
			if id == "" {
				id = contract.UUID(r.PathValue("account")) // the one route that names an account, not a task
			}
			if strings.HasPrefix(route.pattern, "POST /v1/tasks/{id}/") {
				if id, err = e.ResolveTask(r.Context(), r.PathValue("id")); err != nil {
					fail(w, r, err)
					return
				}
				if !allowed {
					if source, err := e.TaskSource(r.Context(), id); err != nil || source != client.Actor {
						fail(w, r, &engine.Refusal{Code: contract.ErrorCodeForbidden, Detail: "the client lacks " + string(route.may) + " and did not submit this task"})
						return
					}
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

const createPattern = "POST /v1/tasks"

func createTask(e *engine.Engine) write {
	return func(ctx context.Context, actor contract.Actor, _ contract.UUID, body []byte) (int, any, error) {
		spec, submit, err := specOf(body)
		if err != nil {
			return 0, nil, err
		}
		if len(spec.Inputs) > 0 {
			return 0, nil, invalidAt("/inputs", "a spec with input files is sent as multipart/form-data")
		}
		reply, err := e.CreateTask(ctx, actor, spec, submit)
		return intakeStatus(reply), reply, err
	}
}

// specOf decodes a task spec and hashes what the caller sent, before alias expansion or defaults.
func specOf(body []byte) (contract.TaskSpec, contract.SHA256, error) {
	named, err := renameInlineMCP(body)
	if err != nil {
		return contract.TaskSpec{}, "", err
	}
	spec, err := request[contract.TaskSpec]("faro/task-spec.v1", named)
	if err != nil {
		return spec, "", err
	}
	canonical, err := worktype.CanonicalJSON(body)
	if err != nil {
		return spec, "", invalid(err)
	}
	sum := sha256.Sum256(canonical)
	return spec, contract.SHA256(hex.EncodeToString(sum[:])), nil
}

func intakeStatus(reply contract.IntakeResponse) int {
	if reply.Created {
		return http.StatusCreated
	}
	return http.StatusOK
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

func resumeTask(e *engine.Engine) write {
	return func(ctx context.Context, actor contract.Actor, id contract.UUID, body []byte) (int, any, error) {
		req, err := request[contract.ResumeRequest]("faro/api-write.v1#/$defs/resume_request", body)
		if err != nil {
			return 0, nil, err
		}
		reply, err := e.ResumeTask(ctx, actor, id, req)
		return intakeStatus(reply), reply, err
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

// signIn takes the account to sign in as its target.
func signIn(e *engine.Engine) write {
	return func(ctx context.Context, actor contract.Actor, account contract.UUID, body []byte) (int, any, error) {
		req, err := request[contract.SignedInRequest]("faro/api-write.v1#/$defs/signed_in_request", body)
		if err != nil {
			return 0, nil, err
		}
		reply, err := e.SignIn(ctx, actor, contract.Key(account), req)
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

// invalid is the schema_invalid refusal of err, naming each place the message breaks its schema.
func invalid(err error) *engine.Refusal {
	r := &engine.Refusal{Code: contract.ErrorCodeSchemaInvalid, Detail: err.Error()}
	for _, v := range decode.Violations(err) {
		r.Details = append(r.Details, contract.ErrorDetailsElem{Path: v.Path, Keyword: v.Keyword, Message: v.Keyword})
	}
	return r
}

// invalidAt is the schema_invalid refusal of one place in the request.
func invalidAt(path, detail string) *engine.Refusal {
	return &engine.Refusal{Code: contract.ErrorCodeSchemaInvalid, Detail: detail,
		Details: []contract.ErrorDetailsElem{{Path: path, Keyword: "format", Message: detail}}}
}

func fail(w http.ResponseWriter, r *http.Request, err error) {
	var refusal *engine.Refusal
	if !errors.As(err, &refusal) {
		// A caller that left cancels its own request: nobody waits for the answer and nothing failed here.
		if errors.Is(err, context.Canceled) && r.Context().Err() != nil {
			slog.WarnContext(r.Context(), "request abandoned", "path", r.URL.Path)
		} else {
			slog.ErrorContext(r.Context(), "request failed", "path", r.URL.Path, "error", err)
		}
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
	case contract.ErrorCodeSchemaInvalid, contract.ErrorCodeResultSchemaInvalid, contract.ErrorCodeUnknownWorkType, contract.ErrorCodeUnknownRole,
		contract.ErrorCodeRoleIncompatible, contract.ErrorCodeUnknownRepo, contract.ErrorCodeRepoCount,
		contract.ErrorCodeOptionNotAllowed, contract.ErrorCodeWorkdirRefused, contract.ErrorCodeUnknownOption, contract.ErrorCodeRepoContractUnusable,
		contract.ErrorCodeUnknownModel, contract.ErrorCodeModelUnroutable, contract.ErrorCodeUnknownMcpServer:
		return http.StatusUnprocessableEntity
	case contract.ErrorCodeUnknownTask, contract.ErrorCodeNotFound:
		return http.StatusNotFound
	case contract.ErrorCodeIdempotencyConflict, contract.ErrorCodePaused, contract.ErrorCodeInvalidTransition,
		contract.ErrorCodeGateClosed, contract.ErrorCodeWorkTypePreview, contract.ErrorCodeNoClientResult, contract.ErrorCodeNoOutput,
		contract.ErrorCodeWorkTypeUnusable:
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
