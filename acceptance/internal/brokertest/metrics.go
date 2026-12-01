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
