package config

import (
	"math"
	"testing"
	"time"
)

// timeouts.systemd_s bounds every systemd D-Bus call once converted to a time.Duration: the largest count of seconds
// that conversion holds loads, and any larger one, which would wrap and leave those calls with no real deadline, is
// refused (INV-3).
func TestValidateSemanticsRefusesSystemdTimeoutOverflow(t *testing.T) {
	maxSeconds := int(math.MaxInt64 / int64(time.Second))
	cfg := exampleConfig(t)
	cfg.Timeouts.SystemdS = maxSeconds
	if err := validateSemantics(cfg); err != nil {
		t.Fatalf("the largest representable timeouts.systemd_s (%d) is refused: %v", maxSeconds, err)
	}
	for _, overflow := range []int{maxSeconds + 1, math.MaxInt64} {
		cfg.Timeouts.SystemdS = overflow
		if err := validateSemantics(cfg); err == nil {
			t.Errorf("timeouts.systemd_s = %d, which wraps as a duration, is accepted", overflow)
		}
	}
}
