package core

import "testing"

// A load before a branch cannot be reused at a merge when one arm stores the
// same address: the dominator path alone does not prove the value survives.
func TestGVNLoadsNotForwardedAcrossBranchStores(t *testing.T) {
	m := NewModule("gvnload", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32), I1}, false), []string{"p", "c"})
	p, c := fn.Params[0], fn.Params[1]
	left := fn.NewBlock("left")
	right := fn.NewBlock("right")
	merge := fn.NewBlock("merge")
	b := NewBuilder(fn)
	v0 := b.Load(p, 0, false)
	b.CondBr(c, left, right)
	b.SetBlock(left)
	b.Store(p, b.ConstInt(5, I32), 0, false)
	b.Br(merge)
	b.SetBlock(right)
	b.Br(merge)
	b.SetBlock(merge)
	v1 := b.Load(p, 0, false)
	b.Ret(b.Add(v0, v1))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpLoad); n != 2 {
		t.Fatalf("load across a storing arm must not be forwarded: loads=%d\n%s", n, fn.Dump())
	}
}
