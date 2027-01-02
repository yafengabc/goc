package machine

import (
	"testing"
)

func buildPostRACallModule() *Module {
	m := NewModule("postra-call", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	m.Functions = append(m.Functions, &Function{Name: "ext", External: true, RetBits: 32})
	fn := &Function{Name: "f", Entry: 0, RetBits: 32, ParamBits: []int{32}, ParamPtr: []bool{false}}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "p")
	fn.Params = append(fn.Params, p.ID)
	r := fn.NewVReg(GPR32, 32, true, false, "")
	out := fn.NewVReg(GPR32, 32, true, false, "")
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpCall, Dst: r.ID, Callee: "ext"},
		{Op: OpAdd, Dst: out.ID, Args: []Operand{Reg(p.ID), Reg(r.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(out.ID)}},
	}
	if err := m.Verify(); err != nil {
		panic(err)
	}
	return m
}

func TestVerifyRAAcceptsAndDetectsCorruption(t *testing.T) {
	m := buildPostRACallModule()
	fn := m.Functions[1]
	spec := RegAllocSpec{Class: GPR32, Palette: []int{5, 6, 10}, CallerSaved: map[int]bool{5: true, 6: true}}
	res, err := AllocateRegisters(fn, spec)
	if err != nil {
		t.Fatalf("alloc: %v", err)
	}
	if err := VerifyRA(fn, res, spec); err != nil {
		t.Fatalf("VerifyRA on fresh allocation: %v", err)
	}

	// Caller-saved color for a value live across a call must be reported.
	// Find the parameter color and force it caller-saved.
	p := fn.Params[0]
	badColor := make(map[int]int, len(res.Color))
	for k, v := range res.Color {
		badColor[k] = v
	}
	badColor[p] = 5
	bad := *res
	bad.Color = badColor
	bad.ParamColors = append([]int(nil), res.ParamColors...)
	for i, id := range fn.Params {
		if id == p {
			bad.ParamColors[i] = 5
		}
	}
	if err := VerifyRA(fn, &bad, spec); err == nil {
		t.Fatalf("VerifyRA accepted call-live v%d colored caller-saved r5", p)
	}

	// Missing color for a live vreg.
	bad3 := *res
	bad3.Color = map[int]int{}
	for k, v := range res.Color {
		bad3.Color[k] = v
	}
	delete(bad3.Color, 1)
	if err := VerifyRA(fn, &bad3, spec); err == nil {
		t.Fatalf("VerifyRA accepted uncolored live vreg")
	}
}

func TestVerifyRADetectsInterferenceColorConflict(t *testing.T) {
	m := NewModule("postra-interfere", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32, ParamBits: []int{32, 32}, ParamPtr: []bool{false, false}}
	m.Functions = append(m.Functions, fn)
	a := fn.NewVReg(GPR32, 32, true, false, "a")
	b := fn.NewVReg(GPR32, 32, true, false, "b")
	sum := fn.NewVReg(GPR32, 32, true, false, "")
	fn.Params = []int{a.ID, b.ID}
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpAdd, Dst: sum.ID, Args: []Operand{Reg(a.ID), Reg(b.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(sum.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	spec := RegAllocSpec{Class: GPR32, Palette: []int{5, 6}}
	res, err := AllocateRegisters(fn, spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyRA(fn, res, spec); err != nil {
		t.Fatalf("fresh allocation rejected: %v", err)
	}
	bad := *res
	bad.Color = map[int]int{}
	for k, v := range res.Color {
		bad.Color[k] = v
	}
	bad.Color[a.ID] = res.Color[a.ID]
	bad.Color[b.ID] = res.Color[a.ID]
	bad.ParamColors = append([]int(nil), res.ParamColors...)
	bad.ParamColors[1] = res.Color[a.ID]
	if err := VerifyRA(fn, &bad, spec); err == nil {
		t.Fatalf("VerifyRA accepted same color for interfering params")
	}
}

func TestVerifyRASpilledParams(t *testing.T) {
	m := NewModule("postra-spill", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	const nparams = 5
	var params []int
	for i := 0; i < nparams; i++ {
		v := fn.NewVReg(GPR32, 32, true, false, "")
		params = append(params, v.ID)
	}
	fn.Params = params
	fn.ParamBits = []int{32, 32, 32, 32, 32}
	fn.ParamPtr = []bool{false, false, false, false, false}
	acc := params[0]
	blk := fn.NewBlock("entry")
	var instrs []*Instr
	for i := 1; i < nparams; i++ {
		nv := fn.NewVReg(GPR32, 32, true, false, "")
		instrs = append(instrs, &Instr{Op: OpAdd, Dst: nv.ID, Args: []Operand{Reg(acc), Reg(params[i])}})
		acc = nv.ID
	}
	instrs = append(instrs, &Instr{Op: OpRet, Dst: -1, Args: []Operand{Reg(acc)}})
	blk.Instrs = instrs
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	spec := RegAllocSpec{Class: GPR32, Palette: []int{5, 6}}
	res, err := AllocateRegisters(fn, spec)
	if err != nil {
		t.Fatalf("alloc: %v", err)
	}
	if res.Spills == 0 {
		t.Fatalf("expected spills")
	}
	if err := VerifyRA(fn, res, spec); err != nil {
		t.Fatalf("VerifyRA with spilled params: %v", err)
	}
	// Corrupt ParamSlots length.
	if len(fn.ParamSlots) == 0 {
		t.Fatalf("expected ParamSlots")
	}
	bad := *res
	bad.ParamColors = append([]int(nil), res.ParamColors...)
	for i := range fn.ParamSlots {
		if fn.ParamSlots[i] >= 0 {
			bad.ParamColors[i] = 5
			if err := VerifyRA(fn, &bad, spec); err == nil {
				t.Fatalf("VerifyRA accepted spilled param %d with color 5", i)
			}
			break
		}
	}
}

func TestVerifyPhysicalPostRA(t *testing.T) {
	fn := &Function{Name: "f", Entry: 0, RetBits: 32, Slots: []*StackSlot{{ID: 0, Size: 4, Align: 4}}}
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpLi, Dst: -1, HasPhysDst: true, DstPhys: 10, Args: []Operand{Imm(7)}},
		{Op: OpAdd, Dst: -1, HasPhysDst: true, DstPhys: 11, Args: []Operand{Phys(10), Phys(11)}},
		{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{{Kind: OpndSlot, Slot: 0, Offset: 0}, Phys(11)}},
		{Op: OpLoad, Width: 32, Signed: true, Dst: -1, HasPhysDst: true, DstPhys: 12, Args: []Operand{{Kind: OpndSlot, Slot: 0, Offset: 0}}},
		{Op: OpRet, Dst: -1, Args: []Operand{Phys(12)}},
	}
	color := map[int]int{}
	opts := PhysicalOptions{PhysCount: 32, ReadOnlyPhys: map[int]bool{0: true}}
	if err := VerifyPhysical(fn, color, opts); err != nil {
		t.Fatalf("VerifyPhysical valid: %v", err)
	}
	if err := VerifyPhysical(fn, color, PhysicalOptions{PhysCount: 32, ReadOnlyPhys: map[int]bool{0: true}, AllowPhi: true}); err != nil {
		t.Fatalf("VerifyPhysical valid with allow phi: %v", err)
	}

	// Read-only physical destination.
	bad := cloneFunc(fn)
	bad.Blocks[0].Instrs[0].DstPhys = 0
	if err := VerifyPhysical(bad, color, opts); err == nil {
		t.Fatalf("accepted dst r0")
	}
	// Stack access out of slot bounds.
	bad = cloneFunc(fn)
	bad.Blocks[0].Instrs[2].Args[0].Offset = 2
	if err := VerifyPhysical(bad, color, opts); err == nil {
		t.Fatalf("accepted out-of-range slot offset")
	}
	// Invalid physical operand.
	bad = cloneFunc(fn)
	bad.Blocks[0].Instrs[1].Args[0] = Phys(32)
	if err := VerifyPhysical(bad, color, opts); err == nil {
		t.Fatalf("accepted r32")
	}
	// Uncolored virtual destination.
	bad = cloneFunc(fn)
	bad.Blocks[0].Instrs[1].HasPhysDst = false
	bad.Blocks[0].Instrs[1].DstPhys = 0
	bad.Blocks[0].Instrs[1].Dst = 0
	if err := VerifyPhysical(bad, color, opts); err == nil {
		t.Fatalf("accepted uncolored vreg")
	}
	// Surviving phi.
	bad = cloneFunc(fn)
	bad.Blocks[0].Instrs[0] = &Instr{Op: OpPhi, Dst: 0, Phi: []PhiIncoming{{Block: 0, Value: Imm(1)}}}
	if err := VerifyPhysical(bad, color, opts); err == nil {
		t.Fatalf("accepted surviving phi")
	}
	// Ret non-register operand.
	bad = cloneFunc(fn)
	bad.Blocks[0].Instrs[4].Args[0] = Imm(1)
	if err := VerifyPhysical(bad, color, opts); err == nil {
		t.Fatalf("accepted immediate ret operand")
	}
}

func cloneFunc(fn *Function) *Function {
	out := *fn
	out.Slots = append([]*StackSlot(nil), fn.Slots...)
	for i, s := range out.Slots {
		if s != nil {
			cp := *s
			out.Slots[i] = &cp
		}
	}
	out.Blocks = make([]*Block, len(fn.Blocks))
	for i, b := range fn.Blocks {
		nb := *b
		nb.Instrs = make([]*Instr, len(b.Instrs))
		for j, in := range b.Instrs {
			ni := *in
			ni.Args = append([]Operand(nil), in.Args...)
			ni.Phi = append([]PhiIncoming(nil), in.Phi...)
			nb.Instrs[j] = &ni
		}
		out.Blocks[i] = &nb
	}
	return &out
}
