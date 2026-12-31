package core

import "testing"

func hasPointerPhi(fn *Function) bool {
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && in.Op == OpPhi && in.Result != nil && in.Result.Type != nil && in.Result.Type.IsPtr() {
				return true
			}
		}
	}
	return false
}

func TestLSRAffineDynamicBase(t *testing.T) {
	m := NewModule("lsraffine", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32), I32}, false), []string{"p", "off"})
	p, off := fn.Params[0], fn.Params[1]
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
	idx := b.Add(off, phiI.Result)
	addr := b.GEP(p, idx)
	v := b.Load(addr, 0, false)
	snext := b.Add(phiS.Result, v)
	next := b.Add(phiI.Result, b.ConstInt(1, I32))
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
	if !hasPointerPhi(fn) {
		t.Fatalf("affine dynamic-base GEP was not strengthened to a pointer phi:\n%s", fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestLSRDecrementScaledIndex(t *testing.T) {
	m := NewModule("lsrdec", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32)}, false), []string{"p"})
	p := fn.Params[0]
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b := NewBuilder(fn)
	b.Br(header)
	b.SetBlock(header)
	phiJ := b.Phi(I32)
	phiS := b.Phi(I32)
	cmp := b.ICmp(CmpSgt, phiJ.Result, b.ConstInt(0, I32))
	b.CondBr(cmp, body, exit)
	b.SetBlock(body)
	idx := b.Shl(phiJ.Result, b.ConstInt(1, I32))
	addr := b.GEP(p, idx)
	v := b.Load(addr, 0, false)
	snext := b.Add(phiS.Result, v)
	next := b.Sub(phiJ.Result, b.ConstInt(1, I32))
	b.Br(header)
	b.SetBlock(exit)
	b.Ret(phiS.Result)
	b.AddIncoming(phiJ, fn.Entry, b.ConstInt(8, I32))
	b.AddIncoming(phiJ, body, next)
	b.AddIncoming(phiS, fn.Entry, b.ConstInt(0, I32))
	b.AddIncoming(phiS, body, snext)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if !hasPointerPhi(fn) {
		t.Fatalf("scaled decrementing GEP was not strengthened to a pointer phi:\n%s", fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}
