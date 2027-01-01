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
	if !strings.Contains(dump, "ld") || !strings.Contains(dump, "st") {
		t.Fatalf("expected ld/st in:\n%s", dump)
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

func TestLowerX64RejectsFloat(t *testing.T) {
	m := core.NewModule("float", core.X86_64Windows())
	fn, err := m.NewFunction("f", core.FuncOf(core.F32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.ConstInt(0, core.I32))
	if _, err := LowerModule(m); err == nil {
		t.Fatalf("expected float rejection")
	}
}
