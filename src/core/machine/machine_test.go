package machine

import (
	"strings"
	"testing"
)

func TestMachineCopyPropAndDCE(t *testing.T) {
	m := NewModule("t", "test")
	fn := &Function{Name: "f", Entry: 0}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "x")
	fn.Params = append(fn.Params, p.ID)
	a := fn.NewVReg(GPR32, 32, true, false, "")
	b := fn.NewVReg(GPR32, 32, true, false, "")
	c := fn.NewVReg(GPR32, 32, true, false, "")
	de := fn.NewVReg(GPR32, 32, true, false, "")
	blk := fn.NewBlock("entry")
	// a = mv x; b = add a, 1; dead = li 9; c = add b, a; ret c
	mv := &Instr{Op: OpMv, Dst: a.ID, Args: []Operand{Reg(p.ID)}}
	add1 := &Instr{Op: OpAddi, Dst: b.ID, Args: []Operand{Reg(a.ID), Imm(1)}}
	dead := &Instr{Op: OpLi, Dst: de.ID, Args: []Operand{Imm(9)}}
	add2 := &Instr{Op: OpAdd, Dst: c.ID, Args: []Operand{Reg(b.ID), Reg(a.ID)}}
	ret := &Instr{Op: OpRet, Dst: -1, Args: []Operand{Reg(c.ID)}}
	blk.Instrs = []*Instr{mv, add1, dead, add2, ret}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if n := CopyPropagate(fn); n != 1 {
		t.Fatalf("CopyPropagate removed %d, want 1", n)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after copy: %v", err)
	}
	if fn.Stats().Moves != 0 {
		t.Fatalf("moves survived: %s", fn)
	}
	if add1.Args[0].Reg != p.ID || add2.Args[1].Reg != p.ID {
		t.Fatalf("copy was not propagated: %s", fn)
	}
	if n := DeadCodeElim(fn); n != 1 {
		t.Fatalf("DCE removed %d, want 1", n)
	}
	st := fn.Stats()
	if st.Instrs != 3 || st.Moves != 0 {
		t.Fatalf("unexpected stats %+v\n%s", st, fn)
	}
	if !strings.Contains(m.String(), "machine \"t\" target=\"test\"") {
		t.Fatalf("printer missing header:\n%s", m)
	}
}

func TestMachineVerifyRejectsBadPhiOrder(t *testing.T) {
	m := NewModule("t", "test")
	fn := &Function{Name: "f", Entry: 0}
	m.Functions = append(m.Functions, fn)
	v := fn.NewVReg(GPR32, 32, true, false, "")
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpLi, Dst: v.ID, Args: []Operand{Imm(1)}},
		{Op: OpPhi, Dst: v.ID, Phi: []PhiIncoming{{Block: 0, Value: Reg(v.ID)}}},
		{Op: OpRet, Dst: -1},
	}
	if err := m.Verify(); err == nil {
		t.Fatalf("expected phi-order verification error")
	}
}
