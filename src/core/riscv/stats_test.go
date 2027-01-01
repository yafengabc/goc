package riscv

import (
	"testing"

	"goc/core"
	"goc/core/machine"
)

func TestEmitModuleWithStatsLoop(t *testing.T) {
	build := func() *machine.Module {
		return lowerAndOptimize(t, buildLoopSum(t))
	}
	mir1 := build()
	res, err := EmitModuleWithStats(mir1, EmitOptions{Verify: machine.VerifyFull})
	if err != nil {
		t.Fatalf("EmitModuleWithStats: %v", err)
	}
	text2, err := EmitModuleWithOptions(build(), EmitOptions{Verify: machine.VerifyFull})
	if err != nil {
		t.Fatalf("EmitModuleWithOptions: %v", err)
	}
	if res.Text != text2 {
		t.Fatalf("stats and non-stats emission differ")
	}
	if len(res.Functions) != 1 {
		t.Fatalf("got %d function stats, want 1", len(res.Functions))
	}
	fs := res.Functions[0]
	if fs.Name != "sum" {
		t.Fatalf("function name = %q", fs.Name)
	}
	if !fs.PreRA.HasPressure || fs.PreRA.MaxLiveVRegs == 0 {
		t.Fatalf("pre-RA pressure missing: %+v", fs.PreRA)
	}
	if len(fs.RA.Classes) != 1 || fs.RA.Classes[0].Class != machine.GPR32.String() {
		t.Fatalf("RA summary = %+v", fs.RA)
	}
	if fs.Phi.PhisRemoved == 0 || fs.Phi.PhiMoves == 0 {
		t.Fatalf("phi stats = %+v", fs.Phi)
	}
	if fs.PostPhi.Phis != 0 {
		t.Fatalf("phis after phi elimination = %+v", fs.PostPhi)
	}
	if fs.PostCleanup.Phis != fs.Phi.PhisRemoved {
		t.Fatalf("PostCleanup phis=%d, removed=%d", fs.PostCleanup.Phis, fs.Phi.PhisRemoved)
	}
	if fs.Frame.FrameBytes <= 0 || fs.Frame.SavedRegBytes <= 0 || len(fs.Frame.SavedRegs) == 0 {
		t.Fatalf("frame stats = %+v", fs.Frame)
	}
	if fs.AsmInstrs == 0 || fs.AsmTextBytes == 0 || fs.PrologueInstrs == 0 || fs.EpilogueInstrs == 0 {
		t.Fatalf("emitter stats = %+v", fs)
	}
}

func TestEmitModuleWithStatsSpills(t *testing.T) {
	m := core.NewModule("spillstats", core.RV32())
	fn, err := m.NewFunction("heavy", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"n"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	n := fn.Params[0]
	const count = 30
	vals := make([]*core.Value, count)
	for i := 0; i < count; i++ {
		vals[i] = b.Add(n, b.ConstInt(int64(i), core.I32))
	}
	acc := vals[0]
	for i := 1; i < count; i++ {
		acc = b.Add(acc, vals[i])
	}
	b.Ret(acc)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	mir := lowerAndOptimize(t, m)
	res, err := EmitModuleWithStats(mir, EmitOptions{Verify: machine.VerifyFull})
	if err != nil {
		t.Fatalf("EmitModuleWithStats: %v", err)
	}
	if len(res.Functions) != 1 {
		t.Fatalf("got %d function stats", len(res.Functions))
	}
	fs := res.Functions[0]
	if fs.RA.SpillRounds == 0 || fs.RA.SpilledCount == 0 {
		t.Fatalf("expected spill rounds, got %+v", fs.RA)
	}
	if fs.PostRA.SpillStores == 0 && fs.PostRA.SpillLoads == 0 {
		t.Fatalf("expected spill store/load stats after RA: %+v", fs.PostRA)
	}
	if fs.PostCleanup.ReferencedSpillSlots > fs.PostRA.ReferencedSpillSlots {
		t.Fatalf("cleanup increased referenced spill slots: before=%d after=%d",
			fs.PostRA.ReferencedSpillSlots, fs.PostCleanup.ReferencedSpillSlots)
	}
	if fs.RemainingSpillSlots != fs.PostCleanup.ReferencedSpillSlots {
		t.Fatalf("remaining spill slots = %d, cleanup ref = %d",
			fs.RemainingSpillSlots, fs.PostCleanup.ReferencedSpillSlots)
	}
}
