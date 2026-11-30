package hostres

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	wire "github.com/Shiftuia/hostres/contractv1"
)

// request is one call of the pinned hostres.v1 API.
type request struct {
	method, path string
	query        url.Values
	// secret authorizes a session or lease call; empty sends none.
	secret string
	// body, when not nil, must pass the pinned bodySchema before it is sent.
	body       any
	bodySchema string
	// reply names the pinned schema of a successful answer.
	reply string
	// wait is how long hostres may hold the call on top of the configured timeout.
	wait time.Duration
}

// refusal is a decoded error reply of hostres. Only its code and status decide.
type refusal struct {
	status int
	code   wire.ErrorCode
}

func (r *refusal) Error() string {
	return "hostres: hostres answered " + strconv.Itoa(r.status) + " " + string(r.code)
}

// answered reports whether err is the hostres error reply with this code under
// a status the contract gives it.
func answered(err error, code wire.ErrorCode) bool {
	var r *refusal
	return errors.As(err, &r) && r.code == code && slices.Contains(wire.HTTPStatuses(code), r.status)
}

// definitive reports whether hostres answered that a retry cannot succeed. A
// transport failure, a timeout, a 5xx, an unreadable reply or a code under a
// status the contract does not give it is not definitive.
func definitive(err error) bool {
	var r *refusal
	return errors.As(err, &r) && answered(err, r.code) && r.status >= 400 && r.status < 500 &&
		r.status != http.StatusRequestTimeout && r.status != http.StatusTooManyRequests
}

func (m *Manager) timeout() time.Duration { return time.Duration(m.cfg.TimeoutS) * time.Second }

func (m *Manager) newRequest(ctx context.Context, r request) (*http.Request, error) {
	var body io.Reader
	if r.body != nil {
		raw, err := json.Marshal(r.body)
		if err != nil {
			return nil, fmt.Errorf("hostres: encode request: %w", err)
		}
		if _, err := wire.Decode(r.bodySchema, raw); err != nil {
			return nil, fmt.Errorf("hostres: outbound %s: %w", r.bodySchema, err)
		}
		body = bytes.NewReader(raw)
	}
	target := m.base + r.path
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, r.method, target, body)
	if err != nil {
		return nil, fmt.Errorf("hostres: request: %w", err)
	}
	req.Header.Set(wire.VersionHeader, wire.WireVersion)
	if r.body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if r.secret != "" {
		req.Header.Set("Authorization", "Bearer "+r.secret)
	}
	return req, nil
}

// replyError returns nil for a successful answer of this contract major, a
// *refusal for a decoded error reply, and another error for anything else.
func replyError(resp *http.Response) error {
	if major, _, _ := strings.Cut(resp.Header.Get(wire.VersionHeader), "."); major != strconv.Itoa(wire.WireMajor) {
		return errors.New("hostres: hostres speaks an incompatible contract major")
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	raw, err := readReply(resp.Body)
	if err != nil {
		return err
	}
	decoded, err := wire.DecodeLenient("error.schema.json", raw)
	if err != nil {
		return fmt.Errorf("hostres: unreadable %d error reply: %w", resp.StatusCode, err)
	}
	reply, ok := decoded.(*wire.ErrorReply)
	if !ok {
		return errors.New("hostres: error.schema.json: unexpected decoded type")
	}
	return &refusal{status: resp.StatusCode, code: reply.Code}
}

func readReply(body io.Reader) ([]byte, error) {
	// One byte past the cap lets the decoder refuse an oversized reply.
	return io.ReadAll(io.LimitReader(body, wire.DefaultMaxMessageBytes+1))
}

// send performs one bounded call and decodes its reply, ignoring unknown fields.
// It also returns the reply bytes.
func send[T any](ctx context.Context, m *Manager, r request) (*T, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, m.timeout()+r.wait)
	defer cancel()
	req, err := m.newRequest(ctx, r)
	if err != nil {
		return nil, nil, err
	}
	resp, err := m.transport.RoundTrip(req)
	if err != nil {
		return nil, nil, fmt.Errorf("hostres: %s %s: %w", r.method, r.path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := replyError(resp); err != nil {
		return nil, nil, err
	}
	raw, err := readReply(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("hostres: read %s: %w", r.reply, err)
	}
	decoded, err := decodeReply(r.reply, raw)
	if err != nil {
		return nil, nil, fmt.Errorf("hostres: %s: %w", r.reply, err)
	}
	typed, ok := decoded.(*T)
	if !ok {
		return nil, nil, errors.New("hostres: " + r.reply + ": unexpected decoded type")
	}
	return typed, raw, nil
}

// openStream opens a long-lived reply. The configured timeout bounds the answer's
// headers; the body then lasts until ctx ends or the caller closes it.
func (m *Manager) openStream(ctx context.Context, r request) (io.Reader, func(), error) {
	ctx, cancel := context.WithCancel(ctx)
	deadline := time.AfterFunc(m.timeout(), cancel)
	req, err := m.newRequest(ctx, r)
	if err != nil {
		deadline.Stop()
		cancel()
		return nil, nil, err
	}
	resp, err := m.transport.RoundTrip(req)
	if err != nil {
		deadline.Stop()
		cancel()
		return nil, nil, fmt.Errorf("hostres: %s %s: %w", r.method, r.path, err)
	}
	err = replyError(resp)
	if !deadline.Stop() && err == nil {
		err = context.DeadlineExceeded
	}
	if err != nil {
		_ = resp.Body.Close()
		cancel()
		return nil, nil, err
	}
	// A read in progress ends only when the body closes.
	stop := context.AfterFunc(ctx, func() { _ = resp.Body.Close() })
	return resp.Body, func() {
		if stop() {
			_ = resp.Body.Close()
		}
		cancel()
	}, nil
}
