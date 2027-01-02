package machine

import (
	"encoding/json"
	"strings"
	"testing"
)

func newStatsModule(name string) (*Module, *Function) {
	m := NewModule(name, "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	return m, fn
}

func TestStatsLinearChainPressure(t *testing.T) {
	_, fn := newStatsModule("linear")
	v1 := fn.NewVReg(GPR32, 32, true, false, "")
	v2 := fn.NewVReg(GPR32, 32, true, false, "")
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpLi, Dst: v1.ID, Args: []Operand{Imm(1)}},
		{Op: OpMv, Dst: v2.ID, Args: []Operand{Reg(v1.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(v2.ID)}},
	}
	s := fn.Stats()
	if s.Instrs != 3 || s.Blocks != 1 || s.Moves != 1 || s.VRegs != 2 {
		t.Fatalf("cheap stats = %+v", s)
	}
	if s.DefinedVRegs != 2 || s.UsedVRegs != 2 {
		t.Fatalf("def=%d use=%d, want 2/2", s.DefinedVRegs, s.UsedVRegs)
	}
	if s.HasPressure || s.MaxLiveVRegs != 0 {
		t.Fatalf("Stats() must not compute pressure: %+v", s)
	}
	p := fn.StatsWithPressure()
	if !p.HasPressure {
		t.Fatalf("StatsWithPressure did not set HasPressure")
	}
	if p.MaxLiveVRegs != 1 || p.MaxLiveByClass[GPR32] != 1 || p.MaxLiveByClass[GPR64] != 0 {
		t.Fatalf("pressure = %+v", p)
	}
	if p.LiveVRegs != 2 {
		t.Fatalf("live vregs = %d, want 2", p.LiveVRegs)
	}
	// ClassLive JSON is deterministic and uses fixed class names.
	data, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"max_live_vregs":1`, `"gpr32":1`, `"gpr64":0`, `"fpr32":0`, `"fpr64":0`} {
		if !strings.Contains(string(data), want) {
			t.Fatalf("json %s missing %s", data, want)
		}
	}
}

func TestStatsDiamondPhiEdgeUse(t *testing.T) {
	_, fn := newStatsModule("diamond")
	cond := fn.NewVReg(GPR32, 1, false, false, "")
	x := fn.NewVReg(GPR32, 32, true, false, "")
	y := fn.NewVReg(GPR32, 32, true, false, "")
	ph := fn.NewVReg(GPR32, 32, true, false, "")
	entry := fn.NewBlock("entry")
	tb := fn.NewBlock("t")
	fb := fn.NewBlock("f")
	merge := fn.NewBlock("merge")
	entry.Instrs = []*Instr{
		{Op: OpLi, Dst: cond.ID, Args: []Operand{Imm(1)}},
		{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(cond.ID)}, True: tb.Index, False: fb.Index},
	}
	tb.Instrs = []*Instr{
		{Op: OpLi, Dst: x.ID, Args: []Operand{Imm(10)}},
		{Op: OpBr, Dst: -1, Target: merge.Index},
	}
	fb.Instrs = []*Instr{
		{Op: OpLi, Dst: y.ID, Args: []Operand{Imm(20)}},
		{Op: OpBr, Dst: -1, Target: merge.Index},
	}
	merge.Instrs = []*Instr{
		{Op: OpPhi, Dst: ph.ID, Phi: []PhiIncoming{
			{Block: tb.Index, Value: Reg(x.ID)},
			{Block: fb.Index, Value: Reg(y.ID)},
		}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(ph.ID)}},
	}
	s := fn.StatsWithPressure()
	if s.Phis != 1 || s.Blocks != 4 || s.Instrs != 8 {
		t.Fatalf("stats = %+v", s)
	}
	if s.UsedVRegs != 4 || s.DefinedVRegs != 4 {
		t.Fatalf("def=%d use=%d, want 4/4 (cond,x,y,ph)", s.DefinedVRegs, s.UsedVRegs)
	}
	// cond, x, y and ph all have live ranges; phi edge operands are included.
	if s.LiveVRegs != 4 {
		t.Fatalf("live=%d, want 4", s.LiveVRegs)
	}
	if s.MaxLiveVRegs != 1 || s.MaxLiveByClass[GPR32] != 1 {
		t.Fatalf("maxlive=%d byclass=%v, want 1", s.MaxLiveVRegs, s.MaxLiveByClass)
	}
}

func TestStatsPairDefsAndCallLive(t *testing.T) {
	_, fn := newStatsModule("pair")
	// A parameter held live across a call plus the call's pair result.
	p := fn.NewVReg(GPR32, 32, true, false, "p")
	fn.Params = []int{p.ID}
	lo := fn.NewVReg(GPR32, 32, true, false, "")
	hi := fn.NewVReg(GPR32, 32, true, false, "")
	sum := fn.NewVReg(GPR32, 32, true, false, "")
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpCall, Dst: lo.ID, HasDstHi: true, DstHi: hi.ID, Callee: "pair", Args: []Operand{Reg(p.ID)}},
		{Op: OpAdd, Dst: sum.ID, Args: []Operand{Reg(lo.ID), Reg(hi.ID)}},
		{Op: OpAdd, Dst: sum.ID, Args: []Operand{Reg(sum.ID), Reg(p.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(sum.ID)}},
	}
	// Make the last add SSA-valid with a distinct result.
	out := fn.NewVReg(GPR32, 32, true, false, "")
	blk.Instrs[2].Dst = out.ID
	blk.Instrs[3].Args = []Operand{Reg(out.ID)}

	s := fn.StatsWithPressure()
	if s.PairDefs != 1 || s.DefinedVRegs != 5 {
		t.Fatalf("pair=%d def=%d, want 1/5", s.PairDefs, s.DefinedVRegs)
	}
	if s.Calls != 1 {
		t.Fatalf("calls=%d, want 1", s.Calls)
	}
	// Point before the two-operand add holds lo, hi and p: three live vregs.
	// p spans the call and is not killed by the call's pair result.
	if s.MaxLiveVRegs < 3 || s.MaxLiveByClass[GPR32] < 3 {
		t.Fatalf("maxlive=%d byclass=%v, want >=3", s.MaxLiveVRegs, s.MaxLiveByClass)
	}
}

func TestStatsSlotsAndCleanup(t *testing.T) {
	_, fn := newStatsModule("slots")
	v := fn.NewVReg(GPR32, 32, true, false, "")
	out := fn.NewVReg(GPR32, 32, true, false, "")
	dead := fn.NewStackSlot(8, 8) // declared but never referenced
	_ = dead
	slot := fn.NewStackSlot(4, 4)
	slot.VReg = v.ID
	slotOp := StackOperand(slot.ID)
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{slotOp, Imm(7)}},
		{Op: OpStore, Width: 32, Dst: -1, Args: []Operand{slotOp, Imm(7)}},
		{Op: OpLoad, Width: 32, Signed: true, Dst: out.ID, Args: []Operand{slotOp}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(out.ID)}},
	}
	before := fn.Stats()
	if before.Slots != 2 || before.SpillSlots != 1 || before.ReferencedSlots != 1 || before.ReferencedSpillSlots != 1 {
		t.Fatalf("slot stats = %+v", before)
	}
	if before.SlotBytes != 12 {
		t.Fatalf("slot bytes = %d, want 12", before.SlotBytes)
	}
	if before.Loads != 1 || before.Stores != 2 || before.SpillLoads != 1 || before.SpillStores != 2 {
		t.Fatalf("load/store stats = %+v", before)
	}
	if n := CleanupSpillSlots(fn); n == 0 {
		t.Fatalf("CleanupSpillSlots made no change")
	}
	after := fn.Stats()
	if after.Slots != 2 || after.ReferencedSlots != 1 || after.ReferencedSpillSlots != 1 {
		t.Fatalf("declared slot should remain, referenced slot stats = %+v", after)
	}
	if after.Loads != 0 || after.SpillLoads != 0 || after.Stores != 1 || after.SpillStores != 1 {
		t.Fatalf("cleanup should remove duplicate store and rewrite load: %+v", after)
	}
}

func TestStatsParamSlotAndPassReport(t *testing.T) {
	_, fn := newStatsModule("param")
	p := fn.NewVReg(GPR32, 32, true, false, "p")
	fn.Params = []int{p.ID}
	fn.ParamSlots = []int{0}
	slot := fn.NewStackSlot(4, 4)
	_ = slot
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Imm(0)}}}
	s := fn.Stats()
	if s.DefinedVRegs != 0 || s.UsedVRegs != 0 {
		t.Fatalf("spilled parameter must not be a register def/use: %+v", s)
	}

	// OptimizeWithReport should record per-pass snapshots and agree with changes.
	_, fn2 := newStatsModule("opt")
	v1 := fn2.NewVReg(GPR32, 32, true, false, "")
	v2 := fn2.NewVReg(GPR32, 32, true, false, "")
	blk2 := fn2.NewBlock("entry")
	blk2.Instrs = []*Instr{
		{Op: OpLi, Dst: v1.ID, Args: []Operand{Imm(4)}},
		{Op: OpMv, Dst: v2.ID, Args: []Operand{Reg(v1.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(v2.ID)}},
	}
	rep := OptimizeWithReport(fn2)
	if rep.Rounds == 0 || len(rep.Passes) == 0 {
		t.Fatalf("empty optimize report: %+v", rep)
	}
	sum := 0
	for _, p := range rep.Passes {
		sum += p.Changes
		if p.Pass == "" || p.Round < 0 {
			t.Fatalf("bad pass delta: %+v", p)
		}
	}
	if sum != rep.TotalChanges {
		t.Fatalf("sum of pass changes %d != total %d", sum, rep.TotalChanges)
	}
}
