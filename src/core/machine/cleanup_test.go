package machine

import "testing"

func TestMachineThreadBranchesWithCFG(t *testing.T) {
	m := NewModule("thread", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32, ParamBits: []int{32}, ParamPtr: []bool{false}}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "p")
	fn.Params = []int{p.ID}
	cond := fn.NewVReg(GPR32, 1, false, false, "cond")
	entry := fn.NewBlock("entry")
	tb := fn.NewBlock("t")
	fb := fn.NewBlock("f")
	merge := fn.NewBlock("merge")
	entry.Instrs = []*Instr{
		{Op: OpCmp, Dst: cond.ID, Cond: CondNe, Width: 32, Args: []Operand{Reg(p.ID), Imm(0)}},
		{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(cond.ID)}, True: tb.Index, False: fb.Index},
	}
	tb.Instrs = []*Instr{{Op: OpBr, Dst: -1, Target: merge.Index}}
	fb.Instrs = []*Instr{{Op: OpBr, Dst: -1, Target: merge.Index}}
	merge.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Reg(p.ID)}}}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	n := ThreadBranches(fn)
	if n == 0 {
		t.Fatalf("ThreadBranches made no change")
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after thread: %v\n%s", err, fn)
	}
}

func TestMachineFoldSharedEpilogues(t *testing.T) {
	m := NewModule("epi", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32, ParamBits: []int{32}, ParamPtr: []bool{false}}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "p")
	fn.Params = []int{p.ID}
	cond := fn.NewVReg(GPR32, 1, false, false, "cond")
	entry := fn.NewBlock("entry")
	b1 := fn.NewBlock("b1")
	b2 := fn.NewBlock("b2")
	entry.Instrs = []*Instr{
		{Op: OpCmp, Dst: cond.ID, Cond: CondNe, Width: 32, Args: []Operand{Reg(p.ID), Imm(0)}},
		{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(cond.ID)}, True: b1.Index, False: b2.Index},
	}
	b1.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Reg(p.ID)}}}
	b2.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Reg(p.ID)}}}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := FoldSharedEpilogues(fn); n != 1 {
		t.Fatalf("FoldSharedEpilogues = %d, want 1\n%s", n, fn)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after shared epilogue: %v\n%s", err, fn)
	}
	rets := 0
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in != nil && in.Op == OpRet {
				rets++
			}
		}
	}
	if rets != 1 {
		t.Fatalf("ret count = %d, want 1\n%s", rets, fn)
	}
}

func TestMachineLayoutBlocksReducesJumps(t *testing.T) {
	m := NewModule("layout", "test")
	m.Info = NewTargetInfo("test", 64, 64)
	fn := &Function{Name: "f", Entry: 0, RetBits: 0}
	m.Functions = append(m.Functions, fn)
	cond := fn.NewVReg(GPR64, 1, false, false, "c")
	b0 := fn.NewBlock("entry")
	b1 := fn.NewBlock("header")
	b2 := fn.NewBlock("body")
	b3 := fn.NewBlock("target")
	b4 := fn.NewBlock("stub")
	b0.Instrs = []*Instr{
		{Op: OpLi, Dst: cond.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Imm(1)}},
		{Op: OpBr, Dst: -1, Slot: -1, Target: b1.Index, True: -1, False: -1, Default: -1},
	}
	b1.Instrs = []*Instr{
		{Op: OpCondBr, Dst: -1, Slot: -1, Args: []Operand{Reg(cond.ID)}, Target: -1, True: b4.Index, False: b2.Index, Default: -1},
	}
	b2.Instrs = []*Instr{{Op: OpBr, Dst: -1, Slot: -1, Target: b1.Index, True: -1, False: -1, Default: -1}}
	b3.Instrs = []*Instr{{Op: OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1}}
	b4.Instrs = []*Instr{{Op: OpBr, Dst: -1, Slot: -1, Target: b3.Index, True: -1, False: -1, Default: -1}}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	order := []int{0, 1, 2, 3, 4}
	before := layoutOrderCost(fn, order)
	if n := LayoutBlocks(fn); n == 0 {
		t.Fatalf("LayoutBlocks made no change (cost=%d):\n%s", before, fn)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after LayoutBlocks: %v\n%s", err, fn)
	}
	if b4.Index >= b3.Index {
		t.Fatalf("stub b4=%d not placed before its target b3=%d\n%s", b4.Index, b3.Index, fn)
	}
	after := layoutOrderCost(fn, []int{0, 1, 2, 3, 4})
	if after >= before {
		t.Fatalf("layout cost did not drop: before=%d after=%d\n%s", before, after, fn)
	}
}

func TestMachineGlobalCSE(t *testing.T) {
	m := NewModule("gcse", "test")
	m.Info = NewTargetInfo("test", 64, 64)
	fn := &Function{Name: "f", Entry: 0, RetBits: 64, ParamBits: []int{64, 64}, ParamPtr: []bool{false, false}}
	m.Functions = append(m.Functions, fn)
	px := fn.NewVReg(GPR64, 64, true, false, "x")
	py := fn.NewVReg(GPR64, 64, true, false, "y")
	fn.Params = []int{px.ID, py.ID}
	v1 := fn.NewVReg(GPR64, 64, true, false, "a")
	v2 := fn.NewVReg(GPR64, 64, true, false, "b")
	v3 := fn.NewVReg(GPR64, 64, true, false, "c")
	entry := fn.NewBlock("entry")
	next := fn.NewBlock("next")
	entry.Instrs = []*Instr{
		{Op: OpAdd, Dst: v1.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Reg(px.ID), Reg(py.ID)}},
		{Op: OpBr, Dst: -1, Slot: -1, Target: next.Index, True: -1, False: -1, Default: -1},
	}
	next.Instrs = []*Instr{
		{Op: OpAdd, Dst: v2.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Reg(px.ID), Reg(py.ID)}},
		{Op: OpAdd, Dst: v3.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Reg(v1.ID), Reg(v2.ID)}},
		{Op: OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Reg(v3.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := GlobalCSE(fn); n != 1 {
		t.Fatalf("GlobalCSE = %d, want 1\n%s", n, fn)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after GlobalCSE: %v\n%s", err, fn)
	}
	foundAdd := false
	for _, in := range next.Instrs {
		if in.Op == OpAdd && in.Dst == v3.ID {
			foundAdd = true
			if in.Args[1].Reg != v1.ID {
				t.Fatalf("duplicate dominated add not replaced by dominating def: %+v", in.Args)
			}
		}
	}
	if !foundAdd {
		t.Fatalf("add lost after GlobalCSE:\n%s", fn)
	}
}

func TestMachineGlobalCSEKeepsSiblingExpressions(t *testing.T) {
	m := NewModule("gcse_sib", "test")
	m.Info = NewTargetInfo("test", 64, 64)
	fn := &Function{Name: "f", Entry: 0, RetBits: 64, ParamBits: []int{64, 64}, ParamPtr: []bool{false, false}}
	m.Functions = append(m.Functions, fn)
	px := fn.NewVReg(GPR64, 64, true, false, "x")
	py := fn.NewVReg(GPR64, 64, true, false, "y")
	fn.Params = []int{px.ID, py.ID}
	cond := fn.NewVReg(GPR64, 1, false, false, "c")
	vt := fn.NewVReg(GPR64, 64, true, false, "t")
	vf := fn.NewVReg(GPR64, 64, true, false, "f")
	res := fn.NewVReg(GPR64, 64, true, false, "r")
	entry := fn.NewBlock("entry")
	tb := fn.NewBlock("then")
	fb := fn.NewBlock("else")
	merge := fn.NewBlock("merge")
	entry.Instrs = []*Instr{
		{Op: OpLi, Dst: cond.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Imm(1)}},
		{Op: OpCondBr, Dst: -1, Slot: -1, Args: []Operand{Reg(cond.ID)}, Target: -1, True: tb.Index, False: fb.Index, Default: -1},
	}
	tb.Instrs = []*Instr{
		{Op: OpAdd, Dst: vt.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Reg(px.ID), Reg(py.ID)}},
		{Op: OpBr, Dst: -1, Slot: -1, Target: merge.Index, True: -1, False: -1, Default: -1},
	}
	fb.Instrs = []*Instr{
		{Op: OpAdd, Dst: vf.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Reg(px.ID), Reg(py.ID)}},
		{Op: OpBr, Dst: -1, Slot: -1, Target: merge.Index, True: -1, False: -1, Default: -1},
	}
	merge.Instrs = []*Instr{
		{Op: OpPhi, Dst: res.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Phi: []PhiIncoming{{Block: tb.Index, Value: Reg(vt.ID)}, {Block: fb.Index, Value: Reg(vf.ID)}}},
		{Op: OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Reg(res.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := GlobalCSE(fn); n != 0 {
		t.Fatalf("GlobalCSE merged sibling expressions: %d\n%s", n, fn)
	}
}

func TestMachineMergeBlocksUpdatesPhi(t *testing.T) {
	m := NewModule("mergeblk", "test")
	m.Info = NewTargetInfo("test", 64, 64)
	fn := &Function{Name: "f", Entry: 0, RetBits: 64}
	m.Functions = append(m.Functions, fn)
	x := fn.NewVReg(GPR64, 64, true, false, "x")
	y := fn.NewVReg(GPR64, 64, true, false, "y")
	a := fn.NewBlock("entry")
	b := fn.NewBlock("mid")
	c := fn.NewBlock("exit")
	a.Instrs = []*Instr{{Op: OpBr, Dst: -1, Target: b.Index, True: -1, False: -1, Default: -1}}
	b.Instrs = []*Instr{
		{Op: OpLi, Dst: x.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Imm(7)}},
		{Op: OpBr, Dst: -1, Slot: -1, Target: c.Index, True: -1, False: -1, Default: -1},
	}
	c.Instrs = []*Instr{
		{Op: OpPhi, Dst: y.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Phi: []PhiIncoming{{Block: b.Index, Value: Reg(x.ID)}}},
		{Op: OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Reg(y.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := MergeBlocks(fn); n == 0 {
		t.Fatalf("MergeBlocks made no change:\n%s", fn)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after MergeBlocks: %v\n%s", err, fn)
	}
	if len(fn.Blocks) != 2 {
		t.Fatalf("blocks = %d, want 2 (mid merged; phi exit kept)\n%s", len(fn.Blocks), fn)
	}
	found := false
	for _, blk := range fn.Blocks {
		for _, in := range blk.Instrs {
			if in.Op == OpPhi {
				if len(in.Phi) != 1 || in.Phi[0].Block != fn.Blocks[0].Index {
					t.Fatalf("phi incoming not retargeted to merged block: %+v", in.Phi)
				}
				found = true
			}
		}
	}
	if !found {
		t.Fatalf("phi lost:\n%s", fn)
	}
}

func TestMachineFoldReturnBlocksWithPhi(t *testing.T) {
	m := NewModule("retphi", "test")
	m.Info = NewTargetInfo("test", 64, 64)
	fn := &Function{Name: "f", Entry: 0, RetBits: 64, ParamBits: []int{64}, ParamPtr: []bool{false}}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR64, 64, true, false, "p")
	x := fn.NewVReg(GPR64, 64, true, false, "x")
	y := fn.NewVReg(GPR64, 64, true, false, "y")
	cond := fn.NewVReg(GPR64, 1, false, false, "cond")
	fn.Params = []int{p.ID}
	entry := fn.NewBlock("entry")
	b1 := fn.NewBlock("b1")
	b2 := fn.NewBlock("b2")
	entry.Instrs = []*Instr{
		{Op: OpCmp, Dst: cond.ID, Cond: CondNe, Width: 64, Args: []Operand{Reg(p.ID), Imm(0)}},
		{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(cond.ID)}, True: b1.Index, False: b2.Index},
	}
	b1.Instrs = []*Instr{
		{Op: OpLi, Dst: x.ID, Args: []Operand{Imm(1)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(x.ID)}},
	}
	b2.Instrs = []*Instr{
		{Op: OpLi, Dst: y.ID, Args: []Operand{Imm(2)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(y.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := FoldReturnBlocks(fn); n != 1 {
		t.Fatalf("FoldReturnBlocks = %d, want 1", n)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after FoldReturnBlocks: %v\n%s", err, fn)
	}
	rets, phis, brs := 0, 0, 0
	var shared *Block
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			switch in.Op {
			case OpRet:
				rets++
				shared = b
			case OpPhi:
				phis++
				if len(in.Phi) != 2 {
					t.Fatalf("shared phi incoming = %d, want 2", len(in.Phi))
				}
			case OpBr:
				if in.Target == len(fn.Blocks)-1 {
					brs++
				}
			}
		}
	}
	if rets != 1 || phis != 1 || brs != 2 || shared != fn.Blocks[len(fn.Blocks)-1] {
		t.Fatalf("after fold: rets=%d phis=%d shared-brs=%d\n%s", rets, phis, brs, fn)
	}
}

func TestMachineFoldReturnBlocksSameValueNoPhi(t *testing.T) {
	m := NewModule("retsame", "test")
	m.Info = NewTargetInfo("test", 64, 64)
	fn := &Function{Name: "f", Entry: 0, RetBits: 64}
	m.Functions = append(m.Functions, fn)
	x := fn.NewVReg(GPR64, 64, true, false, "x")
	cond := fn.NewVReg(GPR64, 1, false, false, "cond")
	entry := fn.NewBlock("entry")
	b1 := fn.NewBlock("b1")
	b2 := fn.NewBlock("b2")
	entry.Instrs = []*Instr{
		{Op: OpLi, Dst: x.ID, Args: []Operand{Imm(7)}},
		{Op: OpLi, Dst: cond.ID, Args: []Operand{Imm(1)}},
		{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(cond.ID)}, True: b1.Index, False: b2.Index},
	}
	b1.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Reg(x.ID)}}}
	b2.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Reg(x.ID)}}}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := FoldReturnBlocks(fn); n != 1 {
		t.Fatalf("FoldReturnBlocks = %d, want 1", n)
	}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in.Op == OpPhi {
				t.Fatalf("same-value returns should not need a phi\n%s", fn)
			}
		}
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v\n%s", err, fn)
	}
}

func TestMachineCleanupSpillSlots(t *testing.T) {
	m := NewModule("slot", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	a := fn.NewVReg(GPR32, 32, true, false, "a")
	b := fn.NewVReg(GPR32, 32, true, false, "b")
	slot := fn.NewStackSlot(4, 4)
	slot.VReg = a.ID
	slotOp := StackOperand(slot.ID)
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{slotOp, Imm(7)}},
		{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{slotOp, Imm(7)}}, // redundant
		{Op: OpLoad, Width: 32, Signed: true, Dst: a.ID, Args: []Operand{slotOp}},
		{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{slotOp, Imm(7)}}, // redundant
		{Op: OpLoad, Width: 32, Signed: true, Dst: b.ID, Args: []Operand{slotOp}},
		{Op: OpAdd, Dst: b.ID, Args: []Operand{Reg(b.ID), Reg(a.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(b.ID)}},
	}
	// Fix: single-def SSA; use a third vreg for the add result.
	c := fn.NewVReg(GPR32, 32, true, false, "c")
	blk.Instrs[5].Dst = c.ID
	blk.Instrs[6].Args = []Operand{Reg(c.ID)}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	n := CleanupSpillSlots(fn)
	if n == 0 {
		t.Fatalf("CleanupSpillSlots made no change\n%s", fn)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after slot cleanup: %v\n%s", err, fn)
	}
	// First sw kept, two duplicate sw removed, two loads become li; add/ret stay.
	var ops []Op
	for _, in := range blk.Instrs {
		ops = append(ops, in.Op)
	}
	want := []Op{OpStore, OpLi, OpLi, OpAdd, OpRet}
	if len(ops) != len(want) {
		t.Fatalf("ops = %v, want %v\n%s", ops, want, fn)
	}
	for i := range want {
		if ops[i] != want[i] {
			t.Fatalf("ops = %v, want %v\n%s", ops, want, fn)
		}
	}
}

func TestMachineCleanupSpillSlotsWidth64(t *testing.T) {
	m := NewModule("slot64", "test")
	m.Info = NewTargetInfo("test", 64, 64)
	fn := &Function{Name: "f", Entry: 0, RetBits: 64, ParamBits: []int{64}, ParamPtr: []bool{false}}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR64, 64, true, false, "p")
	fn.Params = []int{p.ID}
	a := fn.NewVReg(GPR64, 64, true, false, "a")
	sum := fn.NewVReg(GPR64, 64, true, false, "sum")
	slot := fn.NewStackSlot(8, 8)
	slot.VReg = p.ID
	slotOp := StackOperand(slot.ID)
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpStore, Width: 64, Dst: -1, Args: []Operand{slotOp, Reg(p.ID)}},
		{Op: OpStore, Width: 64, Dst: -1, Args: []Operand{slotOp, Reg(p.ID)}},
		{Op: OpLoad, Width: 64, Signed: true, Dst: a.ID, Args: []Operand{slotOp}},
		{Op: OpAdd, Dst: sum.ID, Args: []Operand{Reg(a.ID), Reg(p.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(sum.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := CleanupSpillSlots(fn); n == 0 {
		t.Fatalf("expected 64-bit spill cleanup")
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after 64-bit cleanup: %v\n%s", err, fn)
	}
	var ops []Op
	for _, in := range blk.Instrs {
		ops = append(ops, in.Op)
	}
	want := []Op{OpStore, OpMv, OpAdd, OpRet}
	if len(ops) != len(want) {
		t.Fatalf("ops = %v, want %v\n%s", ops, want, fn)
	}
	for i := range want {
		if ops[i] != want[i] {
			t.Fatalf("ops = %v, want %v\n%s", ops, want, fn)
		}
	}
}

func TestMachineCleanupSpillSlotsRegForwarding(t *testing.T) {
	m := NewModule("slotreg", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32, ParamBits: []int{32}, ParamPtr: []bool{false}}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "p")
	fn.Params = []int{p.ID}
	a := fn.NewVReg(GPR32, 32, true, false, "a")
	sum := fn.NewVReg(GPR32, 32, true, false, "sum")
	slot := fn.NewStackSlot(4, 4)
	slot.VReg = p.ID
	slotOp := StackOperand(slot.ID)
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{slotOp, Reg(p.ID)}},
		{Op: OpLoad, Width: 32, Signed: true, Dst: a.ID, Args: []Operand{slotOp}},
		{Op: OpAdd, Dst: sum.ID, Args: []Operand{Reg(a.ID), Reg(p.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(sum.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	n := CleanupSpillSlots(fn)
	if n == 0 {
		t.Fatalf("expected load forwarding")
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v\n%s", err, fn)
	}
	if blk.Instrs[1].Op != OpMv || blk.Instrs[1].Args[0].Reg != p.ID {
		t.Fatalf("load not forwarded to copy of p:\n%s", fn)
	}
}

func TestMachineCleanupSpillSlotsPrivateAcrossCall(t *testing.T) {
	m := NewModule("slotcall", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	ext := &Function{Name: "ext", External: true, RetBits: 0}
	m.Functions = append(m.Functions, ext)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	a := fn.NewVReg(GPR32, 32, true, false, "a")
	slot := fn.NewStackSlot(4, 4)
	slot.VReg = a.ID
	slotOp := StackOperand(slot.ID)
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{slotOp, Imm(7)}},
		{Op: OpCall, Dst: -1, Callee: "ext"},
		{Op: OpLoad, Width: 32, Signed: true, Dst: a.ID, Args: []Operand{slotOp}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(a.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := CleanupSpillSlots(fn); n == 0 {
		t.Fatalf("private spill slot should forward across call\n%s", fn)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v\n%s", err, fn)
	}
	if len(blk.Instrs) != 4 || blk.Instrs[2].Op != OpLi || blk.Instrs[2].Args[0].Imm != 7 {
		t.Fatalf("load after call was not forwarded to li 7:\n%s", fn)
	}
}

func TestMachineCleanupSpillSlotsEscapedSlotNotForwarded(t *testing.T) {
	m := NewModule("slotesc", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	a := fn.NewVReg(GPR32, 32, true, false, "a")
	slot := fn.NewStackSlot(4, 4) // VReg < 0: non-spill slot whose address may escape
	slotOp := StackOperand(slot.ID)
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{slotOp, Imm(7)}},
		{Op: OpLoad, Width: 32, Signed: true, Dst: a.ID, Args: []Operand{slotOp}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(a.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := CleanupSpillSlots(fn); n != 0 {
		t.Fatalf("escaped/non-spill slot must not be forwarded, changes=%d\n%s", n, fn)
	}
	if blk.Instrs[1].Op != OpLoad {
		t.Fatalf("load from escaped slot was rewritten:\n%s", fn)
	}
}
