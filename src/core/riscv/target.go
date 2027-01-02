package riscv

import "goc/core/machine"

// Target-private RISC-V pseudo opcodes live above machine.OpTargetBase. They
// are only described by this package's OpTable; the shared generic table never
// contains RISC-V-specific mnemonics.
const (
	OpSeqz machine.Op = machine.OpTargetBase + iota
	OpSnez
)

func newTargetInfo() *machine.TargetInfo {
	ti := machine.NewTargetInfo(TargetName, 32, 32)
	ti.Ops.Register(OpSeqz, machine.OpInfo{Name: "seqz", NArgs: 1, HasResult: true, Pure: true, Movable: true})
	ti.Ops.Register(OpSnez, machine.OpInfo{Name: "snez", NArgs: 1, HasResult: true, Pure: true, Movable: true})
	return ti
}
