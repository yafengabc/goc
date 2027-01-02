package core

import "testing"

func findCoreFunction(m *Module, name string) *Function {
	for _, fn := range m.Functions {
		if fn != nil && fn.Name == name {
			return fn
		}
	}
	return nil
}

func TestInlineRespectsNoInline(t *testing.T) {
	build := func() (*Module, *Function) {
		m := NewModule("inline", X86_64Windows())
		add, err := m.NewFunction("add1", FuncOf(I32, []*Type{I32}, false), []string{"x"})
		if err != nil {
			t.Fatal(err)
		}
		b := NewBuilder(add)
		b.Ret(b.Add(add.Params[0], b.ConstInt(1, I32)))
		main, err := m.NewFunction("main", FuncOf(I32, nil, false), nil)
		if err != nil {
			t.Fatal(err)
		}
		bm := NewBuilder(main)
		bm.Ret(bm.Call(add, bm.ConstInt(4, I32)))
		return m, add
	}

	m, add := build()
	add.NoInline = true
	changed, err := InlineSimpleCalls(m)
	if err != nil {
		t.Fatalf("inline noinline: %v", err)
	}
	if changed {
		t.Fatalf("InlineSimpleCalls inlined a NoInline function")
	}
	main := findCoreFunction(m, "main")
	if main == nil || len(main.Blocks) != 1 {
		t.Fatalf("main body changed despite NoInline: %+v", main)
	}
	foundCall := false
	for _, in := range main.Blocks[0].Instrs {
		if in != nil && in.Op == OpCall {
			foundCall = true
		}
	}
	if !foundCall {
		t.Fatalf("NoInline call was inlined: %+v", main)
	}

	m2, _ := build()
	changed, err = InlineSimpleCalls(m2)
	if err != nil {
		t.Fatalf("inline default: %v", err)
	}
	if !changed {
		t.Fatalf("InlineSimpleCalls did not inline ordinary simple function")
	}
	main2 := findCoreFunction(m2, "main")
	for _, in := range main2.Blocks[0].Instrs {
		if in.Op == OpCall {
			t.Fatalf("call survived inlining: %+v", in)
		}
	}
}

func TestFunctionNoInlineAndLineFields(t *testing.T) {
	m := NewModule("attrs", X86_64Windows())
	fn, err := m.NewFunction("f", FuncOf(VoidType, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	fn.Line = 9
	fn.NoInline = true
	b := NewBuilder(fn)
	b.Ret(nil)
	if fn.Line != 9 || !fn.NoInline {
		t.Fatalf("function fields = %+v", fn)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
}
