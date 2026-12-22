package runtime

// burstBudget leaves GOGC overrides and explicit memory limits in charge.
// Use an absolute ceiling rather than replenishing the budget at each call.
func burstBudget(used, remaining, percent uint32, limit uint64, ceiling uint32) uint32 {
	if percent == 100 && limit == 1<<63-1 && used < ceiling && remaining < ceiling-used {
		return ceiling - used
	}
	return remaining
}
