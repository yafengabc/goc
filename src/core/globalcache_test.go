package core

import "testing"

func TestCacheGlobalArrayBase(t *testing.T) {
	m := NewModule("gcache", X86_64Windows())
	g := m.NewGlobal("a", ArrayOf(I32, 8), 0)
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32}, false), []string{"x"})
	x := fn.Params[0]
	b := NewBuilder(fn)
	sum := b.Load(b.GEP(b.GlobalAddr(g), b.ConstInt(0, I32), x), 0, false)
	for i := int64(1); i < 4; i++ {
		idx := b.Add(x, b.ConstInt(i, I32))
		v := b.Load(b.GEP(b.GlobalAddr(g), b.ConstInt(0, I32), idx), 0, false)
		sum = b.Add(sum, v)
	}
	b.Ret(sum)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	globalGEPs := 0
	baseGEPs := 0
	for _, blk := range fn.Blocks {
		for _, in := range blk.Instrs {
			if in == nil || in.Op != OpGEP {
				continue
			}
			if len(in.Args) > 0 && in.Args[0] != nil && in.Args[0].Kind == VGlobal {
				globalGEPs++
			}
			if len(in.Args) == 2 && in.Args[0] != nil && in.Args[0].Def != nil &&
				in.Args[0].Def.Op == OpGEP {
				baseGEPs++
			}
		}
	}
	if globalGEPs != 1 || baseGEPs < 4 {
		t.Fatalf("global base cache not applied: globalGEPs=%d baseGEPs=%d\n%s", globalGEPs, baseGEPs, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}
