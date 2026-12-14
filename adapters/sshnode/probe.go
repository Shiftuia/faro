// Package sshnode reaches a LAN node over ssh: it is the one adapter behind core's node.Prober port, so replacing ssh
// changes only this package.
package sshnode

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/Shiftuia/faro/contract"
	"github.com/Shiftuia/faro/core/node"
)

// probeScript is the one command a probe runs on the node, over `sh -s` so the node's login shell never matters:
// whether the container runtime answers, the one-minute load, MemAvailable and the free disk of $HOME, one
// key=value per line.
const probeScript = `if podman info >/dev/null 2>&1; then echo runtime_ok=1; else echo runtime_ok=0; fi
echo loadavg_1m=$(cut -d' ' -f1 /proc/loadavg)
echo mem_available_kib=$(awk '/^MemAvailable:/ {print $2}' /proc/meminfo)
echo disk_free_kib=$(df -Pk "$HOME" | awk 'NR==2 {print $4}')
`

// probeTimeout bounds one probe: a node that does not answer in this long is unreachable.
const probeTimeout = 20 * time.Second

// Runner runs ssh with args, feeding it script on stdin, and returns what it wrote to stdout.
type Runner func(ctx context.Context, script string, args ...string) ([]byte, error)

// Prober probes nodes over the ssh client the host has, reaching each by the alias its config row names.
type Prober struct{ run Runner }

var _ node.Prober = (*Prober)(nil)

// New is a Prober that runs the host's ssh client.
func New() *Prober { return &Prober{run: execSSH} }

// WithRunner is a Prober over run, for a test that has no ssh.
func WithRunner(run Runner) *Prober { return &Prober{run: run} }

func execSSH(ctx context.Context, script string, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "ssh", args...)
	cmd.Stdin = strings.NewReader(script)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("ssh: %w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// Probe asks one node for its facts. An error is a node that did not answer, or whose answer is unreadable.
func (p *Prober) Probe(ctx context.Context, n contract.NodeRow) (node.Facts, error) {
	ctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	// BatchMode: a probe never waits on a prompt. "--" ends the options, so no alias can pose as one.
	out, err := p.run(ctx, probeScript, "-o", "BatchMode=yes", "-o", "ConnectTimeout=10", "--", string(n.Ssh), "sh", "-s")
	if err != nil {
		return node.Facts{}, err
	}
	return parse(string(out))
}

// parse reads the probe script's output. Every key must be there: a node that answers with less is not healthy.
func parse(out string) (node.Facts, error) {
	values := map[string]string{}
	for line := range strings.SplitSeq(out, "\n") {
		if key, value, ok := strings.Cut(strings.TrimSpace(line), "="); ok {
			values[key] = value
		}
	}
	var facts node.Facts
	switch values["runtime_ok"] {
	case "1":
		facts.RuntimeOK = true
	case "0":
	default:
		return node.Facts{}, errors.New("sshnode: unreadable runtime_ok")
	}
	load, err := strconv.ParseFloat(values["loadavg_1m"], 64)
	if err != nil || math.IsNaN(load) || math.IsInf(load, 0) || load < 0 {
		return node.Facts{}, errors.New("sshnode: unreadable loadavg_1m")
	}
	facts.Loadavg1M = contract.Decimal(strconv.FormatFloat(load, 'f', -1, 64))
	if facts.MemAvailableMiB, err = mebibytes(values["mem_available_kib"]); err != nil {
		return node.Facts{}, errors.New("sshnode: unreadable mem_available_kib")
	}
	if facts.DiskFreeMiB, err = mebibytes(values["disk_free_kib"]); err != nil {
		return node.Facts{}, errors.New("sshnode: unreadable disk_free_kib")
	}
	return facts, nil
}

func mebibytes(kib string) (int, error) {
	n, err := strconv.ParseInt(kib, 10, 64)
	if err != nil || n < 0 {
		return 0, errors.New("not a size")
	}
	return int(n / 1024), nil
}
