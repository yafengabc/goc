package core

import "testing"

func TestThreadBoolPhiDirectSwitch(t *testing.T) {
	m := NewModule("threadphi", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I1, I1}, false), []string{"c", "v"})
	c, v := fn.Params[0], fn.Params[1]
	test := fn.NewBlock("test")
	merge := fn.NewBlock("merge")
	yes := fn.NewBlock("yes")
	no := fn.NewBlock("no")
	b := NewBuilder(fn)
	b.CondBr(c, test, merge)
	b.SetBlock(test)
	v2 := b.ICmp(CmpNe, v, c)
	b.Br(merge)
	b.SetBlock(merge)
	phi := b.Phi(I1)
	b.AddIncoming(phi, fn.Entry, b.ConstBool(false))
	b.AddIncoming(phi, test, v2)
	b.CondBr(phi.Result, yes, no)
	b.SetBlock(yes)
	b.Ret(b.ConstInt(1, I32))
	b.SetBlock(no)
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpPhi); n != 0 {
		t.Fatalf("boolean phi survived: %d\n%s", n, fn.Dump())
	}
	if fn.BlockByName("merge") != nil {
		t.Fatalf("merge block survived:\n%s", fn.Dump())
	}
	entryTerm := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if entryTerm.Op != OpCondBr || entryTerm.True != test || entryTerm.False != no {
		t.Fatalf("entry edge not redirected to false target: %v\n%s", entryTerm, fn.Dump())
	}
	testTerm := test.Instrs[len(test.Instrs)-1]
	if testTerm.Op != OpCondBr || len(testTerm.Args) != 1 || testTerm.Args[0] != v2 ||
		testTerm.True != yes || testTerm.False != no {
		t.Fatalf("test edge not converted to branch on dynamic value: %v\n%s", testTerm, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestThreadBoolPhiSplitsCondEdge(t *testing.T) {
	m := NewModule("threadphi2", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I1, I1}, false), []string{"c", "d"})
	c, d := fn.Params[0], fn.Params[1]
	// c chooses entry; d is the existing branch in the second predecessor and
	// also the phi's dynamic incoming value.
	test := fn.NewBlock("test")
	other := fn.NewBlock("other")
	merge := fn.NewBlock("merge")
	yes := fn.NewBlock("yes")
	no := fn.NewBlock("no")
	b := NewBuilder(fn)
	b.CondBr(c, test, merge)
	b.SetBlock(test)
	b.CondBr(d, other, merge)
	b.SetBlock(other)
	b.Ret(b.ConstInt(0, I32))
	b.SetBlock(merge)
	phi := b.Phi(I1)
	b.AddIncoming(phi, fn.Entry, b.ConstBool(false))
	b.AddIncoming(phi, test, d)
	b.CondBr(phi.Result, yes, no)
	b.SetBlock(yes)
	b.Ret(b.ConstInt(1, I32))
	b.SetBlock(no)
	b.Ret(b.ConstInt(2, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpPhi); n != 0 {
		t.Fatalf("boolean phi survived: %d\n%s", n, fn.Dump())
	}
	if fn.BlockByName("merge") != nil {
		t.Fatalf("merge block survived:\n%s", fn.Dump())
	}
	entryTerm := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if entryTerm.Op != OpCondBr || entryTerm.True != test || entryTerm.False != no {
		t.Fatalf("entry constant edge not redirected: %v\n%s", entryTerm, fn.Dump())
	}
	testTerm := test.Instrs[len(test.Instrs)-1]
	if testTerm.Op != OpCondBr || testTerm.True != other {
		t.Fatalf("existing true edge was not preserved: %v\n%s", testTerm, fn.Dump())
	}
	edge := testTerm.False
	if edge == nil || edge == merge || edge == no {
		t.Fatalf("missing edge block for split conditional edge: %v\n%s", edge, fn.Dump())
	}
	et := edge.Instrs[len(edge.Instrs)-1]
	if et.Op != OpCondBr || len(et.Args) != 1 || et.Args[0] != d || et.True != yes || et.False != no {
		t.Fatalf("edge block does not carry dynamic branch: %v\n%s", et, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}
