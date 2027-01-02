package amd64

import (
	"fmt"
	"strings"

	"goc/core"
	"goc/core/machine"
)

// x86-64 physical register numbers in architectural encoding order (0..15).
const (
	RegRAX = iota
	RegRCX
	RegRDX
	RegRBX
	RegRSP
	RegRBP
	RegRSI
	RegRDI
	RegR8
	RegR9
	RegR10
	RegR11
	RegR12
	RegR13
	RegR14
	RegR15
	// XMM0..XMM15 physical register numbers (16..31) for the FPR classes.
	RegXMM0
	RegXMM1
	RegXMM2
	RegXMM3
	RegXMM4
	RegXMM5
	RegXMM6
	RegXMM7
	RegXMM8
	RegXMM9
	RegXMM10
	RegXMM11
	RegXMM12
	RegXMM13
	RegXMM14
	RegXMM15
)

// NewTargetABI returns the shared ABI descriptor for an x86-64 System V or
// Windows target, selected from layout.Name. nil selects X86_64Windows.
func NewTargetABI(layout *core.TargetInfo) core.TargetABI {
	return newX64ABI(layout)
}

func newX64ABI(layout *core.TargetInfo) core.TargetABI {
	if layout == nil {
		layout = core.X86_64Windows()
	}
	name := "sysv64"
	intArgRegs := []int{RegRDI, RegRSI, RegRDX, RegRCX, RegR8, RegR9}
	retRegs := []int{RegRAX, RegRDX}
	floatArgRegs := []int{RegXMM0, RegXMM1, RegXMM2, RegXMM3, RegXMM4, RegXMM5, RegXMM6, RegXMM7}
	floatRetRegs := []int{RegXMM0, RegXMM1}
	floatIndependent := true
	callerSaved := []int{RegRAX, RegRCX, RegRDX, RegRSI, RegRDI, RegR8, RegR9, RegR10, RegR11,
		RegXMM0, RegXMM1, RegXMM2, RegXMM3, RegXMM4, RegXMM5, RegXMM6, RegXMM7,
		RegXMM8, RegXMM9, RegXMM10, RegXMM11, RegXMM12, RegXMM13, RegXMM14, RegXMM15}
	calleeSaved := []int{RegRBX, RegRBP, RegR12, RegR13, RegR14, RegR15, RegRSP}
	var shadow int64
	if strings.Contains(layout.Name, "windows") {
		name = "win64"
		intArgRegs = []int{RegRCX, RegRDX, RegR8, RegR9}
		retRegs = []int{RegRAX}
		floatArgRegs = []int{RegXMM0, RegXMM1, RegXMM2, RegXMM3}
		floatRetRegs = []int{RegXMM0}
		floatIndependent = false
		callerSaved = []int{RegRAX, RegRCX, RegRDX, RegR8, RegR9, RegR10, RegR11,
			RegXMM0, RegXMM1, RegXMM2, RegXMM3, RegXMM4, RegXMM5}
		calleeSaved = []int{RegRBX, RegRBP, RegRDI, RegRSI, RegR12, RegR13, RegR14, RegR15, RegRSP,
			RegXMM6, RegXMM7, RegXMM8, RegXMM9, RegXMM10, RegXMM11, RegXMM12, RegXMM13, RegXMM14, RegXMM15}
		shadow = 32
	}
	return core.NewABIInfo(core.ABIConfig{
		Name:                    name,
		Layout:                  layout,
		IntArgRegs:              intArgRegs,
		ReturnRegs:              retRegs,
		FloatArgRegs:            floatArgRegs,
		FloatReturnRegs:         floatRetRegs,
		FloatArgRegsIndependent: floatIndependent,
		CallerSaved:             callerSaved,
		CalleeSaved:             calleeSaved,
		CallClobber:             callerSaved,
		StackAlign:              layout.StackAlign,
		WordBytes:               8,
		ShadowBytes:             shadow,
		Addressing: core.AddressingModel{
			PointerBits:      layout.PointerBits,
			Endian:           layout.Endian,
			SymbolAbsolute:   true,
			SymbolPCRelative: false,
			GlobalViaGOT:     false,
			MaxImmBits:       32,
		},
	})
}

// NewTargetLowering returns the shared lowering/legalizer interface configured
// for the x86-64 Windows target.
func NewTargetLowering() core.TargetLowering {
	return newTargetLowering(core.X86_64Windows())
}

func newTargetLowering(layout *core.TargetInfo) core.TargetLowering {
	if layout == nil {
		layout = core.X86_64Windows()
	}
	return core.NewLowering(core.LoweringConfig{
		TargetName:   TargetName,
		DiagName:     "x64 MIR",
		Layout:       layout,
		ABI:          newX64ABI(layout),
		LegalizeHook: legalizeX64Type,
	})
}

// legalizeX64Type accepts scalar f32/f64 values as one-register values (they
// live in XMM registers in the x64 MIR lowering). Aggregates and f128 remain
// explicit diagnostics.
func legalizeX64Type(t *core.Type) (core.LegalType, bool, error) {
	if t == nil || t.Kind != core.FloatKind {
		return core.LegalType{}, false, nil
	}
	switch t.Bits {
	case 32, 64:
		return core.LegalType{Kind: core.LegalScalar, Bits: t.Bits}, true, nil
	}
	return core.LegalType{}, true, fmt.Errorf("x64 MIR: floating type %s is not supported (only f32/f64 SSE2)", t)
}

func newTargetInfoFor(layout *core.TargetInfo) *machine.TargetInfo {
	if layout == nil {
		layout = core.X86_64Windows()
	}
	ti := machine.NewTargetInfoFromLayout(TargetName, layout)
	registerX64PrivateOps(ti)
	return ti
}
