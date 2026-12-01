package claude

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"

	"github.com/Shiftuia/faro/contract"
)

// hostIdentity names the calling host process: its pid, its start time in
// clock ticks since boot, and the boot.
func hostIdentity() (contract.EventPayloadStageRunStartedProcess, error) {
	var out contract.EventPayloadStageRunStartedProcess
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return out, fmt.Errorf("claude: process identity: %w", err)
	}
	// The command name, in parentheses, may hold spaces: the fields are counted
	// from behind it, where the third one starts; the start time is the 22nd.
	fields := strings.Fields(string(stat[bytes.LastIndexByte(stat, ')')+1:]))
	if len(fields) < 20 {
		return out, errors.New("claude: process identity: unreadable /proc/self/stat")
	}
	start, err := strconv.Atoi(fields[19])
	if err != nil {
		return out, fmt.Errorf("claude: process identity: %w", err)
	}
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return out, fmt.Errorf("claude: process identity: %w", err)
	}
	return contract.EventPayloadStageRunStartedProcess{
		Pid: os.Getpid(), PidStartTime: start, BootID: strings.TrimSpace(string(boot)),
	}, nil
}
