package amd64

import (
	"strings"
	"testing"

	"goc/core"
	"goc/core/machine"
)

func emitX64(t *testing.T, m *core.Module) string {
	t.Helper()
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	asm, err := EmitModule(mir)
	if err != nil {
		t.Fatalf("emit: %v\n%s", err, mir)
	}
	return asm
}

func mustContain(t *testing.T, asm string, wants ...string) {
	t.Helper()
	for _, w := range wants {
		if !strings.Contains(asm, w) {
			t.Fatalf("assembly missing %q:\n%s", w, asm)
		}
	}
}

func TestEmitX64WinArithmetic(t *testing.T) {
	m := core.NewModule("arith", core.X86_64Windows())
	fn, err := m.NewFunction("add", core.FuncOf(core.I64, []*core.Type{core.I64, core.I64}, false), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.Add(fn.Params[0], fn.Params[1]))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	// Win64 args arrive in rcx/rdx; the result leaves in rax.
	mustContain(t, asm, "add:", "ret", "add ", "mov ", "rcx", "rdx")
	if strings.Contains(asm, "phi") {
		t.Fatalf("phi survived emission:\n%s", asm)
	}
}

func TestEmitX64OmitsUnusedBlockLabels(t *testing.T) {
	m := core.NewModule("labels", core.X86_64Windows())
	fn, err := m.NewFunction("f", core.FuncOf(core.I64, []*core.Type{core.I64}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.Add(fn.Params[0], b.ConstInt(1, core.I64)))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	if strings.Contains(asm, ".L0_b0:") {
		t.Fatalf("unreferenced entry block label was emitted:\n%s", asm)
	}
}

func TestEmitX64SysVArgs(t *testing.T) {
	m := core.NewModule("sysv", core.X86_64Linux())
	sig := core.FuncOf(core.I64, []*core.Type{core.I64, core.I64, core.I64, core.I64, core.I64, core.I64}, false)
	fn, err := m.NewFunction("six", sig, nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	acc := fn.Params[0]
	for i := 1; i < 6; i++ {
		acc = b.Add(acc, fn.Params[i])
	}
	b.Ret(acc)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	// SysV64 integer args arrive in rdi, rsi, rdx, rcx, r8, r9.
	mustContain(t, asm, "rdi", "rsi", "rdx", "rcx", "r8", "r9")
}

func TestEmitX64WinStackArgsAndShadow(t *testing.T) {
	m := core.NewModule("stackargs", core.X86_64Windows())
	eight := make([]*core.Type, 8)
	for i := range eight {
		eight[i] = core.I64
	}
	fn, err := m.NewFunction("eight", core.FuncOf(core.I64, eight, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.Add(fn.Params[3], fn.Params[7]))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	// First four in rcx/rdx/r8/r9, the rest loaded from the incoming stack
	// area (a [rsp+N] load must exist).
	mustContain(t, asm, "rcx", "rdx", "r8", "r9", "[rsp+")
}

func TestEmitX64CallAndShadowSpace(t *testing.T) {
	m := core.NewModule("call", core.X86_64Windows())
	if _, err := m.NewFunction("g", core.FuncOf(core.I64, nil, false), nil); err != nil {
		t.Fatal(err)
	}
	// g is empty: builder must terminate it.
	g := m.Functions[0]
	gb := core.NewBuilder(g)
	gb.Ret(gb.ConstInt(0, core.I64))

	fn, err := m.NewFunction("f", core.FuncOf(core.I64, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.Add(b.Call(g), b.ConstInt(1, core.I64)))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	// The call site reserves Win64 shadow space (32) plus alignment (8).
	mustContain(t, asm, "call g", "sub rsp, 40", "ret")
}

func TestEmitX64Branch(t *testing.T) {
	m := core.NewModule("branch", core.X86_64Windows())
	fn, err := m.NewFunction("max", core.FuncOf(core.I64, []*core.Type{core.I64, core.I64}, false), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	thenBlk := fn.NewBlock("then")
	elseBlk := fn.NewBlock("else")
	cond := b.ICmp(core.CmpSlt, fn.Params[0], fn.Params[1])
	b.CondBr(cond, thenBlk, elseBlk)
	b.SetBlock(thenBlk)
	b.Ret(fn.Params[1])
	b.SetBlock(elseBlk)
	b.Ret(fn.Params[0])
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	// The compare feeds only the branch, so x64 selection fuses it into a
	// direct EFLAGS cmp+jcc instead of materialising a 0/1 condition.
	mustContain(t, asm, "cmp ", "jge ", "ret")
	if strings.Contains(asm, "setl") || strings.Contains(asm, "test ") {
		t.Fatalf("compare/branch was not fused:\n%s", asm)
	}
}

func TestEmitX64LoopPhiElimination(t *testing.T) {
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
	asm := emitX64(t, m)
	if strings.Contains(asm, "phi") {
		t.Fatalf("phi not eliminated:\n%s", asm)
	}
	mustContain(t, asm, "sum:", "ret", "j")
}

func TestEmitX64Memory(t *testing.T) {
	m := core.NewModule("mem", core.X86_64Windows())
	fn, err := m.NewFunction("f", core.FuncOf(core.I64, []*core.Type{core.I64}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	p := b.Alloca(core.I64, 8)
	b.Store(p, fn.Params[0], 8, false)
	v := b.Load(p, 8, false)
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	mustContain(t, asm, "lea ", "mov ", "[rsp+", "ret")
}

func TestEmitX64DivRem(t *testing.T) {
	m := core.NewModule("div", core.X86_64Windows())
	fn, err := m.NewFunction("q", core.FuncOf(core.I64, []*core.Type{core.I64, core.I64}, false), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.SDiv(fn.Params[0], fn.Params[1]))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	mustContain(t, asm, "cqo", "idiv ")
}

func TestEmitX64CalleeSaved(t *testing.T) {
	// A function with many simultaneously-live values forces the allocator to
	// use callee-saved registers, which the prologue/epilogue must save.
	m := core.NewModule("saved", core.X86_64Windows())
	fn, err := m.NewFunction("many", core.FuncOf(core.I64, []*core.Type{core.I64}, false), []string{"n"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	n := fn.Params[0]
	const count = 12
	vals := make([]*core.Value, count)
	for i := 0; i < count; i++ {
		vals[i] = b.Add(n, b.ConstInt(int64(i), core.I64))
	}
	acc := vals[0]
	for i := 1; i < count; i++ {
		acc = b.Add(acc, vals[i])
	}
	b.Ret(acc)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	// Callee-saved GPRs (rbx/rbp/r12..r15) must be saved to and restored from
	// the frame.
	mustContain(t, asm, "[rsp+", "ret")
	if !strings.Contains(asm, "rbx") && !strings.Contains(asm, "rbp") &&
		!strings.Contains(asm, "r12") && !strings.Contains(asm, "r13") &&
		!strings.Contains(asm, "r14") && !strings.Contains(asm, "r15") {
		t.Fatalf("expected a callee-saved register to be used:\n%s", asm)
	}
}

func TestEmitX64ImportLibraryExtern(t *testing.T) {
	m := core.NewModule("importlib", core.X86_64Windows())
	decl, err := m.NewDeclaration("GetCurrentProcessId", core.FuncOf(core.I32, nil, false))
	if err != nil {
		t.Fatal(err)
	}
	decl.ImportLibrary = "kernel32"
	fn, err := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	pid := b.Call(decl)
	thenB := fn.NewBlock("then")
	elseB := fn.NewBlock("else")
	b.CondBr(b.ICmp(core.CmpNe, pid, b.ConstInt(0, core.I32)), thenB, elseB)
	b.SetBlock(thenB)
	b.Ret(b.ConstInt(42, core.I32))
	b.SetBlock(elseB)
	b.Ret(b.ConstInt(7, core.I32))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatal(err)
	}
	asm, err := EmitModuleWithOptions(mir, EmitOptions{Verify: machine.VerifyFull, Syntax: SyntaxIntel})
	if err != nil {
		t.Fatalf("emit Intel: %v\n%s", err, mir)
	}
	mustContain(t, asm, "extern GetCurrentProcessId, kernel32", "call GetCurrentProcessId")
	mir2, err := LowerModule(m)
	if err != nil {
		t.Fatal(err)
	}
	att, err := EmitModuleWithOptions(mir2, EmitOptions{Verify: machine.VerifyFull, Syntax: SyntaxATT})
	if err != nil {
		t.Fatalf("emit AT&T: %v", err)
	}
	mustContain(t, att, "call GetCurrentProcessId")
	if strings.Contains(att, "extern ") {
		t.Fatalf("AT&T output must stay GAS-compatible without goa extern lines:\n%s", att)
	}
}

func TestEmitX64LargeFrameStackProbe(t *testing.T) {
	m := core.NewModule("bigframe", core.X86_64Windows())
	fn, err := m.NewFunction("big", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	arr := b.Alloca(core.ArrayOf(core.I32, 3000), 16)
	p := b.GEP(arr, b.ConstInt(0, core.I32), b.ConstInt(0, core.I32))
	q := b.GEP(arr, b.ConstInt(0, core.I32), b.ConstInt(2999, core.I32))
	b.Store(p, fn.Params[0], 4, false)
	b.Store(q, b.Add(fn.Params[0], b.ConstInt(1, core.I32)), 4, false)
	v := b.Add(b.Load(p, 4, false), b.Load(q, 4, false))
	b.Ret(v)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatal(err)
	}
	asm, err := EmitModuleWithOptions(mir, EmitOptions{Verify: machine.VerifyFull, Syntax: SyntaxIntel})
	if err != nil {
		t.Fatalf("emit Intel: %v\n%s", err, mir)
	}
	mustContain(t, asm, "mov rax, ", "sub rsp, 4096", "mov r11, [rsp]", "cmp rax, 4096", "ja ", "mov r11, [rsp]")
	if strings.Contains(asm, "sub rsp, 120") {
		t.Fatalf("large frame emitted a single unprobed subtraction:\n%s", asm)
	}

	mir2, err := LowerModule(m)
	if err != nil {
		t.Fatal(err)
	}
	att, err := EmitModuleWithOptions(mir2, EmitOptions{Verify: machine.VerifyFull, Syntax: SyntaxATT})
	if err != nil {
		t.Fatalf("emit AT&T: %v", err)
	}
	mustContain(t, att, "subq $4096, %rsp", "movq (%rsp), %r11", "cmpq $4096, %rax", "ja ")
}

func TestEmitX64FloatScalar(t *testing.T) {
	m := core.NewModule("floats", core.X86_64Windows())
	fn, err := m.NewFunction("mix", core.FuncOf(core.F64, []*core.Type{core.F64, core.F32, core.I32}, false), []string{"a", "b", "n"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	ext := b.FPExt(fn.Params[1], core.F64)
	cond := b.FCmp(core.CmpOgt, ext, fn.Params[0])
	sel := b.Select(cond, fn.Params[0], ext)
	b.Ret(b.FAdd(sel, b.SIToFP(fn.Params[2], core.F64)))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatal(err)
	}
	asm, err := EmitModuleWithOptions(mir, EmitOptions{Verify: machine.VerifyFull, Syntax: SyntaxIntel})
	if err != nil {
		t.Fatalf("emit Intel: %v\n%s", err, mir)
	}
	mustContain(t, asm, "cvtss2sd", "ucomisd", "seta", "cvtsi2sd", "addsd", "xmm")
	mir2, err := LowerModule(m)
	if err != nil {
		t.Fatal(err)
	}
	att, err := EmitModuleWithOptions(mir2, EmitOptions{Verify: machine.VerifyFull, Syntax: SyntaxATT})
	if err != nil {
		t.Fatalf("emit AT&T: %v", err)
	}
	mustContain(t, att, "cvtss2sd %xmm", "ucomisd %xmm", "seta %al", "cvtsi2sd", "addsd %xmm")
}

func TestEmitX64SharesReturnEpilogue(t *testing.T) {
	m := core.NewModule("retfold", core.X86_64Windows())
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"a"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	slot := b.Alloca(core.I32, 4)
	b.Store(slot, fn.Params[0], 4, false)
	v := b.Load(slot, 4, false)
	cond := b.ICmp(core.CmpSgt, fn.Params[0], b.ConstInt(0, core.I32))
	tb := fn.NewBlock("then")
	eb := fn.NewBlock("else")
	b.CondBr(cond, tb, eb)
	b.SetBlock(tb)
	b.Ret(v)
	b.SetBlock(eb)
	b.Ret(b.Add(v, b.ConstInt(1, core.I32)))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	rets := 0
	for _, ln := range strings.Split(asm, "\n") {
		if strings.TrimSpace(ln) == "ret" {
			rets++
		}
	}
	if rets != 1 {
		t.Fatalf("expected one shared epilogue ret, got %d:\n%s", rets, asm)
	}
	if strings.Contains(asm, "phi") {
		t.Fatalf("phi survived emission:\n%s", asm)
	}
	mustContain(t, asm, "add rsp,", "jmp ")
}

func TestEmitX64BranchlessSelect(t *testing.T) {
	m := core.NewModule("selcmov", core.X86_64Windows())
	fn, err := m.NewFunction("f", core.FuncOf(core.I64, []*core.Type{core.I64, core.I64}, false), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	cond := b.ICmp(core.CmpSlt, fn.Params[0], fn.Params[1])
	b.Ret(b.Select(cond, fn.Params[0], fn.Params[1]))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	mustContain(t, asm, "cmp ", "cmovge ")
	if strings.Contains(asm, "mov r11") || strings.Contains(asm, "sel_else") || strings.Contains(asm, "sel_end") {
		t.Fatalf("select still emitted a branch:\n%s", asm)
	}
}

func TestEmitX64CmpSelectReusesImmediate(t *testing.T) {
	fn := &machine.Function{
		Name: "f",
		VRegs: []*machine.VReg{
			{ID: 0, Class: machine.GPR64, Bits: 32, Signed: true},
			{ID: 1, Class: machine.GPR64, Bits: 32, Signed: true},
		},
	}
	e := &asmEmitter{
		fn:    fn,
		color: map[int]int{0: RegRDX, 1: RegR8},
		abi:   newX64ABI(core.X86_64Windows()),
		frame: &x64Frame{saveOffsets: map[int]int64{}, allocaOffsets: map[*machine.Instr]int64{}},
	}
	in := &machine.Instr{
		Op: OpX64CmpSelect, Dst: 0, Cond: machine.CondGt, Width: 32,
		Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Args: []machine.Operand{
			machine.Reg(1), machine.Imm(512), machine.Imm(512), machine.Reg(1),
		},
	}
	if err := e.emitInstr(in); err != nil {
		t.Fatal(err)
	}
	asm := e.b.String()
	mustContain(t, asm, "mov edx, 512", "cmp r8d, edx", "cmovle rdx, r8")
	if strings.Contains(asm, "cmp r8d, 512") {
		t.Fatalf("compare did not reuse materialized immediate:\n%s", asm)
	}
	if strings.Index(asm, "mov edx, 512") > strings.Index(asm, "cmp r8d, edx") {
		t.Fatalf("immediate load must precede cmp using dst:\n%s", asm)
	}
}

func TestEmitX64FoldsLoadMultiplyIntoMemoryOperand(t *testing.T) {
	m := core.NewModule("loadmul", core.X86_64Windows())
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.PtrTo(core.I32), core.I32}, false), []string{"p", "i"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	val := b.Load(fn.Params[0], 4, false)
	mask := b.And(fn.Params[1], b.ConstInt(7, core.I32))
	b.Ret(b.Mul(val, mask))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	found := false
	for _, ln := range strings.Split(asm, "\n") {
		if strings.Contains(ln, "imul ") && strings.Contains(ln, "dword [") {
			found = true
		}
		if strings.Contains(ln, "movsxd ") && strings.Contains(ln, "dword [") {
			t.Fatalf("load feeding multiply was not folded:\n%s", asm)
		}
	}
	if !found {
		t.Fatalf("multiply did not use a memory operand:\n%s", asm)
	}
}

func TestEmitX64FoldsLoadCompareBranch(t *testing.T) {
	m := core.NewModule("loadcmp", core.X86_64Windows())
	g := m.NewGlobal("g", core.ArrayOf(core.I32, 4), 4)
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"key"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	base := b.GlobalAddr(g)
	ptr := b.GEP(base, b.ConstInt(0, core.I32), b.ConstInt(2, core.I32))
	val := b.Load(ptr, 4, false)
	tb := fn.NewBlock("then")
	eb := fn.NewBlock("else")
	b.CondBr(b.ICmp(core.CmpSlt, val, fn.Params[0]), tb, eb)
	b.SetBlock(tb)
	b.Ret(b.ConstInt(1, core.I32))
	b.SetBlock(eb)
	b.Ret(b.ConstInt(0, core.I32))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	found := false
	for _, ln := range strings.Split(asm, "\n") {
		if strings.Contains(ln, "cmp ") && strings.Contains(ln, "dword [rip+g+8]") {
			found = true
		}
	}
	if !found {
		t.Fatalf("load-compare-branch was not folded into cmp reg, [mem]:\n%s", asm)
	}
}

func TestEmitX64ShiftLeaMaskAndZeroTest(t *testing.T) {
	m := core.NewModule("encpeep", core.X86_64Windows())
	sh, err := m.NewFunction("sh", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	sb := core.NewBuilder(sh)
	sb.Ret(sb.Shl(sh.Params[0], sb.ConstInt(1, core.I32)))
	mask, err := m.NewFunction("mask", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	mb := core.NewBuilder(mask)
	mb.Ret(mb.And(mask.Params[0], mb.ConstInt(255, core.I32)))
	zero, err := m.NewFunction("zero", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	zb := core.NewBuilder(zero)
	tb := zero.NewBlock("then")
	eb := zero.NewBlock("else")
	zb.CondBr(zb.ICmp(core.CmpEq, zero.Params[0], zb.ConstInt(0, core.I32)), tb, eb)
	zb.SetBlock(tb)
	zb.Ret(zb.ConstInt(1, core.I32))
	zb.SetBlock(eb)
	zb.Ret(zb.ConstInt(2, core.I32))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	mustContain(t, asm, "lea ", "*2]", "movzx ", "test ")
	if strings.Contains(asm, "\tshl ") || strings.Contains(asm, "\tand ") {
		t.Fatalf("shift/mask were not selected to LEA/movzx:\n%s", asm)
	}
	if strings.Contains(asm, "\tcmp ") {
		t.Fatalf("zero comparison was not selected to test:\n%s", asm)
	}
}

func TestEmitX64CompareUsesDestinationByte(t *testing.T) {
	fn := &machine.Function{
		Name: "f",
		VRegs: []*machine.VReg{
			{ID: 0, Class: machine.GPR64, Bits: 32},
			{ID: 1, Class: machine.GPR64, Bits: 32},
			{ID: 2, Class: machine.GPR64, Bits: 32},
		},
	}
	e := &asmEmitter{
		fn:    fn,
		color: map[int]int{0: RegR8, 1: RegR9, 2: RegRDI},
		abi:   newX64ABI(core.X86_64Windows()),
		frame: &x64Frame{saveOffsets: map[int]int64{}, allocaOffsets: map[*machine.Instr]int64{}},
	}
	in := &machine.Instr{
		Op: machine.OpCmp, Dst: 0, Cond: machine.CondLt, Width: 32,
		Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Args: []machine.Operand{machine.Reg(1), machine.Reg(2)},
	}
	if err := e.emitInstr(in); err != nil {
		t.Fatal(err)
	}
	asm := e.b.String()
	if !strings.Contains(asm, "setl r8b") || !strings.Contains(asm, "movzx r8, r8b") {
		t.Fatalf("compare did not write the destination byte directly:\n%s", asm)
	}
	if strings.Contains(asm, " al") || strings.Contains(asm, "rax") {
		t.Fatalf("compare clobbered fixed AL/RAX instead of destination byte:\n%s", asm)
	}
}

func TestX64DropUnusedSignExtendBeforeLow32Consumer(t *testing.T) {
	fn := &machine.Function{Name: "f", Entry: 0}
	for i := 0; i < 3; i++ {
		fn.VRegs = append(fn.VRegs, &machine.VReg{ID: i, Class: machine.GPR64, Bits: 32, Signed: true})
	}
	b := fn.NewBlock("b0")
	b.Instrs = []*machine.Instr{
		{Op: machine.OpMul, Dst: 1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(0), machine.Reg(0)}},
		{Op: machine.OpAndImm, Dst: 2, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(1), machine.Imm(255)}},
		{Op: machine.OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(2)}},
	}
	if got := x64DropUnusedSignExtend(fn); got != 1 {
		t.Fatalf("changes = %d, want 1", got)
	}
	if fn.VRegs[1].Signed {
		t.Fatal("multiply result feeding a low-byte mask should drop sign extension")
	}
	if !fn.VRegs[2].Signed {
		t.Fatal("mask result returned to a 64-bit ABI register must keep sign extension")
	}
}

func TestX64DropUnusedSignExtendFromLoad(t *testing.T) {
	fn := &machine.Function{Name: "load", Entry: 0}
	fn.VRegs = []*machine.VReg{
		{ID: 0, Class: machine.GPR64, Bits: 64},
		{ID: 1, Class: machine.GPR64, Bits: 32, Signed: true},
		{ID: 2, Class: machine.GPR64, Bits: 32, Signed: true},
	}
	b := fn.NewBlock("b0")
	ld := &machine.Instr{
		Op: machine.OpLoad, Dst: 1, Width: 32, Signed: true,
		Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Args: []machine.Operand{machine.Reg(0)},
	}
	b.Instrs = []*machine.Instr{
		ld,
		{Op: machine.OpCmp, Dst: 2, Cond: machine.CondLt, Width: 32,
			Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(1), machine.Reg(1)}},
		{Op: machine.OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(2)}},
	}
	if got := x64DropUnusedSignExtend(fn); got != 1 {
		t.Fatalf("changes = %d, want 1", got)
	}
	if ld.Signed || fn.VRegs[1].Signed {
		t.Fatal("32-bit signed load used only by a 32-bit compare should drop sign extension")
	}
	// A narrow signed load changes the low 32-bit pattern, so it must stay
	// sign-extending even when consumers compare only 32 bits.
	fn2 := &machine.Function{Name: "load8", Entry: 0}
	fn2.VRegs = []*machine.VReg{
		{ID: 0, Class: machine.GPR64, Bits: 64},
		{ID: 1, Class: machine.GPR64, Bits: 32, Signed: true},
		{ID: 2, Class: machine.GPR64, Bits: 32, Signed: true},
	}
	b2 := fn2.NewBlock("b0")
	ld8 := &machine.Instr{
		Op: machine.OpLoad, Dst: 1, Width: 8, Signed: true,
		Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Args: []machine.Operand{machine.Reg(0)},
	}
	b2.Instrs = []*machine.Instr{
		ld8,
		{Op: machine.OpCmp, Dst: 2, Cond: machine.CondLt, Width: 32,
			Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(1), machine.Reg(1)}},
		{Op: machine.OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(2)}},
	}
	if got := x64DropUnusedSignExtend(fn2); got != 0 {
		t.Fatalf("narrow load changes = %d, want 0", got)
	}
	if !ld8.Signed {
		t.Fatal("narrow signed load must keep sign extension")
	}
}

func TestX64DropUnusedSignExtendThroughPhi(t *testing.T) {
	fn := &machine.Function{Name: "loop", Entry: 0}
	for i := 0; i < 3; i++ {
		fn.VRegs = append(fn.VRegs, &machine.VReg{ID: i, Class: machine.GPR64, Bits: 32, Signed: true})
	}
	b := fn.NewBlock("b0")
	phi := &machine.Instr{
		Op: machine.OpPhi, Dst: 0, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Phi: []machine.PhiIncoming{{Block: 0, Value: machine.Reg(1)}},
	}
	b.Instrs = []*machine.Instr{
		phi,
		{Op: machine.OpAddImm, Dst: 1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(0), machine.Imm(1)}},
		{Op: machine.OpCmp, Dst: 2, Cond: machine.CondLt, Width: 32,
			Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(0), machine.Reg(0)}},
		{Op: machine.OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Reg(2)}},
	}
	if got := x64DropUnusedSignExtend(fn); got != 1 {
		t.Fatalf("changes = %d, want 1", got)
	}
	if fn.VRegs[1].Signed {
		t.Fatal("increment feeding a low32-only loop phi should drop sign extension")
	}
}

func TestX64LeafAllowsExtraGPR(t *testing.T) {
	has := func(pal []int, want int) bool {
		for _, r := range pal {
			if r == want {
				return true
			}
		}
		return false
	}
	leaf := &machine.Function{Name: "leaf", Entry: 0}
	b := leaf.NewBlock("b0")
	b.Instrs = []*machine.Instr{{
		Op: machine.OpAddImm, Dst: 0, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Args: []machine.Operand{machine.Reg(1), machine.Imm(1)},
	}}
	pal := x64PaletteFor(leaf)
	for _, r := range []int{RegRAX, RegRCX, RegRDX} {
		if !has(pal, r) {
			t.Fatalf("simple leaf palette missing r%d: %v", r, pal)
		}
	}
	specs := x64AllocSpecsFor(leaf, core.X86_64Windows())
	hasExtra := false
	for _, s := range specs {
		if s.Class != machine.GPR64 {
			continue
		}
		for _, r := range s.Palette {
			if r == RegRAX {
				hasExtra = true
			}
		}
	}
	if !hasExtra {
		t.Fatal("leaf allocation specs do not include RAX")
	}
	varPal := x64PaletteFor(&machine.Function{Name: "var", Variadic: true})
	for _, r := range []int{RegRAX, RegRCX, RegRDX} {
		if has(varPal, r) {
			t.Fatalf("variadic palette unexpectedly includes r%d", r)
		}
	}
	oneOp := func(op machine.Op) []int {
		fn := &machine.Function{Name: "f", Entry: 0}
		blk := fn.NewBlock("b0")
		blk.Instrs = []*machine.Instr{{Op: op, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1}}
		return x64PaletteFor(fn)
	}
	for _, op := range []machine.Op{machine.OpCall, machine.OpVaStart, OpX64InlineAsm} {
		p := oneOp(op)
		for _, r := range []int{RegRAX, RegRCX, RegRDX} {
			if has(p, r) {
				t.Fatalf("%s palette unexpectedly includes r%d", op, r)
			}
		}
	}
	for _, op := range []machine.Op{machine.OpDiv, machine.OpRem} {
		p := oneOp(op)
		if has(p, RegRAX) || has(p, RegRDX) || !has(p, RegRCX) {
			t.Fatalf("%s palette = %v, want RCX only extra", op, p)
		}
	}
	p := oneOp(machine.OpAlloca)
	if has(p, RegRAX) || !has(p, RegRCX) || !has(p, RegRDX) {
		t.Fatalf("alloca palette = %v, want RCX/RDX extra", p)
	}
	for _, op := range []machine.Op{machine.OpShl, machine.OpShr, machine.OpSar} {
		p = oneOp(op)
		if !has(p, RegRAX) || has(p, RegRCX) || !has(p, RegRDX) {
			t.Fatalf("%s palette = %v, want RAX/RDX extra", op, p)
		}
	}
}

func TestEmitX64SmallI32ImmediateUses32BitMove(t *testing.T) {
	newEmitter := func(reg int) *asmEmitter {
		fn := &machine.Function{
			Name: "f",
			VRegs: []*machine.VReg{
				{ID: 0, Class: machine.GPR64, Bits: 32, Signed: true},
			},
		}
		return &asmEmitter{
			fn:    fn,
			color: map[int]int{0: reg},
			abi:   newX64ABI(core.X86_64Windows()),
			frame: &x64Frame{saveOffsets: map[int]int64{}, allocaOffsets: map[*machine.Instr]int64{}},
		}
	}
	emitLi := func(reg int, imm int64) string {
		e := newEmitter(reg)
		in := &machine.Instr{
			Op: machine.OpLi, Dst: 0, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{machine.Imm(imm)},
		}
		if err := e.emitInstr(in); err != nil {
			t.Fatal(err)
		}
		return e.b.String()
	}
	if asm := emitLi(RegRDX, 512); !strings.Contains(asm, "mov edx, 512") {
		t.Fatalf("legacy register non-negative i32 constant should use 32-bit mov:\n%s", asm)
	}
	if asm := emitLi(RegR9, 512); !strings.Contains(asm, "mov r9, 512") || strings.Contains(asm, "mov r9d") {
		t.Fatalf("high register constant should keep 64-bit textual form:\n%s", asm)
	}
	if asm := emitLi(RegRDX, -1); !strings.Contains(asm, "mov rdx, -1") {
		t.Fatalf("negative i32 constant must sign-extend with 64-bit mov:\n%s", asm)
	}
}

func TestEmitX64AddImmByteMask(t *testing.T) {
	newEmitter := func(dst, src int) *asmEmitter {
		fn := &machine.Function{
			Name: "f",
			VRegs: []*machine.VReg{
				{ID: 0, Class: machine.GPR64, Bits: 32, Signed: true},
				{ID: 1, Class: machine.GPR64, Bits: 32, Signed: true},
			},
		}
		return &asmEmitter{
			fn:    fn,
			color: map[int]int{0: dst, 1: src},
			abi:   newX64ABI(core.X86_64Windows()),
			frame: &x64Frame{saveOffsets: map[int]int64{}, allocaOffsets: map[*machine.Instr]int64{}},
		}
	}
	in := &machine.Instr{
		Op: OpX64AddImmMask8, Dst: 0, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Args: []machine.Operand{machine.Reg(1), machine.Imm(11)},
	}
	e := newEmitter(RegR8, RegR8)
	if err := e.emitInstr(in); err != nil {
		t.Fatal(err)
	}
	asm := e.b.String()
	if !strings.Contains(asm, "add r8b, 11") || !strings.Contains(asm, "movzx r8d, r8b") {
		t.Fatalf("aliased add/mask did not use byte add:\n%s", asm)
	}
	if strings.Contains(asm, "lea ") {
		t.Fatalf("aliased add/mask should not emit lea:\n%s", asm)
	}
	e = newEmitter(RegR9, RegR8)
	if err := e.emitInstr(in); err != nil {
		t.Fatal(err)
	}
	asm = e.b.String()
	if !strings.Contains(asm, "lea r9d, [r8+11]") || !strings.Contains(asm, "movzx r9d, r9b") {
		t.Fatalf("non-aliased add/mask did not use lea form:\n%s", asm)
	}
}

func TestEmitX64AndMaskSkipsRedundantSignExtend(t *testing.T) {
	newEmitter := func() *asmEmitter {
		fn := &machine.Function{
			Name: "f",
			VRegs: []*machine.VReg{
				{ID: 0, Class: machine.GPR64, Bits: 32, Signed: true},
				{ID: 1, Class: machine.GPR64, Bits: 32, Signed: true},
			},
		}
		return &asmEmitter{
			fn:    fn,
			color: map[int]int{0: RegR8, 1: RegR9},
			abi:   newX64ABI(core.X86_64Windows()),
			frame: &x64Frame{saveOffsets: map[int]int64{}, allocaOffsets: map[*machine.Instr]int64{}},
		}
	}
	in := &machine.Instr{
		Op: machine.OpAndImm, Dst: 0, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Args: []machine.Operand{machine.Reg(1), machine.Imm(7)},
	}
	e := newEmitter()
	if err := e.emitInstr(in); err != nil {
		t.Fatal(err)
	}
	asm := e.b.String()
	if !strings.Contains(asm, "and r8d, 7") || strings.Contains(asm, "movsxd") {
		t.Fatalf("non-negative mask should not sign-extend:\n%s", asm)
	}
	// A mask with bit 31 set can still yield a negative i32, so the canonical
	// signed representation requires movsxd.
	in.Args[1] = machine.Imm(-2147483648)
	e = newEmitter()
	if err := e.emitInstr(in); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(e.b.String(), "movsxd r8, r8d") {
		t.Fatalf("mask with bit 31 set must keep movsxd:\n%s", e.b.String())
	}
}

func TestEmitX64CommutativeBinaryAliasesSecondSource(t *testing.T) {
	fn := &machine.Function{
		Name: "f",
		VRegs: []*machine.VReg{
			{ID: 0, Class: machine.GPR64, Bits: 32, Signed: true},
			{ID: 1, Class: machine.GPR64, Bits: 32, Signed: true},
			{ID: 2, Class: machine.GPR64, Bits: 32, Signed: true},
		},
	}
	e := &asmEmitter{
		fn:    fn,
		color: map[int]int{0: RegR8, 1: RegR9, 2: RegR8},
		abi:   newX64ABI(core.X86_64Windows()),
		frame: &x64Frame{saveOffsets: map[int]int64{}, allocaOffsets: map[*machine.Instr]int64{}},
	}
	in := &machine.Instr{
		Op: machine.OpMul, Dst: 0, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Args: []machine.Operand{machine.Reg(1), machine.Reg(2)},
	}
	if err := e.emitInstr(in); err != nil {
		t.Fatal(err)
	}
	asm := e.b.String()
	if !strings.Contains(asm, "imul r8d, r9d") || !strings.Contains(asm, "movsxd r8, r8d") {
		t.Fatalf("commutative alias did not emit direct imul:\n%s", asm)
	}
	if strings.Contains(asm, "mov ") || strings.Contains(asm, "r10") {
		t.Fatalf("commutative alias unnecessarily used a move/scratch:\n%s", asm)
	}
}

func TestEmitX64FoldsMultiplyImmediate(t *testing.T) {
	m := core.NewModule("mulimm", core.X86_64Windows())
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.Mul(fn.Params[0], b.ConstInt(37, core.I32)))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	mustContain(t, asm, "imul ", ", 37")
}

func TestEmitX64FoldsCompareChainToBitTest(t *testing.T) {
	m := core.NewModule("cmpchain", core.X86_64Windows())
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	x := fn.Params[0]
	thenBlk := fn.NewBlock("then")
	blk2 := fn.NewBlock("b2")
	blk3 := fn.NewBlock("b3")
	blk4 := fn.NewBlock("b4")
	fallback := fn.NewBlock("fallback")
	b.CondBr(b.ICmp(core.CmpEq, x, b.ConstInt(10, core.I32)), thenBlk, blk2)
	b.SetBlock(blk2)
	b.CondBr(b.ICmp(core.CmpEq, x, b.ConstInt(20, core.I32)), thenBlk, blk3)
	b.SetBlock(blk3)
	b.CondBr(b.ICmp(core.CmpEq, x, b.ConstInt(30, core.I32)), thenBlk, blk4)
	b.SetBlock(blk4)
	b.CondBr(b.ICmp(core.CmpEq, x, b.ConstInt(40, core.I32)), thenBlk, fallback)
	b.SetBlock(thenBlk)
	b.Ret(b.ConstInt(7, core.I32))
	b.SetBlock(fallback)
	b.Ret(b.ConstInt(0, core.I32))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	mustContain(t, asm, "bt ", "ja ")
	if !strings.Contains(asm, "jc ") && !strings.Contains(asm, "jnc ") {
		t.Fatalf("bit-test branch missing from assembly:\n%s", asm)
	}
}

func TestEmitX64FoldsStoreImmediate(t *testing.T) {
	m := core.NewModule("storeimm", core.X86_64Windows())
	g := m.NewGlobal("g", core.I32, 4)
	fn, err := m.NewFunction("s", core.FuncOf(core.VoidType, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Store(b.GlobalAddr(g), b.ConstInt(42, core.I32), 4, false)
	b.Ret(nil)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	mustContain(t, asm, "mov dword [rip+g], 42")
}

func TestEmitX64FoldsScaledIndexAddress(t *testing.T) {
	m := core.NewModule("sib", core.X86_64Windows())
	g := m.NewGlobal("g", core.ArrayOf(core.I32, 16), 4)
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"i"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	base := b.GlobalAddr(g)
	ptr := b.GEP(base, b.ConstInt(0, core.I32), fn.Params[0])
	b.Ret(b.Load(ptr, 4, false))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	mustContain(t, asm, "*4]")
	if strings.Contains(asm, "shl ") {
		t.Fatalf("scaled index was not folded into LEA:\n%s", asm)
	}
}

func TestEmitX64UsesLeaForAddImmediate(t *testing.T) {
	m := core.NewModule("leaaddimm", core.X86_64Windows())
	fn, err := m.NewFunction("inc", core.FuncOf(core.I64, []*core.Type{core.I64}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.Add(fn.Params[0], b.ConstInt(9, core.I64)))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	mustContain(t, asm, "add ", " 9\n")
	if strings.Contains(asm, "\tlea ") {
		t.Fatalf("aliased addimm should use two-address add:\n%s", asm)
	}
}

func TestEmitX64GEBPointerTypeBoundary(t *testing.T) {
	// Dynamic GEP arithmetic goes through untyped address temporaries; the
	// final pointer value must stay a pointer-typed vreg so shared copy
	// propagation cannot feed an integer temp to a pointer call argument.
	m := core.NewModule("gepptr", core.X86_64Windows())
	if _, err := m.NewDeclaration("use", core.FuncOf(core.I32, []*core.Type{core.PtrTo(core.I32)}, false)); err != nil {
		t.Fatal(err)
	}
	var use *core.Function
	for _, f := range m.Functions {
		if f != nil && f.Name == "use" {
			use = f
		}
	}
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.PtrTo(core.I32), core.I32}, false), []string{"p", "i"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	ptr := b.GEP(fn.Params[0], fn.Params[1])
	b.Ret(b.Call(use, ptr))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	mustContain(t, asm, "call use", "ret")
}

func TestEmitX64FoldsAddressOffsetsAndCompareImmediates(t *testing.T) {
	m := core.NewModule("foldtarget", core.X86_64Windows())
	g := m.NewGlobal("g", core.ArrayOf(core.I32, 4), 4)
	f, err := m.NewFunction("f", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	fb := core.NewBuilder(f)
	base := fb.GlobalAddr(g)
	ptr := fb.GEP(base, fb.ConstInt(0, core.I32), fb.ConstInt(2, core.I32))
	fb.Ret(fb.Load(ptr, 4, false))

	h, err := m.NewFunction("h", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	hb := core.NewBuilder(h)
	tb := h.NewBlock("then")
	eb := h.NewBlock("else")
	hb.CondBr(hb.ICmp(core.CmpEq, h.Params[0], hb.ConstInt(42, core.I32)), tb, eb)
	hb.SetBlock(tb)
	hb.Ret(hb.ConstInt(7, core.I32))
	hb.SetBlock(eb)
	hb.Ret(h.Params[0])

	s, err := m.NewFunction("s", core.FuncOf(core.VoidType, []*core.Type{core.I32}, false), []string{"v"})
	if err != nil {
		t.Fatal(err)
	}
	sb := core.NewBuilder(s)
	sbase := sb.GlobalAddr(g)
	sptr := sb.GEP(sbase, sb.ConstInt(0, core.I32), sb.ConstInt(1, core.I32))
	sb.Store(sptr, s.Params[0], 4, false)
	sb.Ret(nil)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	mustContain(t, asm, "dword [rip+g+8]", "mov [rip+g+4], r", "cmp r", ", 42")
}

func TestEmitX64Casts(t *testing.T) {
	m := core.NewModule("casts", core.X86_64Windows())
	fn, err := m.NewFunction("f", core.FuncOf(core.I64, []*core.Type{core.I32}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	z := b.ZExt(fn.Params[0], core.I64)
	s := b.SExt(fn.Params[0], core.I64)
	b.Ret(b.Add(z, s))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	// The i32 parameter is represented in a 64-bit register; ZExt/SExt widen
	// via a 32-bit move / movsxd respectively.
	mustContain(t, asm, "movsxd", "ret")
}

func TestEmitX64SysVVariadic(t *testing.T) {
	// SysV64 variadic functions save GP/SSE argument registers into a frame
	// register-save area, initialize a 24-byte va_list struct with the fixed
	// parameter offsets, and pass the vector-register count in AL at calls.
	vm := core.NewModule("varsysv", core.X86_64Linux())
	vfn, err := vm.NewFunction("v", core.FuncOf(core.I64, []*core.Type{core.I32, core.F64}, true), []string{"n", "d"})
	if err != nil {
		t.Fatal(err)
	}
	vb := core.NewBuilder(vfn)
	p := vb.VaStart()
	if p == nil {
		t.Fatalf("va_start: %v", vb.Err())
	}
	vb.Ret(vb.PtrToInt(p, core.I64))
	ext, err := vm.NewDeclaration("ext", core.FuncOf(core.I64, []*core.Type{core.I32}, true))
	if err != nil {
		t.Fatal(err)
	}
	cv, err := vm.NewFunction("caller", core.FuncOf(core.I64, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	cb := core.NewBuilder(cv)
	cb.Ret(cb.Call(ext, cb.ConstInt(0, core.I32), cb.ConstFloat(1.5, core.F64)))
	if err := vm.Verify(); err != nil {
		t.Fatal(err)
	}
	mir, err := LowerModule(vm)
	if err != nil {
		t.Fatalf("lower variadic: %v", err)
	}
	att, err := EmitModuleWithOptions(mir, EmitOptions{Verify: machine.VerifyFull, Syntax: SyntaxATT})
	if err != nil {
		t.Fatalf("emit AT&T: %v", err)
	}
	mustContain(t, att, "movzbl %al, %r10d", "testl %r10d, %r10d", "movq %rdi,", "movdqu %xmm0,",
		"movl $8,", "movl $64,", "leaq", "movl $1, %eax", "call ext")
	mir2, err := LowerModule(vm)
	if err != nil {
		t.Fatalf("lower variadic intel: %v", err)
	}
	intel, err := EmitModuleWithOptions(mir2, EmitOptions{Verify: machine.VerifyFull, Syntax: SyntaxIntel})
	if err != nil {
		t.Fatalf("emit Intel: %v", err)
	}
	mustContain(t, intel, "movzx r10d, al", "test r10d, r10d", "movdqu [rsp+", "mov dword [",
		"mov eax, 1", "call ext")
}

func TestEmitX64FoldsWrapperTailCall(t *testing.T) {
	m := core.NewModule("tailcall", core.X86_64Windows())
	ext, err := m.NewDeclaration("ext", core.FuncOf(core.I32, nil, false))
	if err != nil {
		t.Fatal(err)
	}
	bm, err := m.NewFunction("bench_main", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	bb := core.NewBuilder(bm)
	bb.Ret(bb.ConstInt(7, core.I32))
	main, err := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	mb := core.NewBuilder(main)
	mb.Ret(mb.Call(bm))
	w, err := m.NewFunction("w", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	wb := core.NewBuilder(w)
	wb.Ret(wb.Call(ext))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	if !strings.Contains(asm, "main:\nbench_main:\n") {
		t.Fatalf("internal wrapper was not aliased to its callee:\n%s", asm)
	}
	if strings.Contains(asm, "jmp bench_main") || strings.Contains(asm, "call bench_main") {
		t.Fatalf("aliased wrapper still emits a jump/call body:\n%s", asm)
	}
	if !strings.Contains(asm, "call ext") {
		t.Fatalf("external wrapper must keep its call:\n%s", asm)
	}
	if !strings.Contains(asm, "main:") || !strings.Contains(asm, "w:") {
		t.Fatalf("wrapper symbols missing:\n%s", asm)
	}
}

func TestEmitX64TailCallWithArguments(t *testing.T) {
	m := core.NewModule("tailargs", core.X86_64Windows())
	g, err := m.NewFunction("g", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	gb := core.NewBuilder(g)
	gb.Ret(gb.Add(g.Params[0], gb.ConstInt(1, core.I32)))
	f, err := m.NewFunction("f", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	fb := core.NewBuilder(f)
	fb.Ret(fb.Call(g, fb.ConstInt(41, core.I32)))
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	asm := emitX64(t, m)
	if !strings.Contains(asm, "jmp g\n") || !strings.Contains(asm, "\tmov ecx, 41\n") {
		t.Fatalf("argument tail call was not emitted:\n%s", asm)
	}
	if strings.Contains(asm, "call g") || strings.Contains(asm, "sub rsp") {
		t.Fatalf("argument tail call kept call/frame sequence:\n%s", asm)
	}
}

func TestEmitX64UnsupportedOpIsExplicit(t *testing.T) {
	// OpMulhu is not produced by x64 lowering, so emitting it must be an
	// explicit error rather than a silently wrong encoding.
	e := &asmEmitter{
		fn:    &machine.Function{Name: "f"},
		color: map[int]int{},
		abi:   newX64ABI(core.X86_64Windows()),
		frame: &x64Frame{saveOffsets: map[int]int64{}, allocaOffsets: map[*machine.Instr]int64{}},
	}
	in := &machine.Instr{Op: machine.OpMulhu, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Args: []machine.Operand{machine.Reg(1), machine.Reg(2)}}
	err := e.emitInstr(in)
	if err == nil || !strings.Contains(err.Error(), "unsupported machine op") {
		t.Fatalf("expected explicit unsupported-op error, got %v", err)
	}
}
