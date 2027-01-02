package riscv

import (
	"strings"
	"testing"

	"goc/core"
	"goc/core/emit"
	"goc/core/machine"
)

func buildEmitContractModule(t *testing.T) *core.Module {
	t.Helper()
	m := core.NewModule("emit_contract", core.RV32())
	g := m.NewGlobal("g", core.I32, 4)
	gp := m.NewGlobal("gp", core.PtrTo(core.I32), 4)
	gp.Init = &core.Value{
		Kind:   core.VGlobal,
		Type:   core.PtrTo(core.I32),
		Global: g,
	}

	helper, err := m.NewFunction("helper", core.FuncOf(core.I32, []*core.Type{core.I32, core.I32}, false), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	helper.Internal = true
	bh := core.NewBuilder(helper)
	bh.Ret(bh.Add(helper.Params[0], helper.Params[1]))

	if _, err := m.NewDeclaration("ext", core.FuncOf(core.I32, nil, false)); err != nil {
		t.Fatal(err)
	}
	ext := m.Functions[len(m.Functions)-1]

	main, err := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	bm := core.NewBuilder(main)
	thenBlk := main.NewBlock("then")
	elseBlk := main.NewBlock("else")
	two := bm.ConstInt(2, core.I32)
	three := bm.ConstInt(3, core.I32)
	h := bm.Call(helper, two, three)
	e := bm.Call(ext)
	sum := bm.Add(h, e)
	cond := bm.ICmp(core.CmpSlt, sum, bm.ConstInt(100, core.I32))
	bm.CondBr(cond, thenBlk, elseBlk)
	bm.SetBlock(thenBlk)
	bm.Ret(sum)
	bm.SetBlock(elseBlk)
	bm.Ret(bm.ConstInt(0, core.I32))
	if err := m.Verify(); err != nil {
		t.Fatalf("core verify: %v", err)
	}
	return m
}

func TestRV32EmitterContractAssemblyArtifact(t *testing.T) {
	coreMod := buildEmitContractModule(t)
	mir, err := LowerModule(coreMod)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	em := NewEmitter()
	caps := em.Capabilities()
	if em.Target() != TargetName || !caps.Assembly || caps.Object || !caps.RuntimeHelpers {
		t.Fatalf("emitter target/caps = %s %+v", em.Target(), caps)
	}
	art, err := emit.Run(em, emit.Request{
		Output:  emit.OutputAssembly,
		Machine: mir,
		Verify:  machine.VerifyFull,
	})
	if err != nil {
		t.Fatalf("emit.Run: %v", err)
	}
	if art.Output != emit.OutputAssembly || art.AssemblyDialect != emit.DialectGAS || art.Target != TargetName {
		t.Fatalf("artifact header = %+v", art)
	}
	if !strings.Contains(art.Text, "main:") || !strings.Contains(art.Text, "call helper") || !strings.Contains(art.Text, "call ext") {
		t.Fatalf("assembly missing expected labels/calls:\n%s", art.Text)
	}
	if len(art.Sections) < 2 || art.Sections[0].Name != ".data" || art.Sections[1].Name != ".text" {
		t.Fatalf("sections = %+v", art.Sections)
	}

	syms := map[string]emit.Symbol{}
	for _, s := range art.Symbols {
		syms[s.Name] = s
	}
	if s, ok := syms["main"]; !ok || s.Kind != emit.SymbolFunction || s.Visibility != emit.VisibilityExternal || !s.Entry || s.Section != ".text" {
		t.Fatalf("main symbol = %+v", s)
	}
	if s, ok := syms["helper"]; !ok || s.Visibility != emit.VisibilityInternal || !s.Entry {
		t.Fatalf("helper symbol = %+v", s)
	}
	if s, ok := syms["ext"]; !ok || s.Visibility != emit.VisibilityImport || s.Section != "" {
		t.Fatalf("ext import symbol = %+v", s)
	}
	if s, ok := syms["g"]; !ok || s.Kind != emit.SymbolObject || s.Section != ".data" || s.Visibility != emit.VisibilityExternal {
		t.Fatalf("g symbol = %+v", s)
	}
	if s, ok := syms["gp"]; !ok || s.Kind != emit.SymbolObject || s.Section != ".data" || s.Size != 4 {
		t.Fatalf("gp symbol = %+v", s)
	}

	foundDataReloc := false
	for _, r := range art.Relocations {
		if r.Section == ".data" && r.Symbol == "g" && r.Kind == "riscv_abs32" && r.Width == 32 && r.Offset == 0 {
			foundDataReloc = true
		}
	}
	if !foundDataReloc {
		t.Fatalf("missing data relocation to g: %+v", art.Relocations)
	}
	calls := map[string]emit.CallSite{}
	for _, c := range art.Calls {
		calls[c.Target] = c
	}
	if c, ok := calls["helper"]; !ok || c.Indirect || c.Function != "main" || c.Section != ".text" || c.Offset != -1 {
		t.Fatalf("helper call = %+v", c)
	}
	if c, ok := calls["ext"]; !ok || c.Indirect || c.Function != "main" {
		t.Fatalf("ext call = %+v", c)
	}
	if art.Branches.Mode != emit.RelaxAssembler || art.Branches.ShortBranches {
		t.Fatalf("branch relaxation = %+v", art.Branches)
	}
	if len(art.Branches.Fixups) == 0 {
		t.Fatalf("expected branch fixups")
	}
	for _, br := range art.Branches.Fixups {
		if br.Function != "main" || br.Section != ".text" || br.Offset != -1 || !strings.HasPrefix(br.Target, ".Lmain_b") {
			t.Fatalf("branch fixup = %+v", br)
		}
	}
	if len(art.Constants) != 0 {
		t.Fatalf("RV32 should not report a constant pool: %+v", art.Constants)
	}
}

func TestRV32EmitterContractLimitsAndRuntimeHelpers(t *testing.T) {
	coreMod := buildEmitContractModule(t)
	mir, err := LowerModule(coreMod)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	em := NewEmitter()

	// Assembly with a core module or object output are explicit errors.
	if _, err := em.Emit(emit.Request{Output: emit.OutputAssembly, Core: coreMod}); err == nil || !strings.Contains(err.Error(), "MachineIR only") {
		t.Fatalf("core input error = %v", err)
	}
	if _, err := em.Emit(emit.Request{Output: emit.OutputObject, Machine: mir}); err == nil || !strings.Contains(err.Error(), "object output is not implemented") {
		t.Fatalf("object output error = %v", err)
	}
	if _, err := emit.Run(em, emit.Request{Output: emit.OutputObject, Machine: mir}); err == nil || !strings.Contains(err.Error(), "object output is not supported") {
		t.Fatalf("Run object error = %v", err)
	}
	if _, err := em.Emit(emit.Request{Output: emit.OutputAssembly, Machine: mir, TargetOptions: "bad"}); err == nil || !strings.Contains(err.Error(), "TargetOptions") {
		t.Fatalf("bad target options error = %v", err)
	}

	// A module that uses 64-bit division references the appended runtime
	// helper, which must appear as a defined Runtime symbol and call site.
	m2 := core.NewModule("emit_runtime", core.RV32())
	fn, err := m2.NewFunction("div64", core.FuncOf(core.I64, []*core.Type{core.I64, core.I64}, false), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.UDiv(fn.Params[0], fn.Params[1]))
	main, err := m2.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b2 := core.NewBuilder(main)
	r := b2.Call(fn, b2.ConstInt(100, core.I64), b2.ConstInt(7, core.I64))
	b2.Ret(b2.Trunc(r, core.I32))
	if err := m2.Verify(); err != nil {
		t.Fatalf("runtime core verify: %v", err)
	}
	mir2, err := LowerModule(m2)
	if err != nil {
		t.Fatalf("runtime lower: %v", err)
	}
	art, err := em.Emit(emit.Request{Output: emit.OutputAssembly, Machine: mir2, Verify: machine.VerifyFull})
	if err != nil {
		t.Fatalf("runtime emit: %v", err)
	}
	foundSym, foundCall, foundReloc := false, false, false
	for _, s := range art.Symbols {
		if s.Name == "__goc_udivdi3" && s.Runtime && s.Section == ".text" && s.Kind == emit.SymbolFunction {
			foundSym = true
		}
	}
	for _, c := range art.Calls {
		if c.Target == "__goc_udivdi3" && c.Runtime {
			foundCall = true
		}
	}
	for _, r := range art.Relocations {
		if r.Symbol == "__goc_udivdi3" && r.Kind == "riscv_call" && r.PCRelative {
			foundReloc = true
		}
	}
	if !foundSym || !foundCall || !foundReloc {
		t.Fatalf("runtime metadata sym=%v call=%v reloc=%v\nsymbols=%+v\ncalls=%+v\nrelocs=%+v",
			foundSym, foundCall, foundReloc, art.Symbols, art.Calls, art.Relocations)
	}
}
