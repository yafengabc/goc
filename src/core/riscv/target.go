package riscv

import (
	"fmt"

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
		TargetName:   TargetName,
		DiagName:     "RV32 MIR",
		Layout:       layout,
		ABI:          newRV32ABI(layout),
		LegalizeHook: legalizeRV32Type,
	})
}

// legalizeRV32Type represents f32 as a 32-bit integer bit pattern and f64 as a
// 64-bit integer-like pair; floating-point arithmetic is lowered to calls to
// the soft-float runtime helpers (__addsf3/__adddf3/...).
func legalizeRV32Type(t *core.Type) (core.LegalType, bool, error) {
	if t == nil || t.Kind != core.FloatKind {
		return core.LegalType{}, false, nil
	}
	switch t.Bits {
	case 32:
		return core.LegalType{Kind: core.LegalScalar, Bits: 32, Signed: false}, true, nil
	case 64:
		return core.LegalType{Kind: core.LegalPair, Bits: 64, Signed: false, Words: []int{32, 32}}, true, nil
	}
	return core.LegalType{}, true, fmt.Errorf("RV32 MIR: floating type %s is not supported (only f32/f64 soft-float)", t)
}
