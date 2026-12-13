package deploy_test

import (
	"testing"

	"github.com/Shiftuia/faro/config"
)

// Task 15902: quota.probe_after_h is how many hours an enabled account may go without a usage observation before
// Faro probes it. A config that omits it takes 24, an explicit value wins, and a span under one hour is refused
// at load, before anything starts.
func TestQuotaProbeAfterHoursDefaultsTo24AndTakesAnExplicitValue(t *testing.T) {
	f := newFixture(t)
	if got := f.load(t, f.cfg).Quota.ProbeAfterH; got != 24 {
		t.Errorf("quota.probe_after_h omitted loads as %d, want 24", got)
	}
	table(f.cfg, "quota")["probe_after_h"] = int64(6)
	if got := f.load(t, f.cfg).Quota.ProbeAfterH; got != 6 {
		t.Errorf("quota.probe_after_h = 6 loads as %d, want 6", got)
	}
	table(f.cfg, "quota")["probe_after_h"] = int64(0)
	f.write(t, f.cfg)
	if cfg, err := config.Load(f.path); err == nil {
		t.Errorf("quota.probe_after_h = 0 loads as %d, want a load error", cfg.Quota.ProbeAfterH)
	}
}
