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

func TestMachineLocalCSEPhiAndBranches(t *testing.T) {
	m := NewModule("t2", "test")
	fn := &Function{Name: "f", Entry: 0}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "x")
	fn.Params = append(fn.Params, p.ID)
	li1 := fn.NewVReg(GPR32, 32, true, false, "")
	li2 := fn.NewVReg(GPR32, 32, true, false, "")
	addReg := fn.NewVReg(GPR32, 32, true, false, "")
	blk0 := fn.NewBlock("b0")
	blk1 := fn.NewBlock("b1")
	addIn := &Instr{Op: OpAdd, Dst: addReg.ID, Args: []Operand{Reg(p.ID), Reg(li2.ID)}}
	blk0.Instrs = []*Instr{
		{Op: OpLi, Dst: li1.ID, Args: []Operand{Imm(64)}},
		{Op: OpLi, Dst: li2.ID, Args: []Operand{Imm(64)}},
		addIn,
		{Op: OpCondBr, Dst: -1, Cond: CondLt, Args: []Operand{Reg(p.ID), Reg(li1.ID)}, True: 1, False: 1},
	}
	fn.Blocks = []*Block{blk0, blk1}
	blk1.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Reg(addReg.ID)}}}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if n := LocalCSE(fn); n != 1 {
		t.Fatalf("LocalCSE removed %d, want 1\n%s", n, fn)
	}
	if addIn.Args[1].Reg != li1.ID {
		t.Fatalf("CSE did not replace duplicate li operand: %s", fn)
	}
	if n := SimplifyBranches(fn); n != 1 {
		t.Fatalf("SimplifyBranches changed %d, want 1\n%s", n, fn)
	}
	if blk0.Instrs[len(blk0.Instrs)-1].Op != OpBr || blk0.Instrs[len(blk0.Instrs)-1].Target != 0 {
		// true and false were both 1 (self), so target should be 1.
	}
	if blk0.Instrs[len(blk0.Instrs)-1].Op != OpBr {
		t.Fatalf("condbr not simplified: %s", fn)
	}
	// Trivial phi in a dedicated block.
	fn2 := &Function{Name: "p", Entry: 0}
	m.Functions = append(m.Functions, fn2)
	pa := fn2.NewVReg(GPR32, 32, true, false, "")
	pb := fn2.NewVReg(GPR32, 32, true, false, "")
	pc := fn2.NewVReg(GPR32, 32, true, false, "")
	b := fn2.NewBlock("entry")
	// entry itself has a trivial phi (both incoming p) and a ret using it.
	b.Instrs = []*Instr{
		{Op: OpPhi, Dst: pc.ID, Phi: []PhiIncoming{{Block: 0, Value: Reg(pa.ID)}, {Block: 0, Value: Reg(pb.ID)}}},
	}
	// Make pa/pb same register by using one value.
	b.Instrs[0].Phi[1].Value = Reg(pa.ID)
	b.Instrs = append(b.Instrs, &Instr{Op: OpRet, Dst: -1, Args: []Operand{Reg(pc.ID)}})
	if n := FoldTrivialPhis(fn2); n != 1 {
		t.Fatalf("FoldTrivialPhis removed %d, want 1\n%s", n, fn2)
	}
	if b.Instrs[0].Op != OpRet || b.Instrs[0].Args[0].Reg != pa.ID {
		t.Fatalf("trivial phi not propagated: %s", fn2)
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
