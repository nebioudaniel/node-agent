package scheduler

func Allocatable(available, total, usedByRuntime uint64, maxPercent int, margin uint64) uint64 {
	budget := total * uint64(maxPercent) / 100
	var headroom uint64
	if usedByRuntime >= budget {
		headroom = 0
	} else {
		headroom = budget - usedByRuntime
	}
	if available < headroom {
		headroom = available
	}
	if margin >= headroom {
		return 0
	}
	return headroom - margin
}
