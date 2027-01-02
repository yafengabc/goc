package core

import "testing"

func TestSharedAliasZeroOffsetGEPForwarding(t *testing.T) {
	m := NewModule("aliasgep0", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	slot := b.Alloca(I32, 4)
	zero := b.GEP(slot, b.ConstInt(0, I32))
	b.Store(slot, b.ConstInt(7, I32), 4, false)
	v := b.Load(zero, 4, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpLoad); n != 0 {
		t.Fatalf("zero-offset GEP load was not forwarded through shared alias: %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSharedAliasDistinctGlobalsDoNotClobber(t *testing.T) {
	m := NewModule("aliasglobals", X86_64Windows())
	g1 := m.NewGlobal("g1", I32, 4)
	g2 := m.NewGlobal("g2", I32, 4)
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	a1 := b.GlobalAddr(g1)
	a2 := b.GlobalAddr(g2)
	b.Store(a1, b.ConstInt(1, I32), 4, false)
	b.Store(a2, b.ConstInt(2, I32), 4, false)
	v := b.Load(a1, 4, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpLoad); n != 0 {
		t.Fatalf("load of distinct global was clobbered: %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSharedAliasVolatileBarrierNegative(t *testing.T) {
	m := NewModule("aliasvolatile", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32)}, false), []string{"p"})
	b := NewBuilder(fn)
	p := fn.Params[0]
	b.Store(p, b.ConstInt(1, I32), 4, false)
	vol := b.Load(p, 4, true)
	b.Store(p, b.ConstInt(3, I32), 4, false)
	v := b.Load(p, 4, false)
	b.Ret(b.Add(vol, v))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpLoad); n != 1 {
		t.Fatalf("volatile load must remain and normal load should be forwarded, loads=%d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpStore); n != 2 {
		t.Fatalf("volatile barrier must prevent DSE of the first store, stores=%d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSharedAliasCallClobberNegative(t *testing.T) {
	m := NewModule("aliascall", X86_64Windows())
	ext, err := m.NewDeclaration("ext", FuncOf(VoidType, nil, false))
	if err != nil {
		t.Fatal(err)
	}
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32)}, false), []string{"p"})
	b := NewBuilder(fn)
	p := fn.Params[0]
	b.Store(p, b.ConstInt(42, I32), 4, false)
	b.Call(ext)
	v := b.Load(p, 4, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpLoad); n != 1 {
		t.Fatalf("call clobber must keep the load, loads=%d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSharedAliasUnknownConservativelyClobbersAlloca(t *testing.T) {
	m := NewModule("aliasunknown", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32)}, false), []string{"p"})
	b := NewBuilder(fn)
	p := fn.Params[0]
	slot := b.Alloca(I32, 4)
	b.Store(slot, b.ConstInt(7, I32), 4, false)
	b.Store(p, b.ConstInt(1, I32), 4, false)
	v := b.Load(slot, 4, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	repl := map[*Value]*Value{}
	ident := func(v *Value) *Value { return v }
	if runMemoryOpt(fn, repl, ident) {
		t.Fatalf("local pass has no escape state and must not forward across unknown store\n%s", fn.Dump())
	}
	if got := repl[v]; got != nil {
		t.Fatalf("load from alloca was rewritten to %v across unknown store\n%s", got, fn.Dump())
	}
}

func TestSharedAliasCFGEscapesOnlyAfterEscape(t *testing.T) {
	m := NewModule("aliasescape", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32)}, false), []string{"p"})
	p := fn.Params[0]
	mid := fn.NewBlock("mid")
	b := NewBuilder(fn)
	slot := b.Alloca(I32, 4)
	b.Store(slot, b.ConstInt(7, I32), 4, false)
	b.Store(p, b.ConstInt(1, I32), 4, false)
	b.Br(mid)
	b.SetBlock(mid)
	v := b.Load(slot, 4, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	repl := map[*Value]*Value{}
	ident := func(v *Value) *Value { return v }
	if !runCFGMemoryOpt(fn, repl, ident) {
		t.Fatalf("unknown store should not clobber unescaped alloca in CFG pass\n%s", fn.Dump())
	}
	if got := repl[v]; got == nil || got.Kind != VConstInt || got.Int != 7 {
		t.Fatalf("CFG alloca load forwarded to %v, want 7\n%s", got, fn.Dump())
	}
}
