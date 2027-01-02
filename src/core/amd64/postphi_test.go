package amd64

import (
	"testing"

	"goc/core/machine"
)

func postPhiTestFunc() (*machine.Function, map[int]int) {
	fn := &machine.Function{Name: "f", Entry: 0}
	for i := 0; i < 4; i++ {
		fn.VRegs = append(fn.VRegs, &machine.VReg{ID: i, Class: machine.GPR64, Bits: 64})
	}
	color := map[int]int{
		0: RegR9,  // producer destination
		1: RegRBP, // producer source
		2: RegR12, // intervening temporary
		3: RegRDI, // intervening source
	}
	return fn, color
}

func postPhiNewInstr(op machine.Op, dst int, args ...machine.Operand) *machine.Instr {
	return &machine.Instr{
		Op: op, Dst: dst, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Args: args,
	}
}

func postPhiTestBlock(fn *machine.Function) *machine.Block {
	b := fn.NewBlock("b0")
	add := func(dst int, src machine.Operand) *machine.Instr {
		return postPhiNewInstr(machine.OpAddImm, dst, src, machine.Imm(1))
	}
	prod := add(0, machine.Reg(1))
	mid := add(2, machine.Reg(3))
	mv := &machine.Instr{
		Op: machine.OpMv, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		HasPhysDst: true, DstPhys: RegRBX,
		Args: []machine.Operand{machine.Phys(RegR9)},
	}
	ret := &machine.Instr{
		Op: machine.OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Args: []machine.Operand{machine.Phys(RegRBX)},
	}
	b.Instrs = []*machine.Instr{prod, mid, mv, ret}
	return b
}

func TestX64CoalescePhiCopies(t *testing.T) {
	fn, color := postPhiTestFunc()
	b := postPhiTestBlock(fn)
	if got := x64CoalescePhiCopies(fn, color); got != 1 {
		t.Fatalf("changes = %d, want 1", got)
	}
	if color[0] != RegRBX {
		t.Fatalf("producer color = r%d, want r%d", color[0], RegRBX)
	}
	if len(b.Instrs) != 3 {
		t.Fatalf("instructions = %d, want 3", len(b.Instrs))
	}
	for _, in := range b.Instrs {
		if in.Op == machine.OpMv && in.HasPhysDst && in.DstPhys == RegRBX {
			t.Fatalf("physical phi copy survived coalescing")
		}
	}
}

func TestX64FoldCallReturns(t *testing.T) {
	fn := &machine.Function{Name: "wrap", Entry: 0}
	fn.VRegs = []*machine.VReg{
		{ID: 0, Class: machine.GPR64, Bits: 64},
		{ID: 1, Class: machine.FPR64, Bits: 64},
	}
	color := map[int]int{0: RegR8, 1: RegXMM1}
	b := fn.NewBlock("b0")
	b.Instrs = []*machine.Instr{
		{Op: machine.OpCall, Dst: 0, Callee: "ext", Slot: -1, Target: -1, True: -1, False: -1, Default: -1},
		{Op: machine.OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(0)}},
		{Op: machine.OpCall, Dst: 1, Callee: "fext", Slot: -1, Target: -1, True: -1, False: -1, Default: -1},
		{Op: machine.OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(1)}},
	}
	if got := x64FoldCallResults(fn, color); got != 2 {
		t.Fatalf("changes = %d, want 2", got)
	}
	if color[0] != RegRAX || color[1] != RegXMM0 {
		t.Fatalf("colors = r%d/xmm%d, want rax/xmm0", color[0], color[1])
	}
}

func TestX64FoldCallResultsIntoNextUse(t *testing.T) {
	fn := &machine.Function{Name: "use", Entry: 0}
	fn.VRegs = []*machine.VReg{
		{ID: 0, Class: machine.GPR64, Bits: 64},
		{ID: 1, Class: machine.GPR64, Bits: 64},
	}
	color := map[int]int{0: RegR8, 1: RegR9}
	b := fn.NewBlock("b0")
	b.Instrs = []*machine.Instr{
		{Op: machine.OpCall, Dst: 0, Callee: "ext", Slot: -1, Target: -1, True: -1, False: -1, Default: -1},
		{Op: machine.OpAddImm, Dst: 1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(0), machine.Imm(1)}},
		{Op: machine.OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(1)}},
	}
	if got := x64FoldCallResults(fn, color); got != 1 {
		t.Fatalf("changes = %d, want 1", got)
	}
	if color[0] != RegRAX {
		t.Fatalf("result color = r%d, want rax", color[0])
	}
}

func TestX64FoldCallReturnsKeepsExtraUse(t *testing.T) {
	fn := &machine.Function{Name: "wrap2", Entry: 0}
	fn.VRegs = []*machine.VReg{{ID: 0, Class: machine.GPR64, Bits: 64}}
	color := map[int]int{0: RegR8}
	b := fn.NewBlock("b0")
	b.Instrs = []*machine.Instr{
		{Op: machine.OpCall, Dst: 0, Callee: "ext", Slot: -1, Target: -1, True: -1, False: -1, Default: -1},
		{Op: machine.OpAddImm, Dst: 0, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(0), machine.Imm(1)}},
		{Op: machine.OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(0)}},
	}
	if got := x64FoldCallResults(fn, color); got != 0 {
		t.Fatalf("changes = %d, want 0", got)
	}
	if color[0] != RegR8 {
		t.Fatalf("color = r%d, want r%d", color[0], RegR8)
	}
}

func TestX64CoalescePhiCopiesKeepsLiveSource(t *testing.T) {
	fn, color := postPhiTestFunc()
	b := postPhiTestBlock(fn)
	// Reuse the producer value after the copy: r9 remains live, so the copy
	// cannot be absorbed without clobbering that later use.
	keep := postPhiNewInstr(machine.OpAddImm, 2, machine.Reg(0), machine.Imm(1))
	b.Instrs = append(b.Instrs[:len(b.Instrs)-1], keep, b.Instrs[len(b.Instrs)-1])
	if got := x64CoalescePhiCopies(fn, color); got != 0 {
		t.Fatalf("changes = %d, want 0", got)
	}
	if color[0] != RegR9 || len(b.Instrs) != 5 {
		t.Fatalf("unexpected rewrite: color=%d instrs=%d", color[0], len(b.Instrs))
	}
}

func TestX64CoalescePhiCopiesRespectsTouchedDest(t *testing.T) {
	fn, color := postPhiTestFunc()
	// The intervening temporary writes rbx (via its different vreg color), so
	// retargeting the producer to rbx would clobber that temporary.
	color[2] = RegRBX
	b := postPhiTestBlock(fn)
	if got := x64CoalescePhiCopies(fn, color); got != 0 {
		t.Fatalf("changes = %d, want 0", got)
	}
	if color[0] != RegR9 || len(b.Instrs) != 4 {
		t.Fatalf("unexpected rewrite: color=%d instrs=%d", color[0], len(b.Instrs))
	}
}
