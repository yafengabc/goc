package amd64

import (
	"testing"

	"goc/core"
	"goc/core/machine"
)

func TestX64FoldRedundantExtend(t *testing.T) {
	m := machine.NewModule("ext", TargetName)
	m.Info = newTargetInfoFor(core.X86_64Windows())
	fn := &machine.Function{
		Name: "f", Entry: 0, RetBits: 64,
		ParamBits: []int{32}, ParamPtr: []bool{false},
	}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(machine.GPR64, 32, true, false, "x")
	x := fn.NewVReg(machine.GPR64, 32, true, false, "")
	y := fn.NewVReg(machine.GPR64, 64, true, false, "")
	fn.Params = []int{p.ID}
	b := fn.NewBlock("entry")
	b.Instrs = []*machine.Instr{
		{Op: machine.OpAddImm, Dst: x.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(p.ID), machine.Imm(1)}},
		{Op: machine.OpSExt, Dst: y.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(x.ID)}},
		{Op: machine.OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(y.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := x64FoldRedundantExtend(fn); n != 1 {
		t.Fatalf("x64FoldRedundantExtend = %d, want 1\n%s", n, fn)
	}
	if b.Instrs[1].Op != machine.OpMv {
		t.Fatalf("SExt after canonical signed i32 producer not folded to OpMv:\n%s", fn)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after fold: %v\n%s", err, fn)
	}
}
