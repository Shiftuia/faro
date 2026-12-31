package brokertest

// EmptyMetrics gives transport fixtures a valid head before their test sends
// its first event. Host, mode and instance come from the same fixture's health.
func EmptyMetrics(health map[string]any) map[string]any {
	classes := make(map[string]any, 4)
	for _, class := range []string{"interactive", "prod", "work", "bg"} {
		classes[class] = map[string]int{"queued": 0, "charged": 0, "granted": 0, "timed_out": 0}
	}
	return map[string]any{
		"host_id": health["host_id"], "mode": health["mode"], "instance_id": health["instance_id"],
		"started_at": health["started_at"], "now": health["started_at"], "last_event_seq": nil,
		"classes": classes, "alerts": map[string]int{},
		"capacity": map[string]any{
			"cpu_capacity_tokens": 4, "cpu_charged_tokens": 0, "mem_budget_mib": 2048, "mem_charged_mib": 0, "gpu_held": false,
		},
	}
}

// IdleStatus is the live state of a host with nothing leased or queued and every class open. Host, mode, instance and
// contract version come from the same fixture's health.
func IdleStatus(health map[string]any) map[string]any {
	var switches []map[string]any
	for key, value := range map[string]int{
		"cpu_capacity_tokens": 64, "pause_interactive": 0, "pause_prod": 0, "pause_work": 0, "pause_bg": 0,
	} {
		switches = append(switches, map[string]any{"source": "default", "switch_seq": nil, "key": key, "value": value,
			"actor": nil, "reason_code": nil, "note": nil, "at": nil})
	}
	return map[string]any{
		"host_id": health["host_id"], "mode": health["mode"], "instance_id": health["instance_id"],
		"boot_id": "6f1c2a3b-4d5e-4f60-8a9b-0c1d2e3f4a5b", "contract_version": health["contract_version"],
		"now": health["started_at"], "recovering": false, "switches": switches,
		"leases": []any{}, "unleased_slices": []any{}, "psi": nil,
		"capacity": map[string]any{
			"cpu": map[string]int{"capacity_tokens": 64, "charged_tokens": 0, "free_tokens": 64},
			"mem": map[string]int{"total_mib": 131072, "reserve_mib": 0, "budget_mib": 131072, "charged_mib": 0,
				"free_mib": 131072, "available_mib": 131072},
			"gpu": map[string]any{"present": false, "render_minor": nil, "holder_lease_id": nil, "lock_delay_until": nil,
				"scan": map[string]any{"scan_scope": "unavailable", "scanned_at": nil, "unleased": []any{}}},
		},
	}
}
