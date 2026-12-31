package core

import "testing"

func TestKnownBitsMaskFolds(t *testing.T) {
	m := NewModule("kbmasks", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32}, false), []string{"x"})
	b := NewBuilder(fn)
	x := fn.Params[0]
	a := b.And(x, b.ConstInt(0xff, I32))
	a2 := b.And(a, b.ConstInt(0xfff, I32))
	ones := b.Or(a, b.ConstInt(-1, I32)) // any value | -1 == -1
	b.Ret(b.Add(a2, ones))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpAnd); n != 1 {
		t.Fatalf("redundant and survived: %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpOr); n != 0 {
		t.Fatalf("fully-known or survived: %d\n%s", n, fn.Dump())
	}
	ret := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if ret == nil || ret.Op != OpRet || len(ret.Args) != 1 {
		t.Fatalf("missing return\n%s", fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestKnownBitsComparisonFolds(t *testing.T) {
	m := NewModule("kbcmp", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{U32}, false), []string{"x"})
	b := NewBuilder(fn)
	x := fn.Params[0]
	a := b.And(x, b.ConstInt(15, U32))
	c1 := b.ICmp(CmpUgt, a, b.ConstInt(16, U32)) // false: a <= 15
	c2 := b.ICmp(CmpUle, a, b.ConstInt(15, U32)) // true
	c3 := b.ICmp(CmpEq, a, b.ConstInt(16, U32))  // false
	z := b.ConstInt(0, I32)
	one := b.ConstInt(1, I32)
	r := b.Add(b.Mul(b.ZExt(c1, I32), b.ConstInt(100, I32)), z)
	r = b.Add(r, b.Mul(b.ZExt(c2, I32), b.ConstInt(10, I32)))
	r = b.Add(r, b.ZExt(c3, I32))
	r = b.Add(r, one)
	b.Ret(r)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpICmp); n != 0 {
		t.Fatalf("known comparison survived: %d\n%s", n, fn.Dump())
	}
	ret := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if ret == nil || ret.Op != OpRet || len(ret.Args) != 1 || ret.Args[0].Kind != VConstInt || ret.Args[0].Int != 11 {
		t.Fatalf("comparison fold result wrong: %v\n%s", ret, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestKnownBitsSignedComparisonFolds(t *testing.T) {
	m := NewModule("kbsigned", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32}, false), []string{"x"})
	b := NewBuilder(fn)
	x := fn.Params[0]
	a := b.And(x, b.ConstInt(0x7f, I32)) // always in [0, 127]
	c1 := b.ICmp(CmpSlt, a, b.ConstInt(-1, I32))
	c2 := b.ICmp(CmpSge, a, b.ConstInt(0, I32))
	c3 := b.ICmp(CmpSgt, a, b.ConstInt(127, I32))
	b.Ret(b.Add(b.Add(b.ZExt(c1, I32), b.ZExt(c2, I32)), b.ZExt(c3, I32)))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpICmp); n != 0 {
		t.Fatalf("signed known comparison survived: %d\n%s", n, fn.Dump())
	}
	ret := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if ret == nil || ret.Op != OpRet || len(ret.Args) != 1 || ret.Args[0].Kind != VConstInt || ret.Args[0].Int != 1 {
		t.Fatalf("signed comparison fold result wrong: %v\n%s", ret, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestKnownBitsSignedUnknownSignRange(t *testing.T) {
	m := NewModule("kbunknownsign", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32}, false), []string{"x"})
	b := NewBuilder(fn)
	x := fn.Params[0]
	// Sign bit can be 0 or 1; lower byte can be anything; middle bits are 0.
	// Signed range is [-2147483648, 255], so both comparisons are false.
	a := b.And(x, b.ConstInt(-2147483393, I32)) // 0x800000ff
	c1 := b.ICmp(CmpSlt, a, b.ConstInt(-2147483648, I32))
	c2 := b.ICmp(CmpSgt, a, b.ConstInt(255, I32))
	b.Ret(b.Add(b.ZExt(c1, I32), b.ZExt(c2, I32)))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpICmp); n != 0 {
		t.Fatalf("unknown-sign range compare survived: %d\n%s", n, fn.Dump())
	}
	ret := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if ret == nil || ret.Op != OpRet || len(ret.Args) != 1 || ret.Args[0].Kind != VConstInt || ret.Args[0].Int != 0 {
		t.Fatalf("unknown-sign range fold wrong: %v\n%s", ret, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestKnownBitsEqualityConflict(t *testing.T) {
	m := NewModule("kbeqconflict", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32, I32}, false), []string{"x", "y"})
	b := NewBuilder(fn)
	x, y := fn.Params[0], fn.Params[1]
	// a has bit 0 known one; b has bit 0 known zero => always different.
	a := b.Or(b.And(x, b.ConstInt(1, I32)), b.ConstInt(1, I32))
	bb := b.And(y, b.ConstInt(-2, I32))
	c := b.ICmp(CmpEq, a, bb)
	b.Ret(b.ZExt(c, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpICmp); n != 0 {
		t.Fatalf("conflicting equality compare survived: %d\n%s", n, fn.Dump())
	}
	ret := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if ret == nil || ret.Op != OpRet || len(ret.Args) != 1 || ret.Args[0].Kind != VConstInt || ret.Args[0].Int != 0 {
		t.Fatalf("conflicting equality fold wrong: %v\n%s", ret, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestKnownBitsAShrToLShr(t *testing.T) {
	m := NewModule("kbashr", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32, I32}, false), []string{"x", "k"})
	b := NewBuilder(fn)
	x, k := fn.Params[0], fn.Params[1]
	nonneg := b.And(x, b.ConstInt(0x7fffffff, I32))
	s := b.AShr(nonneg, k)
	b.Ret(s)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpAShr); n != 0 {
		t.Fatalf("ashr of known-nonnegative value survived: %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpLShr); n != 1 {
		t.Fatalf("expected one lshr, got %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestKnownBitsOptimisticLoopPhi(t *testing.T) {
	m := NewModule("kbphi", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	entry := fn.Entry
	loop := fn.NewBlock("loop")
	cond := fn.NewBlock("cond")
	arm1 := fn.NewBlock("arm1")
	check := fn.NewBlock("check")
	latch := fn.NewBlock("latch")
	arm5 := fn.NewBlock("arm5")
	b := NewBuilder(fn)
	b.SetBlock(entry)
	b.Br(loop)
	b.SetBlock(loop)
	p := b.Phi(I32)
	masked := b.And(p.Result, b.ConstInt(2, I32))
	_ = masked
	b.Br(cond)
	b.SetBlock(cond)
	c0 := b.ICmp(CmpEq, p.Result, b.ConstInt(0, I32))
	b.CondBr(c0, arm1, check)
	b.SetBlock(arm1)
	b.Br(latch)
	b.SetBlock(check)
	c2 := b.ICmp(CmpEq, p.Result, b.ConstInt(2, I32))
	b.CondBr(c2, arm5, latch)
	b.SetBlock(arm5)
	b.Br(latch)
	b.SetBlock(latch)
	q := b.Phi(I32)
	b.Br(loop)
	b.AddIncoming(p, entry, b.ConstInt(0, I32))
	b.AddIncoming(p, latch, q.Result)
	b.AddIncoming(q, arm1, b.ConstInt(1, I32))
	b.AddIncoming(q, check, p.Result)
	b.AddIncoming(q, arm5, b.ConstInt(5, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	known := computeFunctionKnownBits(fn)
	want := kbPair{zero: 0xffffffff &^ 5, one: 0}
	if known[p.Result] != want {
		t.Fatalf("loop phi p known bits = %#v, want %#v", known[p.Result], want)
	}
	if known[q.Result] != want {
		t.Fatalf("loop phi q known bits = %#v, want %#v", known[q.Result], want)
	}
	repl := map[*Value]*Value{}
	runKnownBits(fn, repl)
	r, ok := repl[masked]
	if !ok || r == nil || r.Kind != VConstInt || r.Int != 0 {
		t.Fatalf("and(phi, 2) not folded to 0: repl=%v", r)
	}
}

func TestKnownBitsWide64AndNarrow(t *testing.T) {
	m := NewModule("kbwidth", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(U64, []*Type{U64}, false), []string{"x"})
	b := NewBuilder(fn)
	x := fn.Params[0]
	hi := b.And(x, b.ConstInt(0x7fffffff, U64))
	c := b.ICmp(CmpUle, hi, b.ConstInt(0x7fffffff, U64))
	if c == nil {
		t.Fatal("nil comparison")
	}
	a := b.And(x, b.ConstInt(0xff, U64))
	a = b.And(a, b.ConstInt(0xffff, U64))
	b.Ret(a)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpAnd); n != 1 {
		t.Fatalf("redundant 64-bit mask survived: %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpICmp); n != 0 {
		t.Fatalf("provable 64-bit compare survived: %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}
