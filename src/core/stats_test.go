package core

import "testing"

func TestFunctionAndModuleStats(t *testing.T) {
	m := NewModule("stats", RV32())
	fn, err := m.NewFunction("f", FuncOf(I32, []*Type{I64}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	b := NewBuilder(fn)
	deadt := fn.NewBlock("dead")
	b.SetBlock(deadt)
	b.Ret(b.ConstInt(0, I32))

	b.SetBlock(fn.Entry)
	p := b.Alloca(I64, 8)
	b.Store(p, fn.Params[0], 8, false)
	v := b.Load(p, 8, false)
	w := b.Add(v, b.ConstInt(2, I64))
	tr := b.Trunc(w, I32)
	call := b.Call(fn, fn.Params[0])
	sum := b.Add(tr, call)
	b.Ret(sum)
	if err := b.Err(); err != nil {
		t.Fatalf("builder: %v", err)
	}

	s := fn.Stats()
	if s.Blocks != 2 || s.ReachableBlocks != 1 {
		t.Fatalf("blocks=%d reachable=%d, want 2/1", s.Blocks, s.ReachableBlocks)
	}
	if s.Instrs != 9 {
		t.Fatalf("instrs=%d, want 9", s.Instrs)
	}
	if s.Params != 1 || s.Phis != 0 {
		t.Fatalf("params=%d phis=%d", s.Params, s.Phis)
	}
	// Results: alloca, load, add(i64), trunc, call, add(i32) = 6.
	if s.SSADefs != 6 {
		t.Fatalf("ssaDefs=%d, want 6", s.SSADefs)
	}
	if s.Allocas != 1 || s.Calls != 1 || s.Loads != 1 || s.Stores != 1 {
		t.Fatalf("ops counts: alloca=%d call=%d load=%d store=%d", s.Allocas, s.Calls, s.Loads, s.Stores)
	}
	if s.Casts != 1 || s.GEPs != 0 {
		t.Fatalf("casts=%d geps=%d", s.Casts, s.GEPs)
	}
	// load i64 and add i64 are wider than RV32's native 32-bit integer.
	if s.WideDefs != 2 {
		t.Fatalf("wideDefs=%d, want 2", s.WideDefs)
	}
	// len(fn.Values) includes parameters, constants and globals; SSADefs must not.
	if len(fn.Values) <= s.SSADefs {
		t.Fatalf("test IR unexpectedly has len(Values)=%d <= SSADefs=%d", len(fn.Values), s.SSADefs)
	}

	ms := m.Stats()
	if ms.Functions != 1 || ms.DefinedFunctions != 1 {
		t.Fatalf("module functions=%d defined=%d", ms.Functions, ms.DefinedFunctions)
	}
	if ms.Total != s {
		t.Fatalf("module total = %+v, want function stats %+v", ms.Total, s)
	}
	if len(ms.FunctionStats) != 1 || ms.FunctionStats[0].Name != "f" || ms.FunctionStats[0].Stats != s {
		t.Fatalf("function stats breakdown = %+v", ms.FunctionStats)
	}
}
