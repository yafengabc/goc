package core

import "testing"

func sroaTestValue(fn *Function, id int) *Value {
	v := fn.newValue(VConstInt, I32, "")
	v.Int = int64(id)
	return v
}

func TestSROASplitsStructFields(t *testing.T) {
	m := NewModule("sroa", X86_64Windows())
	st := StructOf("Pair", Field{Name: "a", Type: I32}, Field{Name: "b", Type: I64})
	fn, _ := m.NewFunction("f", FuncOf(I64, nil, false), nil)
	b := NewBuilder(fn)
	p := b.Alloca(st, 0)
	pa := b.GEP(p, sroaTestValue(fn, 0), sroaTestValue(fn, 0))
	pb := b.GEP(p, sroaTestValue(fn, 0), sroaTestValue(fn, 1))
	b.Store(pa, b.ConstInt(7, I32), 0, false)
	b.Store(pb, b.ConstInt(9, I64), 0, false)
	va := b.Load(pa, 0, false)
	vb := b.Load(pb, 0, false)
	b.Ret(b.Add(b.ZExt(va, I64), vb))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := ScalarReplaceAllocas(m); err != nil {
		t.Fatalf("sroa: %v", err)
	}
	if n := countOps(fn, OpAlloca); n != 3 {
		t.Fatalf("alloca count after SROA = %d, want 3 (old aggregate + 2 scalar slots)\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("sroa verify: %v", err)
	}
	if err := PromoteAllocas(m); err != nil {
		t.Fatalf("promote: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpAlloca) + countOps(fn, OpLoad) + countOps(fn, OpStore); n != 0 {
		t.Fatalf("memory operations survived SROA+mem2reg+simplify: %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpGEP); n != 0 {
		t.Fatalf("dead GEP survived: %d\n%s", n, fn.Dump())
	}
	ret := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if ret == nil || ret.Op != OpRet || len(ret.Args) != 1 || ret.Args[0].Kind != VConstInt || ret.Args[0].Int != 16 {
		t.Fatalf("unexpected final return: %v\n%s", ret, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSROAUsesTargetLayout(t *testing.T) {
	m := NewModule("sroa32", RV32())
	st := StructOf("P", Field{Name: "a", Type: I8}, Field{Name: "b", Type: I32}, Field{Name: "p", Type: PtrTo(I32)})
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	p := b.Alloca(st, 0)
	pb := b.GEP(p, sroaTestValue(fn, 0), sroaTestValue(fn, 1))
	pp := b.GEP(p, sroaTestValue(fn, 0), sroaTestValue(fn, 2))
	b.Store(pb, b.ConstInt(3, I32), 0, false)
	b.Store(pp, b.ConstNull(PtrTo(I32)), 0, false)
	v := b.Load(pb, 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := ScalarReplaceAllocas(m); err != nil {
		t.Fatalf("sroa: %v", err)
	}
	if n := countOps(fn, OpAlloca); n != 3 {
		t.Fatalf("alloca count after 32-bit SROA = %d, want 3\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSROARejectsDynamicIndex(t *testing.T) {
	m := NewModule("sroadyn", X86_64Windows())
	arr := ArrayOf(I32, 4)
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32}, false), []string{"i"})
	b := NewBuilder(fn)
	p := b.Alloca(arr, 0)
	slot := b.GEP(p, sroaTestValue(fn, 0), fn.Params[0])
	b.Store(slot, b.ConstInt(5, I32), 0, false)
	v := b.Load(slot, 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := ScalarReplaceAllocas(m); err != nil {
		t.Fatalf("sroa: %v", err)
	}
	if n := countOps(fn, OpAlloca); n != 1 {
		t.Fatalf("dynamic access should keep one aggregate alloca, got %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpStore); n != 1 {
		t.Fatalf("dynamic store was unexpectedly rewritten: %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSROARejectsPartialOverlap(t *testing.T) {
	m := NewModule("sroaoverlap", X86_64Windows())
	arr := ArrayOf(I32, 2)
	fn, _ := m.NewFunction("f", FuncOf(I64, nil, false), nil)
	b := NewBuilder(fn)
	p := b.Alloca(arr, 0)
	p0 := b.GEP(p, sroaTestValue(fn, 0), sroaTestValue(fn, 0))
	b.Store(p0, b.ConstInt(1, I32), 0, false)
	wide := b.BitCast(p, PtrTo(I64))
	v := b.Load(wide, 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := ScalarReplaceAllocas(m); err != nil {
		t.Fatalf("sroa: %v", err)
	}
	if n := countOps(fn, OpAlloca); n != 1 {
		t.Fatalf("overlapping accesses should keep aggregate alloca, got %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSROARejectsEscapingAddress(t *testing.T) {
	m := NewModule("sroaescape", X86_64Windows())
	st := StructOf("S", Field{Name: "a", Type: I32}, Field{Name: "b", Type: I32})
	ext, err := m.NewDeclaration("ext", FuncOf(VoidType, []*Type{PtrTo(st)}, false))
	if err != nil {
		t.Fatal(err)
	}
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	p := b.Alloca(st, 0)
	pa := b.GEP(p, sroaTestValue(fn, 0), sroaTestValue(fn, 0))
	b.Store(pa, b.ConstInt(4, I32), 0, false)
	b.Call(ext, p)
	v := b.Load(pa, 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := ScalarReplaceAllocas(m); err != nil {
		t.Fatalf("sroa: %v", err)
	}
	if n := countOps(fn, OpAlloca); n != 1 {
		t.Fatalf("escaping alloca should remain, got %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSROARejectsMisalignedField(t *testing.T) {
	m := NewModule("sroamisalign", X86_64Windows())
	arr := ArrayOf(I8, 16)
	fn, _ := m.NewFunction("f", FuncOf(I64, nil, false), nil)
	b := NewBuilder(fn)
	p := b.Alloca(arr, 0)
	p4 := b.GEP(p, sroaTestValue(fn, 0), sroaTestValue(fn, 4))
	wide := b.BitCast(p4, PtrTo(I64))
	v := b.Load(wide, 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := ScalarReplaceAllocas(m); err != nil {
		t.Fatalf("sroa: %v", err)
	}
	if n := countOps(fn, OpAlloca); n != 1 {
		t.Fatalf("misaligned access should keep aggregate alloca, got %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}
