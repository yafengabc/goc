package core

import "testing"

func TestPromoteFloatAllocas(t *testing.T) {
	m := NewModule("fmem", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(F64, []*Type{F64}, false), []string{"x"})
	x := fn.Params[0]
	b := NewBuilder(fn)
	slot := b.Alloca(F64, 0)
	b.Store(slot, x, 0, false)
	t0 := b.Load(slot, 0, false)
	y := b.FAdd(t0, b.ConstFloat(1.5, F64))
	b.Store(slot, y, 0, false)
	b.Ret(b.Load(slot, 0, false))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := PromoteAllocas(m); err != nil {
		t.Fatalf("promote: %v", err)
	}
	if n := countOps(fn, OpAlloca) + countOps(fn, OpLoad) + countOps(fn, OpStore); n != 0 {
		t.Fatalf("float scaffold remains: %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}
