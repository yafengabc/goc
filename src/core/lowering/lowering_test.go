package lowering_test

import (
	"reflect"
	"testing"

	"goc/core"
	"goc/core/amd64"
	"goc/core/lowering"
	"goc/core/machine"
	"goc/core/riscv"
)

func TestSharedExternalFunctionLowering(t *testing.T) {
	rvFT := core.FuncOf(core.I64, []*core.Type{core.I32, core.I64}, false)
	rvFn := &core.Function{Name: "extrv", Type: rvFT, External: true}
	rvMF, err := lowering.LowerExternalFunction(rvFn, riscv.NewTargetLowering(), machine.GPR32)
	if err != nil {
		t.Fatalf("rv external: %v", err)
	}
	if !rvMF.External || rvMF.RetBits != 64 || rvMF.RetWords != 2 || len(rvMF.Params) != 4 {
		t.Fatalf("rv external shape = %+v", rvMF)
	}
	if !reflect.DeepEqual(rvMF.ParamBits, []int{32, 32, 32, 32}) {
		t.Fatalf("rv param bits = %v", rvMF.ParamBits)
	}
	for _, v := range rvMF.VRegs {
		if v.Class != machine.GPR32 {
			t.Fatalf("rv param vreg class = %v", v.Class)
		}
	}

	x64FT := core.FuncOf(core.PtrTo(core.I32), []*core.Type{core.I64, core.I32}, true)
	x64Fn := &core.Function{Name: "extx", Type: x64FT, External: true}
	x64MF, err := lowering.LowerExternalFunction(x64Fn, amd64.NewTargetLowering(), machine.GPR64)
	if err != nil {
		t.Fatalf("x64 external: %v", err)
	}
	if !x64MF.External || !x64MF.Variadic || x64MF.RetBits != 64 || !x64MF.RetPtr || len(x64MF.Params) != 2 {
		t.Fatalf("x64 external shape = %+v", x64MF)
	}
	if !reflect.DeepEqual(x64MF.ParamBits, []int{64, 32}) || !reflect.DeepEqual(x64MF.ParamPtr, []bool{false, false}) {
		t.Fatalf("x64 params = %v / %v", x64MF.ParamBits, x64MF.ParamPtr)
	}
	for _, v := range x64MF.VRegs {
		if v.Class != machine.GPR64 {
			t.Fatalf("x64 param vreg class = %v", v.Class)
		}
	}
}

func TestSharedLowerGlobalsUsesLayout(t *testing.T) {
	m := core.NewModule("globals", core.RV32())
	g := m.NewGlobal("bytes", core.ArrayOf(core.U8, 4), 0)
	g.InitBytes = []byte{1, 2, 3, 0}
	globals, err := lowering.LowerGlobals(m, m.Target)
	if err != nil {
		t.Fatalf("lower globals: %v", err)
	}
	if len(globals) != 1 {
		t.Fatalf("globals = %d", len(globals))
	}
	mg := globals[0]
	if mg.Name != "bytes" || mg.Size != 4 || mg.Align != 1 {
		t.Fatalf("global layout = %+v", mg)
	}
	if want := []byte{1, 2, 3, 0}; !reflect.DeepEqual(mg.Init, want) {
		t.Fatalf("global init = %v, want %v", mg.Init, want)
	}

	// A 32-bit layout places a pointer field at offset 4 in {i32, ptr}.
	structTy := core.StructOf("s", core.Field{Name: "i", Type: core.I32}, core.Field{Name: "p", Type: core.PtrTo(core.I8)})
	gs := m.NewGlobal("s", structTy, 0)
	gs.Init = nil
	globals, err = lowering.LowerGlobals(m, m.Target)
	if err != nil {
		t.Fatalf("lower struct globals: %v", err)
	}
	if got := globals[1]; got.Size != 8 || got.Align != 4 {
		t.Fatalf("rv32 struct global layout = size %d align %d", got.Size, got.Align)
	}
}
