package lowering_test

import (
	"reflect"
	"testing"

	"goc/core"
	"goc/core/amd64"
	"goc/core/machine"
	"goc/core/riscv"
)

func buildPassParityModule(t *testing.T, target *core.TargetInfo) *core.Function {
	t.Helper()
	m := core.NewModule("pass_parity", target)
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"n"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	n := fn.Params[0]
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b.Br(header)
	b.SetBlock(header)
	iv := b.Phi(core.I32)
	acc := b.Phi(core.I32)
	b.AddIncoming(iv, fn.Entry, b.ConstInt(0, core.I32))
	b.AddIncoming(acc, fn.Entry, b.ConstInt(0, core.I32))
	cond := b.ICmp(core.CmpSlt, iv.Result, n)
	b.CondBr(cond, body, exit)
	b.SetBlock(body)
	nxt := b.Add(iv.Result, b.ConstInt(1, core.I32))
	sum := b.Add(acc.Result, iv.Result)
	dead := b.Mul(iv.Result, b.ConstInt(7, core.I32)) // DCE candidate
	_ = dead
	// A same-block duplicate computation for LocalCSE.
	sum2 := b.Add(acc.Result, iv.Result)
	use := b.Add(sum, sum2)
	b.AddIncoming(iv, body, nxt)
	b.AddIncoming(acc, body, use)
	b.Br(header)
	b.SetBlock(exit)
	b.Ret(acc.Result)
	if err := m.Verify(); err != nil {
		t.Fatalf("core verify: %v", err)
	}
	return fn
}

func TestSharedPassStatsRV32AndX64Parity(t *testing.T) {
	rvFn := buildPassParityModule(t, core.RV32())
	x64Fn := buildPassParityModule(t, core.X86_64Windows())
	rvModule := rvFn.Module
	x64Module := x64Fn.Module
	rvMIR, err := riscv.LowerModule(rvModule)
	if err != nil {
		t.Fatalf("riscv lower: %v", err)
	}
	x64MIR, err := amd64.LowerModule(x64Module)
	if err != nil {
		t.Fatalf("amd64 lower: %v", err)
	}
	rv := rvMIR.Function("f")
	x64 := x64MIR.Function("f")
	if rv == nil || x64 == nil {
		t.Fatalf("missing lowered functions rv=%v x64=%v", rv, x64)
	}
	rvRep := machine.OptimizeWithReport(rv)
	x64Rep := machine.OptimizeWithReport(x64)
	if rvRep.TotalChanges != x64Rep.TotalChanges || rvRep.Rounds != x64Rep.Rounds {
		t.Fatalf("pass report mismatch: rv=%+v x64=%+v", rvRep, x64Rep)
	}
	if len(rvRep.Passes) != len(x64Rep.Passes) {
		t.Fatalf("pass delta count mismatch: rv=%d x64=%d", len(rvRep.Passes), len(x64Rep.Passes))
	}
	seen := map[string]bool{}
	for i := range rvRep.Passes {
		rp, xp := rvRep.Passes[i], x64Rep.Passes[i]
		seen[rp.Pass] = true
		// Compare the pass pipeline shape and structural stats before/after.
		if !reflect.DeepEqual(rp, xp) {
			t.Fatalf("pass[%d] mismatch:\n rv=%+v\nx64=%+v", i, rp, xp)
		}
	}
	for _, want := range []string{"CopyPropagate", "LocalCSE", "FoldTrivialPhis", "SimplifyBranches", "DeadCodeElim"} {
		if !seen[want] {
			t.Fatalf("pass report missing %s: %+v", want, rvRep.Passes)
		}
	}
	if !reflect.DeepEqual(rvRep, x64Rep) {
		t.Fatalf("reports differ:\nrv=%+v\nx64=%+v", rvRep, x64Rep)
	}
	if rv.Stats().Instrs >= rvRep.Passes[0].Before.Instrs {
		t.Fatalf("optimization did not reduce instructions: %+v", rv.Stats())
	}
	for _, want := range []string{"LocalCSE", "DeadCodeElim"} {
		found := false
		for _, p := range rvRep.Passes {
			if p.Pass == want && p.Changes > 0 {
				found = true
			}
		}
		if !found {
			t.Fatalf("%s did not report any changes: %+v", want, rvRep.Passes)
		}
	}
}
