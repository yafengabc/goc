package riscv

import (
	"strings"
	"testing"

	"goc/core"
	"goc/core/machine"
)

func lowerAndOptimize(t *testing.T, m *core.Module) *machine.Module {
	t.Helper()
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	for _, fn := range mir.Functions {
		if fn != nil && !fn.External {
			machine.Optimize(fn)
		}
	}
	if err := mir.Verify(); err != nil {
		t.Fatalf("mir verify: %v", err)
	}
	return mir
}

func buildLoopSum(t *testing.T) *core.Module {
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
	return m
}

func TestEmitRV32StackArgsCall(t *testing.T) {
	m := core.NewModule("stackargs", core.RV32())
	var tenParams []*core.Type
	for i := 0; i < 10; i++ {
		tenParams = append(tenParams, core.I32)
	}
	sum10, err := m.NewFunction("sum10", core.FuncOf(core.I32, tenParams, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(sum10)
	acc := sum10.Params[0]
	for i := 1; i < 10; i++ {
		acc = b.Add(acc, sum10.Params[i])
	}
	b.Ret(acc)
	main, err := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b2 := core.NewBuilder(main)
	args := make([]*core.Value, 10)
	for i := range args {
		args[i] = b2.ConstInt(int64(i+1), core.I32)
	}
	res := b2.Call(sum10, args...)
	b2.Ret(res)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	mir := lowerAndOptimize(t, m)
	asm, err := EmitModule(mir)
	if err != nil {
		t.Fatalf("emit: %v", err)
	}
	got, err := RunAssembly(asm, "main", nil, 0)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, asm)
	}
	if got != 55 {
		t.Fatalf("sum10(1..10) = %d, want 55\n%s", got, asm)
	}
}

func TestEmitRV32SpillsAndInterpret(t *testing.T) {
	m := core.NewModule("spill", core.RV32())
	fn, err := m.NewFunction("heavy", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"n"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	n := fn.Params[0]
	const count = 30
	vals := make([]*core.Value, count)
	for i := 0; i < count; i++ {
		vals[i] = b.Add(n, b.ConstInt(int64(i), core.I32))
	}
	acc := vals[0]
	for i := 1; i < count; i++ {
		acc = b.Add(acc, vals[i])
	}
	b.Ret(acc)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	mir := lowerAndOptimize(t, m)
	asm, err := EmitModule(mir)
	if err != nil {
		t.Fatalf("emit: %v", err)
	}
	got, err := RunAssembly(asm, "heavy", []uint32{1}, 0)
	if err != nil {
		t.Fatalf("run: %v\n%s", err, asm)
	}
	// sum_{i=0..29} (1+i) = 465
	if got != 465 {
		t.Fatalf("heavy(1) = %d, want 465\n%s", got, asm)
	}
	// Sanity: spills were actually required for 30 live values with 24 colors.
	slots := 0
	for _, line := range strings.Split(asm, "\n") {
		if strings.Contains(line, "sw ") || strings.Contains(line, "lw ") {
			slots++
		}
	}
	if slots == 0 {
		t.Fatalf("expected spill loads/stores in asm:\n%s", asm)
	}
}

func TestEmitRV32LoopAndInterpret(t *testing.T) {
	m := buildLoopSum(t)
	mir := lowerAndOptimize(t, m)
	asm, err := EmitModule(mir)
	if err != nil {
		t.Fatalf("emit: %v", err)
	}
	if !strings.Contains(asm, "sum:") || !strings.Contains(asm, "call") && strings.Contains(asm, "bogus") {
		t.Fatalf("unexpected asm:\n%s", asm)
	}
	for _, tc := range []struct{ n, want uint32 }{{0, 0}, {1, 0}, {10, 45}, {100, 4950}} {
		got, err := RunAssembly(asm, "sum", []uint32{tc.n}, 0)
		if err != nil {
			t.Fatalf("run sum(%d): %v\n%s", tc.n, err, asm)
		}
		if got != tc.want {
			t.Fatalf("sum(%d) = %d, want %d\n%s", tc.n, got, tc.want, asm)
		}
	}
}
