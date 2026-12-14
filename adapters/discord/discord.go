// Package discord is Faro's one Notifier adapter: it posts a rendered
// notify.Message to a chat webhook and maps the answer to the port's failure
// codes.
package discord

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/notify"
)

// Notifier posts to one webhook address, read once at New.
type Notifier struct {
	url    string
	client *http.Client
}

// New reads the webhook address from webhookURLFile once: one absolute http
// or https URL, a trailing newline allowed. Every Send after is bounded by
// timeout and follows no redirect.
func New(webhookURLFile string, timeout time.Duration) (*Notifier, error) {
	data, err := os.ReadFile(webhookURLFile)
	if err != nil {
		return nil, fmt.Errorf("adapters/discord: read %s: %w", webhookURLFile, err)
	}
	raw := strings.TrimSuffix(string(data), "\n")
	if raw == "" || strings.ContainsAny(raw, "\n\r") {
		return nil, fmt.Errorf("adapters/discord: %s does not hold one webhook address", webhookURLFile)
	}
	address, err := url.Parse(raw)
	if err != nil || !address.IsAbs() || (address.Scheme != "http" && address.Scheme != "https") {
		return nil, fmt.Errorf("adapters/discord: %s does not hold an absolute http(s) webhook address", webhookURLFile)
	}
	query := address.Query()
	query.Set("wait", "true")
	address.RawQuery = query.Encode()
	return &Notifier{
		url: address.String(),
		client: &http.Client{
			Timeout:       timeout,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

type postBody struct {
	Content         string          `json:"content"`
	AllowedMentions allowedMentions `json:"allowed_mentions"`
}

type allowedMentions struct {
	Parse []string `json:"parse"`
}

// Send posts m and maps the webhook's answer to the Notifier port's failure
// codes: 2xx to its message id, 400 and 413 to rejected, any other status or
// a transport error to unavailable, the deadline to timeout. No error it
// returns names the webhook address.
func (n *Notifier) Send(ctx context.Context, m notify.Message) (string, error) {
	content := m.Body
	if m.Title != "" {
		content = m.Title + "\n" + m.Body
	}
	body, err := json.Marshal(postBody{
		Content:         content,
		AllowedMentions: allowedMentions{Parse: []string{}},
	})
	if err != nil {
		return "", &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeInternal}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.url, bytes.NewReader(body))
	if err != nil {
		return "", &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeInternal}
	}
	req.Header.Set("Content-Type", "application/json")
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
		var decoded struct {
			ID string `json:"id"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&decoded)
		return decoded.ID, nil
	case resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusRequestEntityTooLarge:
		return "", &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeRejected, Detail: fmt.Sprintf("status %d", resp.StatusCode)}
	default:
		return "", &notify.Failure{Code: contract.EventPayloadCommandFinishedErrorCodeUnavailable, Detail: fmt.Sprintf("status %d", resp.StatusCode)}
	}
}
