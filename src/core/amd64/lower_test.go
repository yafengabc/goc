package amd64

import (
	"strings"
	"testing"

	"goc/core"
	"goc/core/machine"
)

func TestLowerX64LoopToMIR(t *testing.T) {
	m := core.NewModule("loop", core.X86_64Windows())
	fn, err := m.NewFunction("sum", core.FuncOf(core.I64, []*core.Type{core.I64}, false), []string{"n"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	n := fn.Params[0]
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b.Br(header)
	b.SetBlock(header)
	iv := b.Phi(core.I64)
	acc := b.Phi(core.I64)
	b.AddIncoming(iv, fn.Entry, b.ConstInt(0, core.I64))
	b.AddIncoming(acc, fn.Entry, b.ConstInt(0, core.I64))
	cond := b.ICmp(core.CmpSlt, iv.Result, n)
	b.CondBr(cond, body, exit)
	b.SetBlock(body)
	nxt := b.Add(iv.Result, b.ConstInt(1, core.I64))
	sum := b.Add(acc.Result, iv.Result)
	b.AddIncoming(iv, body, nxt)
	b.AddIncoming(acc, body, sum)
	b.Br(header)
	b.SetBlock(exit)
	b.Ret(acc.Result)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	if err := mir.Verify(); err != nil {
		t.Fatalf("mir verify: %v", err)
	}
	mf := mir.Functions[0]
	dump := mf.String()
	if !strings.Contains(dump, "cmp.lt") {
		t.Fatalf("loop compare was not lowered to a condition value:\n%s", dump)
	}
	condReg, ok := findCondBrCond(mf)
	if !ok {
		t.Fatalf("loop has no condition-value condbr:\n%s", dump)
	}
	if findDefOp(mf, condReg) != machine.OpCmp {
		t.Fatalf("branch condition is not produced by cmp:\n%s", dump)
	}
	if st := mf.Stats(); st.Phis != 2 || st.Blocks != 4 {
		t.Fatalf("unexpected stats %+v\n%s", st, dump)
	}
	if len(mf.VRegs) == 0 || mf.VRegs[0].Class != machine.GPR64 {
		t.Fatalf("x64 MIR should use 64-bit virtual registers:\n%s", dump)
	}
}

func findCondBrCond(fn *machine.Function) (int, bool) {
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in.Op == machine.OpCondBr && len(in.Args) == 1 && in.Args[0].Kind == machine.OpndReg {
				return in.Args[0].Reg, true
			}
		}
	}
	return 0, false
}

func findDefOp(fn *machine.Function, vreg int) machine.Op {
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in.Dst == vreg {
				return in.Op
			}
		}
	}
	return machine.OpNop
}

func TestLowerX64MemoryAndGlobal(t *testing.T) {
	m := core.NewModule("mem", core.X86_64Windows())
	m.NewGlobal("g", core.I64, 0)
	fn, err := m.NewFunction("f", core.FuncOf(core.I64, []*core.Type{core.PtrTo(core.I64)}, false), []string{"p"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	p := fn.Params[0]
	gep := b.GEP(p, b.ConstInt(1, core.I32))
	v := b.Load(gep, 0, false)
	b.Store(gep, v, 0, false)
	b.Ret(v)
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	if err := mir.Verify(); err != nil {
		t.Fatalf("mir verify: %v", err)
	}
	dump := mir.Functions[0].String()
	if !strings.Contains(dump, "load.") || !strings.Contains(dump, "store.") {
		t.Fatalf("expected generic load/store in:\n%s", dump)
	}
}

func TestLowerX64CopyPropagation(t *testing.T) {
	m := core.NewModule("copy", core.X86_64Windows())
	fn, err := m.NewFunction("f", core.FuncOf(core.U64, []*core.Type{core.I64}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	x := fn.Params[0]
	cast := b.BitCast(x, core.U64)
	res := b.Add(cast, b.ConstInt(1, core.U64))
	b.Ret(res)
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	mf := mir.Functions[0]
	before := mf.Stats()
	removed := machine.CopyPropagate(mf)
	after := mf.Stats()
	if removed == 0 || after.Moves != 0 || after.Instrs >= before.Instrs {
		t.Fatalf("copy propagation removed=%d before=%+v after=%+v\n%s", removed, before, after, mf)
	}
	if err := mir.Verify(); err != nil {
		t.Fatalf("verify after copy: %v", err)
	}
}

func TestLowerX64GlobalsAndExternalCall(t *testing.T) {
	m := core.NewModule("gl", core.X86_64Windows())
	one := &core.Value{Kind: core.VConstInt, Type: core.I32, Int: 1}
	three := &core.Value{Kind: core.VConstInt, Type: core.I32, Int: 3}
	arr := m.NewGlobal("arr", core.ArrayOf(core.I32, 3), 0)
	arr.InitElems = []*core.Value{one, nil, three}
	p := m.NewGlobal("p", core.PtrTo(core.I32), 0)
	p.Init = &core.Value{Kind: core.VGlobal, Type: core.PtrTo(core.I32), Global: arr}
	decl, err := m.NewDeclaration("ext", core.FuncOf(core.I32, []*core.Type{core.PtrTo(core.I32)}, false))
	if err != nil {
		t.Fatal(err)
	}
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.PtrTo(core.I32)}, false), []string{"q"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	call := b.Call(decl, fn.Params[0])
	b.Ret(call)
	if err := m.Verify(); err != nil {
		t.Fatalf("core verify: %v", err)
	}
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	if err := mir.Verify(); err != nil {
		t.Fatalf("mir verify: %v", err)
	}
	if len(mir.Globals) != 2 {
		t.Fatalf("globals = %d, want 2", len(mir.Globals))
	}
	ga := mir.Global("arr")
	if ga == nil || ga.Size != 12 || ga.Align != 4 {
		t.Fatalf("bad arr global: %+v", ga)
	}
	want := []byte{1, 0, 0, 0, 0, 0, 0, 0, 3, 0, 0, 0}
	if len(ga.Init) != len(want) {
		t.Fatalf("arr init = %v, want %v", ga.Init, want)
	}
	for i := range want {
		if ga.Init[i] != want[i] {
			t.Fatalf("arr init = %v, want %v", ga.Init, want)
		}
	}
	gp := mir.Global("p")
	if gp == nil || len(gp.Relocs) != 1 || gp.Relocs[0].Symbol != "arr" || gp.Relocs[0].Offset != 0 {
		t.Fatalf("bad pointer global: %+v", gp)
	}
	ext := mir.Function("ext")
	if ext == nil || !ext.External || ext.RetBits != 32 || len(ext.ParamBits) != 1 || ext.ParamBits[0] != 64 || len(ext.ParamPtr) != 1 || !ext.ParamPtr[0] {
		t.Fatalf("bad external signature: %+v", ext)
	}
	// Round-trip the textual form including globals and external signatures.
	parsed, err := machine.ParseModule(mir.String())
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, mir)
	}
	if err := parsed.Verify(); err != nil {
		t.Fatalf("parsed verify: %v\n%s", err, mir)
	}
	if parsed.String() != mir.String() {
		t.Fatalf("round-trip mismatch:\n--- want ---\n%s\n--- got ---\n%s", mir, parsed)
	}
}

func TestLowerX64RejectsF128(t *testing.T) {
	m := core.NewModule("f128", core.X86_64Windows())
	fn, err := m.NewFunction("f", core.FuncOf(core.F128, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.ConstInt(0, core.I32))
	if _, err := LowerModule(m); err == nil || !strings.Contains(err.Error(), "f128") {
		t.Fatalf("expected f128 rejection, got %v", err)
	}
}
