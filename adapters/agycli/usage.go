package agycli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/contract/decode"
	"github.com/Shiftuia/faro/core/quota"
)

const (
	// usageTimeout bounds one probe: the CLI makes one HTTPS call, so a slower one is unreachable.
	usageTimeout = 30 * time.Second
	// usageMaxBytes bounds what a probe reads from the CLI's stdout.
	usageMaxBytes = 1 << 20
)

// UsageRunner runs `agy usage --json` under env and returns its stdout. An error is a CLI that did not run or did not
// finish.
type UsageRunner func(ctx context.Context, env []string) ([]byte, error)

// UsageProbe reports an account's usage windows from `agy usage --json`, which asks the service without a model
// turn. It is the one adapter behind core's quota.Prober for agy: if the CLI changes or is replaced, only this file
// and its capture change.
type UsageProbe struct{ run UsageRunner }

var _ quota.Prober = (*UsageProbe)(nil)

// Path is the agy on this process's PATH, for a process that hands it to NewUsageProbeAt in another.
func Path() (string, error) { return exec.LookPath(binary) }

// NewUsageProbe is a UsageProbe that runs the agy on the daemon's PATH.
func NewUsageProbe() *UsageProbe { return NewUsageProbeAt(binary) }

// NewUsageProbeAt is a UsageProbe that runs the agy at path, for a process whose own PATH may hold
// none.
func NewUsageProbeAt(path string) *UsageProbe {
	return &UsageProbe{run: func(ctx context.Context, env []string) ([]byte, error) { return execUsage(ctx, path, env) }}
}

func execUsage(ctx context.Context, path string, env []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, usageTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "usage", "--json")
	cmd.Env = env
	cmd.WaitDelay = time.Second
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	out, readErr := io.ReadAll(io.LimitReader(pipe, usageMaxBytes+1))
	if len(out) > usageMaxBytes {
		cancel()
		readErr = errors.New("output over the cap")
	}
	if err := cmd.Wait(); err != nil {
		return nil, err
	}
	return out, readErr
}

// usageReply is the part of the CLI's answer that is read: free text in it is never kept.
type usageReply struct {
	Status  string `json:"status"`
	Command *struct {
		Data *struct {
			Groups []struct {
				Buckets []usageBucket `json:"buckets"`
			} `json:"groups"`
		} `json:"data"`
	} `json:"command"`
}

type usageBucket struct {
	ID                string   `json:"id"`
	Window            string   `json:"window"`
	RemainingFraction *float64 `json:"remaining_fraction"`
	ResetTime         string   `json:"reset_time"`
	Disabled          bool     `json:"disabled"`
}

// Usage runs the probe in the account's own home.
func (p *UsageProbe) Usage(ctx context.Context, account contract.Account) ([]contract.LimitWindow, error) {
	home := string(account.TokenFile)
	if !filepath.IsAbs(home) || filepath.Clean(home) != home {
		return nil, fmt.Errorf("adapters/agycli: account home %q must be absolute", home)
	}
	env := []string{homeEnv + "=" + home, "AGY_CLI_DISABLE_AUTO_UPDATE=true"}
	for _, name := range inherited() {
		if v, ok := os.LookupEnv(name); ok {
			env = append(env, name+"="+v)
		}
	}
	out, err := p.run(ctx, env)
	if err != nil {
		return nil, &quota.Failure{Reason: quota.Unreachable, Err: err}
	}
	return readUsageReply(out)
}

// readUsageReply maps the CLI's answer to windows. A bucket of another pool, or whose window is no quota name, or
// whose remaining share or reset is unusable, is dropped; a window no one has seen is data, not an error.
func readUsageReply(out []byte) ([]contract.LimitWindow, error) {
	var reply usageReply
	if err := json.NewDecoder(bytes.NewReader(out)).Decode(&reply); err != nil {
		return nil, &quota.Failure{Reason: quota.Unreadable, Err: errors.New("not a JSON object")}
	}
	if reply.Status != "SUCCESS" {
		return nil, &quota.Failure{Reason: quota.Refused, Err: errors.New("status " + strconv.Quote(reply.Status))}
	}
	if reply.Command == nil || reply.Command.Data == nil {
		return nil, &quota.Failure{Reason: quota.Unreadable, Err: errors.New("no command data")}
	}
	var windows []contract.LimitWindow
	for _, group := range reply.Command.Data.Groups {
		for _, b := range group.Buckets {
			if w, ok := b.window(); ok {
				windows = append(windows, w)
			}
		}
	}
	if len(windows) == 0 {
		return nil, &quota.Failure{Reason: quota.Unreadable, Err: errors.New("no usable bucket")}
	}
	return windows, nil
}

// window is the bucket as a limit window. The pool is the id up to its first dash; the CLI may still report the
// group of models it no longer serves, which is dropped here. A disabled bucket does not apply now: not limiting,
// and neither a share nor a reset is read from it.
func (b usageBucket) window() (contract.LimitWindow, bool) {
	pool, _, dashed := strings.Cut(strings.ToLower(b.ID), "-")
	if !dashed || pool != poolGemini || !decode.IsQuotaName(b.Window) {
		return contract.LimitWindow{}, false
	}
	status := contract.LimitWindowStatusAllowed
	w := contract.LimitWindow{Pool: &pool, Window: b.Window, Status: &status}
	if b.Disabled {
		return w, true
	}
	f := b.RemainingFraction
	if f == nil || math.IsNaN(*f) || *f < 0 || *f > 1 {
		return contract.LimitWindow{}, false
	}
	if b.ResetTime != "" {
		at, err := time.Parse(time.RFC3339, b.ResetTime)
		if err != nil {
			return contract.LimitWindow{}, false
		}
		reset := contract.Timestamp(at.UTC().Format(time.RFC3339))
		w.ResetsAt = &reset
	}
	if *f == 0 {
		status = contract.LimitWindowStatusRejected
	}
	used := contract.Decimal(strconv.FormatFloat(math.Round((1-*f)*1000)/10, 'f', -1, 64))
	w.UsedPct = &used
	return w, true
}
