package machine

import (
	"strings"
	"testing"
)

func TestMachineCopyPropAndDCE(t *testing.T) {
	m := NewModule("t", "test")
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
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
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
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
		{Op: OpCondBr, Dst: -1, Cond: CondLt, Width: 32, Args: []Operand{Reg(p.ID), Reg(li1.ID)}, True: 1, False: 1},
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

func TestMachineCFGDominatorsAndSwitch(t *testing.T) {
	m := NewModule("cfg", "test")
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "x")
	fn.Params = append(fn.Params, p.ID)
	t1 := fn.NewVReg(GPR32, 32, true, false, "")
	t2 := fn.NewVReg(GPR32, 32, true, false, "")
	b0 := fn.NewBlock("entry")
	b1 := fn.NewBlock("one")
	b2 := fn.NewBlock("two")
	b0.Instrs = []*Instr{
		{Op: OpSwitch, Dst: -1, Args: []Operand{Reg(p.ID)}, Default: b2.Index,
			Cases: []SwitchCase{{Value: 7, Dest: b1.Index}}},
	}
	// Each target defines its own result (and both return it).
	b1.Instrs = []*Instr{{Op: OpLi, Dst: t1.ID, Args: []Operand{Imm(1)}}, {Op: OpRet, Dst: -1, Args: []Operand{Reg(t1.ID)}}}
	b2.Instrs = []*Instr{{Op: OpLi, Dst: t2.ID, Args: []Operand{Imm(2)}}, {Op: OpRet, Dst: -1, Args: []Operand{Reg(t2.ID)}}}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
	cfg := BuildCFG(fn)
	if len(cfg.Preds[b1.Index]) != 1 || cfg.Preds[b1.Index][0] != b0.Index || len(cfg.Preds[b2.Index]) != 1 {
		t.Fatalf("switch CFG preds wrong: %+v", cfg.Preds)
	}
	dom := computeDominators(fn, cfg)
	if !dom.Dominates(b0.Index, b1.Index) || !dom.Dominates(b0.Index, b2.Index) {
		t.Fatalf("entry should dominate switch targets")
	}
}

func TestMachineVerifierRejectsSSABreaks(t *testing.T) {
	// Duplicate definition.
	m := NewModule("dup", "test")
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	v := fn.NewVReg(GPR32, 32, true, false, "")
	b := fn.NewBlock("entry")
	b.Instrs = []*Instr{
		{Op: OpLi, Dst: v.ID, Args: []Operand{Imm(1)}},
		{Op: OpLi, Dst: v.ID, Args: []Operand{Imm(2)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(v.ID)}},
	}
	if err := m.Verify(); err == nil {
		t.Fatalf("duplicate definition accepted")
	}
	// Non-dominating use.
	m2 := NewModule("dom", "test")
	fn2 := &Function{Name: "g", Entry: 0, RetBits: 32}
	m2.Functions = append(m2.Functions, fn2)
	def := fn2.NewVReg(GPR32, 32, true, false, "")
	param := fn2.NewVReg(GPR32, 32, true, false, "x")
	fn2.Params = append(fn2.Params, param.ID)
	entry := fn2.NewBlock("entry")
	left := fn2.NewBlock("left")
	right := fn2.NewBlock("right")
	entry.Instrs = []*Instr{{Op: OpCondBr, Dst: -1, Cond: CondEq, Width: 32,
		Args: []Operand{Reg(param.ID), Imm(0)}, True: left.Index, False: right.Index}}
	left.Instrs = []*Instr{{Op: OpLi, Dst: def.ID, Args: []Operand{Imm(7)}}, {Op: OpRet, Dst: -1, Args: []Operand{Reg(def.ID)}}}
	right.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Reg(def.ID)}}}
	if err := m2.Verify(); err == nil {
		t.Fatalf("non-dominating use accepted")
	}
}

func TestMachineSimplifyBranchesWidthAndPrune(t *testing.T) {
	build := func(width int) *Module {
		m := NewModule("br", "test")
		fn := &Function{Name: "f", Entry: 0, RetBits: 32}
		m.Functions = append(m.Functions, fn)
		entry := fn.NewBlock("entry")
		tb := fn.NewBlock("true")
		fb := fn.NewBlock("false")
		v1 := fn.NewVReg(GPR32, 32, true, false, "")
		v2 := fn.NewVReg(GPR32, 32, true, false, "")
		entry.Instrs = []*Instr{{Op: OpCondBr, Dst: -1, Cond: CondLt, Width: width,
			Args: []Operand{Imm(0x100000000), Imm(1)}, True: tb.Index, False: fb.Index}}
		tb.Instrs = []*Instr{{Op: OpLi, Dst: v1.ID, Args: []Operand{Imm(1)}}, {Op: OpRet, Dst: -1, Args: []Operand{Reg(v1.ID)}}}
		fb.Instrs = []*Instr{{Op: OpLi, Dst: v2.ID, Args: []Operand{Imm(2)}}, {Op: OpRet, Dst: -1, Args: []Operand{Reg(v2.ID)}}}
		return m
	}
	// Width 32: low word 0 < 1 -> true target survives.
	m32 := build(32)
	if n := SimplifyBranches(m32.Functions[0]); n == 0 {
		t.Fatalf("SimplifyBranches made no change")
	}
	fn32 := m32.Functions[0]
	if err := m32.Verify(); err != nil {
		t.Fatalf("verify 32: %v", err)
	}
	if len(fn32.Blocks) != 2 {
		t.Fatalf("expected unreachable block pruned, blocks=%d\n%s", len(fn32.Blocks), fn32)
	}
	if fn32.Blocks[0].Instrs[len(fn32.Blocks[0].Instrs)-1].Target != 1 {
		t.Fatalf("width32 branch target wrong:\n%s", fn32)
	}
	// Width 64: 0x100000000 < 1 is false -> false target survives.
	m64 := build(64)
	if n := SimplifyBranches(m64.Functions[0]); n == 0 {
		t.Fatalf("SimplifyBranches made no change")
	}
	fn64 := m64.Functions[0]
	if err := m64.Verify(); err != nil {
		t.Fatalf("verify 64: %v", err)
	}
	if len(fn64.Blocks) != 2 {
		t.Fatalf("expected unreachable block pruned, blocks=%d\n%s", len(fn64.Blocks), fn64)
	}
	if fn64.Blocks[0].Instrs[len(fn64.Blocks[0].Instrs)-1].Target != 1 {
		t.Fatalf("width64 branch target wrong:\n%s", fn64)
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
