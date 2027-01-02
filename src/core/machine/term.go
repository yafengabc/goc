package machine

// targetTerminatorShape infers the successor convention of a target-private
// terminator from the standard Instr target fields. Target packages should use
// Target for an unconditional branch, True/False for a conditional branch, and
// Default/Cases for a switch-like terminator. Shared CFG/liveness/verifier code
// uses this shape to remain target-agnostic for private terminators.
func targetTerminatorShape(in *Instr) (sw bool, cond bool, uncond bool) {
	if in == nil || !in.Op.IsTargetSpecific() {
		return false, false, false
	}
	if len(in.Cases) > 0 || in.Default >= 0 {
		return true, false, false
	}
	if in.True >= 0 || in.False >= 0 {
		return false, true, false
	}
	if in.Target >= 0 {
		return false, false, true
	}
	return false, false, false
}
