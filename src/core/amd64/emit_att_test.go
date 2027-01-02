package amd64

import (
	"strings"
	"testing"

	"goc/core"
	"goc/core/machine"
)

func emitX64ATT(t *testing.T, m *core.Module) string {
	t.Helper()
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	asm, err := EmitModuleWithOptions(mir, EmitOptions{Verify: machine.VerifyFull, Syntax: SyntaxATT})
	if err != nil {
		t.Fatalf("emit ATT: %v\n%s", err, mir)
	}
	return asm
}

func TestEmitX64ATTArithmeticAndATSyntax(t *testing.T) {
	m := core.NewModule("arith_att", core.X86_64Windows())
	fn, err := m.NewFunction("add", core.FuncOf(core.I64, []*core.Type{core.I64, core.I64}, false), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.Add(fn.Params[0], fn.Params[1]))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64ATT(t, m)
	for _, want := range []string{
		".section .text", ".globl add", "add:", "%rcx", "%rdx", "addq ", "ret",
	} {
		if !strings.Contains(asm, want) {
			t.Fatalf("ATT assembly missing %q:\n%s", want, asm)
		}
	}
	for _, bad := range []string{"add ", "mov ", "rcx\n", "rdx\n"} {
		if strings.Contains(asm, bad) {
			t.Fatalf("ATT assembly still looks Intel (%q):\n%s", bad, asm)
		}
	}
	// Default remains Intel (goa dialect).
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatal(err)
	}
	def, err := EmitModule(mir)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(def, "%rcx") || !strings.Contains(def, "section .text") {
		t.Fatalf("default emission changed away from Intel:\n%s", def)
	}
}

func TestEmitX64ATTBranchMemoryAndCall(t *testing.T) {
	m := core.NewModule("att_mem", core.X86_64Windows())
	g := m.NewGlobal("g", core.I64, 8)
	g.Init = &core.Value{Kind: core.VConstInt, Type: core.I64, Int: 1}
	bss := m.NewGlobal("b", core.I64, 8)
	_ = bss
	val := m.NewGlobal("p", core.PtrTo(core.I64), 8)
	val.Init = &core.Value{Kind: core.VGlobal, Type: core.PtrTo(core.I64), Global: g}
	if _, err := m.NewFunction("callee", core.FuncOf(core.I64, []*core.Type{core.I64}, false), []string{"x"}); err != nil {
		t.Fatal(err)
	}
	var callee *core.Function
	for _, f := range m.Functions {
		if f != nil && f.Name == "callee" {
			callee = f
		}
	}
	cb := core.NewBuilder(callee)
	cb.Ret(callee.Params[0])

	fn, err := m.NewFunction("f", core.FuncOf(core.I64, []*core.Type{core.I64, core.PtrTo(core.I64)}, false), []string{"x", "ptr"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	thenBlk := fn.NewBlock("then")
	elseBlk := fn.NewBlock("else")
	cond := b.ICmp(core.CmpSlt, fn.Params[0], b.ConstInt(10, core.I64))
	b.CondBr(cond, thenBlk, elseBlk)
	b.SetBlock(thenBlk)
	v := b.Load(fn.Params[1], 0, false)
	b.Ret(b.Call(callee, v))
	b.SetBlock(elseBlk)
	b.Store(fn.Params[1], b.ConstInt(5, core.I64), 0, false)
	b.Ret(b.ConstInt(0, core.I64))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64ATT(t, m)
	for _, want := range []string{
		".section .data", ".quad g", ".section .bss", ".space 8",
		"cmpq ", "setl %al", "testq ", "call callee", "(%r",
	} {
		if !strings.Contains(asm, want) {
			t.Fatalf("ATT assembly missing %q:\n%s", want, asm)
		}
	}
	if strings.Contains(asm, "extern ") {
		t.Fatalf("GAS AT&T output should not contain goa-only extern lines:\n%s", asm)
	}
	// Verify unsupported instruction error is explicit.
	if _, err := intelInstrToATT("frobnicate rax, rbx"); err == nil {
		t.Fatal("expected unsupported instruction error")
	}
	// Verify converter handles all emitted forms without error for a loop.
	ml := core.NewModule("att_loop", core.X86_64Windows())
	lf, err := ml.NewFunction("sum", core.FuncOf(core.I64, []*core.Type{core.I64}, false), []string{"n"})
	if err != nil {
		t.Fatal(err)
	}
	lb := core.NewBuilder(lf)
	n := lf.Params[0]
	header := lf.NewBlock("header")
	body := lf.NewBlock("body")
	exit := lf.NewBlock("exit")
	lb.Br(header)
	lb.SetBlock(header)
	iv := lb.Phi(core.I64)
	acc := lb.Phi(core.I64)
	lb.AddIncoming(iv, lf.Entry, lb.ConstInt(0, core.I64))
	lb.AddIncoming(acc, lf.Entry, lb.ConstInt(0, core.I64))
	cond2 := lb.ICmp(core.CmpSlt, iv.Result, n)
	lb.CondBr(cond2, body, exit)
	lb.SetBlock(body)
	nxt := lb.Add(iv.Result, lb.ConstInt(1, core.I64))
	sum := lb.Add(acc.Result, iv.Result)
	lb.AddIncoming(iv, body, nxt)
	lb.AddIncoming(acc, body, sum)
	lb.Br(header)
	lb.SetBlock(exit)
	lb.Ret(acc.Result)
	if err := ml.Verify(); err != nil {
		t.Fatal(err)
	}
	lAsm := emitX64ATT(t, ml)
	for _, want := range []string{"%r", "jz ", "jmp ", "ret"} {
		if !strings.Contains(lAsm, want) {
			t.Fatalf("ATT loop missing %q:\n%s", want, lAsm)
		}
	}
}
