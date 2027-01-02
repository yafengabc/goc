package machine

import (
	"testing"
)

func buildLoopModule() *Module {
	m := NewModule("lv", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "loop", Entry: 0, RetBits: 32, ParamBits: []int{32}, ParamPtr: []bool{false}}
	m.Functions = append(m.Functions, fn)
	n := fn.NewVReg(GPR32, 32, true, false, "n")
	fn.Params = append(fn.Params, n.ID)
	iv := fn.NewVReg(GPR32, 32, true, false, "iv")
	acc := fn.NewVReg(GPR32, 32, true, false, "acc")
	cond := fn.NewVReg(GPR32, 1, false, false, "cond")
	nxt := fn.NewVReg(GPR32, 32, true, false, "nxt")
	sum := fn.NewVReg(GPR32, 32, true, false, "sum")
	entry := fn.NewBlock("entry")
	hdr := fn.NewBlock("hdr")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	entry.Instrs = []*Instr{{Op: OpBr, Dst: -1, Target: hdr.Index}}
	hdr.Instrs = []*Instr{
		{Op: OpPhi, Dst: iv.ID, Phi: []PhiIncoming{
			{Block: entry.Index, Value: Imm(0)}, {Block: body.Index, Value: Reg(nxt.ID)},
		}},
		{Op: OpPhi, Dst: acc.ID, Phi: []PhiIncoming{
			{Block: entry.Index, Value: Imm(0)}, {Block: body.Index, Value: Reg(sum.ID)},
		}},
		{Op: OpCmp, Dst: cond.ID, Cond: CondLt, Width: 32, Args: []Operand{Reg(iv.ID), Reg(n.ID)}},
		{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(cond.ID)}, True: body.Index, False: exit.Index},
	}
	body.Instrs = []*Instr{
		{Op: OpAddImm, Dst: nxt.ID, Args: []Operand{Reg(iv.ID), Imm(1)}},
		{Op: OpAdd, Dst: sum.ID, Args: []Operand{Reg(acc.ID), Reg(iv.ID)}},
		{Op: OpBr, Dst: -1, Target: hdr.Index},
	}
	exit.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Reg(acc.ID)}}}
	return m
}

func TestMachineLivenessSSA(t *testing.T) {
	m := buildLoopModule()
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	fn := m.Functions[0]
	lv := ComputeLiveness(fn)
	// Find block indices by name.
	idx := map[string]int{}
	for i, b := range fn.Blocks {
		idx[b.Name] = i
	}
	hdr, body := idx["hdr"], idx["body"]
	vreg := func(name string) int {
		for _, v := range fn.VRegs {
			if v.Name == name {
				return v.ID
			}
		}
		t.Fatalf("vreg %s missing", name)
		return -1
	}
	iv, acc, cond, nxt, sum, n := vreg("iv"), vreg("acc"), vreg("cond"), vreg("nxt"), vreg("sum"), vreg("n")
	if !lv.LiveIn[hdr].Has(n) {
		t.Fatalf("hdr live-in missing n: %v", lv.LiveIn[hdr])
	}
	if lv.LiveIn[hdr].Has(iv) || lv.LiveIn[hdr].Has(acc) {
		t.Fatalf("phi-defined values should not be live-in to hdr: %v", lv.LiveIn[hdr])
	}
	if lv.LiveIn[hdr].Has(cond) {
		t.Fatalf("cond defined in hdr should not be live-in")
	}
	if !lv.LiveOut[body].Has(nxt) || !lv.LiveOut[body].Has(sum) || !lv.LiveOut[body].Has(n) {
		t.Fatalf("body live-out missing edge phi operands or n: %v", lv.LiveOut[body])
	}
	if !lv.LiveOut[hdr].Has(iv) || !lv.LiveOut[hdr].Has(acc) || !lv.LiveOut[hdr].Has(n) {
		t.Fatalf("hdr live-out should carry iv/acc/n to body: %v", lv.LiveOut[hdr])
	}
	if lv.LiveOut[hdr].Has(cond) {
		t.Fatalf("cond is used in hdr and should not be live-out")
	}
	_ = nxt
	_ = sum
}

func TestMachineRegAllocColor(t *testing.T) {
	m := NewModule("ra", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32, ParamBits: []int{32, 32}, ParamPtr: []bool{false, false}}
	m.Functions = append(m.Functions, fn)
	p0 := fn.NewVReg(GPR32, 32, true, false, "a")
	p1 := fn.NewVReg(GPR32, 32, true, false, "b")
	fn.Params = []int{p0.ID, p1.ID}
	a := fn.NewVReg(GPR32, 32, true, false, "")
	b := fn.NewVReg(GPR32, 32, true, false, "")
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpAdd, Dst: a.ID, Args: []Operand{Reg(p0.ID), Reg(p1.ID)}},
		{Op: OpAdd, Dst: b.ID, Args: []Operand{Reg(a.ID), Reg(p1.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(b.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	spec := RegAllocSpec{Class: GPR32, Palette: []int{5, 6}}
	res, err := AllocateRegisters(fn, spec)
	if err != nil {
		t.Fatalf("alloc: %v", err)
	}
	if res.Spills != 0 {
		t.Fatalf("unexpected spills %d", res.Spills)
	}
	if res.Color[p0.ID] == res.Color[p1.ID] {
		t.Fatalf("interfering params got same color: %+v", res.Color)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after alloc: %v", err)
	}
}

func TestMachineRegAllocCallLiveRestriction(t *testing.T) {
	m := NewModule("ra-call", "test")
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
		t.Fatal(err)
	}
	spec := RegAllocSpec{Class: GPR32, Palette: []int{5, 6, 10}, CallerSaved: map[int]bool{5: true, 6: true}}
	res, err := AllocateRegisters(fn, spec)
	if err != nil {
		t.Fatalf("alloc: %v", err)
	}
	if got := res.Color[p.ID]; got != 10 {
		t.Fatalf("call-live param colored %d, want 10 (callee-saved); colors=%+v", got, res.Color)
	}
}

func TestMachineRegAllocSpillConvergesWithShortCondTemp(t *testing.T) {
	// A loop carrying more live values than the palette has registers, with a
	// short-lived compare condition used by the branch. Spilling that condition
	// cannot lower pressure (the reload still needs a register at the branch),
	// so the allocator must move on to a long-lived value rather than spilling
	// the freshly generated reload/definition temporaries forever.
	m := NewModule("ra-loop-pressure", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32,
		ParamBits: []int{32, 32, 32, 32}, ParamPtr: []bool{false, false, false, false}}
	m.Functions = append(m.Functions, fn)
	var ps []int
	for i := 0; i < 4; i++ {
		p := fn.NewVReg(GPR32, 32, true, false, "")
		ps = append(ps, p.ID)
	}
	fn.Params = ps
	iv := fn.NewVReg(GPR32, 32, true, false, "")
	acc := fn.NewVReg(GPR32, 32, true, false, "")
	cond := fn.NewVReg(GPR32, 1, false, false, "")
	nxt := fn.NewVReg(GPR32, 32, true, false, "")
	t0 := fn.NewVReg(GPR32, 32, true, false, "")
	t1 := fn.NewVReg(GPR32, 32, true, false, "")
	t2 := fn.NewVReg(GPR32, 32, true, false, "")
	t3 := fn.NewVReg(GPR32, 32, true, false, "")
	entry := fn.NewBlock("entry")
	hdr := fn.NewBlock("hdr")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	entry.Instrs = []*Instr{{Op: OpBr, Dst: -1, Target: hdr.Index}}
	hdr.Instrs = []*Instr{
		{Op: OpPhi, Dst: iv.ID, Phi: []PhiIncoming{
			{Block: entry.Index, Value: Imm(0)}, {Block: body.Index, Value: Reg(nxt.ID)},
		}},
		{Op: OpPhi, Dst: acc.ID, Phi: []PhiIncoming{
			{Block: entry.Index, Value: Imm(0)}, {Block: body.Index, Value: Reg(t3.ID)},
		}},
		{Op: OpCmp, Dst: cond.ID, Cond: CondLt, Width: 32, Args: []Operand{Reg(iv.ID), Reg(ps[0])}},
		{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(cond.ID)}, True: body.Index, False: exit.Index},
	}
	body.Instrs = []*Instr{
		{Op: OpAdd, Dst: t0.ID, Args: []Operand{Reg(acc.ID), Reg(ps[0])}},
		{Op: OpAdd, Dst: t1.ID, Args: []Operand{Reg(t0.ID), Reg(ps[1])}},
		{Op: OpAdd, Dst: t2.ID, Args: []Operand{Reg(t1.ID), Reg(ps[2])}},
		{Op: OpAdd, Dst: t3.ID, Args: []Operand{Reg(t2.ID), Reg(ps[3])}},
		{Op: OpAddImm, Dst: nxt.ID, Args: []Operand{Reg(iv.ID), Imm(1)}},
		{Op: OpBr, Dst: -1, Target: hdr.Index},
	}
	exit.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Reg(acc.ID)}}}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	spec := RegAllocSpec{Class: GPR32, Palette: []int{5, 6}}
	res, err := AllocateRegisters(fn, spec)
	if err != nil {
		t.Fatalf("alloc with loop pressure: %v", err)
	}
	if res.Spills == 0 {
		t.Fatalf("expected spills under 2-register palette, got %+v", res)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after spilling: %v", err)
	}
	if err := VerifyRA(fn, res, spec); err != nil {
		t.Fatalf("VerifyRA after spilling: %v", err)
	}
}

func TestMachineRegAllocMultipleClasses(t *testing.T) {
	m := NewModule("ra-multi", "test")
	m.Info = NewTargetInfo("test", 64, 64)
	fn := &Function{Name: "f", Entry: 0, RetBits: 64,
		ParamBits: []int{64, 64}, ParamPtr: []bool{false, false}}
	m.Functions = append(m.Functions, fn)
	g := fn.NewVReg(GPR64, 64, true, false, "g")
	f := fn.NewVReg(FPR64, 64, false, false, "f")
	fn.Params = []int{g.ID, f.ID}
	g2 := fn.NewVReg(GPR64, 64, true, false, "")
	f2 := fn.NewVReg(FPR64, 64, false, false, "")
	slot := fn.NewStackSlot(8, 8)
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpAdd, Dst: g2.ID, Args: []Operand{Reg(g.ID), Reg(g.ID)}},
		{Op: OpMv, Dst: f2.ID, Args: []Operand{Reg(f.ID)}},
		{Op: OpStore, Width: 64, Dst: -1, Args: []Operand{StackOperand(slot.ID), Reg(f2.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(g2.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	res, err := AllocateRegistersForClasses(fn, []RegAllocSpec{
		{Class: GPR64, Palette: []int{0, 1}},
		{Class: FPR64, Palette: []int{16, 17}},
	})
	if err != nil {
		t.Fatalf("multi-class alloc: %v", err)
	}
	if len(res.Classes) != 2 {
		t.Fatalf("Classes = %v, want 2 classes", res.Classes)
	}
	for _, v := range []int{g.ID, g2.ID} {
		if c := res.Color[v]; c != 0 && c != 1 {
			t.Fatalf("GPR v%d colored %d, want 0/1", v, c)
		}
	}
	for _, v := range []int{f.ID, f2.ID} {
		if c := res.Color[v]; c != 16 && c != 17 {
			t.Fatalf("FPR v%d colored %d, want 16/17", v, c)
		}
	}
	if err := VerifyRAForClasses(fn, res, []RegAllocSpec{
		{Class: GPR64, Palette: []int{0, 1}},
		{Class: FPR64, Palette: []int{16, 17}},
	}); err != nil {
		t.Fatalf("VerifyRAForClasses: %v", err)
	}
}

func TestMachineRegAllocSharedClassFile(t *testing.T) {
	m := NewModule("ra-shared-file", "test")
	m.Info = NewTargetInfo("test", 64, 64)
	fn := &Function{Name: "f", Entry: 0, RetBits: 64,
		ParamBits: []int{32, 64}, ParamPtr: []bool{false, false}}
	m.Functions = append(m.Functions, fn)
	f32 := fn.NewVReg(FPR32, 32, false, false, "a")
	f64 := fn.NewVReg(FPR64, 64, false, false, "b")
	fn.Params = []int{f32.ID, f64.ID}
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Reg(f64.ID)}}}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	spec := RegAllocSpec{
		Class:   FPR64,
		Classes: []RegClass{FPR32},
		Palette: []int{16, 17},
	}
	res, err := AllocateRegistersForClasses(fn, []RegAllocSpec{spec})
	if err != nil {
		t.Fatalf("shared-class alloc: %v", err)
	}
	if res.Color[f32.ID] == res.Color[f64.ID] {
		t.Fatalf("FPR32/FPR64 params share one XMM register: %+v", res.Color)
	}
	for _, v := range []int{f32.ID, f64.ID} {
		if c := res.Color[v]; c != 16 && c != 17 {
			t.Fatalf("v%d colored %d, want 16/17", v, c)
		}
	}
	if err := VerifyRAForClasses(fn, res, []RegAllocSpec{spec}); err != nil {
		t.Fatalf("VerifyRAForClasses: %v", err)
	}
}

func TestMachineRegAllocForcedSpillNoAllowedColor(t *testing.T) {
	m := NewModule("ra-force-spill", "test")
	m.Info = NewTargetInfo("test", 64, 64)
	ext := &Function{Name: "ext", Entry: -1, External: true, RetBits: 0}
	fn := &Function{Name: "f", Entry: 0, RetBits: 64,
		ParamBits: []int{64}, ParamPtr: []bool{false}}
	m.Functions = append(m.Functions, ext, fn)
	f := fn.NewVReg(FPR64, 64, false, false, "x")
	fn.Params = []int{f.ID}
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpCall, Dst: -1, Callee: "ext", Target: -1, True: -1, False: -1, Default: -1},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(f.ID)}},
	}
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	spec := RegAllocSpec{
		Class:       FPR64,
		Palette:     []int{16, 17},
		CallClobber: map[int]bool{16: true, 17: true},
	}
	res, err := AllocateRegisters(fn, spec)
	if err != nil {
		t.Fatalf("forced spill alloc: %v", err)
	}
	if res.Spills == 0 {
		t.Fatalf("expected spill for call-live FPR with all registers clobbered: %+v", res)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after forced spill: %v\n%s", err, fn)
	}
	if err := VerifyRA(fn, res, spec); err != nil {
		t.Fatalf("VerifyRA after forced spill: %v", err)
	}
}

func TestMachineRegAllocSpillWidth64(t *testing.T) {
	m := NewModule("ra-spill64", "test")
	m.Info = NewTargetInfo("test", 64, 64)
	fn := &Function{Name: "f", Entry: 0, RetBits: 64}
	m.Functions = append(m.Functions, fn)
	var params, pIDs []int
	for i := 0; i < 5; i++ {
		v := fn.NewVReg(GPR64, 64, true, false, "")
		params = append(params, v.ID)
		pIDs = append(pIDs, v.ID)
	}
	fn.Params = params
	fn.ParamBits = []int{64, 64, 64, 64, 64}
	fn.ParamPtr = []bool{false, false, false, false, false}
	acc := pIDs[0]
	blk := fn.NewBlock("entry")
	var instrs []*Instr
	for i := 1; i < len(pIDs); i++ {
		nv := fn.NewVReg(GPR64, 64, true, false, "")
		instrs = append(instrs, &Instr{Op: OpAdd, Dst: nv.ID, Args: []Operand{Reg(acc), Reg(pIDs[i])}})
		acc = nv.ID
	}
	instrs = append(instrs, &Instr{Op: OpRet, Dst: -1, Args: []Operand{Reg(acc)}})
	blk.Instrs = instrs
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	spec := RegAllocSpec{Class: GPR64, Palette: []int{5, 6}}
	res, err := AllocateRegisters(fn, spec)
	if err != nil {
		t.Fatalf("alloc with spills: %v", err)
	}
	if res.Spills == 0 {
		t.Fatalf("expected 64-bit spills, got %+v", res)
	}
	spillOps := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || (in.Op != OpLoad && in.Op != OpStore) || in.Width != 64 {
				continue
			}
			spillOps++
		}
	}
	if spillOps == 0 {
		t.Fatalf("expected 64-bit spill load/store instructions\n%s", fn)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("function not verifier-valid after 64-bit spilling: %v", err)
	}
}

func TestMachineRegAllocSpillsAndKeepsSSA(t *testing.T) {
	m := NewModule("ra-spill", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	nparams := 5
	var pIDs []int
	var params []int
	for i := 0; i < nparams; i++ {
		v := fn.NewVReg(GPR32, 32, true, false, "")
		params = append(params, v.ID)
		pIDs = append(pIDs, v.ID)
	}
	fn.Params = params
	fn.ParamBits = []int{32, 32, 32, 32, 32}
	fn.ParamPtr = []bool{false, false, false, false, false}
	acc := pIDs[0]
	blk := fn.NewBlock("entry")
	var instrs []*Instr
	for i := 1; i < nparams; i++ {
		nv := fn.NewVReg(GPR32, 32, true, false, "")
		instrs = append(instrs, &Instr{Op: OpAdd, Dst: nv.ID, Args: []Operand{Reg(acc), Reg(pIDs[i])}})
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
		t.Fatalf("alloc with spills: %v", err)
	}
	if res.Spills == 0 {
		t.Fatalf("expected spills for 5 simultaneous params with 2 registers")
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("function not verifier-valid after spilling: %v", err)
	}
	if len(fn.Slots) != res.Spills {
		t.Fatalf("spill slots=%d, rounds=%d", len(fn.Slots), res.Spills)
	}
	if len(res.ParamColors) != nparams {
		t.Fatalf("param colors=%d, want %d", len(res.ParamColors), nparams)
	}
	spilledParams := 0
	for i, c := range res.ParamColors {
		if i < len(fn.ParamSlots) && fn.ParamSlots[i] >= 0 {
			if c != -1 {
				t.Fatalf("spilled param %d has color %d", i, c)
			}
			spilledParams++
			continue
		}
		if c != 5 && c != 6 {
			t.Fatalf("param color %d outside palette", c)
		}
	}
	if spilledParams == 0 {
		t.Fatalf("expected spilled params, got slots=%v colors=%v", fn.ParamSlots, res.ParamColors)
	}
}
