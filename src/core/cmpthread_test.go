package core

import "testing"

func TestThreadImpliedCompareBranch(t *testing.T) {
	m := NewModule("cmpthread", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32}, false), []string{"x"})
	x := fn.Params[0]
	check := fn.NewBlock("check")
	low := fn.NewBlock("low")
	zero := fn.NewBlock("zero")
	nonzero := fn.NewBlock("nonzero")
	b := NewBuilder(fn)
	c1 := b.ICmp(CmpSgt, x, b.ConstInt(0, I32))
	b.CondBr(c1, check, low)
	b.SetBlock(check)
	c2 := b.ICmp(CmpEq, x, b.ConstInt(0, I32))
	b.CondBr(c2, zero, nonzero)
	b.SetBlock(low)
	b.Ret(b.ConstInt(2, I32))
	b.SetBlock(zero)
	b.Ret(b.ConstInt(0, I32))
	b.SetBlock(nonzero)
	b.Ret(b.ConstInt(1, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if fn.BlockByName("check") != nil {
		t.Fatalf("redundant compare block survived:\n%s", fn.Dump())
	}
	term := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if term.Op != OpCondBr || term.True != nonzero || term.False != low {
		t.Fatalf("entry edge not redirected: %v\n%s", term, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestThreadImpliedCompareNoImplication(t *testing.T) {
	m := NewModule("cmpthread2", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32}, false), []string{"x"})
	x := fn.Params[0]
	check := fn.NewBlock("check")
	low := fn.NewBlock("low")
	high := fn.NewBlock("high")
	b := NewBuilder(fn)
	c1 := b.ICmp(CmpSgt, x, b.ConstInt(0, I32))
	b.CondBr(c1, check, low)
	b.SetBlock(check)
	c2 := b.ICmp(CmpSgt, x, b.ConstInt(5, I32))
	b.CondBr(c2, high, low)
	b.SetBlock(high)
	b.Ret(b.ConstInt(1, I32))
	b.SetBlock(low)
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if fn.BlockByName("check") == nil {
		t.Fatalf("non-implied compare block was removed:\n%s", fn.Dump())
	}
	term := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if term.Op != OpCondBr || term.True != check || term.False != low {
		t.Fatalf("non-implied edge was redirected: %v\n%s", term, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestThreadImpliedCompareWideUnsigned(t *testing.T) {
	m := NewModule("cmpthread64", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{U64}, false), []string{"x"})
	x := fn.Params[0]
	check := fn.NewBlock("check")
	low := fn.NewBlock("low")
	high := fn.NewBlock("high")
	b := NewBuilder(fn)
	c1 := b.ICmp(CmpUlt, x, b.ConstInt(10, U64))
	b.CondBr(c1, check, low)
	b.SetBlock(check)
	c2 := b.ICmp(CmpUlt, x, b.ConstInt(100, U64))
	b.CondBr(c2, high, low)
	b.SetBlock(high)
	b.Ret(b.ConstInt(1, I32))
	b.SetBlock(low)
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if fn.BlockByName("check") != nil {
		t.Fatalf("wide unsigned compare block survived:\n%s", fn.Dump())
	}
	term := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if term.Op != OpCondBr || term.True != high || term.False != low {
		t.Fatalf("wide unsigned entry edge not redirected: %v\n%s", term, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}
