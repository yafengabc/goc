package amd64

import (
	"strings"
	"testing"

	"goc/core"
)

func TestX64ABIWindowsAndLinuxQueries(t *testing.T) {
	tl := NewTargetLowering()
	if tl.TargetName() != TargetName || tl.DataLayout().PointerBits != 64 || tl.DataLayout().WordBits() != 64 {
		t.Fatalf("x64 lowering target/layout = %q/%+v", tl.TargetName(), tl.DataLayout())
	}
	win := tl.ABI()
	if win.Name() != "win64" || win.StackAlign() != 16 || win.WordBytes() != 8 || win.ShadowBytes() != 32 {
		t.Fatalf("win abi = %s stack=%d word=%d shadow=%d", win.Name(), win.StackAlign(), win.WordBytes(), win.ShadowBytes())
	}
	if got := win.IntArgRegs(); len(got) != 4 || got[0] != RegRCX || got[1] != RegRDX || got[2] != RegR8 || got[3] != RegR9 {
		t.Fatalf("win arg regs = %v", got)
	}
	if got := win.ReturnRegs(); len(got) != 1 || got[0] != RegRAX {
		t.Fatalf("win return regs = %v", got)
	}
	has := func(regs []int, r int) bool {
		for _, x := range regs {
			if x == r {
				return true
			}
		}
		return false
	}
	if !has(win.CalleeSaved(), RegRDI) || !has(win.CalleeSaved(), RegRSI) || has(win.CallerSaved(), RegRDI) {
		t.Fatalf("win callee/caller = %v / %v", win.CalleeSaved(), win.CallerSaved())
	}
	if !has(win.CallerSaved(), RegRAX) || !has(win.CallerSaved(), RegR11) {
		t.Fatalf("win caller saved = %v", win.CallerSaved())
	}
	addr := win.Addressing()
	if addr.PointerBits != 64 || !addr.SymbolAbsolute || addr.MaxImmBits != 32 {
		t.Fatalf("x64 addressing = %+v", addr)
	}

	linuxTL := newTargetLowering(core.X86_64Linux())
	sysv := linuxTL.ABI()
	if sysv.Name() != "sysv64" || sysv.ShadowBytes() != 0 {
		t.Fatalf("sysv abi = %s shadow=%d", sysv.Name(), sysv.ShadowBytes())
	}
	if got := sysv.IntArgRegs(); len(got) != 6 || got[0] != RegRDI || got[1] != RegRSI || got[5] != RegR9 {
		t.Fatalf("sysv arg regs = %v", got)
	}
	if !has(sysv.CallerSaved(), RegRDI) || !has(sysv.CallerSaved(), RegRSI) || has(sysv.CalleeSaved(), RegRDI) {
		t.Fatalf("sysv callee/caller = %v / %v", sysv.CalleeSaved(), sysv.CallerSaved())
	}
	if got := sysv.ReturnRegs(); len(got) != 2 || got[0] != RegRAX || got[1] != RegRDX {
		t.Fatalf("sysv return regs = %v", got)
	}
}

func TestX64LegalizerAndSignatureLocations(t *testing.T) {
	tl := NewTargetLowering()
	i64, err := tl.LegalizeType(core.I64)
	if err != nil || i64.Kind != core.LegalScalar || i64.Bits != 64 {
		t.Fatalf("i64 legalize = %+v, %v", i64, err)
	}
	ptr, err := tl.LegalizeType(core.PtrTo(core.I32))
	if err != nil || !ptr.Ptr || ptr.Bits != 64 {
		t.Fatalf("ptr legalize = %+v, %v", ptr, err)
	}
	if f32, err := tl.LegalizeType(core.F32); err != nil || f32.Kind != core.LegalScalar || f32.Bits != 32 {
		t.Fatalf("f32 legalize = %+v, %v", f32, err)
	}
	if f64, err := tl.LegalizeType(core.F64); err != nil || f64.Kind != core.LegalScalar || f64.Bits != 64 {
		t.Fatalf("f64 legalize = %+v, %v", f64, err)
	}
	if _, err := tl.LegalizeType(core.F128); err == nil || !strings.Contains(err.Error(), "x64 MIR") {
		t.Fatalf("f128 error = %v", err)
	}

	ft := core.FuncOf(core.I64, []*core.Type{core.I32, core.I64, core.I32, core.I32, core.I64}, false)
	sig, err := tl.LowerSignature(ft)
	if err != nil {
		t.Fatalf("win signature: %v", err)
	}
	if len(sig.Params) != 5 {
		t.Fatalf("win params = %d", len(sig.Params))
	}
	wantRegs := []int{RegRCX, RegRDX, RegR8, RegR9}
	for i, want := range wantRegs {
		loc := sig.Params[i].Locations
		if len(loc) != 1 || loc[0].Kind != core.ABILocationRegister || loc[0].Reg != want {
			t.Fatalf("win param %d loc = %+v, want reg %d", i, loc, want)
		}
	}
	last := sig.Params[4].Locations
	if len(last) != 1 || last[0].Kind != core.ABILocationStack || last[0].StackOffset != 32 {
		t.Fatalf("win stack param = %+v", last)
	}
	if sig.StackBytes != 48 || sig.ShadowBytes != 32 {
		t.Fatalf("win stack bytes/shadow = %d/%d", sig.StackBytes, sig.ShadowBytes)
	}
	if len(sig.ResultLocations) != 1 || sig.ResultLocations[0].Reg != RegRAX {
		t.Fatalf("win result loc = %+v", sig.ResultLocations)
	}

	linuxSig, err := newTargetLowering(core.X86_64Linux()).LowerSignature(ft)
	if err != nil {
		t.Fatalf("linux signature: %v", err)
	}
	if len(linuxSig.Params) != 5 || linuxSig.StackBytes != 0 || linuxSig.ShadowBytes != 0 {
		t.Fatalf("linux params/stack/shadow = %d/%d/%d", len(linuxSig.Params), linuxSig.StackBytes, linuxSig.ShadowBytes)
	}
	if linuxSig.Params[4].Locations[0].Reg != RegR8 {
		t.Fatalf("linux fifth arg = %+v", linuxSig.Params[4].Locations)
	}

	st := core.StructOf("s", core.Field{Name: "a", Type: core.I64}, core.Field{Name: "b", Type: core.I64})
	if _, err := tl.LowerSignature(core.FuncOf(core.VoidType, []*core.Type{st}, false)); err == nil || !strings.Contains(err.Error(), "byval") {
		t.Fatalf("aggregate param diagnostic = %v", err)
	}
	if _, err := tl.LowerSignature(core.FuncOf(st, nil, false)); err == nil || !strings.Contains(err.Error(), "sret") {
		t.Fatalf("aggregate return diagnostic = %v", err)
	}
}

func TestX64LowerModuleUsesProjectedTargetLayout(t *testing.T) {
	m := core.NewModule("proj", core.X86_64Linux())
	fn, err := m.NewFunction("f", core.FuncOf(core.I64, []*core.Type{core.I64}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.Add(fn.Params[0], b.ConstInt(1, core.I64)))
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	if mir.Info == nil || mir.Info.Name != TargetName || mir.Info.DataLayout() != m.Target {
		t.Fatalf("module target info = %+v", mir.Info)
	}
	if mir.Info.PointerBits() != 64 || mir.Info.WordBits() != 64 {
		t.Fatalf("projected widths = %d/%d", mir.Info.PointerBits(), mir.Info.WordBits())
	}
}
