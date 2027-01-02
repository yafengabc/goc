package amd64

import (
	"strings"
	"testing"

	"goc/core"
	"goc/core/machine"
)

func TestLowerX64FloatMIR(t *testing.T) {
	m := core.NewModule("float", core.X86_64Windows())
	fn, err := m.NewFunction("f", core.FuncOf(core.F64, []*core.Type{core.F64, core.F32, core.I64, core.U64}, false),
		[]string{"a", "b", "n", "u"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	a, fb, n, u := fn.Params[0], fn.Params[1], fn.Params[2], fn.Params[3]
	ext := b.FPExt(fb, core.F64)
	sum := b.FAdd(a, ext)
	diff := b.FSub(sum, b.ConstFloat(1.5, core.F64))
	prod := b.FMul(diff, b.ConstFloat(2.25, core.F64))
	quot := b.FDiv(prod, b.ConstFloat(4.0, core.F64))

	c0 := b.FCmp(core.CmpOeq, quot, a)
	c1 := b.FCmp(core.CmpOne, quot, a)
	c2 := b.FCmp(core.CmpOlt, quot, a)
	c3 := b.FCmp(core.CmpOle, quot, a)
	c4 := b.FCmp(core.CmpOgt, quot, a)
	c5 := b.FCmp(core.CmpOge, quot, a)

	i64 := b.FPToSI(quot, core.I64)
	u32 := b.FPToUI(quot, core.U32)
	back := b.SIToFP(i64, core.F64)
	uback := b.UIToFP(u32, core.F32)
	trunc := b.FPTrunc(back, core.F32)
	f32sum := b.FAdd(uback, trunc)
	f64sum := b.FPExt(f32sum, core.F64)
	// Bitcast round-trip between FPR and GPR.
	bits := b.BitCast(f64sum, core.I64)
	asF := b.BitCast(bits, core.F64)
	_ = c0
	_ = c1
	_ = c2
	_ = c3
	_ = c4
	_ = c5
	_ = n
	_ = u
	b.Ret(b.FAdd(asF, b.FPExt(trunc, core.F64)))
	if err := m.Verify(); err != nil {
		t.Fatalf("core verify: %v", err)
	}
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	if err := mir.Verify(); err != nil {
		t.Fatalf("mir verify: %v\n%s", err, mir)
	}
	mf := mir.Function("f")
	if mf == nil {
		t.Fatal("missing lowered f")
	}
	counts := map[machine.Op]int{}
	foundConds := map[machine.Cond]bool{}
	classes := map[machine.RegClass]int{}
	for _, v := range mf.VRegs {
		if v != nil {
			classes[v.Class]++
		}
	}
	for _, blk := range mf.Blocks {
		for _, in := range blk.Instrs {
			counts[in.Op]++
			if in.Op == OpX64FCmp {
				foundConds[in.Cond] = true
				if in.Width != 64 {
					t.Fatalf("fcmp width = %d, want 64", in.Width)
				}
			}
		}
	}
	if classes[machine.FPR32] == 0 || classes[machine.FPR64] == 0 {
		t.Fatalf("expected FPR32/FPR64 vregs: %+v", classes)
	}
	for _, op := range []machine.Op{OpX64FAdd, OpX64FSub, OpX64FMul, OpX64FDiv, OpX64FCmp, OpX64FExt, OpX64FTrunc, OpX64IntToFP, OpX64FPToInt, OpX64FConst} {
		if counts[op] == 0 {
			t.Fatalf("missing lowered op %s\n%s", op, mf)
		}
	}
	for _, c := range []machine.Cond{X64CondOeq, X64CondOne, X64CondOlt, X64CondOle, X64CondOgt, X64CondOge} {
		if !foundConds[c] {
			t.Fatalf("missing fcmp predicate %s in %+v", c, foundConds)
		}
	}
	if counts[machine.OpBitCast] == 0 {
		t.Fatalf("expected bitcast between FPR/GPR\n%s", mf)
	}
	// f32 source param and f64 return value must be FPR vregs.
	if p := mf.VRegs[mf.Params[1]]; p.Class != machine.FPR32 || p.Bits != 32 {
		t.Fatalf("f32 param class = %+v", p)
	}
	if p := mf.VRegs[mf.Params[0]]; p.Class != machine.FPR64 || p.Bits != 64 {
		t.Fatalf("f64 param class = %+v", p)
	}
	if !strings.Contains(mir.String(), "x64fadd") {
		t.Fatalf("dump missing x64fadd:\n%s", mir)
	}
}

func TestLowerX64FloatLoadStoreAndSelect(t *testing.T) {
	m := core.NewModule("fmem", core.X86_64Linux())
	g := m.NewGlobal("gd", core.F64, 8)
	g.Init = &core.Value{Kind: core.VConstFloat, Type: core.F64, Float: 2.5}
	fn, err := m.NewFunction("f", core.FuncOf(core.F64, []*core.Type{core.PtrTo(core.F64), core.F32}, false), []string{"p", "y"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	p, y := fn.Params[0], fn.Params[1]
	v := b.Load(p, 0, false)
	b.Store(p, v, 0, false)
	cond := b.FCmp(core.CmpOgt, v, b.ConstFloat(0.0, core.F64))
	sel := b.Select(cond, v, b.FPExt(y, core.F64))
	b.Ret(sel)
	if err := m.Verify(); err != nil {
		t.Fatalf("core verify: %v", err)
	}
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	if err := mir.Verify(); err != nil {
		t.Fatalf("mir verify: %v\n%s", err, mir)
	}
	mf := mir.Function("f")
	loads, stores := 0, 0
	for _, blk := range mf.Blocks {
		for _, in := range blk.Instrs {
			if in.Op == machine.OpLoad {
				loads++
				if in.Width != 64 || mf.VRegs[in.Dst].Class != machine.FPR64 {
					t.Fatalf("bad float load: %+v", in)
				}
			}
			if in.Op == machine.OpStore {
				stores++
				if in.Width != 64 {
					t.Fatalf("bad float store: %+v", in)
				}
			}
		}
	}
	if loads == 0 || stores == 0 {
		t.Fatalf("loads=%d stores=%d\n%s", loads, stores, mf)
	}
	gd := mir.Global("gd")
	if gd == nil || gd.Size != 8 || len(gd.Init) != 8 {
		t.Fatalf("float global = %+v", gd)
	}
}
