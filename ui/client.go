package ui

import (
	"bytes"
	"context"
	"net/http"
	"strconv"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
)

// Schema keys of the reads this screen makes, registered in contract/decode.
const (
	schemaHealth     = "faro/api-read.v1#/$defs/health"
	schemaQueue      = "faro/api-read.v1#/$defs/queue"
	schemaNodes      = "faro/api-read.v1#/$defs/nodes"
	schemaQuota      = "faro/api-read.v1#/$defs/quota"
	schemaTaskList   = "faro/api-read.v1#/$defs/task_list"
	schemaTaskDetail = "faro/api-read.v1#/$defs/task_detail"
	schemaError      = "faro/api-write.v1#/$defs/error"
)

// unknownFormat is shown for a read whose answer the strict decoder refuses.
const unknownFormat = "Faro answered in a format this page does not know"

// readFailure is a read that did not become a usable document: either the
// backing API refused it, or its answer is one the strict decoder refuses.
type readFailure struct {
	status  int
	message string
}

// capture is an in-process http.ResponseWriter that keeps what the read
// handler wrote, never touching a socket.
type capture struct {
	status int
	header http.Header
	body   bytes.Buffer
}

func newCapture() *capture { return &capture{status: http.StatusOK, header: make(http.Header)} }

func (c *capture) Header() http.Header { return c.header }

func (c *capture) Write(p []byte) (int, error) { return c.body.Write(p) }

func (c *capture) WriteHeader(status int) { c.status = status }

// get issues one in-process GET of path against reads, carrying ctx and the
// caller's own Authorization header, and reports its status and body. Every
// read goes through here: once the caller has left, none is made.
func get(ctx context.Context, reads http.Handler, authorization []string, path string) (int, []byte) {
	if ctx.Err() != nil {
		return http.StatusInternalServerError, nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, path, nil)
	if err != nil {
		return http.StatusInternalServerError, nil
	}
	if len(authorization) > 0 {
		req.Header["Authorization"] = authorization
	}
	rec := newCapture()
	reads.ServeHTTP(rec, req)
	return rec.status, rec.body.Bytes()
}

// decodeAs strictly decodes body against schema into T, the way every read
// answer not already shaped is read: contract/decode is the only entry point
// for bytes from the API, even taken in-process.
func decodeAs[T any](schema string, body []byte) (T, bool) {
	var zero T
	v, err := decode.Decode(schema, body)
	if err != nil {
		return zero, false
	}
	typed, ok := v.(*T)
	if !ok {
		return zero, false
	}
	return *typed, true
}

// fetch reads one document of type T from path, decoded against schema. A
// non-200 answer or one the strict decoder refuses is a readFailure; nothing
// else ever reaches the caller.
func fetch[T any](ctx context.Context, reads http.Handler, authorization []string, path, schema string) (T, *readFailure) {
	status, body := get(ctx, reads, authorization, path)
	if status == http.StatusOK {
		if v, ok := decodeAs[T](schema, body); ok {
			return v, nil
		}
		var zero T
		return zero, &readFailure{status: status, message: unknownFormat}
	}
	var zero T
	return zero, &readFailure{status: status, message: errorMessage(status, body)}
}

// errorMessage names a failed read's typed error code and HTTP status, the
// way the owner is shown it; a body the strict decoder also refuses falls
// back to the status alone.
func errorMessage(status int, body []byte) string {
	text := strconv.Itoa(status)
	if e, ok := decodeAs[contract.Error](schemaError, body); ok {
		return string(e.Code) + " (" + text + "): " + e.Message
	}
	return "http " + text
}
