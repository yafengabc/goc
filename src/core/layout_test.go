package core

import "testing"

func TestLayoutBlocksPrefersFallthroughSuccessor(t *testing.T) {
	m := NewModule("layout", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I1}, false), []string{"c"})
	c := fn.Params[0]
	exit := fn.NewBlock("exit")
	body := fn.NewBlock("body")
	b := NewBuilder(fn)
	b.CondBr(c, body, exit)
	b.SetBlock(body)
	b.Ret(b.ConstInt(1, I32))
	b.SetBlock(exit)
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	LayoutBlocks(m)
	if len(fn.Blocks) != 3 || fn.Blocks[0] != fn.Entry || fn.Blocks[1] != body || fn.Blocks[2] != exit {
		t.Fatalf("unexpected layout: %s", fn.Dump())
	}
	for i, blk := range fn.Blocks {
		if blk.Index != i {
			t.Fatalf("block %s index %d, want %d", blk.Name, blk.Index, i)
		}
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}
