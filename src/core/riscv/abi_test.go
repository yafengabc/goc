package riscv

import (
	"strings"
	"testing"

	"goc/core"
)

func TestRV32ABIAndLegalizerQueries(t *testing.T) {
	tl := NewTargetLowering()
	if tl.TargetName() != TargetName {
		t.Fatalf("target name = %q", tl.TargetName())
	}
	layout := tl.DataLayout()
	if layout == nil || layout.PointerBits != 32 || layout.WordBits() != 32 {
		t.Fatalf("layout = %+v", layout)
	}
	abi := tl.ABI()
	if abi.Name() != "ilp32" || abi.Layout() != layout {
		t.Fatalf("abi = %s layout=%p", abi.Name(), abi.Layout())
	}
	if abi.StackAlign() != 16 || abi.WordBytes() != 4 || abi.ShadowBytes() != 0 {
		t.Fatalf("stack/word/shadow = %d/%d/%d", abi.StackAlign(), abi.WordBytes(), abi.ShadowBytes())
	}
	has := func(regs []int, r int) bool {
		for _, x := range regs {
			if x == r {
				return true
			}
		}
		return false
	}
	if !has(abi.IntArgRegs(), RegA0) || len(abi.IntArgRegs()) != 8 {
		t.Fatalf("arg regs = %v", abi.IntArgRegs())
	}
	if len(abi.ReturnRegs()) != 2 || abi.ReturnRegs()[0] != RegA0 || abi.ReturnRegs()[1] != RegA0+1 {
		t.Fatalf("return regs = %v", abi.ReturnRegs())
	}
	if !has(abi.CalleeSaved(), RegS0) || !has(abi.CalleeSaved(), RegS11) || has(abi.CalleeSaved(), RegA0) {
		t.Fatalf("callee saved = %v", abi.CalleeSaved())
	}
	if !has(abi.CallerSaved(), RegRA) || !has(abi.CallerSaved(), RegT0) || !has(abi.CallerSaved(), RegA7) || has(abi.CallerSaved(), RegS0) {
		t.Fatalf("caller saved = %v", abi.CallerSaved())
	}
	if len(abi.CallClobber()) != len(abi.CallerSaved()) {
		t.Fatalf("call clobber = %v", abi.CallClobber())
	}
	addr := abi.Addressing()
	if addr.PointerBits != 32 || !addr.SymbolAbsolute || addr.MaxImmBits != 12 {
		t.Fatalf("addressing = %+v", addr)
	}

	lt, err := tl.LegalizeType(core.U64)
	if err != nil || lt.Kind != core.LegalPair || lt.WordCount() != 2 {
		t.Fatalf("u64 legalize = %+v, %v", lt, err)
	}
	if lt, err := tl.LegalizeType(core.F32); err != nil || lt.Kind != core.LegalScalar || lt.Bits != 32 {
		t.Fatalf("f32 legalize = %+v, %v", lt, err)
	}
	if lt, err := tl.LegalizeType(core.F64); err != nil || lt.Kind != core.LegalPair || lt.WordCount() != 2 {
		t.Fatalf("f64 legalize = %+v, %v", lt, err)
	}
	if _, err := tl.LegalizeType(core.F128); err == nil || !strings.Contains(err.Error(), "RV32 MIR") {
		t.Fatalf("f128 error = %v", err)
	}
}

func TestRV32SignatureLocationsAndDiagnostics(t *testing.T) {
	tl := NewTargetLowering()
	ft := core.FuncOf(core.I64, []*core.Type{
		core.I32, core.I64, core.I32, core.I32, core.I32, core.I32, core.I32, core.I32,
	}, true)
	sig, err := tl.LowerSignature(ft)
	if err != nil {
		t.Fatalf("lower signature: %v", err)
	}
	if !sig.Variadic || sig.Result.Kind != core.LegalPair || len(sig.ResultLocations) != 2 {
		t.Fatalf("result = %+v variadic=%v", sig.Result, sig.Variadic)
	}
	if sig.ResultLocations[0].Reg != RegA0 || sig.ResultLocations[1].Reg != RegA0+1 {
		t.Fatalf("result locations = %+v", sig.ResultLocations)
	}
	if len(sig.Params) != 8 || len(sig.Params[1].Locations) != 2 ||
		sig.Params[1].Locations[0].Reg != RegA0+1 || sig.Params[1].Locations[1].Reg != RegA0+2 {
		t.Fatalf("pair param (consecutive registers) = %+v", sig.Params)
	}
	last := sig.Params[7].Locations
	if len(last) != 1 || last[0].Kind != core.ABILocationStack || last[0].StackOffset != 0 {
		t.Fatalf("stack param = %+v", last)
	}
	if sig.StackBytes != 16 {
		t.Fatalf("stack bytes = %d", sig.StackBytes)
	}

	st := core.StructOf("pair", core.Field{Name: "a", Type: core.I32}, core.Field{Name: "b", Type: core.I32})
	if _, err := tl.LowerSignature(core.FuncOf(core.VoidType, []*core.Type{st}, false)); err == nil || !strings.Contains(err.Error(), "byval") {
		t.Fatalf("aggregate param diagnostic = %v", err)
	}
	if _, err := tl.LowerSignature(core.FuncOf(st, nil, false)); err == nil || !strings.Contains(err.Error(), "sret") {
		t.Fatalf("aggregate return diagnostic = %v", err)
	}
	if sig, err := tl.LowerSignature(core.FuncOf(core.F32, nil, false)); err != nil || sig.Result.Kind != core.LegalScalar || sig.Result.Bits != 32 {
		t.Fatalf("f32 signature = %+v, %v", sig, err)
	}
	if sig, err := tl.LowerSignature(core.FuncOf(core.F64, nil, false)); err != nil || sig.Result.Kind != core.LegalPair || len(sig.ResultLocations) != 2 {
		t.Fatalf("f64 signature = %+v, %v", sig, err)
	}
	if _, err := tl.LowerSignature(core.FuncOf(core.F128, nil, false)); err == nil || !strings.Contains(err.Error(), "RV32 MIR") {
		t.Fatalf("f128 diagnostic = %v", err)
	}
}

func TestRV32LowerModuleUsesProjectedTargetLayout(t *testing.T) {
	m := core.NewModule("proj", core.RV32())
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.Add(fn.Params[0], b.ConstInt(1, core.I32)))
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	if mir.Info == nil || mir.Info.Name != TargetName || mir.Info.DataLayout() != m.Target {
		t.Fatalf("module target info = %+v", mir.Info)
	}
	if mir.Info.PointerBits() != 32 || mir.Info.WordBits() != 32 {
		t.Fatalf("projected widths = %d/%d", mir.Info.PointerBits(), mir.Info.WordBits())
	}
}
