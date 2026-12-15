// Package webhook is Faro's signed-webhook Notifier adapter: the agent sink.
// It posts a rendered notify.Message as common.v1 notification JSON, signed
// with an HMAC-SHA256 the receiver can verify independently, and maps the
// answer to the port's failure codes.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/notify"
)

// Notifier posts to one webhook address, signing each post with the secret
// read once at New.
type Notifier struct {
	url    string
	secret []byte
	now    func() time.Time
	client *http.Client
}

// New validates rawURL (an absolute http or https address) and reads
// secretFile once: an owner-only 0600 regular file, never a symlink, holding
// one line, the HMAC key that signs every post. Every Send after is bounded
// by timeout and follows no redirect.
func New(rawURL, secretFile string, timeout time.Duration, now func() time.Time) (*Notifier, error) {
	address, err := url.Parse(rawURL)
	if err != nil || !address.IsAbs() || (address.Scheme != "http" && address.Scheme != "https") || address.Hostname() == "" {
		return nil, fmt.Errorf("adapters/webhook: %q is not an absolute http(s) address with a host", rawURL)
	}
	secret, err := readSecret(secretFile)
	if err != nil {
		return nil, err
	}
	return &Notifier{
		url:    address.String(),
		secret: secret,
		now:    now,
		client: &http.Client{
			Timeout:       timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

// readSecret follows the token file's rules: an existing owner-only 0600
// regular file, never a symlink, holding exactly one line.
func readSecret(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, fmt.Errorf("adapters/webhook: secret_file %s does not exist", path)
	}
	if info.Mode()&os.ModeSymlink != 0 {
		return nil, fmt.Errorf("adapters/webhook: secret_file %s is a symlink", path)
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("adapters/webhook: secret_file %s is not a regular file", path)
	}
	if info.Mode().Perm() != 0o600 {
		return nil, fmt.Errorf("adapters/webhook: secret_file %s must be mode 0600", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("adapters/webhook: secret_file %s cannot be read", path)
	}
	content := strings.TrimSuffix(string(raw), "\n")
	if content == "" || strings.Contains(content, "\n") {
		return nil, fmt.Errorf("adapters/webhook: secret_file %s must hold exactly one line", path)
	}
	return []byte(content), nil
}

// Send posts m as common.v1 notification JSON and maps the receiver's answer
// to the Notifier port's failure codes: 2xx to its empty message id, 400 and
// 413 to rejected, any other status or a transport error to unavailable, the
// deadline to timeout. No error it returns names the secret.
func (n *Notifier) Send(ctx context.Context, m notify.Message) (string, error) {
	body, err := json.Marshal(contract.Notification{
		Schema: "faro.notification.v1", NotificationID: m.ID, Template: m.Kind,
		TaskID: m.TaskID, Seq: m.Seq, GateID: m.GateID, TaskEnd: m.TaskEnd, NotifyRef: m.NotifyRef, Text: m.Title + "\n" + m.Body,
	})
	if err != nil {
		return "", &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeInternal}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.url, bytes.NewReader(body))
	if err != nil {
		return "", &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeInternal}
	}
	timestamp := strconv.FormatInt(n.now().Unix(), 10)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Webhook-Timestamp", timestamp)
	req.Header.Set("X-Webhook-Signature-V2", n.sign(timestamp, body))
	req.Header.Set("X-Request-ID", string(m.ID))
	resp, err := n.client.Do(req)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return "", &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeTimeout}
		}
		return "", &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeUnavailable}
	}
	defer func() { _ = resp.Body.Close() }()
	switch {
	case resp.StatusCode >= 200 && resp.StatusCode < 300:
		return "", nil
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusRequestEntityTooLarge:
		return "", &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeRejected, Detail: fmt.Sprintf("status %d", resp.StatusCode)}
	default:
		return "", &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeUnavailable, Detail: fmt.Sprintf("status %d", resp.StatusCode)}
	}
}

// sign is the lowercase hex HMAC-SHA256 of "<timestamp>.<body>" keyed by the
// secret read at New.
func (n *Notifier) sign(timestamp string, body []byte) string {
	mac := hmac.New(sha256.New, n.secret)
	mac.Write([]byte(timestamp + "."))
	mac.Write(body)
	return hex.EncodeToString(mac.Sum(nil))
}
