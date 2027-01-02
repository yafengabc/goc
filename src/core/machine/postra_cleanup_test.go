package machine

import (
	"testing"

	"goc/core/alias"
)

// buildPhysicalFn builds a physical-form function with a single entry block
// containing the given instructions and one private spill slot (VReg >= 0).
// Physical form has no virtual registers, so it is exercised without SSA
// verification. All instructions carry Dst: -1 (the Instr zero value for Dst
// is 0, which would otherwise masquerade as a virtual destination).
func buildPhysicalFn(ops ...*Instr) *Function {
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	fn.Slots = []*StackSlot{{ID: 0, Size: 4, Align: 4, VReg: 0}}
	fn.NewBlock("entry").Instrs = ops
	return fn
}

func physMove(dst, src int) *Instr {
	return &Instr{Op: OpMv, Dst: -1, HasPhysDst: true, DstPhys: dst, Args: []Operand{Phys(src)}}
}

func TestEliminateSelfMovesPhys(t *testing.T) {
	fn := buildPhysicalFn(
		physMove(5, 5), // self -> remove
		physMove(6, 5), // non-self -> keep
		&Instr{Op: OpLi, Dst: -1, HasPhysDst: true, DstPhys: 7, Args: []Operand{Imm(1)}}, // keep
		&Instr{Op: OpRet, Dst: -1, Args: []Operand{Phys(6)}},
	)
	n := EliminateSelfMoves(fn)
	if n != 1 {
		t.Fatalf("EliminateSelfMoves = %d, want 1", n)
	}
	got := fn.Blocks[0].Instrs
	if len(got) != 3 || got[0].Op != OpMv || got[0].DstPhys != 6 || got[0].Args[0].Phys != 5 {
		t.Fatalf("unexpected result:\n%s", fn)
	}
}

func TestEliminateSelfMovesVReg(t *testing.T) {
	// A vreg self move is not valid SSA (the vreg would be double-defined), but
	// the pass must still remove it without crashing. Construct directly.
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	fn.NewVReg(GPR32, 32, true, false, "a")
	b := fn.NewBlock("entry")
	b.Instrs = []*Instr{
		{Op: OpMv, Dst: 0, Args: []Operand{Reg(0)}}, // self -> remove
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(0)}},
	}
	if n := EliminateSelfMoves(fn); n != 1 {
		t.Fatalf("EliminateSelfMoves = %d, want 1", n)
	}
	if len(b.Instrs) != 1 || b.Instrs[0].Op != OpRet {
		t.Fatalf("self vreg move not removed:\n%s", fn)
	}
}

func TestEliminateSelfMovesKeepsOffsetAndMismatch(t *testing.T) {
	fn := buildPhysicalFn(
		physMove(5, 5), // self -> remove
		physMove(6, 7), // non-self -> keep
		&Instr{Op: OpRet, Dst: -1, Args: []Operand{Phys(6)}},
	)
	if n := EliminateSelfMoves(fn); n != 1 {
		t.Fatalf("EliminateSelfMoves = %d, want 1", n)
	}

	// A vreg move whose source carries a non-zero offset is an address
	// computation, never a self copy.
	fn2 := &Function{Name: "g", Entry: 0, RetBits: 32}
	fn2.NewVReg(GPR32, 32, true, false, "a")
	b2 := fn2.NewBlock("entry")
	b2.Instrs = []*Instr{
		{Op: OpMv, Dst: 0, Args: []Operand{RegOff(0, 4)}}, // offset != 0: not self
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(0)}},
	}
	if n := EliminateSelfMoves(fn2); n != 0 {
		t.Fatalf("offset move wrongly removed:\n%s", fn2)
	}
}

func TestCleanupPostRACopiesDeadMoves(t *testing.T) {
	m := NewModule("deadcopy", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32, ParamBits: []int{32}, ParamPtr: []bool{false}}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "p")
	fn.Params = []int{p.ID}
	a := fn.NewVReg(GPR32, 32, true, false, "a") // dead copy destination
	b := fn.NewVReg(GPR32, 32, true, false, "b") // live copy destination
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpMv, Dst: a.ID, Args: []Operand{Reg(p.ID)}}, // dead
		{Op: OpMv, Dst: b.ID, Args: []Operand{Reg(p.ID)}}, // live
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(b.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := CleanupPostRACopies(fn); n != 1 {
		t.Fatalf("CleanupPostRACopies = %d, want 1\n%s", n, fn)
	}
	got := fn.Blocks[0].Instrs
	if len(got) != 2 || got[0].Op != OpMv || got[1].Op != OpRet {
		t.Fatalf("dead copy not removed:\n%s", fn)
	}
	if got[0].Dst != b.ID {
		t.Fatalf("live copy dst changed:\n%s", fn)
	}
}

func TestCleanupPostRACopiesKeepsLive(t *testing.T) {
	m := NewModule("livecopy", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32, ParamBits: []int{32}, ParamPtr: []bool{false}}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "p")
	fn.Params = []int{p.ID}
	b := fn.NewVReg(GPR32, 32, true, false, "b")
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpMv, Dst: b.ID, Args: []Operand{Reg(p.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(b.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := CleanupPostRACopies(fn); n != 0 {
		t.Fatalf("live copy removed, changes=%d\n%s", n, fn)
	}
}

func TestCleanupPostRACopiesKeepsCallTerminatorSideEffects(t *testing.T) {
	m := NewModule("sidefx", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	m.Functions = append(m.Functions, &Function{Name: "ext", External: true, RetBits: 32})
	fn := &Function{Name: "f", Entry: 0, RetBits: 32, ParamBits: []int{32}, ParamPtr: []bool{false}}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "p")
	fn.Params = []int{p.ID}
	x := fn.NewVReg(GPR32, 32, true, false, "x")   // dead li (pure) -> removed
	ld := fn.NewVReg(GPR32, 32, true, false, "ld") // dead load (not pure) -> kept
	r := fn.NewVReg(GPR32, 32, true, false, "r")   // call result, unused -> kept (call not pure)
	slot := fn.NewStackSlot(4, 4)
	slot.VReg = p.ID
	slotOp := StackOperand(slot.ID)
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpLi, Dst: x.ID, Args: []Operand{Imm(5)}},
		{Op: OpLoad, Width: 32, Signed: true, Dst: ld.ID, Args: []Operand{slotOp}},
		{Op: OpCall, Dst: r.ID, Callee: "ext"},
		{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{slotOp, Reg(p.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(p.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	if n := CleanupPostRACopies(fn); n != 1 {
		t.Fatalf("CleanupPostRACopies = %d, want 1\n%s", n, fn)
	}
	got := fn.Blocks[0].Instrs
	if len(got) != 4 || got[0].Op != OpLoad || got[1].Op != OpCall || got[2].Op != OpStore || got[3].Op != OpRet {
		t.Fatalf("side-effecting instructions removed:\n%s", fn)
	}
}

func TestCleanupPostRACopiesPhysDeadAndLive(t *testing.T) {
	fn := buildPhysicalFn(
		physMove(5, 10), // dead -> remove
		&Instr{Op: OpLi, Dst: -1, HasPhysDst: true, DstPhys: 6, Args: []Operand{Imm(1)}},            // dead -> remove
		&Instr{Op: OpAdd, Dst: -1, HasPhysDst: true, DstPhys: 7, Args: []Operand{Phys(8), Phys(9)}}, // live
		&Instr{Op: OpRet, Dst: -1, Args: []Operand{Phys(7)}},
	)
	if n := CleanupPostRACopies(fn); n != 2 {
		t.Fatalf("CleanupPostRACopies = %d, want 2\n%s", n, fn)
	}
	got := fn.Blocks[0].Instrs
	if len(got) != 2 || got[0].Op != OpAdd || got[1].Op != OpRet {
		t.Fatalf("phys dead copies not removed:\n%s", fn)
	}
}

func TestCleanupPostRACopiesPhysLiveAcrossCallKept(t *testing.T) {
	// A physical copy whose destination is used after a call is conservatively
	// kept (no caller-saved info), even though the call would clobber it.
	fn := buildPhysicalFn(
		physMove(5, 10),
		&Instr{Op: OpCall, Dst: -1, Callee: "ext"},
		&Instr{Op: OpAdd, Dst: -1, HasPhysDst: true, DstPhys: 7, Args: []Operand{Phys(5), Phys(6)}},
		&Instr{Op: OpRet, Dst: -1, Args: []Operand{Phys(7)}},
	)
	if n := CleanupPostRACopies(fn); n != 0 {
		t.Fatalf("call-live copy removed, changes=%d\n%s", n, fn)
	}
}

func TestCleanupPostRACopiesCopyChain(t *testing.T) {
	// mv r11, r10 ; mv r12, r11 ; ret r12  ->  mv r12, r10 ; ret r12
	fn := buildPhysicalFn(
		physMove(11, 10),
		physMove(12, 11),
		&Instr{Op: OpRet, Dst: -1, Args: []Operand{Phys(12)}},
	)
	if n := CleanupPostRACopies(fn); n != 2 {
		t.Fatalf("CleanupPostRACopies = %d, want 2 (1 fold + 1 removal)\n%s", n, fn)
	}
	got := fn.Blocks[0].Instrs
	if len(got) != 2 || got[0].Op != OpMv || got[0].DstPhys != 12 || got[0].Args[0].Phys != 10 || got[1].Op != OpRet {
		t.Fatalf("copy chain not folded to mv r12, r10:\n%s", fn)
	}
}

func TestFoldPostRAStackReloadsForwardImm(t *testing.T) {
	m := NewModule("reload", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	a := fn.NewVReg(GPR32, 32, true, false, "a")
	slot := fn.NewStackSlot(4, 4)
	slot.VReg = a.ID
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
	if n := FoldPostRAStackReloads(fn); n != 1 {
		t.Fatalf("FoldPostRAStackReloads = %d, want 1\n%s", n, fn)
	}
	if blk.Instrs[1].Op != OpLi || blk.Instrs[1].Args[0].Imm != 7 {
		t.Fatalf("load not forwarded to li 7:\n%s", fn)
	}
}

func TestFoldPostRAStackReloadsForwardPhysReg(t *testing.T) {
	fn := buildPhysicalFn(
		&Instr{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{{Kind: OpndSlot, Slot: 0}, Phys(5)}},
		&Instr{Op: OpLoad, Width: 32, Signed: true, Dst: -1, HasPhysDst: true, DstPhys: 6, Args: []Operand{{Kind: OpndSlot, Slot: 0}}},
		&Instr{Op: OpRet, Dst: -1, Args: []Operand{Phys(6)}},
	)
	if n := FoldPostRAStackReloads(fn); n != 1 {
		t.Fatalf("FoldPostRAStackReloads = %d, want 1\n%s", n, fn)
	}
	got := fn.Blocks[0].Instrs
	if got[1].Op != OpMv || got[1].DstPhys != 6 || got[1].Args[0].Phys != 5 {
		t.Fatalf("phys reload not forwarded to mv r6, r5:\n%s", fn)
	}
}

func TestFoldPostRAStackReloadsMixedPhysStoreVRegLoad(t *testing.T) {
	// A physical store followed by virtual-destination loads must track the
	// loaded vreg as the new source, not a bogus physical register derived from
	// the virtual destination's empty DstPhys field.
	fn := &Function{Name: "mixed", Entry: 0, RetBits: 32}
	a := fn.NewVReg(GPR32, 32, true, false, "a")
	b := fn.NewVReg(GPR32, 32, true, false, "b")
	c := fn.NewVReg(GPR32, 32, true, false, "c")
	slot := fn.NewStackSlot(4, 4)
	slot.VReg = a.ID
	slotOp := StackOperand(slot.ID)
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{slotOp, Phys(5)}},
		{Op: OpLoad, Width: 32, Dst: a.ID, Args: []Operand{slotOp}},
		{Op: OpLoad, Width: 32, Dst: b.ID, Args: []Operand{slotOp}},
		{Op: OpAdd, Dst: c.ID, Width: 32, Args: []Operand{Reg(a.ID), Reg(b.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(c.ID)}},
	}
	if n := FoldPostRAStackReloads(fn); n != 2 {
		t.Fatalf("FoldPostRAStackReloads = %d, want 2\n%s", n, fn)
	}
	got := blk.Instrs
	if got[1].Op != OpMv || got[1].Args[0].Kind != OpndPhys || got[1].Args[0].Phys != 5 {
		t.Fatalf("first reload = %+v, want mv v%d, r5", got[1], a.ID)
	}
	if got[2].Op != OpMv || got[2].Args[0].Kind != OpndReg || got[2].Args[0].Reg != a.ID {
		t.Fatalf("second reload = %+v, want mv v%d, v%d", got[2], b.ID, a.ID)
	}
}

func TestFoldPostRAStackReloadsRegisterRedefined(t *testing.T) {
	// The source register is redefined between the store and the load; the
	// forward must be suppressed.
	fn := buildPhysicalFn(
		&Instr{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{{Kind: OpndSlot, Slot: 0}, Phys(5)}},
		&Instr{Op: OpLi, Dst: -1, HasPhysDst: true, DstPhys: 5, Args: []Operand{Imm(99)}}, // redefine r5
		&Instr{Op: OpLoad, Width: 32, Signed: true, Dst: -1, HasPhysDst: true, DstPhys: 6, Args: []Operand{{Kind: OpndSlot, Slot: 0}}},
		&Instr{Op: OpRet, Dst: -1, Args: []Operand{Phys(6)}},
	)
	if n := FoldPostRAStackReloads(fn); n != 0 {
		t.Fatalf("redefined source still forwarded, changes=%d\n%s", n, fn)
	}
	if fn.Blocks[0].Instrs[2].Op != OpLoad {
		t.Fatalf("load was rewritten despite source redefinition:\n%s", fn)
	}
}

func TestFoldPostRAStackReloadsCallBarrier(t *testing.T) {
	// Immediate value forwards across a call (private slot); a register source
	// does not (caller-saved clobber).
	fn := buildPhysicalFn(
		&Instr{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{{Kind: OpndSlot, Slot: 0}, Imm(7)}},
		&Instr{Op: OpCall, Dst: -1, Callee: "ext"},
		&Instr{Op: OpLoad, Width: 32, Signed: true, Dst: -1, HasPhysDst: true, DstPhys: 6, Args: []Operand{{Kind: OpndSlot, Slot: 0}}},
		&Instr{Op: OpRet, Dst: -1, Args: []Operand{Phys(6)}},
	)
	if n := FoldPostRAStackReloads(fn); n != 1 {
		t.Fatalf("imm reload should forward across call, changes=%d\n%s", n, fn)
	}
	if fn.Blocks[0].Instrs[2].Op != OpLi {
		t.Fatalf("imm load not forwarded to li:\n%s", fn)
	}

	fn2 := buildPhysicalFn(
		&Instr{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{{Kind: OpndSlot, Slot: 0}, Phys(5)}},
		&Instr{Op: OpCall, Dst: -1, Callee: "ext"},
		&Instr{Op: OpLoad, Width: 32, Signed: true, Dst: -1, HasPhysDst: true, DstPhys: 6, Args: []Operand{{Kind: OpndSlot, Slot: 0}}},
		&Instr{Op: OpRet, Dst: -1, Args: []Operand{Phys(6)}},
	)
	if n := FoldPostRAStackReloads(fn2); n != 0 {
		t.Fatalf("register reload forwarded across call, changes=%d\n%s", n, fn2)
	}
}

func TestFoldPostRAStackReloadsStoreBarrierAndAliasMismatch(t *testing.T) {
	// An overlapping store at a different offset invalidates the known value.
	fn := buildPhysicalFn(
		&Instr{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{{Kind: OpndSlot, Slot: 0, Offset: 0}, Imm(7)}},
		&Instr{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{{Kind: OpndSlot, Slot: 0, Offset: 2}, Imm(9)}},
		&Instr{Op: OpLoad, Width: 32, Signed: true, Dst: -1, HasPhysDst: true, DstPhys: 6, Args: []Operand{{Kind: OpndSlot, Slot: 0, Offset: 0}}},
		&Instr{Op: OpRet, Dst: -1, Args: []Operand{Phys(6)}},
	)
	if n := FoldPostRAStackReloads(fn); n != 0 {
		t.Fatalf("overlapping store barrier not respected, changes=%d\n%s", n, fn)
	}

	// A load of a different width than the store must not forward (alias
	// requires identical byte ranges).
	fn2 := buildPhysicalFn(
		&Instr{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{{Kind: OpndSlot, Slot: 0}, Imm(7)}},
		&Instr{Op: OpLoad, Width: 16, Signed: true, Dst: -1, HasPhysDst: true, DstPhys: 6, Args: []Operand{{Kind: OpndSlot, Slot: 0}}},
		&Instr{Op: OpRet, Dst: -1, Args: []Operand{Phys(6)}},
	)
	if n := FoldPostRAStackReloads(fn2); n != 0 {
		t.Fatalf("width-mismatched load forwarded, changes=%d\n%s", n, fn2)
	}
}

func TestFoldPostRAStackReloadsVolatileAtomicBoundary(t *testing.T) {
	// The shared Instr carries no volatile/atomic flag today, so the pass
	// treats all slot accesses as ordinary. Pin the alias-layer boundary the
	// pass relies on: a volatile or atomic store must never be forwarded.
	effects := alias.NewAnalyzer()
	loc := alias.Location{Object: alias.Object{Kind: alias.StackSlotObject, Name: "0"},
		Offset: 0, OffsetKnown: true, Size: 4, Align: 4}
	store := alias.Access{Kind: alias.Write, Loc: loc, Align: 4, Volatile: true}
	load := alias.Access{Kind: alias.Read, Loc: loc, Align: 4}
	if effects.CanForward(store, load) {
		t.Fatal("volatile store forwarded by alias layer")
	}
	store.Atomic = true
	store.Volatile = false
	if effects.CanForward(store, load) {
		t.Fatal("atomic store forwarded by alias layer")
	}
}

func TestOptimizePostRAIdempotent(t *testing.T) {
	fn := buildPhysicalFn(
		physMove(5, 5),   // self -> removed
		physMove(11, 10), // chain src
		physMove(12, 11), // folded + intermediate removed
		&Instr{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{{Kind: OpndSlot, Slot: 0}, Imm(7)}},
		&Instr{Op: OpLoad, Width: 32, Signed: true, Dst: -1, HasPhysDst: true, DstPhys: 6, Args: []Operand{{Kind: OpndSlot, Slot: 0}}},
		&Instr{Op: OpRet, Dst: -1, Args: []Operand{Phys(12)}},
	)
	first := OptimizePostRA(fn)
	if first == 0 {
		t.Fatalf("OptimizePostRA made no change\n%s", fn)
	}
	second := OptimizePostRA(fn)
	if second != 0 {
		t.Fatalf("OptimizePostRA not idempotent: second run = %d\n%s", second, fn)
	}
	if n := CleanupPostRACopies(fn); n != 0 {
		t.Fatalf("CleanupPostRACopies not idempotent: %d", n)
	}
	if n := FoldPostRAStackReloads(fn); n != 0 {
		t.Fatalf("FoldPostRAStackReloads not idempotent: %d", n)
	}
}

// TestPostRACleanupTargetIndependent verifies the shared semantics do not
// depend on any target description: the same function, built under an RV32 and
// an x64 target info, is cleaned identically.
func TestPostRACleanupTargetIndependent(t *testing.T) {
	build := func(target string, ptrBits, wordBits int) *Function {
		m := NewModule("tgt", target)
		m.Info = NewTargetInfo(target, ptrBits, wordBits)
		fn := &Function{Name: "f", Entry: 0, RetBits: 32, ParamBits: []int{32}, ParamPtr: []bool{false}}
		m.Functions = append(m.Functions, fn)
		p := fn.NewVReg(GPR32, 32, true, false, "p")
		fn.Params = []int{p.ID}
		a := fn.NewVReg(GPR32, 32, true, false, "a")
		b := fn.NewVReg(GPR32, 32, true, false, "b")
		slot := fn.NewStackSlot(4, 4)
		slot.VReg = p.ID
		slotOp := StackOperand(slot.ID)
		blk := fn.NewBlock("entry")
		blk.Instrs = []*Instr{
			{Op: OpMv, Dst: a.ID, Args: []Operand{Reg(p.ID)}}, // dead
			{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{slotOp, Imm(7)}},
			{Op: OpLoad, Width: 32, Signed: true, Dst: b.ID, Args: []Operand{slotOp}},
			{Op: OpRet, Dst: -1, Args: []Operand{Reg(b.ID)}},
		}
		return fn
	}
	rv := build("riscv32", 32, 32)
	x64 := build("x64", 64, 64)
	if n := OptimizePostRA(rv); n != 2 {
		t.Fatalf("rv32 OptimizePostRA = %d, want 2\n%s", n, rv)
	}
	if n := OptimizePostRA(x64); n != 2 {
		t.Fatalf("x64 OptimizePostRA = %d, want 2\n%s", n, x64)
	}
	if rv.String() != x64.String() {
		t.Fatalf("target-dependent cleanup:\nrv32:\n%s\nx64:\n%s", rv, x64)
	}
}
