package machine

// SpillCostFunc returns the relative cost of spilling vreg in fn. Lower values
// are spilled first. uses is AnalyzeDefUse(fn).UseCount(vreg). When nil the
// allocator uses its legacy heuristic (use count + 1, discounting narrow
// temporaries). The hook must be deterministic and return a non-negative cost.
type SpillCostFunc func(fn *Function, vreg int, uses int) int

// SpillSlotSpec is the stack slot request for one spill round.
type SpillSlotSpec struct {
	Size  int64
	Align int64
}

// SpillSlotHook constrains the stack slot allocated when spilling vreg.
// widthBits is fn.VRegs[vreg].Bits. Size must be at least 4 bytes (the current
// spill load/store width) and Align a positive power of two. Nil means the
// legacy 4-byte, 4-aligned slot.
type SpillSlotHook func(fn *Function, vreg int, widthBits int) (SpillSlotSpec, error)

// LiveRange is a half-open [Start, End) instruction-index range reserved for a
// future linear-scan/live-interval allocator.
type LiveRange struct {
	Start int
	End   int
}

// LiveInterval is a reserved live-interval description consumed by future
// coalescing/rematerialization/shrink-wrap passes. The current graph-coloring
// allocator does not construct intervals; the type fixes the shape so target
// hooks can be added without changing MachineIR.
type LiveInterval struct {
	VReg   int
	Class  RegClass
	Ranges []LiveRange
}

// CoalescingPolicy is a reserved interface for move-related vreg coalescing.
// AllocateRegisters stores it on RegAllocSpec but does not invoke it yet.
type CoalescingPolicy interface {
	// PreferredColor reports a target-preferred physical register for vreg.
	PreferredColor(fn *Function, vreg int) (int, bool)
}

// RematerializationHook is a reserved interface for recomputing a value
// instead of reloading it from a spill slot. AllocateRegisters stores it on
// RegAllocSpec but does not invoke it yet.
type RematerializationHook interface {
	Rematerialize(fn *Function, vreg int, def *Instr) (*Instr, bool)
}

// ShrinkWrapPolicy is a reserved description of per-block prologue/epilogue
// placement. The current RV32/x64 paths keep a single entry prologue; future
// targets can consume this hook without extending the allocator API.
type ShrinkWrapPolicy struct {
	EntryBlock int
	ExitBlocks []int
}
