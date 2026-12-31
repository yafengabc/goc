package core

import "testing"

func TestDCERemovesDeadPhiCycle(t *testing.T) {
	m := NewModule("dcecycle", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I1}, false), []string{"c"})
	c := fn.Params[0]
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b := NewBuilder(fn)
	b.Br(header)
	b.SetBlock(header)
	dead := b.Phi(I32)
	b.CondBr(c, body, exit)
	b.SetBlock(body)
	next := b.Add(dead.Result, b.ConstInt(1, I32))
	b.Br(header)
	b.SetBlock(exit)
	b.Ret(b.ConstInt(7, I32))
	b.AddIncoming(dead, fn.Entry, b.ConstInt(0, I32))
	b.AddIncoming(dead, body, next)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpPhi); n != 0 {
		t.Fatalf("dead phi cycle survived: %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpAdd); n != 0 {
		t.Fatalf("dead add cycle survived: %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}
