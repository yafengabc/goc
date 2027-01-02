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

func TestEmitX64ATTGlobalAlignment(t *testing.T) {
	m := core.NewModule("align_att", core.X86_64Linux())
	c := m.NewGlobal("c", core.I8, 1)
	c.Init = &core.Value{Kind: core.VConstInt, Type: core.I8, Int: 1}
	d := m.NewGlobal("d", core.I64, 8)
	d.Init = &core.Value{Kind: core.VConstInt, Type: core.I64, Int: 2}
	fn, err := m.NewFunction("main", core.FuncOf(core.I64, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.ConstInt(0, core.I64))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatal(err)
	}
	intel, err := EmitModuleWithOptions(mir, EmitOptions{Verify: machine.VerifyFull, Syntax: SyntaxIntel})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(intel, "\talign 8\n") {
		t.Fatalf("Intel emission missing global alignment:\n%s", intel)
	}
	// Re-lower because EmitModule mutates the module (RA/frame side effects).
	mir2, err := LowerModule(m)
	if err != nil {
		t.Fatal(err)
	}
	att, err := EmitModuleWithOptions(mir2, EmitOptions{Verify: machine.VerifyFull, Syntax: SyntaxATT})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(att, "\t.balign 8\n") {
		t.Fatalf("AT&T emission missing .balign:\n%s", att)
	}
	if strings.Contains(att, "\talign 8\n") {
		t.Fatalf("AT&T emission kept native align directive:\n%s", att)
	}
}

func TestEmitX64GlobalsMixedRelocs(t *testing.T) {
	m := core.NewModule("globals", core.X86_64Linux())
	a := m.NewGlobal("a", core.I32, 4)
	a.Init = &core.Value{Kind: core.VConstInt, Type: core.I32, Int: 11}
	s := m.NewGlobal("s", core.ArrayOf(core.I8, 24), 8)
	s.InitBytes = make([]byte, 24)
	s.InitBytes[0] = 7
	s.InitBytes[16] = 9
	s.InitPtrs = []core.GlobalReloc{{
		Offset: 8,
		Value:  &core.Value{Kind: core.VGlobal, Type: core.PtrTo(core.I32), Global: a},
	}}
	// A relocation-only global with a NULL hole between two pointer slots.
	ptrs := m.NewGlobal("ptrs", core.ArrayOf(core.PtrTo(core.I32), 3), 8)
	ptrs.InitBytes = make([]byte, 24)
	ptrs.InitPtrs = []core.GlobalReloc{
		{Offset: 0, Value: &core.Value{Kind: core.VGlobal, Type: core.PtrTo(core.I32), Global: a}},
		{Offset: 16, Value: &core.Value{Kind: core.VGlobal, Type: core.PtrTo(core.I32), Global: a}},
	}
	fn, err := m.NewFunction("main", core.FuncOf(core.I64, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.ConstInt(0, core.I64))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatal(err)
	}
	att, err := EmitModuleWithOptions(mir, EmitOptions{Verify: machine.VerifyFull, Syntax: SyntaxATT})
	if err != nil {
		t.Fatalf("emit AT&T: %v", err)
	}
	for _, want := range []string{
		"s:\n\t.byte 7, 0, 0, 0, 0, 0, 0, 0\n\t.quad a\n\t.byte 9, 0, 0, 0, 0, 0, 0, 0\n",
		"ptrs:\n\t.quad a\n\t.byte 0, 0, 0, 0, 0, 0, 0, 0\n\t.quad a\n",
	} {
		if !strings.Contains(att, want) {
			t.Fatalf("mixed global layout missing %q:\n%s", want, att)
		}
	}

	// Bad relocations must be diagnosed, not silently truncated.
	var sb strings.Builder
	if err := emitGlobalData(&sb, &machine.Global{
		Size:   8,
		Relocs: []machine.Reloc{{Offset: 4, Symbol: "a"}},
	}); err == nil {
		t.Fatal("expected relocation out-of-range error")
	}
	sb.Reset()
	if err := emitGlobalData(&sb, &machine.Global{
		Size:   16,
		Init:   make([]byte, 16),
		Relocs: []machine.Reloc{{Offset: 8, Symbol: "a"}, {Offset: 4, Symbol: "b"}},
	}); err == nil {
		t.Fatal("expected overlapping relocation error")
	}
}

func TestIntelToATTSSEForms(t *testing.T) {
	cases := []struct{ in, want string }{
		{"imul r8d, r9d, 37", "imull $37, %r9d, %r8d"},
		{"cmovne r8, r9", "cmovneq %r9, %r8"},
		{"inc r8d", "incl %r8d"},
		{"dec r8", "decq %r8"},
		{"lea r8, [r9+r10*4+8]", "leaq 8(%r9,%r10,4), %r8"},
		{"lea r8d, [r9+r10]", "leal (%r9,%r10), %r8d"},
		{"movsd xmm0, qword [rsp+8]", "movsd 8(%rsp), %xmm0"},
		{"movsd qword [rsp+8], xmm0", "movsd %xmm0, 8(%rsp)"},
		{"movss xmm0, dword [rdi]", "movss (%rdi), %xmm0"},
		{"addsd xmm0, xmm1", "addsd %xmm1, %xmm0"},
		{"subss xmm2, dword [rsp]", "subss (%rsp), %xmm2"},
		{"mulsd xmm0, xmm1", "mulsd %xmm1, %xmm0"},
		{"divsd xmm0, xmm1", "divsd %xmm1, %xmm0"},
		{"sqrtsd xmm0, xmm1", "sqrtsd %xmm1, %xmm0"},
		{"ucomisd xmm0, xmm1", "ucomisd %xmm1, %xmm0"},
		{"cvtss2sd xmm0, xmm1", "cvtss2sd %xmm1, %xmm0"},
		{"cvtsd2ss xmm4, xmm5", "cvtsd2ss %xmm5, %xmm4"},
		{"xorpd xmm0, xmm0", "xorpd %xmm0, %xmm0"},
		{"pxor xmm0, xmm1", "pxor %xmm1, %xmm0"},
		{"cvtsi2sd xmm0, rax", "cvtsi2sdq %rax, %xmm0"},
		{"cvtsi2sd xmm0, eax", "cvtsi2sdl %eax, %xmm0"},
		{"cvtsi2ss xmm1, qword [rsp+16]", "cvtsi2ssq 16(%rsp), %xmm1"},
		{"cvttsd2si rax, xmm0", "cvttsd2siq %xmm0, %rax"},
		{"cvttss2si eax, xmm1", "cvttss2sil %xmm1, %eax"},
		{"cvtsd2si rcx, xmm2", "cvtsd2siq %xmm2, %rcx"},
		{"movq xmm0, rax", "movq %rax, %xmm0"},
		{"movq rax, xmm0", "movq %xmm0, %rax"},
		{"movd xmm0, eax", "movd %eax, %xmm0"},
		{"movd eax, xmm0", "movd %xmm0, %eax"},
	}
	for _, tc := range cases {
		got, err := intelInstrToATT(tc.in)
		if err != nil {
			t.Errorf("%q: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("%q = %q, want %q", tc.in, got, tc.want)
		}
	}
	for _, bad := range []string{
		"cvtsi2sd xmm0, al",
		"cvttsd2si al, xmm0",
		"movsd xmm0",
	} {
		if got, err := intelInstrToATT(bad); err == nil {
			t.Errorf("%q: expected error, got %q", bad, got)
		}
	}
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
		"cmpq ", "jge ", "call callee", "(%r",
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
	for _, want := range []string{"%r", "jge ", "jmp ", "ret"} {
		if !strings.Contains(lAsm, want) {
			t.Fatalf("ATT loop missing %q:\n%s", want, lAsm)
		}
	}
}
