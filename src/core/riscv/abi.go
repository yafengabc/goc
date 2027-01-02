package riscv

import "goc/core"

// NewTargetABI returns the shared ABI descriptor for the RV32 ILP32 target.
// layout is the authoritative data-layout description (nil selects core.RV32).
func NewTargetABI(layout *core.TargetInfo) core.TargetABI {
	return newRV32ABI(layout)
}

func newRV32ABI(layout *core.TargetInfo) core.TargetABI {
	if layout == nil {
		layout = core.RV32()
	}
	return core.NewABIInfo(core.ABIConfig{
		Name:        "ilp32",
		Layout:      layout,
		IntArgRegs:  []int{RegA0, RegA0 + 1, RegA0 + 2, RegA0 + 3, RegA0 + 4, RegA0 + 5, RegA0 + 6, RegA0 + 7},
		ReturnRegs:  []int{RegA0, RegA0 + 1},
		CallerSaved: rv32CallerSavedRegs,
		CalleeSaved: rv32CalleeSavedRegs,
		CallClobber: rv32CallerSavedRegs,
		StackAlign:  layout.StackAlign,
		ShadowBytes: 0,
		Addressing: core.AddressingModel{
			PointerBits:      layout.PointerBits,
			Endian:           layout.Endian,
			SymbolAbsolute:   true,
			SymbolPCRelative: false,
			GlobalViaGOT:     false,
			MaxImmBits:       12,
		},
	})
}
