package amd64

import (
	"goc/core"
	"goc/core/machine"
)

// x86-64 GPR names in architectural encoding order (0..15). The register
// constants themselves live in target.go.
var x64RegNames = [16]string{
	"rax", "rcx", "rdx", "rbx", "rsp", "rbp", "rsi", "rdi",
	"r8", "r9", "r10", "r11", "r12", "r13", "r14", "r15",
}

var x64Reg8Names = [16]string{
	"al", "cl", "dl", "bl", "spl", "bpl", "sil", "dil",
	"r8b", "r9b", "r10b", "r11b", "r12b", "r13b", "r14b", "r15b",
}

var x64Reg16Names = [16]string{
	"ax", "cx", "dx", "bx", "sp", "bp", "si", "di",
	"r8w", "r9w", "r10w", "r11w", "r12w", "r13w", "r14w", "r15w",
}

var x64Reg32Names = [16]string{
	"eax", "ecx", "edx", "ebx", "esp", "ebp", "esi", "edi",
	"r8d", "r9d", "r10d", "r11d", "r12d", "r13d", "r14d", "r15d",
}

func regName(r int) string {
	if r < 0 || r >= 16 {
		return "?"
	}
	return x64RegNames[r]
}

func reg8Name(r int) string {
	if r < 0 || r >= 16 {
		return "?"
	}
	return x64Reg8Names[r]
}

func reg16Name(r int) string {
	if r < 0 || r >= 16 {
		return "?"
	}
	return x64Reg16Names[r]
}

func reg32Name(r int) string {
	if r < 0 || r >= 16 {
		return "?"
	}
	return x64Reg32Names[r]
}

// regNameFor returns the register spelling for the given bit width (8/16/32/64).
func regNameFor(r, bits int) string {
	switch bits {
	case 8:
		return reg8Name(r)
	case 16:
		return reg16Name(r)
	case 32:
		return reg32Name(r)
	}
	return regName(r)
}

// Reserved fixed/scratch registers kept out of the allocatable palette.
//
// RAX/RDX are the implicit dividend/quotient/remainder registers of div/idiv
// and the return value register; RCX supplies the variable shift count (cl);
// R10/R11 are codegen scratch (parallel-copy cycle breaking, immediate
// materialisation, switch case temporaries). RSP is the stack pointer.
// All of RAX/RCX/RDX/R10/R11 are caller-saved in both ABIs, so excluding them
// from the palette does not change call-save semantics.
const (
	scratch0 = RegR11 // parallel-copy cycle break / address temporary
	scratch1 = RegR10 // general temporary
)

// x64Palette returns the allocatable GPR64 registers, in preference order.
// Caller-saved registers come first so short-lived temporaries avoid forcing
// callee-saved saves. R8/R9 are caller-saved in both ABIs; RSI/RDI are
// caller-saved in SysV64 (callee-saved in Win64); the remainder are
// callee-saved in both ABIs.
func x64Palette() []int {
	return []int{RegR8, RegR9, RegRSI, RegRDI, RegRBX, RegRBP, RegR12, RegR13, RegR14, RegR15}
}

// x64PaletteFor returns the per-function allocatable GPR palette. The base
// palette keeps RAX/RCX/RDX out so live ranges never cross calls or implicit
// clobber instructions. A function whose instructions cannot clobber a given
// register may add it ahead of callee-saved registers:
//   - RAX: no call/div/rem/alloca/va_start/varargs/inline asm
//   - RCX: no call/variable shift/va_start/varargs/inline asm
//   - RDX: no call/div/rem/va_start/varargs/inline asm
func x64PaletteFor(fn *machine.Function) []int {
	base := x64Palette()
	if fn == nil {
		return base
	}
	noRAX, noRCX, noRDX := fn.Variadic, fn.Variadic, fn.Variadic
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			switch in.Op {
			case machine.OpCall, machine.OpVaStart, OpX64InlineAsm:
				noRAX, noRCX, noRDX = true, true, true
			case machine.OpDiv, machine.OpRem:
				noRAX, noRDX = true, true
			case machine.OpAlloca:
				noRAX = true
			case machine.OpShl, machine.OpShr, machine.OpSar:
				noRCX = true
			}
		}
	}
	extra := make([]int, 0, 3)
	if !noRAX {
		extra = append(extra, RegRAX)
	}
	if !noRCX {
		extra = append(extra, RegRCX)
	}
	if !noRDX {
		extra = append(extra, RegRDX)
	}
	if len(extra) == 0 {
		return base
	}
	pal := make([]int, 0, len(base)+len(extra))
	pal = append(pal, RegR8, RegR9)
	pal = append(pal, extra...)
	for _, r := range base {
		if r == RegR8 || r == RegR9 {
			continue
		}
		pal = append(pal, r)
	}
	return pal
}

// x64AllocSpec builds the shared machine.RegAllocSpec for the GPR64 subset of
// layout (Win64 or SysV64). CallClobber is derived from the shared ABI
// descriptor; the palette is the fixed x64 GPR64 set above.
func x64AllocSpec(layout *core.TargetInfo) machine.RegAllocSpec {
	abi := newX64ABI(layout)
	clobber := map[int]bool{}
	for _, r := range abi.CallClobber() {
		clobber[r] = true
	}
	return machine.RegAllocSpec{
		Class:           machine.GPR64,
		Palette:         x64Palette(),
		CallClobber:     clobber,
		SpillSlot:       x64SpillSlot,
		CallSlotArgs:    true,
		OptimisticColor: true,
	}
}

// x64SpillSlot asks the shared allocator for an 8-byte, 8-aligned slot for a
// spilled 64-bit value. NOTE: the shared allocator's spill load/store width is
// still 32-bit (a shared RV32-era limitation); see emit.go for the boundary.
func x64SpillSlot(_ *machine.Function, _ int, _ int) (machine.SpillSlotSpec, error) {
	return machine.SpillSlotSpec{Size: 8, Align: 8}, nil
}

// isX64CalleeSaved reports whether physical register r is preserved across a
// call for the given ABI (used by frame layout to decide which allocated
// registers need a save slot in the prologue/epilogue).
func isX64CalleeSaved(abi core.TargetABI, r int) bool {
	if r == RegRSP {
		return false
	}
	for _, saved := range abi.CalleeSaved() {
		if saved == r {
			return true
		}
	}
	return false
}
