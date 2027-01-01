package riscv

import "goc/core/machine"

// ClassAllocStats records allocation summary for one register class.
type ClassAllocStats struct {
	Class        string `json:"class"`
	ColoredVRegs int    `json:"colored_vregs"`
	SpillRounds  int    `json:"spill_rounds"`
	SpilledVRegs []int  `json:"spilled_vregs,omitempty"`
	SpilledCount int    `json:"spilled_count"`
	ParamSpills  int    `json:"param_spills"`
}

// RegAllocSummary aggregates AllocateRegisters results by register class.
// Current RV32 allocates a single GPR32 class, but the shape supports future
// multi-class targets.
type RegAllocSummary struct {
	Classes      []ClassAllocStats `json:"classes"`
	SpillRounds  int               `json:"spill_rounds"`
	ColoredVRegs int               `json:"colored_vregs"`
	SpilledCount int               `json:"spilled_count"`
	ParamSpills  int               `json:"param_spills"`
}

// PhiElimStats summarizes phi lowering after register allocation.
type PhiElimStats struct {
	PhisRemoved int `json:"phis_removed"`
	PhiMoves    int `json:"phi_moves"`
	EdgeBlocks  int `json:"edge_blocks"`
}

// FrameStats exposes the private RV32 frame layout result.
type FrameStats struct {
	FrameBytes    int64 `json:"frame_bytes"`
	OutgoingBytes int64 `json:"outgoing_bytes"`
	SavedRegBytes int64 `json:"saved_reg_bytes"`
	SavedRegs     []int `json:"saved_regs"`
}

// FunctionEmitStats contains per-function lowering/RA/frame/emission metrics.
type FunctionEmitStats struct {
	Name string `json:"name"`

	PreRA       machine.Stats   `json:"pre_ra"`
	RA          RegAllocSummary `json:"ra"`
	PostRA      machine.Stats   `json:"post_ra"`
	PostCleanup machine.Stats   `json:"post_cleanup"`
	PostPhi     machine.Stats   `json:"post_phi"`

	SpillStores         int          `json:"spill_stores"`
	SpillReloads        int          `json:"spill_reloads"`
	RemainingSpillSlots int          `json:"remaining_spill_slots"`
	Phi                 PhiElimStats `json:"phi"`
	Frame               FrameStats   `json:"frame"`

	PrologueInstrs int `json:"prologue_instrs"`
	EpilogueInstrs int `json:"epilogue_instrs"`
	AsmInstrs      int `json:"asm_instrs"`
	AsmTextBytes   int `json:"asm_text_bytes"`
}

// EmitResult is the assembly plus per-function statistics returned by
// EmitModuleWithStats. Text is the same assembly EmitModuleWithOptions returns.
type EmitResult struct {
	Text      string              `json:"-"`
	Functions []FunctionEmitStats `json:"functions"`
}

func summarizeRA(res *machine.RegAllocResult) RegAllocSummary {
	var sum RegAllocSummary
	if res == nil {
		return sum
	}
	cs := ClassAllocStats{
		Class:        res.Class.String(),
		ColoredVRegs: res.ColoredVRegs,
		SpillRounds:  res.SpillRounds,
		SpilledVRegs: append([]int(nil), res.SpilledVRegs...),
		SpilledCount: len(res.SpilledVRegs),
		ParamSpills:  res.ParamSpills,
	}
	sum.Classes = append(sum.Classes, cs)
	sum.SpillRounds += cs.SpillRounds
	sum.ColoredVRegs += cs.ColoredVRegs
	sum.SpilledCount += cs.SpilledCount
	sum.ParamSpills += cs.ParamSpills
	return sum
}

func (fr *rvFrame) stats() FrameStats {
	if fr == nil {
		return FrameStats{}
	}
	regs := append([]int(nil), fr.savedRegs...)
	return FrameStats{
		FrameBytes:    fr.size,
		OutgoingBytes: fr.outgoing,
		SavedRegBytes: int64(len(regs) * 4),
		SavedRegs:     regs,
	}
}
