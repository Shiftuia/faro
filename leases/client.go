package leases

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/hostres/contractv1"
)

const (
	contractHeader = "Hostres-Contract"
	contractMajor  = "1"
	contractSent   = contractMajor + ".0"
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

// codeStatus is the HTTP status hostres.v1 pins to each code faro decides on.
var codeStatus = map[contractv1.ErrorCode]int{
	contractv1.ErrorCodeUnknownSession:    http.StatusNotFound,
	contractv1.ErrorCodeUnknownLease:      http.StatusNotFound,
	contractv1.ErrorCodeInvalidTransition: http.StatusConflict,
	contractv1.ErrorCodeSessionEnded:      http.StatusGone,
	contractv1.ErrorCodeCursorUnknown:     http.StatusGone,
	contractv1.ErrorCodeLeaseReleased:     http.StatusGone,
	contractv1.ErrorCodeLeaseExpired:      http.StatusGone,
	contractv1.ErrorCodeLeaseCancelled:    http.StatusGone,
	contractv1.ErrorCodeLeaseTimedOut:     http.StatusGone,
	contractv1.ErrorCodeLeaseRevoked:      http.StatusGone,
}

// refusal is a decoded error reply of hostres. Only its code and status decide.
type refusal struct {
	status int
	code   contractv1.ErrorCode
}

func (r *refusal) Error() string {
	return "leases: hostres answered " + strconv.Itoa(r.status) + " " + string(r.code)
}

// answered reports whether err is the hostres error reply with this code under
// the status the contract gives it.
func answered(err error, code contractv1.ErrorCode) bool {
	var r *refusal
	return errors.As(err, &r) && r.code == code && r.status == codeStatus[code]
}

// definitive reports whether hostres answered that a retry cannot succeed. A
// transport failure, a timeout, a 5xx or an unreadable reply is not definitive.
func definitive(err error) bool {
	var r *refusal
	return errors.As(err, &r) && r.status >= 400 && r.status < 500 &&
		r.status != http.StatusRequestTimeout && r.status != http.StatusTooManyRequests
}

func (m *Manager) timeout() time.Duration { return time.Duration(m.cfg.TimeoutS) * time.Second }

func (m *Manager) newRequest(ctx context.Context, r request) (*http.Request, error) {
	var body io.Reader
	if r.body != nil {
		raw, err := json.Marshal(r.body)
		if err != nil {
			return nil, fmt.Errorf("leases: encode request: %w", err)
		}
		if _, err := contractv1.Decode(r.bodySchema, raw); err != nil {
			return nil, fmt.Errorf("leases: outbound %s: %w", r.bodySchema, err)
		}
		body = bytes.NewReader(raw)
	}
	target := m.base + r.path
	if len(r.query) > 0 {
		target += "?" + r.query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, r.method, target, body)
	if err != nil {
		return nil, fmt.Errorf("leases: request: %w", err)
	}
	req.Header.Set(contractHeader, contractSent)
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
	if major, _, _ := strings.Cut(resp.Header.Get(contractHeader), "."); major != contractMajor {
		return errors.New("leases: hostres speaks an incompatible contract major")
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return nil
	}
	raw, err := readReply(resp.Body)
	if err != nil {
		return err
	}
	decoded, err := contractv1.DecodeLenient("error.schema.json", raw)
	if err != nil {
		return fmt.Errorf("leases: unreadable %d error reply: %w", resp.StatusCode, err)
	}
	reply, ok := decoded.(*contractv1.ErrorReply)
	if !ok {
		return errors.New("leases: error.schema.json: unexpected decoded type")
	}
	return &refusal{status: resp.StatusCode, code: reply.Code}
}

func readReply(body io.Reader) ([]byte, error) {
	// One byte past the cap lets the decoder refuse an oversized reply.
	return io.ReadAll(io.LimitReader(body, contractv1.DefaultMaxMessageBytes+1))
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
		return nil, nil, fmt.Errorf("leases: %s %s: %w", r.method, r.path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := replyError(resp); err != nil {
		return nil, nil, err
	}
	raw, err := readReply(resp.Body)
	if err != nil {
		return nil, nil, fmt.Errorf("leases: read %s: %w", r.reply, err)
	}
	decoded, err := contractv1.DecodeLenient(r.reply, raw)
	if err != nil {
		return nil, nil, fmt.Errorf("leases: %s: %w", r.reply, err)
	}
	typed, ok := decoded.(*T)
	if !ok {
		return nil, nil, errors.New("leases: " + r.reply + ": unexpected decoded type")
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
		return nil, nil, fmt.Errorf("leases: %s %s: %w", r.method, r.path, err)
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
