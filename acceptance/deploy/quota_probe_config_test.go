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

// Task 58870 (AC-2): quota.usage_probe_every_min is how often Faro probes each eligible account whose CLI has a
// usage probe adapter. Omitted defaults to 60, an explicit value in 5..1440 wins, and values outside that range
// fail load before startup.
func TestQuotaUsageProbeEveryMinDefaultsTo60AndBoundsConfig(t *testing.T) {
	f := newFixture(t)
	if got := f.load(t, f.cfg).Quota.UsageProbeEveryMin; got != 60 {
		t.Errorf("quota.usage_probe_every_min omitted loads as %d, want 60", got)
	}
	table(f.cfg, "quota")["usage_probe_every_min"] = int64(30)
	if got := f.load(t, f.cfg).Quota.UsageProbeEveryMin; got != 30 {
		t.Errorf("quota.usage_probe_every_min = 30 loads as %d, want 30", got)
	}
	for _, bad := range []int64{0, 4, 1441} {
		table(f.cfg, "quota")["usage_probe_every_min"] = bad
		f.write(t, f.cfg)
		if cfg, err := config.Load(f.path); err == nil {
			t.Errorf("quota.usage_probe_every_min = %d loads as %d, want a load error", bad, cfg.Quota.UsageProbeEveryMin)
		}
	}
}
