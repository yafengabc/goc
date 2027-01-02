package core

import "testing"

func buildLoopInfoTestModule(t *testing.T) (*Module, *Function, *Block, *Block, *Block) {
	t.Helper()
	m := NewModule("loopinfo", X86_64Windows())
	fn, err := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	if err != nil {
		t.Fatalf("new function: %v", err)
	}
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b := NewBuilder(fn)
	b.Br(header)
	b.SetBlock(header)
	b.CondBr(b.ICmp(CmpNe, b.ConstInt(1, I32), b.ConstInt(0, I32)), body, exit)
	b.SetBlock(body)
	b.Br(header)
	b.SetBlock(exit)
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v\n%s", err, fn.Dump())
	}
	return m, fn, header, body, exit
}

func TestLoopInfoSimpleLoop(t *testing.T) {
	m, fn, header, body, exit := buildLoopInfoTestModule(t)
	_ = m
	li := ComputeLoopInfo(fn)
	if li == nil {
		t.Fatal("ComputeLoopInfo returned nil")
	}
	if len(li.Loops) != 1 {
		t.Fatalf("loops = %d, want 1", len(li.Loops))
	}
	lp := li.Loops[0]
	if lp.Header != header {
		t.Fatalf("header = %q, want header", lp.Header.Name)
	}
	if len(lp.BackEdges) != 1 || lp.BackEdges[0] != body {
		t.Fatalf("backedges = %v, want [body]", lp.BackEdges)
	}
	if !lp.Blocks[header] || !lp.Blocks[body] || lp.Blocks[exit] || lp.Blocks[fn.Entry] {
		t.Fatalf("unexpected loop blocks: %v", lp.BlockList)
	}
	if len(lp.BlockList) != 2 || lp.BlockList[0] != header || lp.BlockList[1] != body {
		t.Fatalf("block list = %v, want [header body]", lp.BlockList)
	}
	if len(lp.Predecessors) != 1 || lp.Predecessors[0] != fn.Entry {
		t.Fatalf("outside predecessors = %v, want [entry]", lp.Predecessors)
	}
	if lp.Preheader != fn.Entry {
		t.Fatalf("preheader = %v, want entry", lp.Preheader)
	}
	if lp.Parent != nil || lp.Depth != 0 || len(lp.Children) != 0 {
		t.Fatalf("unexpected nesting: parent=%v depth=%d children=%d", lp.Parent, lp.Depth, len(lp.Children))
	}
	if li.LoopFor(header) != lp || li.LoopFor(fn.Entry) != nil {
		t.Fatal("LoopFor mismatch")
	}
	ordered := li.InnermostFirst()
	if len(ordered) != 1 || ordered[0] != lp {
		t.Fatalf("InnermostFirst = %v, want [%v]", ordered, lp)
	}
}

func TestLoopInfoNestedLoops(t *testing.T) {
	m := NewModule("loopinfo-nested", X86_64Windows())
	fn, err := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	if err != nil {
		t.Fatalf("new function: %v", err)
	}
	outerHeader := fn.NewBlock("outer_header")
	innerHeader := fn.NewBlock("inner_header")
	innerBody := fn.NewBlock("inner_body")
	outerLatch := fn.NewBlock("outer_latch")
	exit := fn.NewBlock("exit")
	b := NewBuilder(fn)
	b.Br(outerHeader)
	b.SetBlock(outerHeader)
	b.CondBr(b.ICmp(CmpNe, b.ConstInt(1, I32), b.ConstInt(0, I32)), innerHeader, exit)
	b.SetBlock(innerHeader)
	b.CondBr(b.ICmp(CmpNe, b.ConstInt(1, I32), b.ConstInt(0, I32)), innerBody, outerLatch)
	b.SetBlock(innerBody)
	b.Br(innerHeader)
	b.SetBlock(outerLatch)
	b.CondBr(b.ICmp(CmpNe, b.ConstInt(1, I32), b.ConstInt(0, I32)), outerHeader, exit)
	b.SetBlock(exit)
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v\n%s", err, fn.Dump())
	}

	li := ComputeLoopInfo(fn)
	if len(li.Loops) != 2 {
		t.Fatalf("loops = %d, want 2\n%s", len(li.Loops), fn.Dump())
	}
	outer := li.LoopFor(outerHeader)
	inner := li.LoopFor(innerHeader)
	if outer == nil || inner == nil {
		t.Fatalf("missing loops: outer=%v inner=%v", outer, inner)
	}
	if len(outer.BackEdges) != 1 || outer.BackEdges[0] != outerLatch {
		t.Fatalf("outer backedges = %v, want [outer_latch]", outer.BackEdges)
	}
	if len(inner.BackEdges) != 1 || inner.BackEdges[0] != innerBody {
		t.Fatalf("inner backedges = %v, want [inner_body]", inner.BackEdges)
	}
	for _, want := range []*Block{outerHeader, innerHeader, innerBody, outerLatch} {
		if !outer.Contains(want) {
			t.Errorf("outer loop missing %s", want.Name)
		}
	}
	if outer.Contains(exit) || outer.Contains(fn.Entry) {
		t.Errorf("outer loop contains out-of-loop block")
	}
	for _, want := range []*Block{innerHeader, innerBody} {
		if !inner.Contains(want) {
			t.Errorf("inner loop missing %s", want.Name)
		}
	}
	if inner.Contains(outerLatch) || inner.Contains(outerHeader) {
		t.Errorf("inner loop too large: %v", inner.BlockList)
	}
	if inner.Parent != outer || len(outer.Children) != 1 || outer.Children[0] != inner {
		t.Fatalf("nesting wrong: inner.parent=%v outer.children=%d", inner.Parent, len(outer.Children))
	}
	if outer.Parent != nil || outer.Depth != 0 || inner.Depth != 1 {
		t.Fatalf("depth wrong: outer=%d inner=%d", outer.Depth, inner.Depth)
	}
	if outer.Preheader != fn.Entry {
		t.Fatalf("outer preheader = %v, want entry", outer.Preheader)
	}
	// The inner loop is entered through outer_header's conditional branch,
	// not a dedicated unconditional preheader.
	if len(inner.Predecessors) != 1 || inner.Predecessors[0] != outerHeader {
		t.Fatalf("inner outside predecessors = %v, want [outer_header]", inner.Predecessors)
	}
	if inner.Preheader != nil {
		t.Fatalf("inner preheader = %v, want nil", inner.Preheader)
	}
	ordered := li.InnermostFirst()
	if len(ordered) != 2 || ordered[0] != inner || ordered[1] != outer {
		t.Fatalf("InnermostFirst order = %v, want [inner outer]", ordered)
	}
}

func TestLoopInfoSelfLoop(t *testing.T) {
	m := NewModule("loopinfo-self", X86_64Windows())
	fn, err := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	if err != nil {
		t.Fatalf("new function: %v", err)
	}
	header := fn.NewBlock("header")
	exit := fn.NewBlock("exit")
	b := NewBuilder(fn)
	b.Br(header)
	b.SetBlock(header)
	b.CondBr(b.ICmp(CmpNe, b.ConstInt(1, I32), b.ConstInt(0, I32)), header, exit)
	b.SetBlock(exit)
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v\n%s", err, fn.Dump())
	}
	li := ComputeLoopInfo(fn)
	lp := li.LoopFor(header)
	if lp == nil {
		t.Fatalf("missing self loop\n%s", fn.Dump())
	}
	if len(lp.BackEdges) != 1 || lp.BackEdges[0] != header {
		t.Fatalf("self-loop backedges = %v, want [header]", lp.BackEdges)
	}
	if len(lp.Blocks) != 1 || !lp.Blocks[header] || lp.Blocks[exit] {
		t.Fatalf("self-loop blocks = %v, want {header}", lp.BlockList)
	}
	if len(lp.Predecessors) != 1 || lp.Predecessors[0] != fn.Entry || lp.Preheader != fn.Entry {
		t.Fatalf("self-loop preheader wrong: preds=%v preheader=%v", lp.Predecessors, lp.Preheader)
	}
}
