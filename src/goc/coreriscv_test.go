package compiler

import (
	"testing"

	"goc/core"
	"goc/core/machine"
	"goc/core/riscv"
)

func runRiscvCoreSrc(t *testing.T, src string) uint32 {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleTarget(prog, core.RV32(), "u")
	if err != nil {
		t.Fatalf("GenCoreModuleTarget: %v", err)
	}
	if err := optimizeCoreForMIR(mod); err != nil {
		t.Fatalf("optimizeCoreForMIR: %v", err)
	}
	mir, err := riscv.LowerModule(mod)
	if err != nil {
		t.Fatalf("LowerModule: %v", err)
	}
	for _, fn := range mir.Functions {
		if fn != nil && !fn.External {
			machine.Optimize(fn)
		}
	}
	asm, err := riscv.EmitModule(mir)
	if err != nil {
		t.Fatalf("EmitModule: %v", err)
	}
	got, err := riscv.RunAssembly(asm, "main", nil, 0)
	if err != nil {
		t.Fatalf("RunAssembly: %v\n%s", err, asm)
	}
	return got
}

func TestCoreRiscvAsmRunFunctionPointerAndRecursion(t *testing.T) {
	src := `
int g = 7;
int *p = &g;
int add(int a, int b) { return a + b; }
int (*fp)(int, int) = add;
int fib(int n) { if (n < 2) return n; return fib(n - 1) + fib(n - 2); }
int main(void) { return *p + fp(2, 3) + fib(10); }`
	if got := runRiscvCoreSrc(t, src); got != 67 {
		t.Fatalf("rv32 fp/recursion program returned %d, want 67", got)
	}
}

func TestCoreRiscvAsmRunGlobalsArraysCalls(t *testing.T) {
	src := `
int g = 5;
int arr[4];
int addg(int v) { g = g + v; return g; }
int gcd(int a, int b) {
    while (b) { int t; t = a % b; a = b; b = t; }
    return a;
}
int main(void) {
    int s;
    int i;
    s = 0;
    for (i = 0; i < 4; i = i + 1) {
        arr[i] = i * i;
        s = s + arr[i];
    }
    return s + addg(7) + gcd(1071, 462);
}`
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleTarget(prog, core.RV32(), "u")
	if err != nil {
		t.Fatalf("GenCoreModuleTarget: %v", err)
	}
	if err := optimizeCoreForMIR(mod); err != nil {
		t.Fatalf("optimizeCoreForMIR: %v", err)
	}
	mir, err := riscv.LowerModule(mod)
	if err != nil {
		t.Fatalf("LowerModule: %v", err)
	}
	for _, fn := range mir.Functions {
		if fn != nil && !fn.External {
			machine.Optimize(fn)
		}
	}
	asm, err := riscv.EmitModule(mir)
	if err != nil {
		t.Fatalf("EmitModule: %v", err)
	}
	got, err := riscv.RunAssembly(asm, "main", nil, 0)
	if err != nil {
		t.Fatalf("RunAssembly: %v\n%s", err, asm)
	}
	// arr sum = 0+1+4+9 = 14; g becomes 5+7 = 12; gcd(1071,462) = 21.
	if got != 47 {
		t.Fatalf("rv32 program returned %d, want 47\n%s", got, asm)
	}
}
