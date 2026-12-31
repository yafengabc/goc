package core

import "testing"

func TestFoldPureLoopSum(t *testing.T) {
	m := NewModule("pureloop", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b := NewBuilder(fn)
	b.Br(header)
	b.SetBlock(header)
	phiI := b.Phi(I32)
	phiS := b.Phi(I32)
	cmp := b.ICmp(CmpSlt, phiI.Result, b.ConstInt(5, I32))
	b.CondBr(cmp, body, exit)
	b.SetBlock(body)
	next := b.Add(phiI.Result, b.ConstInt(1, I32))
	sq := b.Mul(phiI.Result, phiI.Result)
	snext := b.Add(phiS.Result, sq)
	b.Br(header)
	b.SetBlock(exit)
	b.Ret(phiS.Result)
	b.AddIncoming(phiI, fn.Entry, b.ConstInt(0, I32))
	b.AddIncoming(phiI, body, next)
	b.AddIncoming(phiS, fn.Entry, b.ConstInt(0, I32))
	b.AddIncoming(phiS, body, snext)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpPhi); n != 0 {
		t.Fatalf("pure loop phis survived: %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpCondBr); n != 0 {
		t.Fatalf("pure loop branch survived: %d\n%s", n, fn.Dump())
	}
	ret := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if ret.Op != OpRet || len(ret.Args) != 1 || ret.Args[0].Kind != VConstInt || ret.Args[0].Int != 30 {
		t.Fatalf("pure loop result = %v, want 30\n%s", ret, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestFoldPureLoopUnknownBoundPreserved(t *testing.T) {
	m := NewModule("pureloop2", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32}, false), []string{"n"})
	n := fn.Params[0]
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b := NewBuilder(fn)
	b.Br(header)
	b.SetBlock(header)
	phiI := b.Phi(I32)
	cmp := b.ICmp(CmpSlt, phiI.Result, n)
	b.CondBr(cmp, body, exit)
	b.SetBlock(body)
	next := b.Add(phiI.Result, b.ConstInt(1, I32))
	b.Br(header)
	b.SetBlock(exit)
	b.Ret(phiI.Result)
	b.AddIncoming(phiI, fn.Entry, b.ConstInt(0, I32))
	b.AddIncoming(phiI, body, next)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if countOps(fn, OpPhi) == 0 || countOps(fn, OpCondBr) == 0 {
		t.Fatalf("loop with unknown bound was folded:\n%s", fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestFoldPureLoopDivisionByZeroPreserved(t *testing.T) {
	m := NewModule("pureloop3", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b := NewBuilder(fn)
	b.Br(header)
	b.SetBlock(header)
	phiI := b.Phi(I32)
	phiS := b.Phi(I32)
	cmp := b.ICmp(CmpSlt, phiI.Result, b.ConstInt(3, I32))
	b.CondBr(cmp, body, exit)
	b.SetBlock(body)
	denom := b.Sub(phiI.Result, b.ConstInt(1, I32))
	term := b.SDiv(b.ConstInt(10, I32), denom)
	next := b.Add(phiI.Result, b.ConstInt(1, I32))
	snext := b.Add(phiS.Result, term)
	b.Br(header)
	b.SetBlock(exit)
	b.Ret(phiS.Result)
	b.AddIncoming(phiI, fn.Entry, b.ConstInt(0, I32))
	b.AddIncoming(phiI, body, next)
	b.AddIncoming(phiS, fn.Entry, b.ConstInt(0, I32))
	b.AddIncoming(phiS, body, snext)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if countOps(fn, OpPhi) == 0 || countOps(fn, OpSDiv) == 0 {
		t.Fatalf("division-by-zero loop was folded:\n%s", fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestFoldPureLoopWideUnsigned(t *testing.T) {
	m := NewModule("pureloop64", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(U64, nil, false), nil)
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b := NewBuilder(fn)
	b.Br(header)
	b.SetBlock(header)
	phiI := b.Phi(U64)
	phiS := b.Phi(U64)
	cmp := b.ICmp(CmpUlt, phiI.Result, b.ConstInt(5, U64))
	b.CondBr(cmp, body, exit)
	b.SetBlock(body)
	next := b.Add(phiI.Result, b.ConstInt(1, U64))
	snext := b.Add(phiS.Result, phiI.Result)
	b.Br(header)
	b.SetBlock(exit)
	b.Ret(phiS.Result)
	b.AddIncoming(phiI, fn.Entry, b.ConstInt(0, U64))
	b.AddIncoming(phiI, body, next)
	b.AddIncoming(phiS, fn.Entry, b.ConstInt(0, U64))
	b.AddIncoming(phiS, body, snext)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	ret := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if ret.Op != OpRet || len(ret.Args) != 1 || ret.Args[0].Kind != VConstInt || ret.Args[0].Int != 10 {
		t.Fatalf("wide pure loop result = %v, want 10\n%s", ret, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}
