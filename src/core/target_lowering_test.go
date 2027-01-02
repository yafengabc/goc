package core

import (
	"strings"
	"testing"
)

func testABI(layout *TargetInfo, name string, argRegs, retRegs []int, shadow int64) *ABIInfo {
	return NewABIInfo(ABIConfig{
		Name:        name,
		Layout:      layout,
		IntArgRegs:  argRegs,
		ReturnRegs:  retRegs,
		CallerSaved: []int{1, 2, 3},
		CalleeSaved: []int{4, 5},
		CallClobber: []int{1, 2, 3},
		ShadowBytes: shadow,
		Addressing:  AddressingModel{PointerBits: layout.PointerBits, SymbolAbsolute: true, MaxImmBits: 12},
	})
}

func TestTargetInfoWordBits(t *testing.T) {
	if got := RV32().WordBits(); got != 32 {
		t.Fatalf("RV32 WordBits = %d", got)
	}
	if got := X86_64Windows().WordBits(); got != 64 {
		t.Fatalf("x64 WordBits = %d", got)
	}
	var nilTI *TargetInfo
	if got := nilTI.WordBits(); got != 32 {
		t.Fatalf("nil WordBits = %d", got)
	}
}

func TestLoweringLegalizeType(t *testing.T) {
	rvLayout := RV32()
	rv := NewLowering(LoweringConfig{
		TargetName: "riscv32", DiagName: "RV32 MIR", Layout: rvLayout,
		ABI: testABI(rvLayout, "ilp32", []int{10, 11}, []int{10, 11}, 0),
	})
	scalar, err := rv.LegalizeType(I32)
	if err != nil || scalar.Kind != LegalScalar || scalar.Bits != 32 || !scalar.Signed {
		t.Fatalf("RV32 i32 = %+v, %v", scalar, err)
	}
	pair, err := rv.LegalizeType(U64)
	if err != nil || pair.Kind != LegalPair || pair.Bits != 64 || pair.Signed || pair.WordCount() != 2 {
		t.Fatalf("RV32 u64 = %+v, %v", pair, err)
	}
	if ws := pair.WordWidths(); len(ws) != 2 || ws[0] != 32 || ws[1] != 32 {
		t.Fatalf("RV32 u64 words = %v", ws)
	}
	ptr, err := rv.LegalizeType(PtrTo(I32))
	if err != nil || ptr.Kind != LegalScalar || !ptr.Ptr || ptr.Bits != 32 {
		t.Fatalf("RV32 ptr = %+v, %v", ptr, err)
	}
	if _, err := rv.LegalizeType(F32); err == nil || !strings.Contains(err.Error(), "does not support type") {
		t.Fatalf("RV32 f32 error = %v", err)
	}
	if _, err := rv.LegalizeType(ArrayOf(I32, 4)); err == nil || !strings.Contains(err.Error(), "aggregate") {
		t.Fatalf("RV32 array error = %v", err)
	}
	if _, err := rv.LegalizeType(IntType(128, true)); err == nil || !strings.Contains(err.Error(), "cannot represent") {
		t.Fatalf("RV32 i128 error = %v", err)
	}
	if _, err := rv.LegalizeType(nil); err == nil {
		t.Fatalf("nil type accepted")
	}
	st := StructOf("pair", Field{Name: "a", Type: I32}, Field{Name: "b", Type: PtrTo(I32)})
	if cls, err := rv.ABI().ClassifyType(st); err != nil || cls != ABIClassAggregate {
		t.Fatalf("RV32 aggregate class = %v, %v", cls, err)
	}
	if cls, err := rv.ABI().ClassifyType(F32); err != nil || cls != ABIClassFloat {
		t.Fatalf("RV32 float class = %v, %v", cls, err)
	}
	if lay, err := rv.ABI().Layout().LayoutStruct(st); err != nil || lay.Size != 8 || len(lay.Offsets) != 2 || lay.Offsets[1] != 4 {
		t.Fatalf("RV32 aggregate layout = %+v, %v", lay, err)
	}
	regs := rv.ABI().IntArgRegs()
	regs[0] = 99
	if rv.ABI().IntArgRegs()[0] == 99 {
		t.Fatalf("ABI register slice is mutable through getter")
	}

	x64Layout := X86_64Windows()
	x64 := NewLowering(LoweringConfig{
		TargetName: "x64", Layout: x64Layout,
		ABI: testABI(x64Layout, "win64", []int{1, 2, 8, 9}, []int{0}, 32),
	})
	i64, err := x64.LegalizeType(I64)
	if err != nil || i64.Kind != LegalScalar || i64.Bits != 64 {
		t.Fatalf("x64 i64 = %+v, %v", i64, err)
	}
	if _, err := x64.LegalizeType(F64); err == nil {
		t.Fatalf("x64 f64 accepted")
	}
}

func TestLoweringHookOverridesTypeRule(t *testing.T) {
	layout := RV32()
	l := NewLowering(LoweringConfig{
		TargetName: "test", Layout: layout,
		ABI: testABI(layout, "test", []int{10}, []int{10}, 0),
		LegalizeHook: func(t *Type) (LegalType, bool, error) {
			if t != nil && t.Kind == FloatKind && t.Bits == 32 {
				return LegalType{Kind: LegalScalar, Bits: 32}, true, nil
			}
			return LegalType{}, false, nil
		},
	})
	lt, err := l.LegalizeType(F32)
	if err != nil || lt.Kind != LegalScalar || lt.Bits != 32 {
		t.Fatalf("hook float = %+v, %v", lt, err)
	}
	if _, err := l.LegalizeType(F64); err == nil {
		t.Fatalf("unhandled float accepted")
	}
}

func TestLoweringSignatureLocations(t *testing.T) {
	rvLayout := RV32()
	rv := NewLowering(LoweringConfig{
		TargetName: "riscv32", DiagName: "RV32 MIR", Layout: rvLayout,
		ABI: testABI(rvLayout, "ilp32", []int{10, 11, 12, 13, 14, 15, 16, 17}, []int{10, 11}, 0),
	})
	ft := FuncOf(I64, []*Type{I32, I64, I32, I32, I32, I32, I32, I32}, true)
	sig, err := rv.LowerSignature(ft)
	if err != nil {
		t.Fatalf("lower signature: %v", err)
	}
	if !sig.Variadic || sig.Result.Kind != LegalPair || len(sig.ResultLocations) != 2 {
		t.Fatalf("rv signature result/variadic = %+v", sig)
	}
	if sig.ResultLocations[0].Reg != 10 || sig.ResultLocations[1].Reg != 11 {
		t.Fatalf("rv result locations = %+v", sig.ResultLocations)
	}
	if len(sig.Params) != 8 {
		t.Fatalf("params = %d", len(sig.Params))
	}
	if p := sig.Params[1]; p.Legal.Kind != LegalPair || len(p.Locations) != 2 || p.Locations[0].Reg != 11 || p.Locations[1].Reg != 12 {
		t.Fatalf("rv pair param (consecutive registers, ILP32 psABI) = %+v", p)
	}
	last := sig.Params[7]
	if len(last.Locations) != 1 || last.Locations[0].Kind != ABILocationStack || last.Locations[0].StackOffset != 0 {
		t.Fatalf("rv stack param = %+v", last)
	}
	if sig.StackBytes != 16 {
		t.Fatalf("rv stack bytes = %d, want 16", sig.StackBytes)
	}

	// Seven i32 arguments fill a0..a6; an i64 then splits low word in a7 and
	// high word on the stack. With eight i32 arguments plus one stack i32, a
	// following i64 must be 8-byte aligned on the stack and insert one
	// padding word before its parameter words.
	splitSig, err := rv.LowerSignature(FuncOf(VoidType, []*Type{
		I32, I32, I32, I32, I32, I32, I32, I64,
	}, false))
	if err != nil {
		t.Fatalf("split signature: %v", err)
	}
	sp := splitSig.Params[7]
	if len(sp.Locations) != 2 || sp.Locations[0].Reg != 17 || sp.Locations[1].Kind != ABILocationStack || sp.Locations[1].StackOffset != 0 || sp.PadBefore != 0 {
		t.Fatalf("split pair param = %+v", sp)
	}
	padSig, err := rv.LowerSignature(FuncOf(VoidType, []*Type{
		I32, I32, I32, I32, I32, I32, I32, I32, I32, I64,
	}, false))
	if err != nil {
		t.Fatalf("pad signature: %v", err)
	}
	pp := padSig.Params[9]
	if pp.PadBefore != 1 || len(pp.Locations) != 2 || pp.Locations[0].Kind != ABILocationStack || pp.Locations[0].StackOffset != 8 || pp.Locations[1].StackOffset != 12 {
		t.Fatalf("stack-aligned pair param = %+v", pp)
	}
	if padSig.StackBytes != 16 {
		t.Fatalf("pad stack bytes = %d, want 16", padSig.StackBytes)
	}

	winLayout := X86_64Windows()
	win := NewLowering(LoweringConfig{
		TargetName: "x64", DiagName: "x64 MIR", Layout: winLayout,
		ABI: testABI(winLayout, "win64", []int{1, 2, 8, 9}, []int{0}, 32),
	})
	winSig, err := win.LowerSignature(FuncOf(I64, []*Type{I64, I64, I64, I64, I64}, false))
	if err != nil {
		t.Fatalf("win signature: %v", err)
	}
	if len(winSig.Params) != 5 || winSig.Params[0].Locations[0].Reg != 1 || winSig.Params[3].Locations[0].Reg != 9 {
		t.Fatalf("win register params = %+v", winSig.Params)
	}
	stackLoc := winSig.Params[4].Locations[0]
	if stackLoc.Kind != ABILocationStack || stackLoc.StackOffset != 32 {
		t.Fatalf("win stack param = %+v", stackLoc)
	}
	if winSig.StackBytes != 48 || winSig.ShadowBytes != 32 {
		t.Fatalf("win stack = %d shadow = %d", winSig.StackBytes, winSig.ShadowBytes)
	}
	if len(winSig.ResultLocations) != 1 || winSig.ResultLocations[0].Reg != 0 {
		t.Fatalf("win result = %+v", winSig.ResultLocations)
	}
}

func TestLoweringSignatureRejectsUnsupportedABI(t *testing.T) {
	layout := X86_64Windows()
	l := NewLowering(LoweringConfig{
		TargetName: "x64", DiagName: "x64 MIR", Layout: layout,
		ABI: testABI(layout, "win64", []int{1, 2, 8, 9}, []int{0}, 32),
	})
	st := StructOf("s", Field{Name: "a", Type: I32}, Field{Name: "b", Type: I32})
	if _, err := l.LowerSignature(FuncOf(VoidType, []*Type{st}, false)); err == nil || !strings.Contains(err.Error(), "byval") {
		t.Fatalf("aggregate param error = %v", err)
	}
	if _, err := l.LowerSignature(FuncOf(st, nil, false)); err == nil || !strings.Contains(err.Error(), "sret") {
		t.Fatalf("aggregate return error = %v", err)
	}
	if _, err := l.LowerSignature(FuncOf(F32, nil, false)); err == nil || !strings.Contains(err.Error(), "does not support type") {
		t.Fatalf("float return error = %v", err)
	}
}

func TestLowerFunctionSignatureUsesParamFallback(t *testing.T) {
	layout := RV32()
	l := NewLowering(LoweringConfig{
		TargetName: "riscv32", Layout: layout,
		ABI: testABI(layout, "ilp32", []int{10, 11}, []int{10}, 0),
	})
	ft := FuncOf(I32, nil, false)
	fn := &Function{Name: "ext", External: true, Type: ft, Params: []*Value{{Type: I32}}}
	sig, err := l.LowerFunctionSignature(fn)
	if err != nil {
		t.Fatalf("lower fn signature: %v", err)
	}
	if len(sig.Params) != 1 || sig.Params[0].Legal.Bits != 32 || len(sig.Params[0].Locations) != 1 {
		t.Fatalf("fallback params = %+v", sig.Params)
	}
}
