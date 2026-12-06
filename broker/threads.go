package broker

import (
	"strconv"

	"github.com/Shiftuia/faro/contract"
)

// ThreadBudget is a dev container's share of a lease of cpuTokens as hostres's grant sets it in
// the workload environment: HOSTRES_CPU is the cpu tokens and the four library thread variables
// are max(cpu_tokens, 1). Faro derives it from the stage's capacity class, so every broker,
// none included, gives a container the same budget (run-isolation).
func ThreadBudget(cpuTokens int) []contract.DevLaunchEnvElem {
	threads := strconv.Itoa(max(cpuTokens, 1))
	return []contract.DevLaunchEnvElem{
		{Name: "HOSTRES_CPU", Value: strconv.Itoa(cpuTokens)},
		{Name: "OMP_NUM_THREADS", Value: threads},
		{Name: "OPENBLAS_NUM_THREADS", Value: threads},
		{Name: "MKL_NUM_THREADS", Value: threads},
		{Name: "NUMEXPR_MAX_THREADS", Value: threads},
	}
}
