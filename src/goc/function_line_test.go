package compiler

import (
	"testing"

	"goc/core"
	"goc/core/riscv"
)

func findFunctionLine(m *core.Module, name string) *core.Function {
	for _, fn := range m.Functions {
		if fn != nil && fn.Name == name {
			return fn
		}
	}
	return nil
}

func TestFunctionDeclarationLineReachesMIR(t *testing.T) {
	src := "int g;\n" +
		"int helper(int a) {\n" +
		"    return a + 1;\n" +
		"}\n" +
		"int main(void) {\n" +
		"    return helper(41);\n" +
		"}\n"
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleTarget(prog, core.RV32(), "u")
	if err != nil {
		t.Fatalf("GenCoreModuleTarget: %v", err)
	}
	helper := findFunctionLine(mod, "helper")
	if helper == nil || helper.Line != 2 {
		t.Fatalf("helper line = %+v, want 2", helper)
	}
	main := findFunctionLine(mod, "main")
	if main == nil || main.Line != 5 {
		t.Fatalf("main line = %+v, want 5", main)
	}
	mir, err := riscv.LowerModule(mod)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	if mir.Function("helper").Loc.Line != 2 || mir.Function("main").Loc.Line != 5 {
		t.Fatalf("MIR locs = helper %+v main %+v", mir.Function("helper").Loc, mir.Function("main").Loc)
	}
}
