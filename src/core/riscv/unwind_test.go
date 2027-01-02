package riscv

import (
	"testing"

	"goc/core"
	"goc/core/machine"
)

func TestRV32UnwindMetadataAndFunctionLocation(t *testing.T) {
	m := core.NewModule("unwind", core.RV32())
	fn, err := m.NewFunction("helper", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	if err != nil {
		t.Fatal(err)
	}
	fn.Line = 17
	b := core.NewBuilder(fn)
	b.Ret(b.Add(fn.Params[0], b.ConstInt(1, core.I32)))
	main, err := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	main.Line = 23
	bm := core.NewBuilder(main)
	bm.Ret(bm.Call(fn, bm.ConstInt(41, core.I32)))
	if err := m.Verify(); err != nil {
		t.Fatalf("core verify: %v", err)
	}
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	if mir.Function("helper").Loc.Line != 17 || mir.Function("main").Loc.Line != 23 {
		t.Fatalf("function locs = helper %+v main %+v", mir.Function("helper").Loc, mir.Function("main").Loc)
	}
	if _, err := EmitModule(mir); err != nil {
		t.Fatalf("emit: %v", err)
	}
	hw := mir.Function("helper")
	if hw == nil || hw.Unwind == nil || !hw.Unwind.Present {
		t.Fatalf("helper unwind metadata missing: %+v", hw)
	}
	u := hw.Unwind
	if u.CFARegister != RegSP || u.CFAOffset <= 0 || u.CodeAlign != 4 || u.DataAlign != 4 {
		t.Fatalf("helper unwind header = %+v", u)
	}
	foundRA := false
	for _, r := range u.Rules {
		if r.Register == RegRA {
			foundRA = true
			if r.Kind != machine.UnwindRuleCFAOffset || r.Offset >= 0 {
				t.Fatalf("ra unwind rule = %+v", r)
			}
		}
	}
	if !foundRA {
		t.Fatalf("unwind rules missing ra: %+v", u.Rules)
	}
	if err := u.Validate(); err != nil {
		t.Fatalf("validate unwind: %v", err)
	}
}
