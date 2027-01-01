package interp_test

import (
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"goc/core"
	"goc/core/interp"
)

func newVM(t *testing.T, m *core.Module, opts interp.Options) *interp.VM {
	t.Helper()
	if err := m.Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
	vm, err := interp.New(m, opts)
	if err != nil {
		t.Fatalf("interp.New: %v", err)
	}
	return vm
}

func callInt(t *testing.T, vm *interp.VM, name string, args ...any) int64 {
	t.Helper()
	v, err := vm.Call(name, args...)
	if err != nil {
		t.Fatalf("Call(%s): %v", name, err)
	}
	return v.Int64()
}

func buildLoopSumModule() *core.Module {
	m := core.NewModule("loop", core.X86_64Windows())
	fn, _ := m.NewFunction("sum_to", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"n"})
	b := core.NewBuilder(fn)
	n := fn.Params[0]
	zero := b.ConstInt(0, core.I32)
	one := b.ConstInt(1, core.I32)
	loop := fn.NewBlock("loop")
	body := fn.NewBlock("body")
	done := fn.NewBlock("done")
	b.Br(loop)

	b.SetBlock(loop)
	i := b.Phi(core.I32)
	acc := b.Phi(core.I32)
	cond := b.ICmp(core.CmpSlt, i.Result, n)
	b.CondBr(cond, body, done)

	b.SetBlock(body)
	next := b.Add(i.Result, one)
	sum := b.Add(acc.Result, i.Result)
	b.Br(loop)

	b.SetBlock(done)
	b.Ret(acc.Result)

	b.SetBlock(fn.Entry)
	b.AddIncoming(i, fn.Entry, zero)
	b.AddIncoming(i, body, next)
	b.AddIncoming(acc, fn.Entry, zero)
	b.AddIncoming(acc, body, sum)
	return m
}

func TestInterpreterLoopAndRecursion(t *testing.T) {
	vm := newVM(t, buildLoopSumModule(), interp.Options{})
	for _, tc := range []struct {
		n    int
		want int64
	}{{0, 0}, {1, 0}, {10, 45}, {-3, 0}} {
		if got := callInt(t, vm, "sum_to", tc.n); got != tc.want {
			t.Errorf("sum_to(%d) = %d, want %d", tc.n, got, tc.want)
		}
	}

	m := core.NewModule("fib", core.X86_64Windows())
	fib, _ := m.NewFunction("fib", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"n"})
	b := core.NewBuilder(fib)
	n := fib.Params[0]
	base := fib.NewBlock("base")
	rec := fib.NewBlock("rec")
	small := b.ICmp(core.CmpSlt, n, b.ConstInt(2, core.I32))
	b.CondBr(small, base, rec)
	b.SetBlock(base)
	b.Ret(n)
	b.SetBlock(rec)
	nm1 := b.Sub(n, b.ConstInt(1, core.I32))
	nm2 := b.Sub(n, b.ConstInt(2, core.I32))
	r1 := b.Call(fib, nm1)
	r2 := b.Call(fib, nm2)
	b.Ret(b.Add(r1, r2))
	vm2 := newVM(t, m, interp.Options{})
	if got := callInt(t, vm2, "fib", 10); got != 55 {
		t.Fatalf("fib(10) = %d, want 55", got)
	}
	if got := callInt(t, vm2, "fib", 0); got != 0 {
		t.Fatalf("fib(0) = %d, want 0", got)
	}
}

func TestInterpreterArithmeticAndConversions(t *testing.T) {
	m := core.NewModule("arith", core.X86_64Windows())
	div, _ := m.NewFunction("sdiv", core.FuncOf(core.I32, []*core.Type{core.I32, core.I32}, false), []string{"a", "b"})
	bd := core.NewBuilder(div)
	bd.Ret(bd.SDiv(div.Params[0], div.Params[1]))
	rem, _ := m.NewFunction("srem", core.FuncOf(core.I32, []*core.Type{core.I32, core.I32}, false), []string{"a", "b"})
	br := core.NewBuilder(rem)
	br.Ret(br.SRem(rem.Params[0], rem.Params[1]))
	udiv, _ := m.NewFunction("udiv", core.FuncOf(core.U32, []*core.Type{core.U32, core.U32}, false), []string{"a", "b"})
	bu := core.NewBuilder(udiv)
	bu.Ret(bu.UDiv(udiv.Params[0], udiv.Params[1]))
	ashr, _ := m.NewFunction("ashr", core.FuncOf(core.I32, []*core.Type{core.I32, core.I32}, false), []string{"a", "b"})
	ba := core.NewBuilder(ashr)
	ba.Ret(ba.AShr(ashr.Params[0], ashr.Params[1]))
	cvt, _ := m.NewFunction("cvts", core.FuncOf(core.I32, []*core.Type{core.F64}, false), []string{"f"})
	bc := core.NewBuilder(cvt)
	bc.Ret(bc.FPToSI(cvt.Params[0], core.I32))
	vm := newVM(t, m, interp.Options{})
	if got := callInt(t, vm, "sdiv", -7, 2); got != -3 {
		t.Errorf("sdiv(-7,2) = %d, want -3", got)
	}
	if got := callInt(t, vm, "srem", -7, 2); got != -1 {
		t.Errorf("srem(-7,2) = %d, want -1", got)
	}
	if got := callInt(t, vm, "udiv", uint32(0x80000000), 2); got != 0x40000000 {
		t.Errorf("udiv(0x80000000,2) = %d, want 0x40000000", got)
	}
	if got := callInt(t, vm, "ashr", -8, 1); got != -4 {
		t.Errorf("ashr(-8,1) = %d, want -4", got)
	}
	if got := callInt(t, vm, "cvts", -12.75); got != -12 {
		t.Errorf("fptosi(-12.75) = %d, want -12", got)
	}
	if _, err := vm.Call("sdiv", 1, 0); err == nil || !strings.Contains(err.Error(), "division by zero") {
		t.Errorf("divide by zero error = %v", err)
	}
	if _, err := vm.Call("ashr", 1, 32); err == nil || !strings.Contains(err.Error(), "shift count") {
		t.Errorf("shift out of range error = %v", err)
	}
}

func TestInterpreterFloats(t *testing.T) {
	m := core.NewModule("floats", core.X86_64Windows())
	fn, _ := m.NewFunction("f64_expr", core.FuncOf(core.F64, []*core.Type{core.I32}, false), []string{"x"})
	b := core.NewBuilder(fn)
	f := b.SIToFP(fn.Params[0], core.F64)
	y := b.FAdd(b.FMul(f, b.ConstFloat(1.5, core.F64)), b.ConstFloat(0.25, core.F64))
	b.Ret(y)
	f32, _ := m.NewFunction("f32_expr", core.FuncOf(core.F32, []*core.Type{core.F32, core.F32}, false), []string{"a", "b"})
	b32 := core.NewBuilder(f32)
	b32.Ret(b32.FAdd(b32.FMul(f32.Params[0], f32.Params[1]), f32.Params[0]))
	cmp, _ := m.NewFunction("lt", core.FuncOf(core.I1, []*core.Type{core.F64, core.F64}, false), []string{"a", "b"})
	bc := core.NewBuilder(cmp)
	bc.Ret(bc.FCmp(core.CmpOlt, cmp.Params[0], cmp.Params[1]))
	vm := newVM(t, m, interp.Options{})
	v, err := vm.Call("f64_expr", 3)
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(v.Float64()-4.75) > 1e-12 {
		t.Errorf("f64_expr(3) = %v, want 4.75", v.Float64())
	}
	v32, err := vm.Call("f32_expr", float32(1.5), float32(2.0))
	if err != nil {
		t.Fatal(err)
	}
	if math.Abs(v32.Float64()-4.5) > 1e-6 {
		t.Errorf("f32_expr = %v, want 4.5", v32.Float64())
	}
	if got := callInt(t, vm, "lt", 1.0, 2.0); got != 1 {
		t.Errorf("lt(1,2) = %d, want 1", got)
	}
	if got := callInt(t, vm, "lt", math.NaN(), 2.0); got != 0 {
		t.Errorf("lt(NaN,2) = %d, want 0", got)
	}
}

func TestInterpreterGlobalsPointersAndAggregates(t *testing.T) {
	m := core.NewModule("globals", core.X86_64Windows())
	arr := m.NewGlobal("arr", core.ArrayOf(core.I32, 3), 4)
	arr.InitElems = []*core.Value{
		{Kind: core.VConstInt, Type: core.I32, Int: 1},
		nil,
		{Kind: core.VConstInt, Type: core.I32, Int: 3},
	}
	ptrG := m.NewGlobal("p", core.PtrTo(core.I32), 0)
	ptrG.Init = &core.Value{Kind: core.VGlobal, Type: core.PtrTo(core.I32), Global: arr, Offset: 4}

	add1, _ := m.NewFunction("add1", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	ba := core.NewBuilder(add1)
	ba.Ret(ba.Add(add1.Params[0], ba.ConstInt(1, core.I32)))
	fpG := m.NewGlobal("fp", core.PtrTo(add1.Type), 0)
	fpG.Init = &core.Value{Kind: core.VFunc, Type: core.PtrTo(add1.Type), Func: add1}

	mainFn, _ := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	b := core.NewBuilder(mainFn)
	z := b.ConstInt(0, core.I32)
	one := b.ConstInt(1, core.I32)
	two := b.ConstInt(2, core.I32)
	g0 := b.Load(b.GEP(b.GlobalAddr(arr), z, z), 4, false)
	g2 := b.Load(b.GEP(b.GlobalAddr(arr), z, two), 4, false)
	pv := b.Load(b.GlobalAddr(ptrG), 8, false)
	b.Store(pv, b.ConstInt(7, core.I32), 4, false)
	g1 := b.Load(b.GEP(b.GlobalAddr(arr), z, one), 4, false)
	fp := b.Load(b.GlobalAddr(fpG), 8, false)
	r := b.CallIndirect(fp, b.Add(b.Add(g0, g2), g1))
	b.Ret(r)

	// Struct field GEP, load/store of aggregates, and pointer width layout.
	st := core.StructOf("Pair", core.Field{Name: "a", Type: core.I32}, core.Field{Name: "b", Type: core.I64})
	sfn, _ := m.NewFunction("pair", core.FuncOf(core.I64, []*core.Type{core.I32}, false), []string{"x"})
	bs := core.NewBuilder(sfn)
	sz := bs.ConstInt(0, core.I32)
	sone := bs.ConstInt(1, core.I32)
	sp := bs.Alloca(st, 8)
	fieldA := bs.GEP(sp, sz, sz)
	bs.Store(fieldA, sfn.Params[0], 4, false)
	fieldB := bs.GEP(sp, sz, sone)
	wide := bs.SExt(sfn.Params[0], core.I64)
	bs.Store(fieldB, wide, 8, false)
	whole := bs.Load(sp, 8, false)
	aggptr := bs.Alloca(st, 8)
	bs.Store(aggptr, whole, 8, false)
	bWhole := bs.GEP(aggptr, sz, sone)
	bval := bs.Load(bWhole, 8, false)
	aval := bs.Load(bs.GEP(aggptr, sz, sz), 4, false)
	bs.Ret(bs.Add(bval, bs.SExt(aval, core.I64)))

	vm := newVM(t, m, interp.Options{})
	if got := callInt(t, vm, "main"); got != 12 {
		t.Fatalf("main = %d, want 12 (1+3+7+1)", got)
	}
	if got := callInt(t, vm, "pair", 9); got != 18 {
		t.Fatalf("pair(9) = %d, want 18", got)
	}
	// Memory sentinel around the globally stored i32 at arr[1] = offset 4.
	if addr, ok := vm.GlobalAddr("arr"); !ok {
		t.Fatal("arr global missing")
	} else {
		mem, err := vm.ReadMemory(addr, 12)
		if err != nil {
			t.Fatal(err)
		}
		want := []byte{1, 0, 0, 0, 7, 0, 0, 0, 3, 0, 0, 0}
		for i := range want {
			if mem[i] != want[i] {
				t.Fatalf("arr memory = %v, want %v", mem, want)
			}
		}
	}
}

func TestInterpreterStructAggregateCopy(t *testing.T) {
	m := core.NewModule("agg", core.X86_64Windows())
	st := core.StructOf("Pair", core.Field{Name: "a", Type: core.I32}, core.Field{Name: "b", Type: core.I32})
	fn, _ := m.NewFunction("copy_sum", core.FuncOf(core.I32, []*core.Type{core.I32, core.I32}, false), []string{"a", "b"})
	b := core.NewBuilder(fn)
	z := b.ConstInt(0, core.I32)
	src := b.Alloca(st, 4)
	b.Store(b.GEP(src, z, z), fn.Params[0], 4, false)
	b.Store(b.GEP(src, z, b.ConstInt(1, core.I32)), fn.Params[1], 4, false)
	agg := b.Load(src, 4, false)
	dst := b.Alloca(st, 4)
	b.Store(dst, agg, 4, false)
	out := b.Add(
		b.Load(b.GEP(dst, z, z), 4, false),
		b.Load(b.GEP(dst, z, b.ConstInt(1, core.I32)), 4, false),
	)
	b.Ret(out)
	vm := newVM(t, m, interp.Options{})
	if got := callInt(t, vm, "copy_sum", 20, 22); got != 42 {
		t.Fatalf("copy_sum = %d, want 42", got)
	}
}

func TestInterpreterVarargs(t *testing.T) {
	m := core.NewModule("varargs", core.X86_64Windows())
	ft := core.FuncOf(core.I32, []*core.Type{core.I32}, true)
	fn, err := m.NewFunction("vsum", ft, []string{"n"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	zero := b.ConstInt(0, core.I32)
	one := b.ConstInt(1, core.I32)
	eight := b.ConstInt(8, core.I32)
	va := b.VaStart()
	loop := fn.NewBlock("loop")
	body := fn.NewBlock("body")
	done := fn.NewBlock("done")
	b.Br(loop)

	b.SetBlock(loop)
	i := b.Phi(core.I32)
	cur := b.Phi(core.PtrTo(core.I8))
	acc := b.Phi(core.I32)
	cond := b.ICmp(core.CmpSlt, i.Result, fn.Params[0])
	b.CondBr(cond, body, done)

	b.SetBlock(body)
	p64 := b.BitCast(cur.Result, core.PtrTo(core.I64))
	raw := b.Load(p64, 8, false)
	val := b.Trunc(raw, core.I32)
	nextCur := b.GEP(cur.Result, eight)
	nextI := b.Add(i.Result, one)
	nextAcc := b.Add(acc.Result, val)
	b.Br(loop)

	b.SetBlock(done)
	b.Ret(acc.Result)

	b.SetBlock(fn.Entry)
	b.AddIncoming(i, fn.Entry, zero)
	b.AddIncoming(i, body, nextI)
	b.AddIncoming(cur, fn.Entry, va)
	b.AddIncoming(cur, body, nextCur)
	b.AddIncoming(acc, fn.Entry, zero)
	b.AddIncoming(acc, body, nextAcc)
	if err := b.Err(); err != nil {
		t.Fatal(err)
	}
	vm := newVM(t, m, interp.Options{})
	if got := callInt(t, vm, "vsum", 3, 10, 20, 12); got != 42 {
		t.Fatalf("vsum(3,...) = %d, want 42", got)
	}
	if got := callInt(t, vm, "vsum", 0); got != 0 {
		t.Fatalf("vsum(0) = %d, want 0", got)
	}
}

func TestInterpreterHostAndRuntimeErrors(t *testing.T) {
	m := core.NewModule("host", core.X86_64Windows())
	decl, err := m.NewDeclaration("host_add", core.FuncOf(core.I32, []*core.Type{core.I32, core.I32}, false))
	if err != nil {
		t.Fatal(err)
	}
	use, _ := m.NewFunction("use", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	b := core.NewBuilder(use)
	b.Ret(b.Call(decl, use.Params[0], b.ConstInt(5, core.I32)))
	spin, _ := m.NewFunction("spin", core.FuncOf(core.I32, nil, false), nil)
	bs := core.NewBuilder(spin)
	loop := spin.NewBlock("loop")
	bs.Br(loop)
	bs.SetBlock(loop)
	bs.Br(loop)
	unr, _ := m.NewFunction("unr", core.FuncOf(core.I32, nil, false), nil)
	bu := core.NewBuilder(unr)
	bu.Unreachable()
	load, _ := m.NewFunction("load", core.FuncOf(core.I32, []*core.Type{core.PtrTo(core.I32)}, false), []string{"p"})
	bl := core.NewBuilder(load)
	bl.Ret(bl.Load(load.Params[0], 4, false))

	vm := newVM(t, m, interp.Options{Host: map[string]interp.HostFunc{
		"host_add": func(_ *interp.VM, args []interp.Value) (any, error) {
			return args[0].Int64() + args[1].Int64(), nil
		},
	}})
	if got := callInt(t, vm, "use", 37); got != 42 {
		t.Fatalf("use(37) = %d, want 42", got)
	}
	vmSpin := newVM(t, m, interp.Options{MaxSteps: 100})
	if _, err := vmSpin.Call("spin"); err == nil || !strings.Contains(err.Error(), "step limit") {
		t.Errorf("spin step limit error = %v", err)
	}
	if _, err := vm.Call("unr"); err == nil || !strings.Contains(err.Error(), "unreachable") {
		t.Errorf("unreachable error = %v", err)
	}
	if _, err := vm.Call("load", 0); err == nil || !strings.Contains(err.Error(), "out of bounds") {
		t.Errorf("null load error = %v", err)
	}
	vmNoHost := newVM(t, m, interp.Options{})
	if _, err := vmNoHost.Call("use", 1); err == nil || !strings.Contains(err.Error(), "not provided") {
		t.Errorf("missing host error = %v", err)
	}
}

func TestInterpreterRejectsInvalidModule(t *testing.T) {
	m := core.NewModule("bad", core.X86_64Windows())
	m.NewGlobal("g", core.I32, 4) // no functions
	fn, _ := m.NewFunction("f", core.FuncOf(core.I32, nil, false), nil)
	b := core.NewBuilder(fn)
	b.Ret(b.ConstInt(1, core.I64))
	if _, err := interp.New(m, interp.Options{}); err == nil {
		t.Fatal("interp.New accepted an invalid module")
	}
}

func TestInterpreterRV32PointerWidth(t *testing.T) {
	m := core.NewModule("p32", core.RV32())
	fn, _ := m.NewFunction("roundtrip", core.FuncOf(core.I32, []*core.Type{core.PtrTo(core.I32)}, false), []string{"p"})
	b := core.NewBuilder(fn)
	pi := b.PtrToInt(fn.Params[0], core.I32)
	back := b.IntToPtr(pi, core.PtrTo(core.I32))
	b.Store(back, b.ConstInt(99, core.I32), 4, false)
	b.Ret(b.Load(fn.Params[0], 4, false))
	g := m.NewGlobal("slot", core.I32, 4)
	mainFn, _ := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	bm := core.NewBuilder(mainFn)
	bm.Ret(bm.Call(fn, bm.GlobalAddr(g)))
	vm := newVM(t, m, interp.Options{})
	if got := callInt(t, vm, "main"); got != 99 {
		t.Fatalf("rv32 main = %d, want 99", got)
	}
}

func TestInterpreterExternGlobalsAndCString(t *testing.T) {
	m := core.NewModule("extern", core.X86_64Windows())
	ext := m.NewGlobal("ext", core.ArrayOf(core.I32, 3), 4)
	ext.External = true
	msg := m.NewGlobal("msg", core.ArrayOf(core.I8, 8), 1)
	msg.InitBytes = []byte{'h', 'i', 0, 0, 0, 0, 0, 0}
	mainFn, _ := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	b := core.NewBuilder(mainFn)
	zero := b.ConstInt(0, core.I32)
	one := b.ConstInt(1, core.I32)
	base := b.GlobalAddr(ext)
	p0 := b.GEP(base, zero, zero)
	p1 := b.GEP(base, zero, one)
	v := b.Load(p1, 4, false)
	b.Store(p0, b.Add(v, b.ConstInt(5, core.I32)), 4, false)
	b.Ret(v)

	init := make([]byte, 12)
	binary.LittleEndian.PutUint32(init[0:], 7)
	binary.LittleEndian.PutUint32(init[4:], 9)
	binary.LittleEndian.PutUint32(init[8:], 11)
	vm := newVM(t, m, interp.Options{ExternGlobals: map[string][]byte{"ext": init}})
	if got := callInt(t, vm, "main"); got != 9 {
		t.Fatalf("main = %d, want 9", got)
	}
	addr, ok := vm.GlobalAddr("ext")
	if !ok {
		t.Fatal("GlobalAddr(ext) missing")
	}
	got, err := vm.ReadMemory(addr, 12)
	if err != nil {
		t.Fatalf("ReadMemory: %v", err)
	}
	if len(got) != 12 || binary.LittleEndian.Uint32(got[0:]) != 14 ||
		binary.LittleEndian.Uint32(got[4:]) != 9 || binary.LittleEndian.Uint32(got[8:]) != 11 {
		t.Fatalf("ext bytes after main = %v", got)
	}
	msgAddr, ok := vm.GlobalAddr("msg")
	if !ok {
		t.Fatal("GlobalAddr(msg) missing")
	}
	s, err := vm.ReadCString(msgAddr, 8)
	if err != nil || s != "hi" {
		t.Fatalf("ReadCString = %q, %v; want hi", s, err)
	}
	if _, err := vm.ReadCString(msgAddr, 1); err == nil {
		t.Fatal("ReadCString accepted an unterminated limit")
	}

	for name, bad := range map[string]map[string][]byte{
		"wrong-size": {"ext": {1, 2, 3}},
		"unknown":    {"nope": {1}},
		"non-extern": {"msg": make([]byte, 8)},
	} {
		if _, err := interp.New(m, interp.Options{ExternGlobals: bad}); err == nil {
			t.Errorf("%s ExternGlobals unexpectedly accepted", name)
		}
	}
}
