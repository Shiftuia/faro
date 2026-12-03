package worker

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// HostProcess runs one CLI process directly on the host, behind the Process
// port: it frames whatever command and environment the invocation's Runner
// plans, under the same watchdogs and cost accounting an isolated
// AgentRuntime applies inside a container.
type HostProcess struct{}

var _ Process = HostProcess{}

// Identity names the calling process: its pid, its start time in clock ticks
// since boot, and the boot.
func (HostProcess) Identity() (contract.EventPayloadStageRunStartedProcess, error) {
	var out contract.EventPayloadStageRunStartedProcess
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return out, fmt.Errorf("worker: process identity: %w", err)
	}
	// The command name, in parentheses, may hold spaces: the fields are counted
	// from behind it, where the third one starts; the start time is the 22nd.
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	if len(fields) < 20 {
		return out, errors.New("worker: process identity: unreadable /proc/self/stat")
	}
	start, err := strconv.Atoi(fields[19])
	if err != nil {
		return out, fmt.Errorf("worker: process identity: %w", err)
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return out, fmt.Errorf("worker: process identity: %w", err)
	}
	return contract.EventPayloadStageRunStartedProcess{
		Pid: os.Getpid(), PidStartTime: start, BootID: strings.TrimSpace(string(boot)),
	}, nil
}

// Run refuses a nil Runner with ErrRefused before planning a turn, builds the
// host's own exec.Cmd from what the turn plans, and hands it to the turn to run
// under the job's watchdogs: the turn itself sets stdin, stdout, stderr, process
// group and WaitDelay.
func (HostProcess) Run(ctx context.Context, in Invocation) (InvocationResult, error) {
	if in.Runner == nil {
		return InvocationResult{}, fmt.Errorf("worker: %w: no runner", ErrRefused)
	}
	turn, err := in.Runner.Turn(in)
	if err != nil {
		return InvocationResult{}, err
	}
	command := turn.Command()
	if len(command) == 0 {
		return InvocationResult{}, fmt.Errorf("worker: %w: the turn names no command", ErrRefused)
	}
	cmd := exec.Command(command[0], command[1:]...)
	cmd.Dir = turn.Workspace()
	cmd.Env = append(append([]string{}, turn.Env()...), inheritedEnv(in.Env, turn.Inherit())...)
	return turn.Run(ctx, cmd)
}

// inheritedEnv is the host environment a turn's Inherit names take, added
// first, else the payload's own.
func inheritedEnv(added map[string]string, names []string) []string {
	out := make([]string, 0, len(names))
	for _, name := range names {
		if value, ok := added[name]; ok {
			out = append(out, name+"="+value)
		} else if value, ok := os.LookupEnv(name); ok {
			out = append(out, name+"="+value)
		}
	}
	return out
}
