package riscv

import (
	"strings"
	"testing"

	"goc/core"
	"goc/core/machine"
)

func TestLowerRV32LoopToMIR(t *testing.T) {
	m := core.NewModule("loop", core.RV32())
	fn, err := m.NewFunction("sum", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"n"})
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
	iv := b.Phi(core.I32)
	acc := b.Phi(core.I32)
	b.AddIncoming(iv, fn.Entry, b.ConstInt(0, core.I32))
	b.AddIncoming(acc, fn.Entry, b.ConstInt(0, core.I32))
	cond := b.ICmp(core.CmpSlt, iv.Result, n)
	b.CondBr(cond, body, exit)
	b.SetBlock(body)
	nxt := b.Add(iv.Result, b.ConstInt(1, core.I32))
	sum := b.Add(acc.Result, iv.Result)
	b.AddIncoming(iv, body, nxt)
	b.AddIncoming(acc, body, sum)
	b.Br(header)
	b.SetBlock(exit)
	b.Ret(acc.Result)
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
	mf := mir.Functions[0]
	dump := mf.String()
	condReg, ok := findCondBrCond(mf)
	if !ok {
		t.Fatalf("loop has no condition-value condbr:\n%s", dump)
	}
	if op := findDefOp(mf, condReg); op != machine.OpCmp {
		t.Fatalf("branch condition is not produced by cmp (%v):\n%s", op, dump)
	}
	st := mf.Stats()
	if st.Phis != 2 || st.Blocks != 4 {
		t.Fatalf("unexpected stats %+v\n%s", st, dump)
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

func TestLowerRV32RepeatedTruncStaysSSA(t *testing.T) {
	m := core.NewModule("trunc", core.RV32())
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32, core.I32}, false), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	x := b.Trunc(fn.Params[0], core.I8)
	y := b.Trunc(fn.Params[1], core.I8)
	ex := b.ZExt(x, core.I32)
	ey := b.ZExt(y, core.I32)
	b.Ret(b.Add(ex, ey))
	if err := m.Verify(); err != nil {
		t.Fatalf("core verify: %v", err)
	}
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	if err := mir.Verify(); err != nil {
		t.Fatalf("mir verify before CSE: %v", err)
	}
	machine.Optimize(mir.Functions[0])
	if err := mir.Verify(); err != nil {
		t.Fatalf("mir verify after CSE/Optimize (SSA broken?): %v\n%s", err, mir)
	}
	asm, err := EmitModule(mir)
	if err != nil {
		t.Fatalf("emit: %v", err)
	}
	got, err := RunAssembly(asm, "f", []uint32{300, 511}, 0)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, asm)
	}
	// (300 & 0xff) + (511 & 0xff) = 44 + 255 = 299.
	if got != 299 {
		t.Fatalf("f(300,511) = %d, want 299\n%s", got, asm)
	}
}

func TestLowerRV32PairParamsAndCalls(t *testing.T) {
	m := core.NewModule("pairargs", core.RV32())
	mix, err := m.NewFunction("mix", core.FuncOf(core.I64, []*core.Type{core.I32, core.I64, core.I32}, false), []string{"a", "b", "c"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(mix)
	a := b.SExt(mix.Params[0], core.I64)
	c := b.SExt(mix.Params[2], core.I64)
	b.Ret(b.Add(b.Add(a, mix.Params[1]), c))

	// Eight i32 arguments fill a0..a7, the ninth i32 goes to stack slot 0,
	// and the following i64 must be 8-byte aligned (padding word at stack 4,
	// pair at stack 8/12): 8 + 1 + 1 pad + 2 = 12 flat parameter words.
	stackTypes := []*core.Type{core.I32, core.I32, core.I32, core.I32, core.I32, core.I32, core.I32, core.I32, core.I32, core.I64}
	stackFn, err := m.NewFunction("stackpair", core.FuncOf(core.I64, stackTypes, false), []string{"p0", "p1", "p2", "p3", "p4", "p5", "p6", "p7", "p8", "x"})
	if err != nil {
		t.Fatal(err)
	}
	bs := core.NewBuilder(stackFn)
	sum := bs.SExt(stackFn.Params[8], core.I64)
	bs.Ret(bs.Add(bs.Add(sum, stackFn.Params[9]), bs.SExt(stackFn.Params[0], core.I64)))

	main, err := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b2 := core.NewBuilder(main)
	res := b2.Call(mix, b2.ConstInt(5, core.I32), b2.ConstInt(1000000, core.I64), b2.ConstInt(7, core.I32))
	callArgs := make([]*core.Value, 0, 10)
	for i := 0; i < 9; i++ {
		callArgs = append(callArgs, b2.ConstInt(int64(i+1), core.I32))
	}
	callArgs = append(callArgs, b2.ConstInt(1000000, core.I64))
	res2 := b2.Call(stackFn, callArgs...)
	b2.Ret(b2.Trunc(b2.Add(res, res2), core.I32))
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
	mixMF := mir.Function("mix")
	if mixMF == nil || len(mixMF.Params) != 4 || len(mixMF.ParamBits) != 4 {
		t.Fatalf("mix params = %+v", mixMF)
	}
	for i, b := range mixMF.ParamBits {
		if b != 32 {
			t.Fatalf("mix ParamBits[%d] = %d", i, b)
		}
	}
	stackMF := mir.Function("stackpair")
	if stackMF == nil || len(stackMF.Params) != 12 || len(stackMF.ParamBits) != 12 {
		t.Fatalf("stackpair params = %+v", stackMF)
	}
	mainMF := mir.Function("main")
	foundMix, foundStack := false, false
	for _, blk := range mainMF.Blocks {
		for _, in := range blk.Instrs {
			if in.Op != machine.OpCall {
				continue
			}
			switch in.Callee {
			case "mix":
				foundMix = true
				if len(in.Args) != 4 {
					t.Fatalf("call mix args = %d, want 4 (no fixed-arg padding)", len(in.Args))
				}
			case "stackpair":
				foundStack = true
				if len(in.Args) != 12 {
					t.Fatalf("call stackpair args = %d, want 12 (stack alignment padding included)", len(in.Args))
				}
			}
		}
	}
	if !foundMix || !foundStack {
		t.Fatalf("calls found mix=%v stackpair=%v", foundMix, foundStack)
	}
	asm, err := EmitModule(mir)
	if err != nil {
		t.Fatalf("emit: %v", err)
	}
	got, err := RunAssembly(asm, "main", nil, 0)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, asm)
	}
	// mix = 5 + 1000000 + 7 = 1000012; stackpair = 1 + 9 + 1000000 = 1000010.
	if got != 2000022 {
		t.Fatalf("pair call returned %d, want 2000022", got)
	}
}

func TestLowerRV32CopyPropagation(t *testing.T) {
	m := core.NewModule("copy", core.RV32())
	fn, err := m.NewFunction("f", core.FuncOf(core.U32, []*core.Type{core.I32}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	x := fn.Params[0]
	cast := b.BitCast(x, core.U32)
	res := b.Add(cast, b.ConstInt(1, core.U32))
	b.Ret(res)
	// BitCast same-width pointer/int lowering can also produce a move.
	// Lower to MIR and remove the generated mv with the shared pass.
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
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
		t.Fatalf("mir verify after copy: %v", err)
	}
}

func TestLowerRV32MemoryAndGlobals(t *testing.T) {
	m := core.NewModule("mem", core.RV32())
	g := m.NewGlobal("g", core.I32, 0)
	_ = g
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.PtrTo(core.I32)}, false), []string{"p"})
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

func TestLowerRV32RejectsF128(t *testing.T) {
	m := core.NewModule("f128", core.RV32())
	fn, err := m.NewFunction("f", core.FuncOf(core.F128, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.ConstInt(0, core.I32))
	if _, err := LowerModule(m); err == nil {
		t.Fatalf("expected error for f128")
	}
}
