package core

import (
	"fmt"
	"strings"
	"testing"
)

func TestTargetLayouts(t *testing.T) {
	win := X86_64Windows()
	lin := X86_64Linux()
	rv := RV32()
	arm := ARM32()

	cases := []struct {
		name string
		ti   *TargetInfo
		want int64
	}{
		{"win ptr", win, 8}, {"lin ptr", lin, 8}, {"rv ptr", rv, 4}, {"arm ptr", arm, 4},
	}
	for _, c := range cases {
		got, err := c.ti.SizeOf(PtrTo(I32))
		if err != nil || got != c.want {
			t.Errorf("%s: SizeOf(*i32)=%d,%v want %d", c.name, got, err, c.want)
		}
	}
	if win.LongBits != 32 || lin.LongBits != 64 || rv.LongBits != 32 || arm.LongBits != 32 {
		t.Fatalf("C long widths wrong: win=%d lin=%d rv=%d arm=%d", win.LongBits, lin.LongBits, rv.LongBits, arm.LongBits)
	}
	if !rv.NeedsSplit64() || win.NeedsSplit64() || lin.NeedsSplit64() {
		t.Errorf("NeedsSplit64 wrong: win=%v lin=%v rv=%v", win.NeedsSplit64(), lin.NeedsSplit64(), rv.NeedsSplit64())
	}
	if !win.LegalWidth(64) || rv.LegalWidth(64) || !rv.LegalWidth(32) {
		t.Errorf("LegalWidth wrong")
	}

	// struct { i8, i64 } on 64-bit: offset 8, size 16, align 8
	st := StructOf("S", Field{Name: "a", Type: I8}, Field{Name: "b", Type: I64})
	for _, ti := range []*TargetInfo{win, lin} {
		lay, err := ti.LayoutStruct(st)
		if err != nil {
			t.Fatal(err)
		}
		if lay.Align != 8 || lay.Size != 16 || lay.Offsets[0] != 0 || lay.Offsets[1] != 8 {
			t.Errorf("%s struct layout = %+v", ti.Name, lay)
		}
	}
	// On rv32: pointer 4, i64 align 8, same struct size 16.
	lay, err := rv.LayoutStruct(st)
	if err != nil {
		t.Fatal(err)
	}
	if lay.Size != 16 || lay.Offsets[1] != 8 {
		t.Errorf("rv32 struct layout = %+v", lay)
	}
	// Array and padding.
	arr := ArrayOf(I32, 3)
	if s, _ := rv.SizeOf(arr); s != 12 {
		t.Errorf("array size = %d", s)
	}
	st2 := StructOf("P", Field{Name: "c", Type: U8}, Field{Name: "i", Type: I32}, Field{Name: "d", Type: U8})
	lay2, _ := win.LayoutStruct(st2)
	if lay2.Size != 12 || lay2.Offsets[1] != 4 || lay2.Offsets[2] != 8 {
		t.Errorf("padding layout = %+v", lay2)
	}
}

func TestTypeValidationAndEquality(t *testing.T) {
	if !I32.Equal(IntType(32, true)) || I32.Equal(U32) || I32.Equal(IntType(64, true)) {
		t.Fatal("integer type equality is wrong")
	}
	if !PtrTo(I32).Equal(PtrTo(IntType(32, true))) || PtrTo(I32).Equal(PtrTo(U32)) {
		t.Fatal("pointer type equality is wrong")
	}
	bad := &Type{Kind: IntKind, Bits: 0}
	if bad.Validate() == nil {
		t.Fatal("bad integer width accepted")
	}
	if (&Type{Kind: PtrKind}).Validate() == nil {
		t.Fatal("pointer without element accepted")
	}
	if (&Type{Kind: StructKind}).Validate() == nil {
		t.Fatal("empty struct accepted")
	}
	if !strings.Contains(F64.String(), "f64") || !strings.Contains(ArrayOf(U8, 4).String(), "[4 x") {
		t.Fatalf("type printing wrong: %s / %s", F64, ArrayOf(U8, 4))
	}
}

func buildSumModule(t *testing.T) *Module {
	t.Helper()
	m := NewModule("sum", X86_64Windows())
	fn, err := m.NewFunction("sum_to", FuncOf(I32, []*Type{I32}, false), []string{"n"})
	if err != nil {
		t.Fatal(err)
	}
	b := NewBuilder(fn)
	n := fn.Params[0]
	zero := b.ConstInt(0, I32)
	one := b.ConstInt(1, I32)
	loop := fn.NewBlock("loop")
	body := fn.NewBlock("body")
	done := fn.NewBlock("done")
	b.Br(loop)

	b.SetBlock(loop)
	i := b.Phi(I32)
	acc := b.Phi(I32)
	cond := b.ICmp(CmpSlt, i.Result, n)
	b.CondBr(cond, body, done)

	b.SetBlock(body)
	next := b.Add(i.Result, one)
	sum := b.Add(acc.Result, next)
	b.Br(loop)

	b.SetBlock(done)
	b.Ret(acc.Result)

	b.SetBlock(fn.Entry)
	b.AddIncoming(i, fn.Entry, zero)
	b.AddIncoming(i, body, next)
	b.AddIncoming(acc, fn.Entry, zero)
	b.AddIncoming(acc, body, sum)
	if err := b.Err(); err != nil {
		t.Fatalf("builder error: %v", err)
	}
	return m
}

func TestBuilderPrintVerify(t *testing.T) {
	m := buildSumModule(t)
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
	text := m.String()
	for _, want := range []string{
		`module "sum" target "x86_64-windows"`,
		`func @sum_to(i32 %n) -> i32 {`,
		`entry:`,
		`%t3 = phi i32 [0, entry], [%t6, body]`,
		`%t4 = phi i32 [0, entry], [%t7, body]`,
		`%t5 = icmp slt %t3, %n`,
		`condbr %t5, body, done`,
		`ret i32 %t4`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("printed module missing %q:\n%s", want, text)
		}
	}
	fn := m.Functions[0]
	cfg := BuildCFG(fn)
	dt := Dominators(fn, cfg)
	if !dt.Dominates(fn.Entry, fn.BlockByName("loop")) || dt.Dominates(fn.BlockByName("body"), fn.BlockByName("done")) {
		t.Errorf("dominator relation wrong")
	}
	if got := len(cfg.Preds[fn.BlockByName("loop")]); got != 2 {
		t.Errorf("loop preds = %d, want 2", got)
	}
}

func TestGEPAndMemory(t *testing.T) {
	m := NewModule("mem", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32)}, false), []string{"p"})
	b := NewBuilder(fn)
	p := fn.Params[0]
	zero := b.ConstInt(0, I32)
	two := b.ConstInt(2, I32)
	q := b.GEP(p, two)
	qval := b.Load(q, 4, false)
	b.Store(p, qval, 4, false)
	if err := b.Err(); err != nil {
		t.Fatal(err)
	}
	if q.Type.String() != "*i32" {
		t.Errorf("gep result type = %s", q.Type)
	}
	if off, err := GEPByteOffset(m.Target, PtrTo(I32), []*Value{two}); err != nil || off != 8 {
		t.Errorf("byte offset = %d, %v", off, err)
	}

	// Struct field GEP: field 1 of {i8, i64} is +8.
	st := StructOf("S", Field{Name: "a", Type: I8}, Field{Name: "b", Type: I64})
	base := b.ConstNull(PtrTo(st))
	one := b.ConstInt(1, U8)
	g := b.GEP(base, zero, one)
	if err := b.Err(); err != nil {
		t.Fatal(err)
	}
	if g.Type.String() != "*i64" {
		t.Errorf("struct field gep type = %s", g.Type)
	}
	if off, err := GEPByteOffset(m.Target, PtrTo(st), []*Value{zero, one}); err != nil || off != 8 {
		t.Errorf("struct field offset = %d, %v", off, err)
	}
	b.Ret(qval)
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}

	// Invalid struct index is rejected by the builder/GEP helper.
	m2 := NewModule("badgep", X86_64Windows())
	fn2, _ := m2.NewFunction("g", FuncOf(I32, nil, false), nil)
	b2 := NewBuilder(fn2)
	base2 := b2.ConstNull(PtrTo(st))
	z2 := b2.ConstInt(0, I32)
	badIdx := b2.ConstInt(2, I32)
	if got := b2.GEP(base2, z2, badIdx); got != nil || b2.Err() == nil {
		t.Errorf("out-of-range struct GEP was accepted")
	}
}

func TestVerifyRejectsBadIR(t *testing.T) {
	t.Run("type mismatch", func(t *testing.T) {
		m := NewModule("bad", X86_64Windows())
		fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
		b := NewBuilder(fn)
		x := b.ConstInt(1, I32)
		y := b.ConstInt(2, I64)
		z := b.Add(x, y)
		b.Ret(z)
		if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "types differ") {
			t.Fatalf("type mismatch error = %v", err)
		}
	})
	t.Run("dominance", func(t *testing.T) {
		m := NewModule("dom", X86_64Windows())
		fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32}, false), []string{"n"})
		b := NewBuilder(fn)
		left := fn.NewBlock("left")
		right := fn.NewBlock("right")
		merge := fn.NewBlock("merge")
		n := fn.Params[0]
		cond := b.ICmp(CmpNe, n, b.ConstInt(0, I32))
		b.CondBr(cond, left, right)
		b.SetBlock(left)
		x := b.Add(n, n)
		b.Br(merge)
		b.SetBlock(right)
		b.Ret(x) // x is defined in left, does not dominate right
		b.SetBlock(merge)
		b.Ret(n)
		if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "does not dominate") {
			t.Fatalf("dominance error = %v", err)
		}
	})
	t.Run("phi missing predecessor", func(t *testing.T) {
		m := buildSumModule(t)
		fn := m.Functions[0]
		loop := fn.BlockByName("loop")
		var phi *Instr
		for _, in := range loop.Instrs {
			if in.Op == OpPhi {
				phi = in
				break
			}
		}
		phi.Incoming = phi.Incoming[:1]
		if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "incoming") {
			t.Fatalf("phi error = %v", err)
		}
	})
	t.Run("unreachable block", func(t *testing.T) {
		m := buildSumModule(t)
		fn := m.Functions[0]
		dead := fn.NewBlock("dead")
		NewBuilder(fn).Ret(nil)
		// Make dead a valid terminator block, but leave it unreachable.
		b := NewBuilder(fn)
		b.SetBlock(dead)
		b.Ret(b.ConstInt(0, I32))
		if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "unreachable") {
			t.Fatalf("unreachable error = %v", err)
		}
	})
	t.Run("terminator not last", func(t *testing.T) {
		m := NewModule("term", X86_64Windows())
		fn, _ := m.NewFunction("f", FuncOf(VoidType, nil, false), nil)
		b := NewBuilder(fn)
		r := b.Ret(nil)
		// Force a second instruction after the terminator through raw append.
		extra := &Instr{Op: OpUnreachable}
		fn.Entry.Instrs = append(fn.Entry.Instrs, extra)
		_ = r
		if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "terminator") {
			t.Fatalf("terminator error = %v", err)
		}
	})
	t.Run("wrong return type", func(t *testing.T) {
		m := NewModule("ret", X86_64Windows())
		fn, _ := m.NewFunction("f", FuncOf(I64, nil, false), nil)
		b := NewBuilder(fn)
		b.Ret(b.ConstInt(1, I32))
		if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "ret value type") {
			t.Fatalf("return type error = %v", err)
		}
	})
	t.Run("call arg mismatch", func(t *testing.T) {
		m := NewModule("call", X86_64Windows())
		callee, _ := m.NewFunction("g", FuncOf(I32, []*Type{I64}, false), []string{"x"})
		bg := NewBuilder(callee)
		bg.Ret(bg.ConstInt(0, I32))
		fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
		b := NewBuilder(fn)
		b.Ret(b.Call(callee, b.ConstInt(1, I32)))
		if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "call arg") {
			t.Fatalf("call arg error = %v", err)
		}
	})
	t.Run("bad store value type", func(t *testing.T) {
		m := NewModule("store", X86_64Windows())
		fn, _ := m.NewFunction("f", FuncOf(VoidType, nil, false), nil)
		b := NewBuilder(fn)
		p := b.Alloca(I32, 4)
		b.Store(p, b.ConstInt(1, I64), 4, false)
		b.Ret(nil)
		if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "store value type") {
			t.Fatalf("store type error = %v", err)
		}
	})
}

func TestArrayLeafTypesAndGlobalInit(t *testing.T) {
	mat := ArrayOf(ArrayOf(I32, 3), 2)
	leaves, err := ArrayLeafTypes(mat)
	if err != nil {
		t.Fatalf("ArrayLeafTypes: %v", err)
	}
	if len(leaves) != 6 {
		t.Fatalf("matrix leaves = %d, want 6", len(leaves))
	}
	for _, lt := range leaves {
		if !lt.Equal(I32) {
			t.Errorf("matrix leaf type = %s, want i32", lt)
		}
	}
	if _, err := ArrayLeafTypes(I32); err == nil {
		t.Errorf("non-array accepted by ArrayLeafTypes")
	}

	m := NewModule("arr", X86_64Windows())
	g := m.NewGlobal("a", ArrayOf(I32, 3), 4)
	v1 := &Value{Kind: VConstInt, Type: I32, Int: 1}
	v3 := &Value{Kind: VConstInt, Type: I32, Int: 3}
	g.InitElems = []*Value{v1, nil, v3}
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("verify array global: %v", err)
	}
	if text := m.String(); !strings.Contains(text, `global @a : [3 x i32] align 4 = [1, 0, 3]`) {
		t.Errorf("unexpected global print:\n%s", text)
	}

	// Wrong leaf count and element type are rejected.
	g.InitElems = []*Value{v1, nil}
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "leaves") {
		t.Fatalf("wrong leaf count error = %v", err)
	}
	g.InitElems = []*Value{v1, nil, &Value{Kind: VConstInt, Type: I64, Int: 3}}
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "array element 2") {
		t.Fatalf("wrong element type error = %v", err)
	}
}

func TestFuncAddrAndIndirectCall(t *testing.T) {
	m := NewModule("fp", X86_64Windows())
	add, err := m.NewFunction("add", FuncOf(I32, []*Type{I32, I32}, false), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	ba := NewBuilder(add)
	ba.Ret(ba.Add(add.Params[0], add.Params[1]))
	mainFn, _ := m.NewFunction("main", FuncOf(I32, nil, false), nil)
	b := NewBuilder(mainFn)
	fp := b.Alloca(PtrTo(add.Type), 8)
	addr := b.FuncAddr(add)
	b.Store(fp, addr, 8, false)
	loaded := b.Load(fp, 8, false)
	r := b.CallIndirect(loaded, b.ConstInt(40, I32), b.ConstInt(2, I32))
	b.Ret(r)
	if err := b.Err(); err != nil {
		t.Fatal(err)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
	text := m.String()
	for _, want := range []string{
		`store *(i32, i32) -> i32 @add`,
		`call i32 %t2(40, 2)`,
	} {
		if !strings.Contains(text, want) {
			t.Errorf("module print missing %q:\n%s", want, text)
		}
	}
}

func TestGlobalFunctionPointerInitializer(t *testing.T) {
	m := NewModule("gfp", X86_64Windows())
	add, err := m.NewFunction("add", FuncOf(I32, []*Type{I32, I32}, false), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	ba := NewBuilder(add)
	ba.Ret(ba.Add(add.Params[0], add.Params[1]))
	fpt := PtrTo(add.Type)
	gp := m.NewGlobal("gp", fpt, 0)
	gp.Init = &Value{Kind: VFunc, Type: fpt, Func: add}
	mainFn, _ := m.NewFunction("main", FuncOf(I32, nil, false), nil)
	b := NewBuilder(mainFn)
	addr := b.GlobalAddr(gp)
	fp := b.Load(addr, 8, false)
	r := b.CallIndirect(fp, b.ConstInt(40, I32), b.ConstInt(2, I32))
	b.Ret(r)
	if err := m.Verify(); err != nil {
		t.Fatalf("verify global function pointer: %v", err)
	}
	if text := m.String(); !strings.Contains(text, `global @gp : *(i32, i32) -> i32 = @add`) {
		t.Errorf("global function pointer print:\n%s", text)
	}
	// Wrong initializer type is rejected.
	gp.Init = &Value{Kind: VFunc, Type: PtrTo(add.Type), Func: mainFn}
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("mismatched function pointer initializer error = %v", err)
	}
}

func TestInternalSymbols(t *testing.T) {
	m := NewModule("internal", X86_64Windows())
	gs := m.NewGlobal("secret", I32, 4)
	gs.Internal = true
	m.NewGlobal("public_g", I32, 4)
	priv, _ := m.NewFunction("helper", FuncOf(I32, nil, false), nil)
	priv.Internal = true
	bp := NewBuilder(priv)
	bp.Ret(bp.ConstInt(1, I32))
	pub, _ := m.NewFunction("get", FuncOf(I32, nil, false), nil)
	bpub := NewBuilder(pub)
	bpub.Ret(bpub.Call(priv))
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
	got := m.InternalSymbols()
	if !got["secret"] || !got["helper"] || len(got) != 2 {
		t.Errorf("InternalSymbols = %v, want secret and helper only", got)
	}
}

func TestGlobalArrayDecayAddressInitializer(t *testing.T) {
	m := NewModule("arrdecay", X86_64Windows())
	ga := m.NewGlobal("ga", ArrayOf(I32, 3), 4)
	fpt := PtrTo(I32)
	p := m.NewGlobal("p", fpt, 0)
	p.Init = &Value{Kind: VGlobal, Type: fpt, Global: ga}
	mainFn, _ := m.NewFunction("main", FuncOf(I32, nil, false), nil)
	b := NewBuilder(mainFn)
	addr := b.GlobalAddr(p)
	lp := b.Load(addr, 8, false)
	b.Ret(b.Load(lp, 4, false))
	if err := m.Verify(); err != nil {
		t.Fatalf("verify array decay initializer: %v", err)
	}
	if text := m.String(); !strings.Contains(text, `global @p : *i32 = @ga`) {
		t.Errorf("array decay global print:\n%s", text)
	}
	// Non-zero element offsets are valid when aligned/in-range.
	p.Init = &Value{Kind: VGlobal, Type: fpt, Global: ga, Offset: 4}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify &ga[1] offset: %v", err)
	}
	if text := m.String(); !strings.Contains(text, `global @p : *i32 = @ga+4`) {
		t.Errorf("offset global print:\n%s", text)
	}
	// One-past-the-end is allowed; beyond that or misaligned is rejected.
	p.Init = &Value{Kind: VGlobal, Type: fpt, Global: ga, Offset: 12}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify one-past offset: %v", err)
	}
	p.Init = &Value{Kind: VGlobal, Type: fpt, Global: ga, Offset: 16}
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("out-of-range offset error = %v", err)
	}
	p.Init = &Value{Kind: VGlobal, Type: fpt, Global: ga, Offset: 5}
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("misaligned offset error = %v", err)
	}
	// Nested array subobjects: &m[1][1] is offset 12 with pointer type *i32;
	// &m[1] is offset 8 with pointer type *[2 x i32].
	mat := m.NewGlobal("m", ArrayOf(ArrayOf(I32, 2), 2), 4)
	p.Init = &Value{Kind: VGlobal, Type: PtrTo(I32), Global: mat, Offset: 12}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify nested &m[1][1]: %v", err)
	}
	row := m.NewGlobal("row", PtrTo(ArrayOf(I32, 2)), 0)
	row.Init = &Value{Kind: VGlobal, Type: PtrTo(ArrayOf(I32, 2)), Global: mat, Offset: 8}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify nested row pointer &m[1]: %v", err)
	}
	// *[2 x i32] at offset 12 is not an array boundary and must be rejected.
	row.Init = &Value{Kind: VGlobal, Type: PtrTo(ArrayOf(I32, 2)), Global: mat, Offset: 12}
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("misaligned row pointer error = %v", err)
	}
	// A pointer to the wrong element type is still rejected.
	p.Init = &Value{Kind: VGlobal, Type: PtrTo(I64), Global: ga}
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "does not match") {
		t.Fatalf("wrong array decay pointer type error = %v", err)
	}
}

func TestGlobalInitBytes(t *testing.T) {
	m := NewModule("bytes", X86_64Windows())
	g := m.NewGlobal("s", ArrayOf(I8, 4), 1)
	g.InitBytes = []byte{'h', 'i', 0, 0}
	fn, _ := m.NewFunction("main", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("verify InitBytes global: %v", err)
	}
	if text := m.String(); !strings.Contains(text, `global @s : [4 x i8] align 1 = bytes [104, 105, 0, 0]`) {
		t.Errorf("InitBytes global print:\n%s", text)
	}
	g.InitBytes = []byte{1, 2}
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "InitBytes") {
		t.Fatalf("wrong InitBytes length error = %v", err)
	}
	g.InitBytes = []byte{1, 2, 3, 4}
	g.InitElems = []*Value{nil, nil, nil, nil}
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "both") {
		t.Fatalf("conflicting InitBytes/InitElems error = %v", err)
	}
}

func TestFloatOpsAndConversions(t *testing.T) {
	m := NewModule("fpops", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(F64, []*Type{F64, F32}, false), []string{"x", "y"})
	b := NewBuilder(fn)
	x := fn.Params[0]
	y := fn.Params[1]
	y64 := b.FPExt(y, F64)
	two := b.ConstFloat(2.0, F64)
	mul := b.FMul(y64, two)
	sum := b.FAdd(x, mul)
	cmp := b.FCmp(CmpOgt, sum, b.ConstFloat(0, F64))
	sel := b.Select(cmp, sum, b.FSub(sum, sum))
	r := b.FPTrunc(sel, F32)
	r64 := b.FPExt(r, F64)
	tr := b.FDiv(r64, b.ConstFloat(2.0, F64))
	b.Ret(tr)
	if err := b.Err(); err != nil {
		t.Fatal(err)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify float IR: %v", err)
	}
	text := m.String()
	for _, want := range []string{`fpext %y to f64`, `fmul`, `fadd`, `fcmp ogt`, `fsub`, `fptrunc`, `fdiv`} {
		if !strings.Contains(text, want) {
			t.Errorf("float IR missing %q:\n%s", want, text)
		}
	}
}

func TestUnionLayoutAndIR(t *testing.T) {
	u := UnionOf("U", Field{Name: "i", Type: I32}, Field{Name: "d", Type: F64}, Field{Name: "bytes", Type: ArrayOf(U8, 8)})
	lay, err := X86_64Windows().LayoutStruct(u)
	if err != nil {
		t.Fatalf("union layout: %v", err)
	}
	if lay.Size != 8 || lay.Align != 8 || lay.Offsets[0] != 0 || lay.Offsets[1] != 0 || lay.Offsets[2] != 0 {
		t.Fatalf("union layout = %+v", lay)
	}
	if u.Equal(StructOf("U", Field{Name: "i", Type: I32}, Field{Name: "d", Type: F64}, Field{Name: "bytes", Type: ArrayOf(U8, 8)})) {
		t.Errorf("union type compared equal to struct with same fields")
	}
	m := NewModule("union", X86_64Windows())
	m.NewGlobal("gu", u, 0)
	fn, _ := m.NewFunction("main", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("verify union global: %v", err)
	}
	if text := m.String(); !strings.Contains(text, `global @gu : @U union{i: i32, d: f64, bytes: [8 x u8]} = zeroinitializer`) {
		t.Errorf("union print:\n%s", text)
	}
}

func TestGlobalStructInitBytes(t *testing.T) {
	m := NewModule("sbytes", X86_64Windows())
	st := StructOf("P", Field{Name: "x", Type: I32}, Field{Name: "y", Type: I32})
	g := m.NewGlobal("gp", st, 4)
	g.InitBytes = []byte{3, 0, 0, 0, 4, 0, 0, 0}
	fn, _ := m.NewFunction("main", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("verify struct InitBytes: %v", err)
	}
	if text := m.String(); !strings.Contains(text, `global @gp : @P {x: i32, y: i32} align 4 = bytes [3, 0, 0, 0, 4, 0, 0, 0]`) {
		t.Errorf("struct InitBytes print:\n%s", text)
	}
	g.InitBytes = []byte{1, 2}
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "InitBytes") {
		t.Fatalf("wrong struct InitBytes size error = %v", err)
	}
	g.InitBytes = nil
	// Pointer relocation slots inside InitBytes (e.g. &global in a struct).
	pt := StructOf("Ptr", Field{Name: "p", Type: PtrTo(I32)}, Field{Name: "n", Type: I32})
	gptr := m.NewGlobal("gptr", pt, 8)
	gptr.InitBytes = make([]byte, 16)
	base := m.NewGlobal("base", I32, 4)
	gptr.InitPtrs = []GlobalReloc{{Offset: 0, Value: &Value{Kind: VGlobal, Type: PtrTo(I32), Global: base}}}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify struct InitPtrs: %v", err)
	}
	gptr.InitPtrs = []GlobalReloc{{Offset: 3, Value: &Value{Kind: VGlobal, Type: PtrTo(I32), Global: base}}}
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "InitPtrs") {
		t.Fatalf("misaligned InitPtrs error = %v", err)
	}
}

func TestBitFieldLayout(t *testing.T) {
	st := StructOf("B",
		Field{Name: "a", Type: U32, BitWidth: 3},
		Field{Name: "b", Type: U32, BitWidth: 5},
		Field{Name: "c", Type: I32, BitWidth: 6},
		Field{Name: "d", Type: I32, BitWidth: 10},
		Field{Name: "e", Type: U8, BitWidth: 4},
		Field{Name: "f", Type: U8, BitWidth: 4},
	)
	lay, err := X86_64Windows().LayoutStruct(st)
	if err != nil {
		t.Fatalf("layout: %v", err)
	}
	wantOff := []int64{0, 0, 0, 0, 4, 4}
	for i, want := range wantOff {
		if lay.Offsets[i] != want {
			t.Errorf("field %d offset = %d, want %d", i, lay.Offsets[i], want)
		}
	}
	if lay.Size != 8 || lay.Align != 4 {
		t.Errorf("bitfield struct size/align = %d/%d, want 8/4", lay.Size, lay.Align)
	}
	if st.Equal(StructOf("B",
		Field{Name: "a", Type: U32},
		Field{Name: "b", Type: U32},
		Field{Name: "c", Type: I32},
		Field{Name: "d", Type: I32},
		Field{Name: "e", Type: U8},
		Field{Name: "f", Type: U8},
	)) {
		t.Errorf("bitfield struct compared equal to non-bitfield struct")
	}
}

func TestImportLibraryHint(t *testing.T) {
	m := NewModule("imp", X86_64Windows())
	decl, err := m.NewDeclaration("GetCurrentProcessId", FuncOf(I32, nil, false))
	if err != nil {
		t.Fatal(err)
	}
	decl.ImportLibrary = "kernel32"
	fn, _ := m.NewFunction("main", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	b.Ret(b.Call(decl))
	if err := m.Verify(); err != nil {
		t.Fatalf("verify import declaration: %v", err)
	}
	if text := m.String(); !strings.Contains(text, `declare func @GetCurrentProcessId() -> i32 import "kernel32"`) {
		t.Errorf("import declaration print:\n%s", text)
	}
	// Defined functions must not claim an import library.
	decl.External = false
	decl.Entry = fn.Entry
	decl.ImportLibrary = "kernel32"
	if err := m.Verify(); err == nil || !strings.Contains(err.Error(), "import library") {
		t.Fatalf("defined function with import library error = %v", err)
	}
}

func TestSimplifyConditionsGVNAndDCE(t *testing.T) {
	m := NewModule("simp", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32, I32}, false), []string{"x", "y"})
	thenB := fn.NewBlock("then")
	elseB := fn.NewBlock("else")
	merge := fn.NewBlock("merge")
	b := NewBuilder(fn)
	x, y := fn.Params[0], fn.Params[1]
	cmp := b.ICmp(CmpSlt, x, y)
	z := b.ZExt(cmp, I32)
	cond := b.ICmp(CmpNe, z, b.ConstInt(0, I32))
	b.CondBr(cond, thenB, elseB)

	b.SetBlock(thenB)
	_ = b.Add(x, y)
	t2 := b.Add(x, y)
	b.Br(merge)

	b.SetBlock(elseB)
	t3 := b.Sub(x, y)
	b.Br(merge)

	b.SetBlock(merge)
	phi := b.Phi(I32)
	b.AddIncoming(phi, thenB, t2)
	b.AddIncoming(phi, elseB, t3)
	b.Ret(phi.Result)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if got := countOps(fn, OpZExt); got != 0 {
		t.Errorf("zext survived simplify: %d\n%s", got, fn.Dump())
	}
	if got := countOps(fn, OpAdd); got != 1 {
		t.Errorf("duplicate add survived GVN: %d\n%s", got, fn.Dump())
	}
	// The condition must now use the original i1 comparison, either directly
	// in a condbr or in a select after diamond if-conversion.
	var condbr, sel *Instr
	for _, in := range fn.Entry.Instrs {
		if in.Op == OpCondBr {
			condbr = in
		}
		if in.Op == OpSelect {
			sel = in
		}
	}
	if condbr != nil {
		if len(condbr.Args) != 1 || condbr.Args[0] != cmp {
			t.Errorf("condbr did not fold to original i1 comparison: %v\n%s", condbr, fn.Dump())
		}
	} else if sel == nil || len(sel.Args) != 3 || sel.Args[0] != cmp {
		t.Errorf("neither condbr nor select uses original i1 comparison: %v\n%s", sel, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyGEPIndexExtension(t *testing.T) {
	m := NewModule("gepidx", X86_64Windows())
	fn, _ := m.NewFunction("load", FuncOf(I32, []*Type{PtrTo(I32), I32}, false), []string{"p", "i"})
	b := NewBuilder(fn)
	p, i := fn.Params[0], fn.Params[1]
	ext := b.SExt(i, I64)
	addr := b.GEP(p, ext)
	b.Ret(b.Load(addr, 0, false))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpSExt); n != 0 {
		t.Fatalf("GEP index sext survived: %d\n%s", n, fn.Dump())
	}
	var gep *Instr
	for _, in := range fn.Entry.Instrs {
		if in.Op == OpGEP {
			gep = in
		}
	}
	if gep == nil || len(gep.Args) != 2 || gep.Args[1].Type == nil || gep.Args[1].Type.Bits != 32 {
		t.Fatalf("GEP index was not narrowed: %v\n%s", gep, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestInlineSimpleCalls(t *testing.T) {
	m := NewModule("inline", X86_64Windows())
	callee, _ := m.NewFunction("add1", FuncOf(I32, []*Type{I32}, false), []string{"x"})
	bc := NewBuilder(callee)
	bc.Ret(bc.Add(callee.Params[0], bc.ConstInt(1, I32)))
	mainFn, _ := m.NewFunction("main", FuncOf(I32, nil, false), nil)
	bm := NewBuilder(mainFn)
	res := bm.Call(callee, bm.ConstInt(41, I32))
	bm.Ret(res)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	changed, err := InlineSimpleCalls(m)
	if err != nil {
		t.Fatalf("inline: %v", err)
	}
	if !changed {
		t.Fatalf("inline reported no change")
	}
	if n := countOps(mainFn, OpCall); n != 0 {
		t.Fatalf("call survived inline: %d\n%s", n, mainFn.Dump())
	}
	if n := countOps(mainFn, OpAdd); n != 1 {
		t.Fatalf("inlined add missing: %d\n%s", n, mainFn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyCFGConstantBranches(t *testing.T) {
	m := NewModule("cfg", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	thenB := fn.NewBlock("then")
	elseB := fn.NewBlock("else")
	merge := fn.NewBlock("merge")
	b := NewBuilder(fn)
	b.CondBr(b.ConstInt(1, I1), thenB, elseB)
	b.SetBlock(thenB)
	b.Br(merge)
	b.SetBlock(elseB)
	b.Br(merge)
	b.SetBlock(merge)
	p := b.Phi(I32)
	b.AddIncoming(p, thenB, b.ConstInt(10, I32))
	b.AddIncoming(p, elseB, b.ConstInt(20, I32))
	b.Ret(p.Result)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if fn.BlockByName("else") != nil || fn.BlockByName("then") != nil {
		t.Errorf("trivial/unreachable blocks survived:\n%s", fn.Dump())
	}
	if n := countOps(fn, OpPhi); n != 0 {
		t.Errorf("trivial phi survived: %d\n%s", n, fn.Dump())
	}
	var ret *Instr
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in != nil && in.Op == OpRet {
				ret = in
			}
		}
	}
	if ret == nil || len(ret.Args) != 1 || ret.Args[0].Kind != VConstInt || ret.Args[0].Int != 10 {
		t.Errorf("return did not receive chosen phi value: %v\n%s", ret, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyCFGMemoryForwarding(t *testing.T) {
	m := NewModule("cfgmem", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32), I1}, false), []string{"p", "c"})
	p, c := fn.Params[0], fn.Params[1]
	left := fn.NewBlock("left")
	right := fn.NewBlock("right")
	merge := fn.NewBlock("merge")
	b := NewBuilder(fn)
	b.CondBr(c, left, right)
	b.SetBlock(left)
	b.Store(p, b.ConstInt(42, I32), 0, false)
	b.Br(merge)
	b.SetBlock(right)
	b.Store(p, b.ConstInt(42, I32), 0, false)
	b.Br(merge)
	b.SetBlock(merge)
	v := b.Load(p, 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpLoad); n != 0 {
		t.Fatalf("cross-block load not forwarded: %d\n%s", n, fn.Dump())
	}
	var ret *Instr
	for _, blk := range fn.Blocks {
		for _, in := range blk.Instrs {
			if in != nil && in.Op == OpRet {
				ret = in
			}
		}
	}
	if ret == nil || len(ret.Args) != 1 || ret.Args[0].Kind != VConstInt || ret.Args[0].Int != 42 {
		t.Fatalf("wrong forwarded value: %v\n%s", ret, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyCFGMemoryCallBarrier(t *testing.T) {
	m := NewModule("cfgmemcall", X86_64Windows())
	ext, err := m.NewDeclaration("ext", FuncOf(VoidType, nil, false))
	if err != nil {
		t.Fatal(err)
	}
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32)}, false), []string{"p"})
	p := fn.Params[0]
	mid := fn.NewBlock("mid")
	b := NewBuilder(fn)
	b.Store(p, b.ConstInt(42, I32), 0, false)
	b.Br(mid)
	b.SetBlock(mid)
	b.Call(ext)
	v := b.Load(p, 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpLoad); n != 1 {
		t.Fatalf("call barrier load was incorrectly forwarded: %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyCFGMemoryLoopStoreNotForwarded(t *testing.T) {
	m := NewModule("cfgmemloop", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32), PtrTo(I1)}, false), []string{"p", "q"})
	p, q := fn.Params[0], fn.Params[1]
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b := NewBuilder(fn)
	b.Store(p, b.ConstInt(1, I32), 0, false)
	b.Store(q, b.ConstInt(1, I1), 0, false)
	b.Br(header)
	b.SetBlock(header)
	cond := b.Load(q, 0, false)
	b.CondBr(cond, body, exit)
	b.SetBlock(body)
	b.Store(p, b.ConstInt(2, I32), 0, false)
	b.Store(q, b.ConstInt(0, I1), 0, false)
	b.Br(header)
	b.SetBlock(exit)
	v := b.Load(p, 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpLoad); n != 2 {
		t.Fatalf("loop store load was incorrectly forwarded, loads=%d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyCFGMemoryBranchDifferentStoreNotForwarded(t *testing.T) {
	m := NewModule("cfgmembranchkill", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32), I1}, false), []string{"p", "c"})
	p, c := fn.Params[0], fn.Params[1]
	left := fn.NewBlock("left")
	right := fn.NewBlock("right")
	merge := fn.NewBlock("merge")
	b := NewBuilder(fn)
	b.CondBr(c, left, right)
	b.SetBlock(left)
	b.Store(p, b.ConstInt(1, I32), 0, false)
	b.Br(merge)
	b.SetBlock(right)
	b.Store(p, b.ConstInt(2, I32), 0, false)
	b.Br(merge)
	b.SetBlock(merge)
	v := b.Load(p, 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpLoad); n != 1 {
		t.Fatalf("differing branch store load was incorrectly forwarded: %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestCFGMemoryLargeFunctionForwarding(t *testing.T) {
	m := NewModule("cfgmemlarge", X86_64Windows())
	const nkeys = 26
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	slots := make([]*Value, nkeys)
	for i := 0; i < nkeys; i++ {
		slots[i] = b.Alloca(I32, 4)
		b.Store(slots[i], b.ConstInt(int64(i+1), I32), 0, false)
	}
	prev := fn.Entry
	for i := 0; i < 60; i++ {
		nb := fn.NewBlock(fmt.Sprintf("chain%d", i))
		b.SetBlock(prev)
		b.Br(nb)
		prev = nb
	}
	b.SetBlock(prev)
	v := b.Load(slots[0], 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if len(fn.Blocks) <= 48 || nkeys <= 24 {
		t.Fatalf("test function not large enough: blocks=%d keys=%d", len(fn.Blocks), nkeys)
	}
	repl := map[*Value]*Value{}
	if !runCFGMemoryOpt(fn, repl, func(v *Value) *Value { return v }) {
		t.Fatalf("large function load not forwarded:\n%s", fn.Dump())
	}
	got := repl[v]
	if got == nil || got.Kind != VConstInt || got.Int != 1 {
		t.Fatalf("large function forwarded value = %v, want 1\n%s", got, fn.Dump())
	}
}

func TestSimplifyMergeLinearBlocks(t *testing.T) {
	m := NewModule("merge", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	b1 := fn.NewBlock("b1")
	b2 := fn.NewBlock("b2")
	b := NewBuilder(fn)
	b.Br(b1)
	b.SetBlock(b1)
	b.Br(b2)
	b.SetBlock(b2)
	b.Ret(b.ConstInt(5, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if len(fn.Blocks) != 1 {
		t.Fatalf("linear blocks not merged: %d blocks\n%s", len(fn.Blocks), fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyTrivialPhiSameValue(t *testing.T) {
	m := NewModule("phitrivial", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I1}, false), []string{"c"})
	left := fn.NewBlock("left")
	right := fn.NewBlock("right")
	merge := fn.NewBlock("merge")
	b := NewBuilder(fn)
	b.CondBr(fn.Params[0], left, right)
	b.SetBlock(left)
	b.Br(merge)
	b.SetBlock(right)
	b.Br(merge)
	b.SetBlock(merge)
	p := b.Phi(I32)
	b.AddIncoming(p, left, b.ConstInt(42, I32))
	b.AddIncoming(p, right, b.ConstInt(42, I32))
	b.Ret(p.Result)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpPhi); n != 0 {
		t.Fatalf("all-equal phi survived: %d\n%s", n, fn.Dump())
	}
	var ret *Instr
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in != nil && in.Op == OpRet {
				ret = in
			}
		}
	}
	if ret == nil || len(ret.Args) != 1 || ret.Args[0].Kind != VConstInt || ret.Args[0].Int != 42 {
		t.Fatalf("return did not receive phi value: %v\n%s", ret, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyAlgebraicAndConstants(t *testing.T) {
	m := NewModule("alg", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32, I32}, false), []string{"x", "y"})
	b := NewBuilder(fn)
	x, y := fn.Params[0], fn.Params[1]
	sum := b.Add(x, b.ConstInt(0, I32))                // -> x
	c := b.Add(b.ConstInt(3, I32), b.ConstInt(4, I32)) // -> 7
	mul := b.Mul(sum, b.ConstInt(8, I32))              // -> shl x, 3
	div := b.UDiv(y, b.ConstInt(4, I32))               // -> lshr y, 2
	rem := b.URem(y, b.ConstInt(4, I32))               // -> and y, 3
	cmp := b.ICmp(CmpEq, x, x)                         // -> true
	t1 := b.Add(mul, div)
	t2 := b.Add(t1, rem)
	t3 := b.Add(t2, c)
	ret := b.Add(t3, b.ZExt(cmp, I32))
	b.Ret(ret)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if countOps(fn, OpMul) != 0 || countOps(fn, OpUDiv) != 0 || countOps(fn, OpURem) != 0 || countOps(fn, OpICmp) != 0 {
		t.Errorf("algebraic/constant ops survived:\n%s", fn.Dump())
	}
	if countOps(fn, OpShl) != 1 || countOps(fn, OpLShr) != 1 || countOps(fn, OpAnd) != 1 {
		t.Errorf("strength reductions missing:\n%s", fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyLICM(t *testing.T) {
	m := NewModule("licm", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32, I32, I32}, false), []string{"x", "y", "n"})
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b := NewBuilder(fn)
	x, y, n := fn.Params[0], fn.Params[1], fn.Params[2]
	b.Br(header)

	b.SetBlock(header)
	iv := b.Phi(I32)
	sum := b.Phi(I32)
	b.AddIncoming(iv, fn.Entry, b.ConstInt(0, I32))
	b.AddIncoming(sum, fn.Entry, b.ConstInt(0, I32))
	cond := b.ICmp(CmpSlt, iv.Result, n)
	b.CondBr(cond, body, exit)

	b.SetBlock(body)
	inv := b.Add(x, y)
	next := b.Add(iv.Result, b.ConstInt(1, I32))
	sum2 := b.Add(sum.Result, inv)
	b.AddIncoming(iv, body, next)
	b.AddIncoming(sum, body, sum2)
	b.Br(header)

	b.SetBlock(exit)
	b.Ret(sum.Result)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	foundEntry := false
	for _, in := range fn.Entry.Instrs {
		if in.Result == inv {
			foundEntry = true
		}
	}
	foundBody := false
	for _, in := range body.Instrs {
		if in.Result == inv {
			foundBody = true
		}
	}
	if !foundEntry || foundBody {
		t.Fatalf("loop-invariant add not hoisted to preheader (entry=%v body=%v)\n%s", foundEntry, foundBody, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func buildLSRLoopModule(t *testing.T, idxType *Type, withOffset bool) (*Module, *Function, *Block, *Block) {
	t.Helper()
	m := NewModule("lsr", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(idxType, []*Type{PtrTo(idxType), idxType}, false), []string{"p", "n"})
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b := NewBuilder(fn)
	p, n := fn.Params[0], fn.Params[1]
	zero := b.ConstInt(0, idxType)
	one := b.ConstInt(1, idxType)
	b.Br(header)

	b.SetBlock(header)
	iv := b.Phi(idxType)
	acc := b.Phi(idxType)
	b.AddIncoming(iv, fn.Entry, zero)
	b.AddIncoming(acc, fn.Entry, zero)
	var cond *Value
	if idxType.Signed {
		cond = b.ICmp(CmpSlt, iv.Result, n)
	} else {
		cond = b.ICmp(CmpUlt, iv.Result, n)
	}
	b.CondBr(cond, body, exit)

	b.SetBlock(body)
	idx := iv.Result
	if withOffset {
		idx = b.Add(idx, one)
	}
	addr := b.GEP(p, idx)
	v := b.Load(addr, 0, false)
	acc2 := b.Add(acc.Result, v)
	next := b.Add(iv.Result, one)
	b.AddIncoming(iv, body, next)
	b.AddIncoming(acc, body, acc2)
	b.Br(header)

	b.SetBlock(exit)
	b.Ret(acc.Result)
	if err := b.Err(); err != nil {
		t.Fatalf("build: %v", err)
	}
	return m, fn, header, body
}

func TestSimplifyLSRPtrInduction(t *testing.T) {
	m, fn, header, _ := buildLSRLoopModule(t, I32, false)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	ptrPhis := 0
	for _, in := range header.Instrs {
		if in != nil && in.Op == OpPhi && in.Result != nil && in.Result.Type.IsPtr() {
			ptrPhis++
		}
	}
	if ptrPhis != 1 {
		t.Fatalf("expected one pointer induction phi, got %d\n%s", ptrPhis, fn.Dump())
	}
	if n := countOps(fn, OpGEP); n != 2 {
		t.Fatalf("expected preheader init and latch update GEP only, got %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyLSROffset(t *testing.T) {
	m, fn, header, _ := buildLSRLoopModule(t, I32, true)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	ptrPhis := 0
	for _, in := range header.Instrs {
		if in != nil && in.Op == OpPhi && in.Result != nil && in.Result.Type.IsPtr() {
			ptrPhis++
		}
	}
	if ptrPhis != 1 {
		t.Fatalf("expected one shared pointer induction phi, got %d\n%s", ptrPhis, fn.Dump())
	}
	// Preheader init, latch update, and the body's constant-offset GEP.
	if n := countOps(fn, OpGEP); n != 3 {
		t.Fatalf("expected three GEPs after offset LSR, got %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyLSRSkipsNarrowUnsignedIndex(t *testing.T) {
	m, fn, header, _ := buildLSRLoopModule(t, U32, false)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	for _, in := range header.Instrs {
		if in != nil && in.Op == OpPhi && in.Result != nil && in.Result.Type.IsPtr() {
			t.Fatalf("unsigned narrow index must not be strength-reduced\n%s", fn.Dump())
		}
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyConstantCasts(t *testing.T) {
	m := NewModule("castfold", X86_64Windows())
	shiftFn, _ := m.NewFunction("shift", FuncOf(U32, nil, false), nil)
	bs := NewBuilder(shiftFn)
	cnt := bs.BitCast(bs.ConstInt(2, I32), U32)
	sh := bs.Shl(bs.ConstInt(1, U32), cnt)
	bs.Ret(sh)
	castFn, _ := m.NewFunction("cast", FuncOf(I64, nil, false), nil)
	bc := NewBuilder(castFn)
	neg := bc.ConstInt(-1, I32)
	ze := bc.ZExt(neg, I64)
	se := bc.SExt(neg, I64)
	bc.Ret(bc.Add(ze, se))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	for _, fn := range []*Function{shiftFn, castFn} {
		for _, op := range []Opcode{OpBitCast, OpShl, OpZExt, OpSExt} {
			if n := countOps(fn, op); n != 0 {
				t.Fatalf("@%s: constant %s survived: %d\n%s", fn.Name, op, n, fn.Dump())
			}
		}
	}
	retShift := shiftFn.Entry.Instrs[len(shiftFn.Entry.Instrs)-1]
	if retShift == nil || retShift.Op != OpRet || len(retShift.Args) != 1 || retShift.Args[0].Kind != VConstInt || retShift.Args[0].Int != 4 {
		t.Fatalf("shift constant fold wrong: %v\n%s", retShift, shiftFn.Dump())
	}
	retCast := castFn.Entry.Instrs[len(castFn.Entry.Instrs)-1]
	if retCast == nil || retCast.Op != OpRet || len(retCast.Args) != 1 || retCast.Args[0].Kind != VConstInt || retCast.Args[0].Int != 4294967294 {
		t.Fatalf("cast constant fold wrong: %v\n%s", retCast, castFn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyLinearize(t *testing.T) {
	m := NewModule("linear", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32}, false), []string{"n"})
	b := NewBuilder(fn)
	n := fn.Params[0]
	a0 := b.Add(n, b.ConstInt(1, I32))
	a1 := b.Add(n, b.ConstInt(2, I32))
	a2 := b.Sub(n, b.ConstInt(3, I32))
	s0 := b.Add(b.Mul(a0, b.ConstInt(3, I32)), b.Mul(a1, b.ConstInt(5, I32)))
	s1 := b.Add(s0, b.Mul(a2, b.ConstInt(7, I32)))
	b.Ret(s1)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	// 3(n+1)+5(n+2)+7(n-3) = 15*n - 8
	if countOps(fn, OpMul) != 1 || countOps(fn, OpAdd)+countOps(fn, OpSub) != 1 {
		t.Fatalf("affine expression not collapsed to multiply+add:\n%s", fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestPruneUnreachableFunctions(t *testing.T) {
	m := NewModule("prune", X86_64Windows())
	used, _ := m.NewFunction("used", FuncOf(I32, nil, false), nil)
	bu := NewBuilder(used)
	bu.Ret(bu.ConstInt(7, I32))
	addrFn, _ := m.NewFunction("addr_taken", FuncOf(I32, nil, false), nil)
	ba := NewBuilder(addrFn)
	ba.Ret(ba.ConstInt(8, I32))
	gp := m.NewGlobal("fp", PtrTo(addrFn.Type), 8)
	gp.Init = &Value{Kind: VFunc, Type: PtrTo(addrFn.Type), Func: addrFn}
	dead, _ := m.NewFunction("dead", FuncOf(I32, nil, false), nil)
	bd := NewBuilder(dead)
	bd.Ret(bd.ConstInt(9, I32))
	mainFn, _ := m.NewFunction("main", FuncOf(I32, nil, false), nil)
	bm := NewBuilder(mainFn)
	bm.Ret(bm.Call(used))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if removed := PruneUnreachableFunctions(m); removed != 1 {
		t.Fatalf("removed = %d, want 1", removed)
	}
	for _, fn := range m.Functions {
		if fn.Name == "dead" {
			t.Fatalf("unreachable function survived: %s", fn.Name)
		}
	}
	seen := map[string]bool{}
	for _, fn := range m.Functions {
		seen[fn.Name] = true
	}
	for _, name := range []string{"main", "used", "addr_taken"} {
		if !seen[name] {
			t.Fatalf("reachable function %s was removed", name)
		}
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyDiamondSelect(t *testing.T) {
	m := NewModule("diamond", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I1}, false), []string{"c"})
	c := fn.Params[0]
	arm := fn.NewBlock("arm")
	merge := fn.NewBlock("merge")
	b := NewBuilder(fn)
	b.CondBr(c, merge, arm)
	b.SetBlock(arm)
	b.Br(merge)
	b.SetBlock(merge)
	phi := b.Phi(I32)
	b.AddIncoming(phi, fn.Entry, b.ConstInt(10, I32))
	b.AddIncoming(phi, arm, b.ConstInt(20, I32))
	b.Ret(phi.Result)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpPhi); n != 0 {
		t.Fatalf("diamond phi survived: %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpSelect); n != 1 {
		t.Fatalf("expected one select, got %d\n%s", n, fn.Dump())
	}
	if fn.BlockByName("arm") != nil {
		t.Fatalf("empty arm block survived:\n%s", fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyImpliedEdgeSelect(t *testing.T) {
	m := NewModule("impliedsel", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32}, false), []string{"x"})
	x := fn.Params[0]
	thenB := fn.NewBlock("then")
	elseB := fn.NewBlock("else")
	b := NewBuilder(fn)
	c1 := b.ICmp(CmpEq, x, b.ConstInt(35, I32))
	b.CondBr(c1, thenB, elseB)
	b.SetBlock(thenB)
	c2 := b.ICmp(CmpEq, x, b.ConstInt(35, I32))
	sel := b.Select(c2, b.ConstInt(1, I32), b.ConstInt(9, I32))
	b.Ret(sel)
	b.SetBlock(elseB)
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpSelect); n != 0 {
		t.Fatalf("implied edge select survived: %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyDiamondBothArmsIfConvert(t *testing.T) {
	m := NewModule("diamond2", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32, I1}, false), []string{"x", "c"})
	x, c := fn.Params[0], fn.Params[1]
	thenB := fn.NewBlock("then")
	elseB := fn.NewBlock("else")
	merge := fn.NewBlock("merge")
	b := NewBuilder(fn)
	b.CondBr(c, thenB, elseB)
	b.SetBlock(thenB)
	tv := b.Add(x, b.ConstInt(1, I32))
	b.Br(merge)
	b.SetBlock(elseB)
	fv := b.Sub(x, b.ConstInt(1, I32))
	b.Br(merge)
	b.SetBlock(merge)
	phi := b.Phi(I32)
	b.AddIncoming(phi, thenB, tv)
	b.AddIncoming(phi, elseB, fv)
	b.Ret(phi.Result)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpPhi); n != 0 {
		t.Fatalf("merge phi survived: %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpSelect); n != 1 {
		t.Fatalf("expected one select, got %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpCondBr); n != 0 {
		t.Fatalf("diamond branch survived: %d\n%s", n, fn.Dump())
	}
	if fn.BlockByName("then") != nil || fn.BlockByName("else") != nil {
		t.Fatalf("empty diamond arms survived:\n%s", fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifySignedPow2DivMod(t *testing.T) {
	m := NewModule("sdivpow2", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{I32}, false), []string{"x"})
	b := NewBuilder(fn)
	x := fn.Params[0]
	q := b.SDiv(x, b.ConstInt(8, I32))
	r := b.SRem(x, b.ConstInt(8, I32))
	b.Ret(b.Add(b.Mul(q, b.ConstInt(4, I32)), r))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpSDiv) + countOps(fn, OpSRem); n != 0 {
		t.Fatalf("signed pow2 div/rem survived: %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpAShr); n == 0 {
		t.Fatalf("bias-and-shift sequence missing\n%s", fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyNarrowExtends(t *testing.T) {
	m := NewModule("narrowext", X86_64Windows())
	shrFn, _ := m.NewFunction("ashr_ok", FuncOf(I32, []*Type{I32}, false), []string{"x"})
	b := NewBuilder(shrFn)
	x := shrFn.Params[0]
	masked := b.And(x, b.ConstInt(0x7f, I32))
	sh := b.Shl(masked, b.ConstInt(8, I32))
	ext := b.AShr(sh, b.ConstInt(8, I32))
	b.Ret(ext)
	badFn, _ := m.NewFunction("ashr_bad", FuncOf(I32, []*Type{I32}, false), []string{"x"})
	bb := NewBuilder(badFn)
	bx := badFn.Params[0]
	bm := bb.And(bx, bb.ConstInt(0x800000, I32))
	bs := bb.Shl(bm, bb.ConstInt(8, I32))
	be := bb.AShr(bs, bb.ConstInt(8, I32))
	bb.Ret(be)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(shrFn, OpAShr) + countOps(shrFn, OpShl); n != 0 {
		t.Fatalf("safe narrow extension pair survived: %d\n%s", n, shrFn.Dump())
	}
	if n := countOps(badFn, OpAShr); n != 1 {
		t.Fatalf("unsafe sign-bit narrow extension was folded: %d\n%s", n, badFn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyTruncMasked(t *testing.T) {
	m := NewModule("truncmask", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I8, []*Type{I32}, false), []string{"x"})
	b := NewBuilder(fn)
	x := fn.Params[0]
	masked := b.And(x, b.ConstInt(255, I32))
	tr := b.Trunc(masked, I8)
	b.Ret(tr)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpAnd); n != 0 {
		t.Fatalf("redundant mask before trunc survived: %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpTrunc); n != 1 {
		t.Fatalf("trunc missing: %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyStoreToLoadForwarding(t *testing.T) {
	m := NewModule("memfwd", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32)}, false), []string{"p"})
	b := NewBuilder(fn)
	p := fn.Params[0]
	b.Store(p, b.ConstInt(42, I32), 0, false)
	v := b.Load(p, 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpLoad); n != 0 {
		t.Fatalf("forwarded load survived: %d\n%s", n, fn.Dump())
	}
	ret := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
	if ret == nil || ret.Op != OpRet || len(ret.Args) != 1 || ret.Args[0].Kind != VConstInt || ret.Args[0].Int != 42 {
		t.Fatalf("return did not receive forwarded value: %v\n%s", ret, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyMemoryDSEChain(t *testing.T) {
	m := NewModule("memdse", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32)}, false), []string{"p"})
	b := NewBuilder(fn)
	p := fn.Params[0]
	b.Store(p, b.ConstInt(1, I32), 0, false)
	v1 := b.Load(p, 0, false)
	v2 := b.Add(v1, b.ConstInt(2, I32))
	b.Store(p, v2, 0, false)
	v3 := b.Load(p, 0, false)
	b.Ret(v3)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpLoad); n != 0 {
		t.Fatalf("forwarded loads survived: %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpStore); n != 1 {
		t.Fatalf("expected one live store after forwarding+DSE, got %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyMemoryDSEConservativeAlias(t *testing.T) {
	m := NewModule("memalias", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32), PtrTo(I32)}, false), []string{"p", "q"})
	b := NewBuilder(fn)
	p, q := fn.Params[0], fn.Params[1]
	b.Store(p, b.ConstInt(1, I32), 0, false)
	vq := b.Load(q, 0, false)
	b.Store(p, b.ConstInt(2, I32), 0, false)
	b.Ret(vq)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpStore); n != 2 {
		t.Fatalf("may-alias load must keep both stores, got %d stores\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpLoad); n != 1 {
		t.Fatalf("unknown-alias load must remain, got %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyMemoryDSEDisjointGlobals(t *testing.T) {
	m := NewModule("memglobals", X86_64Windows())
	ga := m.NewGlobal("a", I32, 4)
	gb := m.NewGlobal("b", I32, 4)
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	pa := b.GlobalAddr(ga)
	pb := b.GlobalAddr(gb)
	b.Store(pa, b.ConstInt(1, I32), 0, false)
	vb := b.Load(pb, 0, false)
	b.Store(pa, b.ConstInt(2, I32), 0, false)
	b.Ret(vb)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpStore); n != 1 {
		t.Fatalf("disjoint global load should allow DSE, got %d stores\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpLoad); n != 1 {
		t.Fatalf("disjoint global load should remain, got %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestSimplifyMemoryCallBarrier(t *testing.T) {
	m := NewModule("memcall", X86_64Windows())
	ext, err := m.NewDeclaration("ext", FuncOf(VoidType, nil, false))
	if err != nil {
		t.Fatal(err)
	}
	fn, _ := m.NewFunction("f", FuncOf(I32, []*Type{PtrTo(I32)}, false), []string{"p"})
	b := NewBuilder(fn)
	p := fn.Params[0]
	b.Store(p, b.ConstInt(1, I32), 0, false)
	b.Call(ext)
	v := b.Load(p, 0, false)
	b.Store(p, b.ConstInt(2, I32), 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := Simplify(m); err != nil {
		t.Fatalf("simplify: %v", err)
	}
	if n := countOps(fn, OpStore); n != 2 {
		t.Fatalf("call must keep both stores, got %d\n%s", n, fn.Dump())
	}
	if n := countOps(fn, OpLoad); n != 1 {
		t.Fatalf("load after call must remain, got %d\n%s", n, fn.Dump())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("post-verify: %v", err)
	}
}

func TestPassManager(t *testing.T) {
	m := buildSumModule(t)
	pm := Pipeline(VerifyPass{})
	if err := pm.Run(m); err != nil {
		t.Fatalf("pipeline: %v", err)
	}
}

func TestInlineAsmIR(t *testing.T) {
	m := NewModule("asm", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	x := b.Alloca(I32, 0)
	b.Store(x, b.ConstInt(7, I32), 0, false)
	b.InlineAsm("mov eax, x\nmov x, eax", []string{"x"}, []*Value{x})
	v := b.Load(x, 0, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatalf("inline asm verify: %v", err)
	}
	text := fn.Dump()
	if !strings.Contains(text, "inline_asm") || !strings.Contains(text, `"mov eax, x\nmov x, eax"`) || !strings.Contains(text, "x=%") {
		t.Errorf("inline asm IR dump missing expected content:\n%s", text)
	}
	// A binding must point to storage, not a value.
	f2, _ := m.NewFunction("bad", FuncOf(I32, nil, false), nil)
	b2 := NewBuilder(f2)
	b2.InlineAsm("nop", []string{"v"}, []*Value{b2.ConstInt(1, I32)})
	if b2.Err() == nil || !strings.Contains(b2.Err().Error(), "not a pointer") {
		t.Errorf("non-pointer inline asm binding error = %v", b2.Err())
	}
}

func TestVaStartIR(t *testing.T) {
	m := NewModule("va", X86_64Windows())
	fn, _ := m.NewFunction("sum", FuncOf(I32, []*Type{I32}, true), []string{"n"})
	b := NewBuilder(fn)
	p := b.VaStart()
	if p == nil || !p.Type.Equal(PtrTo(I8)) {
		t.Fatalf("va_start result = %v", p)
	}
	b.Ret(b.ConstInt(0, I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("variadic va_start verify: %v", err)
	}
	if text := fn.Dump(); !strings.Contains(text, "va_start") {
		t.Errorf("va_start missing from IR dump:\n%s", text)
	}

	// va_start is only meaningful in a variadic function.
	m2 := NewModule("bad", X86_64Windows())
	f2, _ := m2.NewFunction("f", FuncOf(I32, nil, false), nil)
	b2 := NewBuilder(f2)
	b2.VaStart()
	b2.Ret(b2.ConstInt(0, I32))
	if err := m2.Verify(); err == nil || !strings.Contains(err.Error(), "va_start") {
		t.Fatalf("non-variadic va_start error = %v", err)
	}
}
