package compiler

import (
	"strings"
	"testing"

	"goc/core"
)

func TestCoreRiscvRejectsLongDouble(t *testing.T) {
	src := "long double f(long double x) { return x + 1.0L; }\n" +
		"int main(void) { return (int)f(2.0L); }\n"
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := GenCoreModuleTarget(prog, core.RV32(), "u"); err == nil ||
		!strings.Contains(err.Error(), "long double") || !strings.Contains(err.Error(), "32-bit") {
		t.Fatalf("RV32 long double error = %v", err)
	}
	// Windows x64 still follows the MSVC ABI where long double is binary64.
	mod, err := GenCoreModule(prog, false)
	if err != nil {
		t.Fatalf("x64 long double should remain supported: %v", err)
	}
	if mod == nil {
		t.Fatal("nil x64 core module")
	}
}
