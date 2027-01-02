package riscv

import (
	"goc/core"
	"goc/core/machine"
)

// Target-private RISC-V pseudo opcodes live above machine.OpTargetBase. They
// are only described by this package's OpTable; the shared generic table never
// contains RISC-V-specific mnemonics.
const (
	OpSeqz machine.Op = machine.OpTargetBase + iota
	OpSnez
)

func newTargetInfo() *machine.TargetInfo {
	return newTargetInfoFor(core.RV32())
}

func newTargetInfoFor(layout *core.TargetInfo) *machine.TargetInfo {
	if layout == nil {
		layout = core.RV32()
	}
	ti := machine.NewTargetInfoFromLayout(TargetName, layout)
	ti.Ops.Register(OpSeqz, machine.OpInfo{Name: "seqz", NArgs: 1, HasResult: true, Pure: true, Movable: true})
	ti.Ops.Register(OpSnez, machine.OpInfo{Name: "snez", NArgs: 1, HasResult: true, Pure: true, Movable: true})
	return ti
}

// NewTargetLowering returns the shared lowering/legalizer interface configured
// for the RV32 ILP32 target.
func NewTargetLowering() core.TargetLowering {
	return newTargetLowering(core.RV32())
}

func newTargetLowering(layout *core.TargetInfo) core.TargetLowering {
	if layout == nil {
		layout = core.RV32()
	}
	return core.NewLowering(core.LoweringConfig{
		TargetName: TargetName,
		DiagName:   "RV32 MIR",
		Layout:     layout,
		ABI:        newRV32ABI(layout),
	})
}
