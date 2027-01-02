package riscv

import "goc/core/machine"

// RV32 physical register numbers (x0..x31).
const (
	RegZero = 0
	RegRA   = 1
	RegSP   = 2
	RegGP   = 3
	RegTP   = 4
	RegT0   = 5
	RegT1   = 6
	RegT2   = 7
	RegS0   = 8
	RegS1   = 9
	RegA0   = 10
	RegA7   = 17
	RegS2   = 18
	RegS11  = 27
	RegT3   = 28
	RegT4   = 29
	RegT5   = 30
	RegT6   = 31
)

// Reserved scratch registers used by code generation after allocation.
const (
	scratchTarget = RegT4 // indirect call target
	scratch0      = RegT5 // parallel-copy cycle / address temporary
	scratch1      = RegT6 // large offset / immediate temporary
)

var regNames = [32]string{
	"zero", "ra", "sp", "gp", "tp", "t0", "t1", "t2",
	"s0", "s1", "a0", "a1", "a2", "a3", "a4", "a5",
	"a6", "a7", "s2", "s3", "s4", "s5", "s6", "s7",
	"s8", "s9", "s10", "s11", "t3", "t4", "t5", "t6",
}

func regName(r int) string {
	if r < 0 || r >= len(regNames) {
		return "?"
	}
	return regNames[r]
}

// ABI register partitions shared by the allocator and the ABI descriptor.
var (
	rv32CallerSavedRegs = []int{
		RegRA,
		RegT0, RegT1, RegT2, RegT3, RegT4, RegT5, RegT6,
		RegA0, RegA0 + 1, RegA0 + 2, RegA0 + 3, RegA0 + 4, RegA0 + 5, RegA0 + 6, RegA0 + 7,
	}
	rv32CalleeSavedRegs = []int{
		RegS0, RegS1,
		RegS2, RegS2 + 1, RegS2 + 2, RegS2 + 3, RegS2 + 4,
		RegS2 + 5, RegS2 + 6, RegS2 + 7, RegS2 + 8, RegS2 + 9,
	}
)

func isCalleeSaved(r int) bool {
	for _, saved := range rv32CalleeSavedRegs {
		if r == saved {
			return true
		}
	}
	return false
}

// rv32AllocSpec returns the allocator specification for the RV32 ILP32 ABI.
// The palette excludes zero, ra, sp, gp, tp and the codegen scratch registers
// t4/t5/t6. t0-t3, a0-a7, t3 and the ABI temporaries are caller-saved.
func rv32AllocSpec() machine.RegAllocSpec {
	palette := []int{
		RegT0, RegT1, RegT2, RegT3,
		RegA0, RegA0 + 1, RegA0 + 2, RegA0 + 3,
		RegA0 + 4, RegA0 + 5, RegA0 + 6, RegA0 + 7,
		RegS0, RegS1,
		RegS2, RegS2 + 1, RegS2 + 2, RegS2 + 3,
		RegS2 + 4, RegS2 + 5, RegS2 + 6, RegS2 + 7, RegS2 + 8, RegS2 + 9,
	}
	caller := map[int]bool{}
	for _, r := range palette {
		if !isCalleeSaved(r) {
			caller[r] = true
		}
	}
	return machine.RegAllocSpec{Class: machine.GPR32, Palette: palette, CallerSaved: caller}
}
