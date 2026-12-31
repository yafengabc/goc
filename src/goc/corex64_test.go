package compiler

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"goa"
	"goc/core"
)

func coreAsmFor(t *testing.T, src string) string {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModule(prog, false)
	if err != nil {
		t.Fatalf("GenCoreModule: %v", err)
	}
	asm, err := EmitCoreX64(mod)
	if err != nil {
		t.Fatalf("EmitCoreX64: %v", err)
	}
	return asm
}

func assembleAndExitCode(t *testing.T, asm string) int {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "prog.exe")
	if _, err := goa.AssembleWithObject(asm, nil, exe, false); err != nil {
		t.Fatalf("goa assemble: %v\n%s", err, asm)
	}
	cmd := exec.Command(exe)
	err := cmd.Run()
	if err == nil {
		return 0
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode()
	}
	// A Windows process returning a non-zero exit code can surface as a
	// platform-specific error; check ProcessState before failing the test.
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode()
	}
	t.Fatalf("running %s: %v", exe, err)
	return -1
}

func coreRunExit(t *testing.T, src string, want int) {
	t.Helper()
	asm := coreAsmFor(t, src)
	if !strings.Contains(asm, "section .text") || !strings.Contains(asm, "_start:") {
		t.Fatalf("core assembly lacks text/entry:\n%s", asm)
	}
	if runtime.GOOS != "windows" {
		// Assembly validity is still checked by assembling; PE execution needs
		// Windows in this initial Win64-only slice.
		dir := t.TempDir()
		exe := filepath.Join(dir, "prog.exe")
		if _, err := goa.AssembleWithObject(asm, nil, exe, false); err != nil {
			t.Fatalf("goa assemble: %v\n%s", err, asm)
		}
		return
	}
	got := assembleAndExitCode(t, asm)
	if got != want {
		t.Fatalf("exit code = %d, want %d\n%s", got, want, asm)
	}
}

func TestCoreX64SimpleIfCall(t *testing.T) {
	coreRunExit(t, `
int add(int a, int b) { return a + b; }
int main(void) {
    int x = add(40, 2);
    if (x > 40) x = x - 1;
    return x;
}`, 41)
}

func TestCoreX64LoopArrayPointer(t *testing.T) {
	coreRunExit(t, `
int sum(int *p, int n) {
    int s = 0;
    int i;
    for (i = 0; i < n; i = i + 1)
        s = s + p[i];
    return s;
}
int main(void) {
    int a[4];
    int i = 0;
    while (i < 4) {
        a[i] = i * 3;
        i++;
    }
    return sum(a, 4);
}`, 18)
}

func TestCoreX64GlobalsRecursion(t *testing.T) {
	coreRunExit(t, `
int g = 5;
int bump(int d) {
    g = g + d;
    return g;
}
int fib(int n) {
    if (n < 2) return n;
    return fib(n - 1) + fib(n - 2);
}
int main(void) {
    return bump(2) + fib(10);
}`, 62)
}

func TestCoreX64LogicalConditional(t *testing.T) {
	coreRunExit(t, `
int pick(int a, int b, int c) {
    int x = (a < b) && (b < c);
    int y = a ? b : c;
    return x + y;
}
int main(void) { return pick(1, 2, 3); }`, 3)
}

func TestCoreX64DoForBreakContinue(t *testing.T) {
	coreRunExit(t, `
int calc(void) {
    int s = 0;
    int i;
    for (i = 0; i < 10; i = i + 1) {
        if (i == 5) continue;
        if (i == 8) break;
        s = s + i;
    }
    do { s = s + 1; } while (0);
    return s;
}
int main(void) { return calc(); }`, 24)
}

func TestCoreX64MatchesOldGoc(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win64 PE execution is Windows-only in this slice")
	}
	srcs := []string{
		`int f(int x) { if (x < 0) return -x; return x + 3; } int main(void) { return f(-7) + f(4) + f(9); }`,
		`int main(void) { int s = 0; int i; for (i = 1; i <= 6; i = i + 1) s = s + i * i; return s; }`,
		`int g; int main(void) { int i = 0; while (i < 7) { g = g + i; i++; } return g; }`,
		`int sub(int a, int b) { return a - b; } int main(void) { int x = sub(50, 8); return x + (x > 40) * 2; }`,
	}
	for i, src := range srcs {
		oldAsm := genAsm(t, src)
		oldCode := assembleAndExitCode(t, oldAsm)
		coreCode := assembleAndExitCode(t, coreAsmFor(t, src))
		if oldCode != coreCode {
			t.Errorf("case %d: old goc exit %d != core x64 exit %d", i, oldCode, coreCode)
		}
	}
}

func TestCoreX64PromotesScalarAllocas(t *testing.T) {
	prog, err := parseCoreModule(t, `
int pick(int c) {
    int x = 1;
    if (c) x = 10; else x = 20;
    return x;
}
int main(void) { return pick(1); }`)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModule(prog, false)
	if err != nil {
		t.Fatal(err)
	}
	before := 0
	for _, fn := range mod.Functions {
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				if in.Op == core.OpAlloca {
					before++
				}
			}
		}
	}
	if before == 0 {
		t.Fatal("test source did not produce scalar allocas")
	}
	if _, err := EmitCoreX64(mod); err != nil {
		t.Fatalf("EmitCoreX64: %v", err)
	}
	afterAlloca, afterMem, phis := 0, 0, 0
	for _, fn := range mod.Functions {
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				switch in.Op {
				case core.OpAlloca:
					afterAlloca++
				case core.OpLoad, core.OpStore:
					afterMem++
				case core.OpPhi:
					phis++
				}
			}
		}
	}
	if afterAlloca != 0 || afterMem != 0 {
		t.Errorf("scalar memory ops survived backend mem2reg: alloca=%d mem=%d", afterAlloca, afterMem)
	}
	if phis == 0 {
		t.Errorf("expected a phi after promoting if/else local")
	}
}

func TestCoreX64RejectsExternal(t *testing.T) {
	prog, err := parseCoreModule(t, `int putchar(int c); int main(void) { return putchar(65); }`)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModule(prog, false)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := EmitCoreX64(mod); err == nil || !strings.Contains(err.Error(), "external call") {
		t.Fatalf("external call error = %v", err)
	}
}

// Keep os imported for platforms where build tags prune the execution helper
// in future slices.
var _ = os.DevNull
