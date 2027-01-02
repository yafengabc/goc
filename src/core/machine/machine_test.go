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
	add1 := &Instr{Op: OpAddImm, Dst: b.ID, Args: []Operand{Reg(a.ID), Imm(1)}}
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
	cmpReg := fn.NewVReg(GPR32, 1, false, false, "")
	blk0 := fn.NewBlock("b0")
	blk1 := fn.NewBlock("b1")
	addIn := &Instr{Op: OpAdd, Dst: addReg.ID, Args: []Operand{Reg(p.ID), Reg(li2.ID)}}
	blk0.Instrs = []*Instr{
		{Op: OpLi, Dst: li1.ID, Args: []Operand{Imm(64)}},
		{Op: OpLi, Dst: li2.ID, Args: []Operand{Imm(64)}},
		addIn,
		{Op: OpCmp, Dst: cmpReg.ID, Cond: CondLt, Width: 32, Args: []Operand{Reg(p.ID), Reg(li1.ID)}},
		{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(cmpReg.ID)}, True: 1, False: 1},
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
	cond := fn2.NewVReg(GPR32, 1, false, false, "")
	entry := fn2.NewBlock("entry")
	left := fn2.NewBlock("left")
	right := fn2.NewBlock("right")
	entry.Instrs = []*Instr{
		{Op: OpCmp, Dst: cond.ID, Cond: CondEq, Width: 32, Args: []Operand{Reg(param.ID), Imm(0)}},
		{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(cond.ID)}, True: left.Index, False: right.Index},
	}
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
		vcond := fn.NewVReg(GPR32, 1, false, false, "")
		entry.Instrs = []*Instr{
			{Op: OpCmp, Dst: vcond.ID, Cond: CondLt, Width: width,
				Args: []Operand{Imm(0x100000000), Imm(1)}},
			{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(vcond.ID)}, True: tb.Index, False: fb.Index},
		}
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

func TestMachineUnifiedConditionAndVerifierNegative(t *testing.T) {
	// A CondBr must now consume a condition vreg, not inline compare operands.
	m := NewModule("oldcond", "test")
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "x")
	fn.Params = append(fn.Params, p.ID)
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpCondBr, Dst: -1, Cond: CondLt, Width: 32, Args: []Operand{Reg(p.ID), Imm(0)}, True: 0, False: 0},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(p.ID)}},
	}
	if err := m.Verify(); err == nil {
		t.Fatalf("legacy inline CondBr condition accepted")
	}
	// A conditional branch consuming an OpCmp vreg is valid and folds when the
	// comparison operands are constants.
	m2 := NewModule("fold", "test")
	fn2 := &Function{Name: "f", Entry: 0, RetBits: 32}
	m2.Functions = append(m2.Functions, fn2)
	cond := fn2.NewVReg(GPR32, 1, false, false, "")
	tv := fn2.NewVReg(GPR32, 32, true, false, "")
	fv := fn2.NewVReg(GPR32, 32, true, false, "")
	entry := fn2.NewBlock("entry")
	tb := fn2.NewBlock("t")
	fb := fn2.NewBlock("f")
	entry.Instrs = []*Instr{
		{Op: OpCmp, Dst: cond.ID, Cond: CondEq, Width: 64, Args: []Operand{Imm(5), Imm(5)}},
		{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(cond.ID)}, True: tb.Index, False: fb.Index},
	}
	tb.Instrs = []*Instr{{Op: OpLi, Dst: tv.ID, Args: []Operand{Imm(1)}}, {Op: OpRet, Dst: -1, Args: []Operand{Reg(tv.ID)}}}
	fb.Instrs = []*Instr{{Op: OpLi, Dst: fv.ID, Args: []Operand{Imm(2)}}, {Op: OpRet, Dst: -1, Args: []Operand{Reg(fv.ID)}}}
	if err := m2.Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
	if n := SimplifyBranches(fn2); n == 0 {
		t.Fatalf("const condition branch was not folded:\n%s", fn2)
	}
	if err := m2.Verify(); err != nil {
		t.Fatalf("verify after fold: %v", err)
	}
	if len(fn2.Blocks) != 2 {
		t.Fatalf("expected dead branch block pruned:\n%s", fn2)
	}
	last := fn2.Blocks[0].Instrs[len(fn2.Blocks[0].Instrs)-1]
	if last.Op != OpBr || last.Target != 1 {
		t.Fatalf("expected true target to survive:\n%s", fn2)
	}
}

func TestMachineOpTableOwnershipAndDefUse(t *testing.T) {
	m := NewModule("t", "test")
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "x")
	fn.Params = append(fn.Params, p.ID)
	r := fn.NewVReg(GPR32, 32, true, false, "")
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpAddImm, Dst: r.ID, Args: []Operand{Reg(p.ID), Imm(1)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(r.ID)}},
	}
	du := AnalyzeDefUse(fn)
	if d, ok := du.Def(r.ID); !ok || d.Block != 0 || d.Instr != 0 || d.Param {
		t.Fatalf("bad def: %+v", d)
	}
	uses := du.UsesOf(r.ID)
	if len(uses) != 1 || uses[0].Instr != 1 || uses[0].Arg != 0 || du.UseCount(r.ID) != 1 {
		t.Fatalf("bad uses: %+v", uses)
	}
	if d, ok := du.Def(p.ID); !ok || !d.Param {
		t.Fatalf("param def missing: %+v", d)
	}

	// The shared generic table must not contain RISC-V-flavoured mnemonics;
	// its memory operations are width-parameterized generic load/store.
	for _, bad := range []string{"addi", "andi", "ori", "xori", "slli", "srli", "srai", "slti", "sltiu", "seqz", "snez", "lb", "lbu", "lh", "lhu", "lw", "ld", "sb", "sh", "sw", "st"} {
		if _, ok := GenericOpTable().LookupName(bad); ok {
			t.Fatalf("generic op table still exposes target-style opcode %q", bad)
		}
	}
	if op, ok := GenericOpTable().LookupName("load"); !ok || op != OpLoad {
		t.Fatalf("generic load opcode missing from table: op=%v ok=%v", op, ok)
	}
	if op, ok := GenericOpTable().LookupName("store"); !ok || op != OpStore {
		t.Fatalf("generic store opcode missing from table: op=%v ok=%v", op, ok)
	}

	// Explicit target table: clone generic + private op range; unknown ops are
	// rejected by the verifier and no global registration is involved.
	ti := NewTargetInfo("test", 64, 64)
	if ti.Ops.Name() != "test" || GenericOpTable().Name() != "generic" {
		t.Fatalf("op table ownership confusion: %q / %q", ti.Ops.Name(), GenericOpTable().Name())
	}
	const opTestMagic Op = OpTargetBase + 1
	ti.Ops.Register(opTestMagic, OpInfo{Name: "test.magic", NArgs: 0, HasResult: true, Pure: true, Target: true})
	if !opTestMagic.IsTargetSpecific() || OpAddImm.IsTargetSpecific() {
		t.Fatalf("target opcode range boundary broken")
	}
	m.Info = ti
	if err := m.Verify(); err != nil {
		t.Fatalf("verify with explicit target: %v", err)
	}
	// A target private op is accepted only when its own table describes it.
	m2 := NewModule("t2", "test")
	fn2 := &Function{Name: "g", Entry: 0, RetBits: 32}
	m2.Functions = append(m2.Functions, fn2)
	magic := fn2.NewVReg(GPR32, 32, true, false, "")
	b := fn2.NewBlock("entry")
	b.Instrs = []*Instr{
		{Op: opTestMagic, Dst: magic.ID},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(magic.ID)}},
	}
	if err := m2.Verify(); err == nil {
		t.Fatalf("target-private op accepted without target table")
	}
	m2.Info = ti
	if err := m2.Verify(); err != nil {
		t.Fatalf("target-private op rejected with target table: %v", err)
	}
}

func TestMachineVerifyCallSignaturesAndSymbols(t *testing.T) {
	build := func(nargs int, paramBits int, variadic bool, callee string) *Module {
		m := NewModule("calls", "x64")
		m.Info = NewTargetInfo("x64", 64, 64)
		m.Globals = append(m.Globals, &Global{Name: "g", Size: 8, Align: 8})
		ext := &Function{
			Name: "ext", External: true, RetBits: 64, Variadic: variadic,
			ParamBits: []int{paramBits}, ParamPtr: []bool{false},
		}
		m.Functions = append(m.Functions, ext)
		fn := &Function{Name: "caller", Entry: 0, RetBits: 64,
			ParamBits: []int{64}, ParamPtr: []bool{false}}
		m.Functions = append(m.Functions, fn)
		p := fn.NewVReg(GPR64, 64, true, false, "p")
		fn.Params = append(fn.Params, p.ID)
		r := fn.NewVReg(GPR64, 64, true, false, "")
		addr := fn.NewVReg(GPR64, 64, false, true, "")
		blk := fn.NewBlock("entry")
		blk.Instrs = append(blk.Instrs, &Instr{Op: OpLa, Dst: addr.ID, Args: []Operand{Sym(callee, 0)}})
		args := make([]Operand, 0, nargs)
		for i := 0; i < nargs; i++ {
			args = append(args, Reg(p.ID))
		}
		blk.Instrs = append(blk.Instrs, &Instr{Op: OpCall, Dst: r.ID, Callee: callee, Args: args})
		blk.Instrs = append(blk.Instrs, &Instr{Op: OpRet, Dst: -1, Args: []Operand{Reg(r.ID)}})
		return m
	}
	if err := build(1, 64, false, "ext").Verify(); err != nil {
		t.Fatalf("valid call rejected: %v", err)
	}
	if err := build(0, 64, false, "ext").Verify(); err == nil {
		t.Fatalf("wrong call argument count accepted")
	}
	if err := build(1, 32, false, "ext").Verify(); err == nil {
		t.Fatalf("call argument type mismatch accepted")
	}
	if err := build(1, 64, false, "nope").Verify(); err == nil {
		t.Fatalf("call/la to undeclared symbol accepted")
	}
	if err := build(0, 64, true, "ext").Verify(); err == nil {
		t.Fatalf("variadic call with too few fixed args accepted")
	}
	if err := build(2, 64, true, "ext").Verify(); err != nil {
		t.Fatalf("valid variadic call rejected: %v", err)
	}

	// Global symbol table validation.
	bad := NewModule("badglob", "x64")
	bad.Info = NewTargetInfo("x64", 64, 64)
	bad.Globals = append(bad.Globals, &Global{Name: "g", Size: 4, Align: 4, Relocs: []Reloc{{Offset: 0, Symbol: "missing"}}})
	if err := bad.Verify(); err == nil {
		t.Fatalf("global reloc to unknown symbol accepted")
	}
	dup := NewModule("dupglob", "x64")
	dup.Info = NewTargetInfo("x64", 64, 64)
	dup.Globals = append(dup.Globals, &Global{Name: "g", Size: 4}, &Global{Name: "g", Size: 4})
	if err := dup.Verify(); err == nil {
		t.Fatalf("duplicate global accepted")
	}
}

func TestMachineVerifyLoopPhiEdgeDomination(t *testing.T) {
	m := NewModule("loop", "test")
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	entry := fn.NewBlock("entry")
	hdr := fn.NewBlock("header")
	body := fn.NewBlock("body")
	n := fn.NewVReg(GPR32, 32, true, false, "n")
	fn.Params = append(fn.Params, n.ID)
	iv := fn.NewVReg(GPR32, 32, true, false, "iv")
	nxt := fn.NewVReg(GPR32, 32, true, false, "")
	entry.Instrs = []*Instr{{Op: OpBr, Dst: -1, Target: hdr.Index}}
	hdr.Instrs = []*Instr{
		{Op: OpPhi, Dst: iv.ID, Phi: []PhiIncoming{
			{Block: entry.Index, Value: Reg(n.ID)},
			{Block: body.Index, Value: Reg(nxt.ID)},
		}},
		{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(iv.ID)}, True: body.Index, False: body.Index},
	}
	body.Instrs = []*Instr{
		{Op: OpAddImm, Dst: nxt.ID, Args: []Operand{Reg(iv.ID), Imm(1)}},
		{Op: OpBr, Dst: -1, Target: hdr.Index},
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("legal loop phi rejected: %v", err)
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
