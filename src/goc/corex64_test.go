package compiler

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"goa"
	"goc/core"
	"gocld"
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
	code, _ := assembleAndRunIO(t, asm)
	return code
}

func assembleAndRunIO(t *testing.T, asm string) (int, []byte) {
	t.Helper()
	dir := t.TempDir()
	exe := filepath.Join(dir, "prog.exe")
	if _, err := goa.AssembleWithObject(asm, nil, exe, false); err != nil {
		t.Fatalf("goa assemble: %v\n%s", err, asm)
	}
	cmd := exec.Command(exe)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	if err == nil {
		return 0, stdout.Bytes()
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), stdout.Bytes()
	}
	// A Windows process returning a non-zero exit code can surface as a
	// platform-specific error; check ProcessState before failing the test.
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode(), stdout.Bytes()
	}
	t.Fatalf("running %s: %v", exe, err)
	return -1, stdout.Bytes()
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

func TestCoreX64BranchFallthrough(t *testing.T) {
	// Use a runtime global bound so the loop is not a pure constant loop that
	// foldPureLoops can evaluate away.
	asm := coreAsmFor(t, `
int n;
int main(void) {
    int i = 0;
    while (i < n) i = i + 1;
    return i;
}`)
	idx := strings.Index(asm, "main:")
	if idx < 0 {
		t.Fatalf("main not found:\n%s", asm)
	}
	body := asm[idx:]
	// Entry falls through to the loop header and the exit falls out of the
	// conditional; only the loop backedge still needs an unconditional jump.
	if n := strings.Count(body, "\tjmp "); n != 1 {
		t.Fatalf("expected only one unconditional jump (loop backedge), got %d:\n%s", n, body)
	}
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

func TestCoreX64LoopStrengthReductionUnsignedWrap(t *testing.T) {
	coreRunExit(t, `
int a[4];
int main(void) {
    int sum = 0;
    unsigned int i;
    a[0] = 1; a[1] = 2; a[2] = 4; a[3] = 8;
    i = 0xfffffffeu;
    while (i != 2u) {
        if (i < 4u) sum = sum + a[i];
        i = i + 1u;
    }
    return sum;
}`, 3)
}

func TestCoreX64DiamondSelect(t *testing.T) {
	coreRunExit(t, `
int g = 5;
int main(void) {
    int a = g > 3 ? 10 : 20;
    int b = g < 3 ? 30 : 40;
    return a + b;
}`, 50)
}

func TestCoreX64LinearExpression(t *testing.T) {
	coreRunExit(t, `
int gn = 7;
int affine(int n) {
    int a0 = n + 1;
    int a1 = n + 2;
    int a2 = n + 3;
    return a0 * 3 + a1 * 5 + a2 * 7;
}
int main(void) { return affine(gn); }`, 139)
}

func TestCoreX64SignedPow2DivMod(t *testing.T) {
	coreRunExit(t, `
int gx = -17;
int div8(int x) { return x / 8; }
int rem8(int x) { return x % 8; }
int main(void) {
    int a = div8(gx);
    int b = rem8(gx);
    return (a + 10) * 16 + (b + 5);
}`, 132)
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

func TestCoreX64Switch(t *testing.T) {
	coreRunExit(t, `
int classify(int x) {
    switch (x) {
    case 0: return 10;
    case 1:
    case 2: return 20;
    case -1: return 30;
    default: return 40;
    }
}
int main(void) {
    return classify(0) + classify(2) + classify(-1) + classify(9);
}`, 100)
}

func TestCoreX64SwitchFallthroughAndBreak(t *testing.T) {
	coreRunExit(t, `
int f(int x) {
    int s = 0;
    switch (x) {
    case 1: s += 1;
    case 2: s += 2; break;
    case 3: s = 10;
    default: s += 5;
    }
    return s;
}
int main(void) {
    return f(1) + f(2) + f(3) + f(9) + f(0);
}`, 30)
}

func TestCoreX64SwitchDefaultBeforeCase(t *testing.T) {
	coreRunExit(t, `
int f(int x) {
    int s = 0;
    switch (x) {
    default: s += 7;
    case 1: s += 1; break;
    case 2: s = 20;
    }
    return s;
}
int main(void) {
    return f(9) + f(1) + f(2) + f(4);
}`, 37)
}

func TestCoreX64SwitchInLoopContinue(t *testing.T) {
	coreRunExit(t, `
int calc(void) {
    int s = 0;
    int i;
    for (i = 0; i < 5; i++) {
        switch (i) {
        case 1: s += 100; break;
        case 2: continue;
        default: s += i; break;
        }
        s += 10;
    }
    return s;
}
int main(void) { return calc(); }`, 147)
}

func TestCoreX64SwitchNoDefaultExit(t *testing.T) {
	coreRunExit(t, `
int f(int x) {
    int s = 3;
    switch (x) {
    case 1: s = 5; break;
    case 2: s = 7;
    }
    return s;
}
int main(void) { return f(1) + f(2) + f(9); }`, 15)
}

func TestCoreX64StaticLocals(t *testing.T) {
	coreRunExit(t, `
int next(void) {
    static int n = 0;
    n = n + 1;
    return n;
}
int other(void) {
    static int n = 10;
    n++;
    return n;
}
int bump(int i) {
    static int a[3];
    a[i] = a[i] + i + 1;
    return a[i];
}
int main(void) {
    return next() + next() * 10 + next() * 100 + other() +
           bump(0) + bump(1) * 1000 + bump(0) * 10000;
}`, 22333)
}

func TestCoreX64LocalArrayInitializers(t *testing.T) {
	coreRunExit(t, `
int sum(int *p, int n) {
    int s = 0;
    int i;
    for (i = 0; i < n; i++) s += p[i];
    return s;
}
int main(void) {
    int a[5] = {1, 2, 3};
    int b[] = {10, 20, 30, 40};
    int m[2][2] = {{1, 2}, {[1] = 5}};
    int x = {7};
    int z = {};
    return sum(a, 5) + sum(b, 4) * 10 +
           m[0][0] + m[0][1] * 2 + m[1][0] * 3 + m[1][1] * 4 +
           x * 10000 + z;
}`, 71031)
}

func TestCoreX64GlobalAndStaticArrayInitializers(t *testing.T) {
	coreRunExit(t, `
int ga[5] = {1, 2, 3};
int gb[5] = {[2] = 9, [4] = 10};
int gm[2][2] = {{1, 2}, {[1] = 7}};
int gz[3] = {};
int sum(int *p, int n) {
    int s = 0;
    int i;
    for (i = 0; i < n; i++) s += p[i];
    return s;
}
int sf(void) {
    static int s[4] = {5, 6};
    s[2] += 1;
    return s[0] + s[1] + s[2] + s[3];
}
int main(void) {
    return sum(ga, 5) + sum(gb, 5) * 10 +
           gm[0][0] + gm[0][1] * 2 + gm[1][0] * 3 + gm[1][1] * 4 +
           sum(gz, 3) + sf() * 1000 + sf() * 10000;
}`, 142229)
}

func TestCoreX64MoreThanFourArgs(t *testing.T) {
	coreRunExit(t, `
int mix(int a, int b, int c, int d, int e, int f, int g) {
    return a + 2*b + 3*c + 4*d + 5*e + 6*f + 7*g;
}
int relay(int a, int b, int c, int d, int e, int f, int g) {
    return mix(g, f, e, d, c, b, a);
}
int main(void) {
    return mix(1, 2, 3, 4, 5, 6, 7) + relay(1, 2, 3, 4, 5, 6, 7) * 1000;
}`, 84140)
}

func coreRelocAsmInternalsForUnit(t *testing.T, src, unit string) (string, map[string]bool) {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleUnit(prog, false, unit)
	if err != nil {
		t.Fatalf("GenCoreModuleUnit: %v", err)
	}
	asm, err := EmitCoreX64WithOptions(mod, CoreX64Options{Relocatable: true})
	if err != nil {
		t.Fatalf("EmitCoreX64WithOptions: %v", err)
	}
	return asm, CoreX64InternalSymbols(mod)
}

func coreRelocAsmForUnit(t *testing.T, src, unit string) string {
	t.Helper()
	asm, _ := coreRelocAsmInternalsForUnit(t, src, unit)
	return asm
}

// coreRelocAsmLinkForUnit emits an object-mode unit with goclib attached and
// returns its internal and library symbol sets for AssembleOpts.
func coreRelocAsmLinkForUnit(t *testing.T, src, unit string) (string, map[string]bool, map[string]bool) {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleUnitWithLibrary(prog, false, unit)
	if err != nil {
		t.Fatalf("GenCoreModuleUnitWithLibrary: %v", err)
	}
	libSyms, err := CoreLibrarySymbols(prog, false)
	if err != nil {
		t.Fatalf("CoreLibrarySymbols: %v", err)
	}
	asm, err := EmitCoreX64WithOptions(mod, CoreX64Options{Relocatable: true})
	if err != nil {
		t.Fatalf("EmitCoreX64WithOptions: %v", err)
	}
	return asm, CoreX64InternalSymbols(mod), libSyms
}

func linkCoreObjectsAndExit(t *testing.T, srcs ...string) int {
	t.Helper()
	return linkCoreObjectsWithUnits(t, false, srcs...)
}

func linkCoreObjectsWithUnits(t *testing.T, sameUnit bool, srcs ...string) int {
	t.Helper()
	return linkCoreObjectsWithUnitsArgs(t, sameUnit, nil, srcs...)
}

func linkCoreObjectsWithArgs(t *testing.T, args []string, srcs ...string) int {
	t.Helper()
	return linkCoreObjectsWithUnitsArgs(t, false, args, srcs...)
}

func linkCoreObjectsWithUnitsArgs(t *testing.T, sameUnit bool, args []string, srcs ...string) int {
	t.Helper()
	code, _ := linkCoreObjectsWithUnitsArgsIO(t, sameUnit, args, srcs...)
	return code
}

func linkCoreObjectsWithUnitsArgsIO(t *testing.T, sameUnit bool, args []string, srcs ...string) (int, []byte) {
	t.Helper()
	dir := t.TempDir()
	img := gocld.NewImage(gocld.TargetPE)
	img.DeferUndefined(true)
	for i, src := range srcs {
		unit := fmt.Sprintf("unit%d", i)
		if sameUnit {
			unit = "same"
		}
		asm, internals, libSyms := coreRelocAsmLinkForUnit(t, src, unit)
		hasStart := strings.Contains(asm, "global _start") || strings.Contains(asm, "\n_start:")
		if strings.Contains(src, "main(") {
			// The unit defining main carries the PE entry stub (and argc/argv
			// setup when needed) so linking it picks _start as the entry point.
			if !hasStart {
				t.Fatalf("relocatable main unit %d lacks _start:\n%s", i, asm)
			}
		} else if hasStart {
			t.Fatalf("relocatable library unit %d unexpectedly contains _start:\n%s", i, asm)
		}
		objPath := filepath.Join(dir, fmt.Sprintf("u%d.o", i))
		if _, err := goa.AssembleObject(asm, objPath, false, goa.AssembleOpts{InternalSyms: internals, LibSyms: libSyms}); err != nil {
			t.Fatalf("AssembleObject unit %d: %v\n%s", i, err, asm)
		}
		data, err := os.ReadFile(objPath)
		if err != nil {
			t.Fatal(err)
		}
		if err := img.IngestCOFFBytes(data); err != nil {
			t.Fatalf("IngestCOFFBytes unit %d: %v", i, err)
		}
	}
	if err := img.Resolve(); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	img.Subsystem = 3
	img.Entry = "main"
	if _, ok := img.Syms["_start"]; ok {
		img.Entry = "_start"
	}
	exe := filepath.Join(dir, "linked.exe")
	if _, err := gocld.LinkObject(img, nil, exe, false); err != nil {
		t.Fatalf("LinkObject: %v", err)
	}
	cmd := exec.Command(exe, args...)
	var stdout bytes.Buffer
	cmd.Stdout = &stdout
	err := cmd.Run()
	if err == nil {
		return 0, stdout.Bytes()
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), stdout.Bytes()
	}
	if cmd.ProcessState != nil {
		return cmd.ProcessState.ExitCode(), stdout.Bytes()
	}
	t.Fatalf("running linked exe: %v", err)
	return -1, stdout.Bytes()
}

func TestCoreX64ObjectModeMultiUnit(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("linked PE execution is Windows-only")
	}
	addUnit := `
int g = 10;
int add(int a, int b) { return a + b; }
int getg(void) { return g; }`
	mainUnit := `
int add(int a, int b);
int getg(void);
int main(void) {
    int a[3] = {1, 2, 3};
    int (*fp)(int, int) = add;
    return fp(getg(), 30) + fp(a[0], a[2]);
}`
	if got := linkCoreObjectsAndExit(t, mainUnit, addUnit); got != 44 {
		t.Fatalf("linked core objects exit = %d, want 44", got)
	}
}

func TestCoreX64ObjectModeExternGlobals(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("linked PE execution is Windows-only")
	}
	dataUnit := `
int shared_value = 3;
int shared_arr[3] = {4, 5, 6};
struct Pair { int a; int b; };
struct Pair shared_pair = {7, 8};
int *shared_ptr = &shared_value;
int bump(int x) { shared_value += x; return shared_value; }`
	mainUnit := `
extern int shared_value;
extern int shared_arr[3];
struct Pair { int a; int b; };
extern struct Pair shared_pair;
extern int *shared_ptr;
int bump(int x);
int main(void) {
    if (shared_value != 3) return 11;
    shared_value = 10;
    if (shared_value != 10) return 12;
    shared_arr[1] = shared_arr[1] + 2;
    if (shared_arr[1] != 7) return 13;
    shared_pair.b = shared_pair.a + shared_pair.b;
    if (shared_pair.b != 15) return 14;
    *shared_ptr = 20;
    if (shared_value != 20) return 15;
    shared_value += 1000;
    if (shared_value != 1020) return 16;
    if (bump(5) != 1025) return 17;
    if (shared_value != 1025) return 18;
    return 0;
}`
	if got := linkCoreObjectsAndExit(t, mainUnit, dataUnit); got != 0 {
		t.Fatalf("linked core objects with extern globals exit = %d, want 0", got)
	}
}

func TestCoreX64ObjectModeWin32Import(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win32 import execution is Windows-only")
	}
	src := `
extern int GetCurrentProcessId(void), kernel32;
int main(void) { return GetCurrentProcessId() > 0 ? 7 : 9; }`
	asm := coreRelocAsmForUnit(t, src, "winapi")
	if !strings.Contains(asm, "extern GetCurrentProcessId, kernel32") {
		t.Fatalf("object assembly lost import hint:\n%s", asm)
	}
	if got := linkCoreObjectsAndExit(t, src); got != 7 {
		t.Fatalf("linked Win32 import object exit = %d, want 7", got)
	}
}

func TestCoreX64GlobalFunctionPointerInitializers(t *testing.T) {
	coreRunExit(t, `
int add(int a, int b) { return a + b; }
int mul(int a, int b) { return a * b; }
int (*gp)(int, int) = add;
int (*gops[2])(int, int) = {add, mul};
static int (*sp)(int, int) = &mul;
int main(void) {
    static int (*fp)(int, int) = add;
    return gp(1, 2) + gops[1](3, 4) + sp(2, 3) + fp(4, 5);
}`, 30)
}

func TestCoreX64ObjectModeInternalSymbols(t *testing.T) {
	src := `
static int secret = 5;
static int helper(void) { return secret; }
int get(void) { return helper(); }`
	asm, internals := coreRelocAsmInternalsForUnit(t, src, "u")
	for _, name := range []string{"G___goc_static_u_0_secret", "__goc_static_fn_u_helper"} {
		if !internals[name] {
			t.Errorf("internal symbol %q missing from %v", name, internals)
		}
		if !strings.Contains(asm, name) {
			t.Errorf("assembly missing internal symbol %q:\n%s", name, asm)
		}
	}
	if internals["get"] {
		t.Errorf("externally visible function get incorrectly marked internal")
	}
	objPath := filepath.Join(t.TempDir(), "internal.o")
	if _, err := goa.AssembleObject(asm, objPath, false, goa.AssembleOpts{InternalSyms: internals}); err != nil {
		t.Fatalf("AssembleObject with internal symbols: %v\n%s", err, asm)
	}
}

func TestCoreX64GlobalAddressInitializers(t *testing.T) {
	src := `
int g = 40;
int *p = &g;
int *arr[2] = {&g, 0};
static int *sp = &g;
int main(void) {
    *p = *p + 2;
    *arr[0] = *arr[0] + 1;
    *sp = *sp + 3;
    return g;
}`
	coreRunExit(t, src, 46)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 46 {
			t.Fatalf("object global pointer initializer exit = %d, want 46", got)
		}
	}
}

func TestCoreX64GlobalArrayDecayInitializers(t *testing.T) {
	src := `
int ga[3] = {10, 20, 30};
int *p = ga;
int *q = &ga[0];
int *arr[2] = {ga, &ga[0]};
static int *sp = ga;
int main(void) {
    static int *lp = ga;
    return p[1] + q[2] + arr[0][0] + arr[1][2] + sp[1] + lp[0];
}`
	coreRunExit(t, src, 120)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 120 {
			t.Fatalf("object array decay initializer exit = %d, want 120", got)
		}
	}
}

func TestCoreX64NonZeroArrayElementInitializers(t *testing.T) {
	src := `
int ga[4] = {10, 20, 30, 40};
int *p = &ga[1 + 1];
int *arr[2] = {&ga[1], &ga[3]};
static int *sp = &ga[1];
int main(void) {
    static int *lp = &ga[3];
    return *p + *arr[0] + *arr[1] + *sp + *lp;
}`
	coreRunExit(t, src, 150)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 150 {
			t.Fatalf("object &ga[i] initializer exit = %d, want 150", got)
		}
	}
}

func TestCoreX64NestedAndPointerArithmeticInitializers(t *testing.T) {
	src := `
int m[2][2] = {{1, 2}, {3, 4}};
int *p0 = &m[1][0];
int *p1 = &m[1][1];
int *p2 = &m[1][0] + 1;
int (*row)[2] = m + 1;
int *pa[3] = {&m[1][0], &m[1][1], m[0] + 1};
static int *sp = &m[1][1];
int main(void) {
    static int *lp = &m[1][1];
    return *p0 + *p1 + *p2 + row[0][1] + pa[0][0] + pa[1][0] + pa[2][0] + *sp + *lp;
}`
	coreRunExit(t, src, 32)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 32 {
			t.Fatalf("object nested/pointer-arith initializer exit = %d, want 32", got)
		}
	}
}

func TestCoreX64LargeFrameStackProbe(t *testing.T) {
	src := `
int big(int x) {
    int a[3000];
    a[0] = x;
    a[2999] = x + 1;
    a[1500] = a[0] + a[2999];
    return a[0] + a[2999] + a[1500];
}
int main(void) { return big(20); }`
	coreRunExit(t, src, 82)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 82 {
			t.Fatalf("large-frame object exit = %d, want 82", got)
		}
	}
}

func TestCoreX64LargeFunctionHotValuesAndLocalPeephole(t *testing.T) {
	var b strings.Builder
	b.WriteString("int calc(int x) {\n")
	prev := 0
	for i := 1; i <= 360; i++ {
		if i == 1 {
			fmt.Fprintf(&b, "    int v1 = x + 1;\n")
		} else {
			fmt.Fprintf(&b, "    int v%d = v%d + %d;\n", i, prev, i%5+1)
		}
		prev = i
	}
	b.WriteString("    int s = 0;\n")
	for i := 1; i <= 360; i++ {
		fmt.Fprintf(&b, "    s += v%d;\n", i)
	}
	// More than 64 basic blocks exercises the block-count trigger too.
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "    if (x + %d > 0) s += %d;\n", i, i%3)
	}
	b.WriteString("    return s % 200;\n}\nint main(void) { return calc(3); }\n")
	want := 0
	v := make([]int, 361)
	for i := 1; i <= 360; i++ {
		if i == 1 {
			v[i] = 3 + 1
		} else {
			v[i] = v[i-1] + i%5 + 1
		}
		want += v[i]
	}
	for i := 0; i < 40; i++ {
		if 3+i > 0 {
			want += i % 3
		}
	}
	want %= 200
	coreRunExit(t, b.String(), want)
}

func coreRunArgsExit(t *testing.T, src string, args []string, want int) {
	t.Helper()
	asm := coreAsmFor(t, src)
	dir := t.TempDir()
	exe := filepath.Join(dir, "prog.exe")
	if _, err := goa.AssembleWithObject(asm, nil, exe, false); err != nil {
		t.Fatalf("goa assemble: %v\n%s", err, asm)
	}
	if runtime.GOOS != "windows" {
		return
	}
	cmd := exec.Command(exe, args...)
	err := cmd.Run()
	got := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			got = ee.ExitCode()
		} else if cmd.ProcessState != nil {
			got = cmd.ProcessState.ExitCode()
		} else {
			t.Fatalf("running %s: %v", exe, err)
		}
	}
	if got != want {
		t.Fatalf("args %v: exit code = %d, want %d\n%s", args, got, want, asm)
	}
}

func TestCoreX64ArgcArgv(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win32 command-line execution is Windows-only")
	}
	src := `
int main(int argc, char **argv) {
    if (argc < 3) return 1;
    if (argv[1][0] != 'h') return 2;
    if (argv[2][0] != 'w') return 3;
    if (argv[2][6] != 'x') return 4;
    return 7;
}`
	args := []string{"hello", "world x"}
	coreRunArgsExit(t, src, args, 7)
	coreRunArgsExit(t, src, nil, 1)
	if got := linkCoreObjectsWithArgs(t, args, src); got != 7 {
		t.Fatalf("object argc/argv exit = %d, want 7", got)
	}
}

func TestCoreX64ArgcArgvEscapes(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win32 command-line execution is Windows-only")
	}
	src := `
int main(int argc, char **argv) {
    char *s;
    if (argc < 4) return 1;
    s = argv[1];
    if (s[0] != 'a' || s[1] != '"' || s[2] != 'b' || s[3] != 0) return 2;
    s = argv[2];
    if (s[0] != 'C' || s[1] != ':' || s[2] != '\\' || s[3] != 't' ||
        s[7] != '\\' || s[8] != 'f' || s[12] != 0) return 3;
    s = argv[3];
    if (s[0] != 'd' || s[3] != ' ' || s[4] != 'w' || s[14] != '\\' || s[15] != 0) return 4;
    return 7;
}`
	coreRunArgsExit(t, src, []string{`a"b`, `C:\temp\file`, `dir with space\`}, 7)
}

func TestCoreX64Structs(t *testing.T) {
	src := `
struct Point { int x; int y; };
struct Point gp;
int sum(struct Point *p) { return p->x + p->y; }
int main(void) {
    struct Point p = {3, 4};
    struct Point q;
    q.x = 10;
    q.y = 20;
    gp.x = 5;
    return sum(&p) + sum(&q) + gp.x;
}`
	coreRunExit(t, src, 42)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 42 {
			t.Fatalf("object struct exit = %d, want 42", got)
		}
	}
}

func TestCoreX64Floats(t *testing.T) {
	src := `
double gd = 1.5;
double mix(double a, float b) { return a + b * 2.0; }
int main(void) {
    double x = 1.25;
    float y = 2.5f;
    double r = mix(x, y) + gd;
    return (int)(r * 10.0);
}`
	coreRunExit(t, src, 77)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 77 {
			t.Fatalf("object float exit = %d, want 77", got)
		}
	}
}

func TestCoreX64MixedStructFloat(t *testing.T) {
	src := `
struct Vec { double x; double y; };
struct Pt { int a; int b; };
double garr[3] = {0.5, 1.5, 2.5};
double dot(struct Vec *a, struct Vec *b) { return a->x * b->x + a->y * b->y; }
int main(void) {
    struct Vec a = {1.5, 2.0};
    struct Vec b = {.y = 4.0, .x = -0.5};
    struct Pt ps[2] = {{5, 6}, {7, 8}};
    double d = dot(&a, &b);
    int i = (int)(d * 2.0);
    float f = (float)d;
    if (f > 7.0f && f < 8.0f) i += 1;
    double g = garr[2];
    i += (int)(g * 2.0);
    i += ps[1].b;
    return i;
}`
	coreRunExit(t, src, 28)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 28 {
			t.Fatalf("object mixed struct/float exit = %d, want 28", got)
		}
	}
}

func TestCoreX64DLLAggregateSmallParam(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win32 DLL call is Windows-only")
	}
	src := `
struct POINT { int x; int y; };
struct RECT { int l; int t; int r; int b; };
extern int PtInRect(struct RECT *rc, struct POINT pt), user32;
int main(void) {
    struct RECT r = {0, 0, 100, 100};
    struct POINT inside = {50, 60};
    struct POINT outside = {150, 20};
    if (!PtInRect(&r, inside)) return 1;
    if (PtInRect(&r, outside)) return 2;
    int (*fp)(struct RECT *, struct POINT) = PtInRect;
    if (!fp(&r, inside)) return 3;
    if (fp(&r, outside)) return 4;
    return 7;
}`
	coreRunExit(t, src, 7)
	if got := linkCoreObjectsAndExit(t, src); got != 7 {
		t.Fatalf("object DLL small aggregate param exit = %d, want 7", got)
	}
}

func TestCoreX64DLLAggregateSmallReturn(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win32 DLL call is Windows-only")
	}
	src := `
struct COORD { short X; short Y; };
extern void *CreateFileA(char *name, unsigned long access, unsigned long share, void *sec, unsigned long disp, unsigned long flags, void *tmpl), kernel32;
extern struct COORD GetLargestConsoleWindowSize(void *h), kernel32;
extern int AllocConsole(void), kernel32;
extern int FreeConsole(void), kernel32;
int main(void) {
    AllocConsole();
    void *h = CreateFileA("CONOUT$", 0x40000000, 3, 0, 3, 0, 0);
    struct COORD c = GetLargestConsoleWindowSize(h);
    int ok = (int)c.X > 0 && (int)c.Y > 0;
    struct COORD (*fp)(void *) = GetLargestConsoleWindowSize;
    struct COORD c2 = fp(h);
    ok = ok && (int)c2.X > 0 && (int)c2.Y > 0;
    FreeConsole();
    return ok ? 42 : 7;
}`
	coreRunExit(t, src, 42)
	if got := linkCoreObjectsAndExit(t, src); got != 42 {
		t.Fatalf("object DLL small aggregate return exit = %d, want 42", got)
	}
}

func TestCoreX64LongDoubleMSVC(t *testing.T) {
	src := `
struct S { char c; long double d; };
long double g = 1.5L;
long double mix(long double a, double b) { return a + b * 2.0; }
int main(void) {
    long double x = 1.25L;
    long double y = 2.5L;
    if (x + y != 3.75L) return 1;
    if (sizeof(long double) != 8) return 2;
    if (sizeof(struct S) != 16) return 3;
    struct S s;
    s.c = 'A';
    s.d = mix(x, y) + g - 1.5L;
    return (int)(s.d * 10.0);
}`
	coreRunExit(t, src, 62)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 62 {
			t.Fatalf("object long double MSVC exit = %d, want 62", got)
		}
	}
}

func TestCoreX64AggregateByValue(t *testing.T) {
	src := `
struct P { int x; int y; };
struct P make(int a, int b) { struct P p = {a, b}; return p; }
int sum(struct P p) { p.x += 10; return p.x + p.y; }
struct P add(struct P a, struct P b) { struct P r = {a.x + b.x, a.y + b.y}; return r; }
int main(void) {
    struct P a = {1, 2};
    struct P b = make(3, 4);
    struct P c = add(a, b);
    int s = sum(c);
    if (c.x != 4 || c.y != 6) return 99;
    int z = make(5, 6).x;
    struct P (*fp)(struct P, struct P) = add;
    struct P d = fp(a, c);
    return s + c.x + c.y + z + d.y;
}`
	coreRunExit(t, src, 43)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 43 {
			t.Fatalf("object aggregate by-value exit = %d, want 43", got)
		}
	}
}

func TestCoreX64AggregatePointerInitializers(t *testing.T) {
	src := `
struct S { int *p; char *s; int (*f)(int); int n; };
int g = 40;
int inc(int x) { return x + 1; }
struct S gs = {&g, "hi", inc, 5};
int main(void) {
    struct S *p = &gs;
    return *p->p + p->s[0] + p->f(p->n);
}`
	coreRunExit(t, src, 150)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 150 {
			t.Fatalf("object aggregate pointer init exit = %d, want 150", got)
		}
	}
}

func TestCoreX64AggregateCopyAndGlobalInit(t *testing.T) {
	src := `
struct P { int x; int y; };
struct Q { char c; double d; int a[2]; };
union U { int i; double d; };
struct P gp = {3, 4};
struct Q gq = {.c = 'A', .d = 1.5, .a = {7, 8}};
union U gu = {.i = 42};
int main(void) {
    static struct P sp = {5, 6};
    struct P p = gp;
    struct P q;
    q = p;
    struct Q qq = gq;
    union U u = gu;
    struct P arr[2] = {{1, 2}, {3, 4}};
    struct P z = arr[1];
    return q.x + q.y + p.x + (int)qq.d + qq.a[1] + u.i + gu.i + z.y + sp.x;
}`
	coreRunExit(t, src, 112)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 112 {
			t.Fatalf("object aggregate copy/init exit = %d, want 112", got)
		}
	}
}

func TestCoreX64LargeAggregateCopy(t *testing.T) {
	src := `
struct Big { unsigned char d[137]; int tail; };
static struct Big g;
int main(void) {
    for (int i = 0; i < 137; i++) g.d[i] = (unsigned char)(i * 7 + 3);
    g.tail = 42;
    struct Big a = g;
    a.d[10] ^= 1;
    struct Big b;
    b = a;
    b.d[10] ^= 1;
    int sum = 0;
    for (int i = 0; i < 137; i++) {
        if (b.d[i] != (unsigned char)(i * 7 + 3)) return 97;
        sum += b.d[i];
    }
    if (b.tail != 42) return 98;
    if (a.d[10] != 72 || b.d[10] != 73) return 99;
    b = b;
    g = b;
    return sum % 100 + g.tail;
}`
	coreRunExit(t, src, 69)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 69 {
			t.Fatalf("object large aggregate copy exit = %d, want 69", got)
		}
	}
}

func TestCoreX64BitFields(t *testing.T) {
	src := `
struct B { unsigned int a:3; unsigned int b:5; int c:6; int d:10; unsigned char e:4; unsigned char f:4; };
int main(void) {
    struct B s;
    s.a = 5; s.b = 17; s.c = -5; s.d = 300; s.e = 10; s.f = 3;
    int r = s.a + s.b + s.c + s.d + s.e + s.f;
    s.a += 2;
    s.c -= 1;
    s.e++;
    if (s.a != 7 || s.c != -6 || s.e != 11 || s.b != 17) return 99;
    return r + s.e;
}`
	coreRunExit(t, src, 341)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 341 {
			t.Fatalf("object bit-field exit = %d, want 341", got)
		}
	}
}

func TestCoreX64Unions(t *testing.T) {
	src := `
union U { int i; float f; unsigned int u; };
struct Box { int tag; union U val; };
union U gu;
int main(void) {
    union U a;
    a.f = 1.0f;
    if (a.u != 1065353216) return 2;
    union U b = {.i = 42};
    union U c = {7};
    gu.i = 5;
    union U *p = &b;
    struct Box box = {1, {.i = 9}};
    return b.i + c.i + gu.i + p->i + box.val.i + box.tag;
}`
	coreRunExit(t, src, 106)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 106 {
			t.Fatalf("object union exit = %d, want 106", got)
		}
	}
}

func TestCoreX64AnonymousMembers(t *testing.T) {
	src := `
struct Outer {
    int tag;
    struct { int x; int y; };
    union { int u; double d; };
};
struct Outer go = {.tag = 1, .x = 2, .y = 3, .u = 42};
int main(void) {
    struct Outer o = {.tag = 7, .x = 10, .y = 20, .u = 5};
    o.x += 1;
    struct Outer copy = o;
    return go.x + go.y + o.tag + o.x + o.y + o.u + copy.x;
}`
	coreRunExit(t, src, 59)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 59 {
			t.Fatalf("object anonymous-member exit = %d, want 59", got)
		}
	}
}

func TestCoreX64GotoLabels(t *testing.T) {
	src := `
int sum_to(int n) {
    int s = 0;
    int i = 0;
    goto cond;
body:
    s += i;
    i++;
cond:
    if (i < n) goto body;
    return s;
}
int nested(int x) {
    goto L;
    if (x) {
    L:
        return 7;
    }
    return 9;
}
int loop_continue(int n) {
    int s = 0;
    while (n > 0) {
        n--;
        goto body;
        s += 1000;
    body:
        if (n == 2) continue;
        s += n;
        if (n == 0) break;
    }
    return s;
}
int dead(int x) {
    if (x) return 1;
    return 2;
    x = 9;
}
int main(void) {
    int k = 0;
again:
    k++;
    if (k < 3) goto again;
    return sum_to(5) + nested(0) + loop_continue(4) + dead(0) + k;
}`
	coreRunExit(t, src, 26)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 26 {
			t.Fatalf("object goto exit = %d, want 26", got)
		}
	}
}

func TestCoreX64VarArgs(t *testing.T) {
	src := `#include <stdarg.h>
int mix(int n, ...) {
    va_list ap;
    va_start(ap, n);
    int s = 0;
    s += va_arg(ap, int);
    s += va_arg(ap, int);
    s += va_arg(ap, int);
    s += va_arg(ap, int);
    s += (int)va_arg(ap, double);
    int *p = va_arg(ap, int *);
    s += *p;
    s += va_arg(ap, int);
    va_end(ap);
    return s;
}
int copy_sum(int n, ...) {
    va_list a, b;
    va_start(a, n);
    va_copy(b, a);
    int x = va_arg(a, int);
    int y = va_arg(b, int);
    int z = va_arg(b, int);
    va_end(a);
    va_end(b);
    return x * 100 + y * 10 + z;
}
double fixed_float(float f, int n, ...) {
    va_list ap;
    va_start(ap, n);
    double s = f;
    for (int i = 0; i < n; i++) s += va_arg(ap, double);
    va_end(ap);
    return s;
}
int indirect_sum(int n, ...) {
    va_list ap;
    va_start(ap, n);
    int s = 0;
    while (n-- > 0) s = s * 10 + va_arg(ap, int);
    va_end(ap);
    return s;
}
int main(void) {
    int v = 7;
    int a = mix(7, (signed char)-3, (unsigned char)200, (short)1000, -5, 2.75f, &v, 40);
    int b = copy_sum(3, 1, 2, 3);
    int c = (int)(fixed_float(1.5f, 3, 2.5, 3.5, 4.0) * 2);
    int (*fp)(int, ...) = indirect_sum;
    int d = fp(4, 9, 8, 7, 6);
    return (a - 1240) + b + c + (d - 9876);
}`
	coreRunExit(t, src, 136)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 136 {
			t.Fatalf("object varargs exit = %d, want 136", got)
		}
	}
}

func TestCoreX64AggregateVarArgs(t *testing.T) {
	src := `
struct P { int x; int y; };
struct Q { int x; int y; int z; };
int consume(int n, ...) {
    va_list ap;
    va_start(ap, n);
    struct P p = va_arg(ap, struct P);
    struct Q q = va_arg(ap, struct Q);
    p.x += 100;
    va_end(ap);
    return p.x * 1000 + p.y * 100 + q.x * 10 + q.y + q.z;
}
int main(void) {
    struct P p = {3, 4};
    struct Q q = {5, 6, 7};
    int a = consume(2, p, q);
    int (*fp)(int, ...) = consume;
    int b = fp(2, p, q);
    if (p.x != 3 || q.z != 7) return 1;
    return (a == 103463 && b == 103463) ? 42 : 2;
}`
	coreRunExit(t, src, 42)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 42 {
			t.Fatalf("object aggregate vararg exit = %d, want 42", got)
		}
	}
}

func TestCoreX64VariadicAggregateFixedAndReturn(t *testing.T) {
	src := `
struct P { int x; int y; };
struct Q { int x; int y; int z; };
int sump(struct P base, int n, ...) {
    va_list ap;
    va_start(ap, n);
    int s = base.x * 10 + base.y;
    for (int i = 0; i < n; i++) s += va_arg(ap, int);
    va_end(ap);
    return s;
}
struct P makep(int n, ...) {
    va_list ap;
    va_start(ap, n);
    struct P p;
    p.x = va_arg(ap, int) + n;
    p.y = va_arg(ap, int);
    va_end(ap);
    return p;
}
struct Q makeq(struct Q base, int n, ...) {
    va_list ap;
    va_start(ap, n);
    struct Q q;
    q.x = base.x + va_arg(ap, int);
    q.y = base.y + va_arg(ap, int);
    q.z = base.z + n;
    base.x = 99;
    va_end(ap);
    return q;
}
int main(void) {
    struct P b = {1, 2};
    int s = sump(b, 3, 4, 5, 6);
    int (*sfp)(struct P, int, ...) = sump;
    int s2 = sfp(b, 3, 4, 5, 6);
    struct P p = makep(10, 7, 8);
    struct P (*pfp)(int, ...) = makep;
    struct P p2 = pfp(10, 7, 8);
    struct Q bq = {1, 2, 3};
    struct Q q = makeq(bq, 10, 4, 5);
    struct Q (*qfp)(struct Q, int, ...) = makeq;
    struct Q q2 = qfp(bq, 10, 4, 5);
    int ok = s == 27 && s2 == 27 &&
             p.x == 17 && p.y == 8 && p2.x == 17 && p2.y == 8 &&
             q.x == 5 && q.y == 7 && q.z == 13 &&
             q2.x == 5 && q2.y == 7 && q2.z == 13 &&
             b.x == 1 && b.y == 2 && bq.x == 1 && bq.z == 3;
    return ok ? 42 : 7;
}`
	coreRunExit(t, src, 42)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 42 {
			t.Fatalf("object variadic aggregate ABI exit = %d, want 42", got)
		}
	}
}

func TestCoreX64ImportedAggregateVariadicAddress(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win32 DLL address test is Windows-only")
	}
	// wsprintfA is only used as an addressable imported symbol here; the
	// prototype exercises the variadic aggregate signature lowering and the
	// IAT thunk path without calling the mismatched target.
	src := `
struct P { int x; int y; };
extern struct P wsprintfA(int n, ...), user32;
int main(void) {
    struct P (*fp)(int, ...) = wsprintfA;
    return fp != 0 ? 42 : 1;
}`
	coreRunExit(t, src, 42)
	if got := linkCoreObjectsAndExit(t, src); got != 42 {
		t.Fatalf("object imported variadic aggregate address exit = %d, want 42", got)
	}
}

func TestCoreX64ExternalVariadicFloat(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win32 DLL variadic call is Windows-only")
	}
	src := `
extern int sprintf(char *buf, char *fmt, ...), msvcrt;
int main(void) {
    char buf[64];
    char want[] = "1.0,2.0,-3.0,4.0,5.0";
    int n = sprintf(buf, "%.1f,%.1f,%.1f,%.1f,%.1f", 1.0f, 2.0f, -3.0f, 4.0f, 5.0f);
    if (n != 20) return 1;
    for (int i = 0; i < 20; i++) {
        if (buf[i] != want[i]) return 10 + i;
    }
    if (buf[20] != 0) return 2;
    char want2[] = "42 1.0 -7 2.0 -3.0";
    n = sprintf(buf, "%d %.1f %d %.1f %.1f", 42, 1.0, -7, 2.0, -3.0);
    if (n != 18) return 3;
    for (int i = 0; i < 18; i++) {
        if (buf[i] != want2[i]) return 40 + i;
    }
    return 7;
}`
	coreRunExit(t, src, 7)
	if got := linkCoreObjectsAndExit(t, src); got != 7 {
		t.Fatalf("object external variadic float exit = %d, want 7", got)
	}
}

func TestCoreX64RegisterAllocationPressure(t *testing.T) {
	src := `
double helper(double x, double y) { return x + y; }
int main(void) {
    int a=1,b=2,c=3,d=4,e=5,f=6,g=7,h=8,i=9,j=10,k=11,l=12;
    for (int r = 0; r < 12; r++) {
        int t = a;
        a = b; b = c; c = d; d = e; e = f; f = g;
        g = h; h = i; i = j; j = k; k = l; l = t;
    }
    if (!(a == 1 && b == 2 && c == 3 && d == 4 && e == 5 && f == 6 &&
          g == 7 && h == 8 && i == 9 && j == 10 && k == 11 && l == 12))
        return 1;
    double da=1.0, db=2.0, dc=3.0, dd=4.0, de=5.0, df=6.0;
    double dg=7.0, dh=8.0, di=9.0, dj=10.0, dk=11.0, dl=12.0;
    for (int r = 0; r < 12; r++) {
        double t = da;
        da = db; db = dc; dc = dd; dd = de; de = df; df = dg;
        dg = dh; dh = di; di = dj; dj = dk; dk = dl; dl = t;
        if ((r & 3) == 0) da = helper(da, 0.0);
    }
    double s = helper(da, db);
    if (!(da == 1.0 && db == 2.0 && dc == 3.0 && s == 3.0)) return 2;
    return 42;
}`
	coreRunExit(t, src, 42)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 42 {
			t.Fatalf("object register pressure exit = %d, want 42", got)
		}
	}
}

func TestCoreX64InlineAsm(t *testing.T) {
	src := `
int g;
int addasm(int a, int b) {
    int x = a;
    __asm {
        mov eax, x
        add eax, b
        mov x, eax
    }
    return x;
}
int main(void) {
    int x;
    __asm {
        mov eax, 40
        mov x, eax
    }
    x += 2;
    __asm {
        mov eax, x
        mov g, eax
    }
    __asm {
        mov eax, g
        add eax, 1
        mov g, eax
    }
    return addasm(g, 0);
}`
	coreRunExit(t, src, 43)
	if got := linkCoreObjectsAndExit(t, src); got != 43 {
		t.Fatalf("object inline asm exit = %d, want 43", got)
	}
}

func TestCoreX64WideStrings(t *testing.T) {
	src := `
unsigned short *wp = L"hi";
unsigned short wa[] = L"AB";
static unsigned short wsa[4] = L"xy";
struct W { unsigned short s[3]; };
struct W gw = {.s = L"Q"};
int main(void) {
    unsigned short a[] = L"hello";
    static unsigned short *sp = L"z";
    struct W w = {.s = L"R"};
    if (wp[2] != 0 || wa[2] != 0 || a[5] != 0 || w.s[1] != 0) return 1;
    return wp[0] + wp[1] + wa[0] + wa[1] + a[0] + sp[0] + w.s[0] + gw.s[0] + wsa[1];
}`
	coreRunExit(t, src, 850)
	if runtime.GOOS == "windows" {
		if got := linkCoreObjectsAndExit(t, src); got != 850 {
			t.Fatalf("object wide string exit = %d, want 850", got)
		}
	}
}

func TestCoreX64StringLiterals(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win32 import + string execution is Windows-only")
	}
	src := `
extern int lstrlenA(char *s), kernel32;
int slen(char *s) { int n = 0; while (s[n] != 0) n++; return n; }
char *gp = "hi";
char *garr[2] = {"ab", "cd"};
char gs[] = "xy";
static char ssa[4] = "zz";
int main(void) {
    char *p = "hello";
    char a[] = "world";
    char b[6] = "xy";
    static char *sp = "abc";
    static char sa[4] = "zz";
    return slen(p) + slen(a) + slen(b) + slen(gp) + slen(sp)
         + gs[0] + garr[0][0] + ssa[1] + sa[2] + lstrlenA("abc");
}`
	coreRunExit(t, src, 359)
	if got := linkCoreObjectsAndExit(t, src); got != 359 {
		t.Fatalf("object string literal exit = %d, want 359", got)
	}
}

func TestCoreX64GlobalWin32FuncPtrInit(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win32 import execution is Windows-only")
	}
	coreRunExit(t, `
extern int GetCurrentProcessId(void), kernel32;
extern int GetCurrentThreadId(void), kernel32;
int (*gp)(void) = GetCurrentProcessId;
int (*gaps[2])(void) = {GetCurrentProcessId, GetCurrentThreadId};
int main(void) {
    return gp() > 0 && gaps[0]() > 0 && gaps[1]() > 0 ? 7 : 9;
}`, 7)
}

func TestCoreX64ObjectModeWin32GlobalFuncPtr(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win32 import execution is Windows-only")
	}
	src := `
extern int GetCurrentProcessId(void), kernel32;
extern int GetCurrentThreadId(void), kernel32;
int (*gp)(void) = GetCurrentProcessId;
int (*gaps[2])(void) = {GetCurrentProcessId, GetCurrentThreadId};
int main(void) {
    return gp() > 0 && gaps[0]() > 0 && gaps[1]() > 0 ? 7 : 9;
}`
	asm, _ := coreRelocAsmInternalsForUnit(t, src, "winapi_gfp")
	if !strings.Contains(asm, "__goc_iat_thunk_GetCurrentProcessId:") ||
		!strings.Contains(asm, "__goc_iat_thunk_GetCurrentThreadId:") {
		t.Fatalf("missing IAT thunks in object assembly:\n%s", asm)
	}
	if got := linkCoreObjectsAndExit(t, src); got != 7 {
		t.Fatalf("object Win32 global function pointer exit = %d, want 7", got)
	}
}

func TestCoreX64ObjectModeGlobalFuncPtr(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("linked PE execution is Windows-only")
	}
	unitA := `int add(int a, int b) { return a + b; }`
	unitB := `
int add(int a, int b);
int (*gp)(int, int) = add;
int main(void) { return gp(40, 2); }`
	if got := linkCoreObjectsAndExit(t, unitA, unitB); got != 42 {
		t.Fatalf("global function pointer across objects exit = %d, want 42", got)
	}
}

func TestCoreX64ObjectModeStaticLinkage(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("linked PE execution is Windows-only")
	}
	unitA := `
static int sg = 5;
static int sf(void) { return sg; }
int a(void) { static int x = 1; x++; return x; }
int getsg(void) { return sf(); }`
	unitB := `
int a(void);
int getsg(void);
int b(void) { static int x = 10; x++; return x; }
int main(void) { return a() + b() + getsg(); }`
	if got := linkCoreObjectsAndExit(t, unitA, unitB); got != 18 {
		t.Fatalf("multi-unit static linkage exit = %d, want 18", got)
	}
}

func TestCoreX64RelocatableBareExtern(t *testing.T) {
	asm := coreRelocAsmForUnit(t, `int helper(int); int main(void) { return helper(1); }`, "bare")
	if !strings.Contains(asm, "extern helper") || strings.Contains(asm, "extern helper,") {
		t.Fatalf("bare cross-unit extern not emitted correctly:\n%s", asm)
	}
}

func TestCoreX64FunctionPointers(t *testing.T) {
	coreRunExit(t, `
int add(int a, int b) { return a + b; }
int mul(int a, int b) { return a * b; }
int sum6(int a, int b, int c, int d, int e, int f) {
    return a + b + c + d + e + f;
}
int apply(int (*f)(int, int), int a, int b) { return f(a, b); }
int (*gp)(int, int);
int main(void) {
    int (*fp)(int, int) = add;
    int (*f6)(int, int, int, int, int, int) = sum6;
    gp = mul;
    int (*ops[2])(int, int) = {add, mul};
    int r = fp(40, 2);
    r = r + (*fp)(1, 2);
    r = r + apply(gp, 3, 4);
    r = r + ops[0](5, 6);
    r = r + ops[1](2, 3);
    r = r + f6(1, 2, 3, 4, 5, 6);
    return r;
}`, 95)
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
		`int sw(int x) { int s = 0; switch (x) { case 1: s += 1; case 2: s += 2; break; case 3: s = 10; default: s += 5; } return s; } int main(void) { return sw(1) + sw(2) + sw(3) + sw(9); }`,
		`int n(void) { static int k = 3; k += 2; return k; } int main(void) { return n() + n() * 10; }`,
		`int a[4] = {1, 2}; int b[2][2] = {{3, 4}, {[1] = 6}}; int main(void) { int c[3] = {[1] = 5}; return a[0] + a[1] + a[3] + b[0][0] + b[1][1] + c[1]; }`,
		`int mix(int a,int b,int c,int d,int e,int f,int g){return a+2*b+3*c+4*d+5*e+6*f+7*g;} int main(void){return mix(7,6,5,4,3,2,1);}`,
		`extern int GetCurrentProcessId(void), kernel32; int main(void) { return GetCurrentProcessId() > 0 ? 7 : 9; }`,
		`int add(int a,int b){return a+b;} int mul(int a,int b){return a*b;} int apply(int (*f)(int,int),int a,int b){return f(a,b);} int main(void){int (*fp)(int,int)=add; int (*ops[2])(int,int)={add,mul}; return fp(40,2)+(*fp)(1,2)+apply(mul,3,4)+ops[0](5,6)+ops[1](2,3);}`,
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
	afterAlloca, afterMem, phis, selects := 0, 0, 0, 0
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
				case core.OpSelect:
					selects++
				}
			}
		}
	}
	if afterAlloca != 0 || afterMem != 0 {
		t.Errorf("scalar memory ops survived backend mem2reg: alloca=%d mem=%d", afterAlloca, afterMem)
	}
	// The local if/else may already fold to a constant after inlining and
	// simplification; keeping phis/selects is allowed but not required.
	_ = phis + selects
}

func TestCoreX64SROAPromotesLocalStructFields(t *testing.T) {
	prog, err := parseCoreModule(t, `
struct Pair { int a; long long b; };
static int sum_pair(int x) {
    struct Pair p;
    p.a = x + 1;
    p.b = (long long)x * 3;
    return p.a + (int)p.b;
}
int main(void) { return sum_pair(9); }`)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModule(prog, false)
	if err != nil {
		t.Fatal(err)
	}
	aggregateAllocas := 0
	for _, fn := range mod.Functions {
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				if in.Op == core.OpAlloca && in.AllocType != nil && in.AllocType.IsAggregate() {
					aggregateAllocas++
				}
			}
		}
	}
	if aggregateAllocas == 0 {
		t.Fatal("test source did not produce aggregate allocas")
	}
	asm, err := EmitCoreX64(mod)
	if err != nil {
		t.Fatalf("EmitCoreX64: %v", err)
	}
	afterAlloca, afterMem := 0, 0
	for _, fn := range mod.Functions {
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				switch in.Op {
				case core.OpAlloca:
					afterAlloca++
				case core.OpLoad, core.OpStore:
					afterMem++
				}
			}
		}
	}
	if afterAlloca != 0 || afterMem != 0 {
		t.Errorf("aggregate memory ops survived SROA+mem2reg: alloca=%d mem=%d", afterAlloca, afterMem)
	}
	if got := assembleAndExitCode(t, asm); got != 37 {
		t.Fatalf("exit = %d, want 37", got)
	}
}

func TestCoreX64I32LowWordRepresentation(t *testing.T) {
	coreRunExit(t, `
int neg_value(void) { return -7; }
int main(void) {
    int a;
    int b;
    int s1;
    int s2;
    int s3;
    int q;
    int r;
    unsigned int ua;
    unsigned int ub;
    unsigned int ur;
    unsigned long long z;
    long long e;
    int sw;
    int arr[4];
    int negidx;
    int ok;
    a = neg_value();
    b = 3;
    s1 = a < b;
    s2 = a > b;
    ua = (unsigned int)a;
    ub = (unsigned int)b;
    s3 = ua > ub;
    q = a / b;
    r = a % b;
    ur = ua % ub;
    e = (long long)a;
    z = (unsigned long long)ua;
    sw = 0;
    switch (a) {
    case -7: sw = 10; break;
    case 7: sw = 20; break;
    default: sw = 30; break;
    }
    arr[0] = 10; arr[1] = 20; arr[2] = 30; arr[3] = 40;
    negidx = (arr + 2)[-1];
    ok = (s1 == 1) && (s2 == 0) && (s3 == 1) && (q == -2) && (r == -1) &&
         (ur == 0) && (e == -7) && (z == 4294967289ULL) && (sw == 10) &&
         (negidx == 20);
    return ok ? 42 : 1;
}`, 42)
}

func TestCoreX64DirectCallReturn(t *testing.T) {
	coreRunExit(t, `
int sum(int n) {
    if (n <= 0) return 0;
    return n + sum(n - 1);
}
int tail(int n) { return sum(n); }
int main(void) { return tail(4); }`, 10)
}

func TestCoreX64FixedCallArea(t *testing.T) {
	asm := coreAsmFor(t, `
int f(int n) {
    if (n <= 1) return n;
    return f(n - 1) + f(n - 1);
}
int main(void) { return f(2); }`)
	// _start + f + main each allocate one fixed outgoing call area; per-call
	// sub/add would produce additional sub rsp instructions in f. A frameless
	// prologue may fold its rbp alignment pad into the call area (32 -> 40),
	// so only count the fixed stack adjustments, not the exact size. Duplicate
	// epilogues may be merged into an out-of-line tail reached by jmp, which
	// reduces the add rsp count without adding per-call adjustments.
	subs := strings.Count(asm, "\tsub rsp, ")
	adds := strings.Count(asm, "\tadd rsp, ")
	if subs != 3 || adds < 2 {
		t.Fatalf("fixed call area not shared: sub rsp=%d add rsp=%d\n%s", subs, adds, asm)
	}
}

func TestCoreX64DirectALUReusesSecondOperand(t *testing.T) {
	emit := func(op core.Opcode, typ *core.Type, args []*core.Value, colors map[*core.Value]string) string {
		t.Helper()
		res := &core.Value{Kind: core.VReg, Type: typ}
		colors[res] = "r8"
		g := &x64Gen{regAlloc: &coreRegAllocResult{color: colors}}
		in := &core.Instr{Op: op, Args: args, Result: res}
		if err := g.emitBinary(in); err != nil {
			t.Fatalf("emitBinary: %v", err)
		}
		return g.out.String()
	}

	// u32 commutative op: dst already holds the second operand; combine the
	// first directly and skip redundant zero-extension.
	u0 := &core.Value{Kind: core.VReg, Type: core.U32}
	u1 := &core.Value{Kind: core.VReg, Type: core.U32}
	got := emit(core.OpAdd, core.U32, []*core.Value{u0, u1}, map[*core.Value]string{u0: "r9", u1: "r8"})
	if got != "\tadd r8d, r9d\n" {
		t.Fatalf("u32 add reuse emitted %q", got)
	}

	// i32 subtraction with dst holding the subtrahend uses neg+add and no
	// capture moves through rax; 32-bit representation needs no movsxd.
	i0 := &core.Value{Kind: core.VReg, Type: core.I32}
	i1 := &core.Value{Kind: core.VReg, Type: core.I32}
	got = emit(core.OpSub, core.I32, []*core.Value{i0, i1}, map[*core.Value]string{i0: "r9", i1: "r8"})
	if !strings.Contains(got, "\tneg r8d\n") || !strings.Contains(got, "\tadd r8d, r9d\n") ||
		strings.Contains(got, "movsxd") || strings.Contains(got, "rax") {
		t.Fatalf("i32 reversed sub emitted %q", got)
	}

	// Same value on both sides: x - x becomes zero directly.
	same := &core.Value{Kind: core.VReg, Type: core.I32}
	got = emit(core.OpSub, core.I32, []*core.Value{same, same}, map[*core.Value]string{same: "r8"})
	if !strings.Contains(got, "\txor r8d, r8d\n") || strings.Contains(got, "neg") || strings.Contains(got, "rax") {
		t.Fatalf("i32 self sub emitted %q", got)
	}
}

func TestCoreX64FusedSelectCompareLiveness(t *testing.T) {
	m := core.NewModule("fusedsel", core.X86_64Windows())
	id, _ := m.NewFunction("id", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"v"})
	bi := core.NewBuilder(id)
	bi.Ret(id.Params[0])

	f, _ := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32, core.I32, core.I32}, false), []string{"x", "y", "z"})
	bf := core.NewBuilder(f)
	x, y, z := f.Params[0], f.Params[1], f.Params[2]
	bit := bf.And(x, bf.ConstInt(1, core.I32))
	cond := bf.ICmp(core.CmpNe, bit, bf.ConstInt(0, core.I32))
	h := bf.Call(id, y)
	p := bf.Add(h, z)
	q := bf.Sub(h, bf.ConstInt(1, core.I32))
	sel := bf.Select(cond, p, q)
	bf.Ret(sel)

	mainFn, _ := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	bm := core.NewBuilder(mainFn)
	bm.Ret(bm.Call(f, bm.ConstInt(5, core.I32), bm.ConstInt(10, core.I32), bm.ConstInt(3, core.I32)))
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	asm, err := EmitCoreX64(m)
	if err != nil {
		t.Fatalf("EmitCoreX64: %v", err)
	}
	if got := assembleAndExitCode(t, asm); got != 13 {
		t.Fatalf("exit = %d, want 13\n%s", got, asm)
	}
}

func TestCoreX64ExternalImportCall(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win32 import execution is Windows-only")
	}
	coreRunExit(t, `
extern int GetCurrentProcessId(void), kernel32;
int main(void) {
    return GetCurrentProcessId() > 0 ? 7 : 9;
}`, 7)
}

func TestCoreX64CallerSavedAcrossCall(t *testing.T) {
	// Eight loop-carried accumulators compete for seven nonvolatile GPRs while
	// a call sits in the loop. The high-use values are allowed into caller-saved
	// registers and must be explicitly saved/restored around the call.
	asm := coreAsmFor(t, `
int inc(int x) { return x * 3 + 1; }
int f(int n) {
    int (*fp)(int) = inc;
    int x0 = 1, x1 = 2, x2 = 3, x3 = 4, x4 = 5, x5 = 6, x6 = 7, x7 = 8;
    int i;
    for (i = 0; i < n; i++) {
        if (i == 5) x0 += fp(i);
        x0 = x0 + (x0&1) + (x0&3) + (x0&7) + (x0&15) + (x0&31) + (x0&63) + (x0&127) + (x0&255) + (x0&511) + (x0&1023) + (x0&2047) + (x0&4095);
        x1 = x1 + (x1&1) + (x1&3) + (x1&7) + (x1&15) + (x1&31) + (x1&63) + (x1&127) + (x1&255) + (x1&511) + (x1&1023) + (x1&2047) + (x1&4095);
        x2 = x2 + (x2&1) + (x2&3) + (x2&7) + (x2&15) + (x2&31) + (x2&63) + (x2&127) + (x2&255) + (x2&511) + (x2&1023) + (x2&2047) + (x2&4095);
        x3 = x3 + (x3&1) + (x3&3) + (x3&7) + (x3&15) + (x3&31) + (x3&63) + (x3&127) + (x3&255) + (x3&511) + (x3&1023) + (x3&2047) + (x3&4095);
        x4 = x4 + (x4&1) + (x4&3) + (x4&7) + (x4&15) + (x4&31) + (x4&63) + (x4&127) + (x4&255) + (x4&511) + (x4&1023) + (x4&2047) + (x4&4095);
        x5 = x5 + (x5&1) + (x5&3) + (x5&7) + (x5&15) + (x5&31) + (x5&63) + (x5&127) + (x5&255) + (x5&511) + (x5&1023) + (x5&2047) + (x5&4095);
        x6 = x6 + (x6&1) + (x6&3) + (x6&7) + (x6&15) + (x6&31) + (x6&63) + (x6&127) + (x6&255) + (x6&511) + (x6&1023) + (x6&2047) + (x6&4095);
        x7 = x7 + (x7&1) + (x7&3) + (x7&7) + (x7&15) + (x7&31) + (x7&63) + (x7&127) + (x7&255) + (x7&511) + (x7&1023) + (x7&2047) + (x7&4095);
    }
    return (x0 + x1 + x2 + x3 + x4 + x5 + x6 + x7) & 255;
}
int main(void) { return f(10); }`)
	lines := strings.Split(asm, "\n")
	covered := false
	for i, l := range lines {
		if strings.TrimSpace(l) != "call r10" {
			continue
		}
		saved := map[string]string{}
		for j := i - 1; j >= 0 && j >= i-24; j-- {
			s := strings.TrimSpace(lines[j])
			if strings.HasPrefix(s, "mov [rbp-") && strings.Contains(s, "], r") {
				if k := strings.Index(s, ", "); k > 4 {
					saved[s[4:k]] = s[k+2:]
				}
			}
		}
		for j := i + 1; j < len(lines) && j < i+48; j++ {
			s := strings.TrimSpace(lines[j])
			for mem, reg := range saved {
				if s == "mov "+reg+", "+mem {
					covered = true
				}
			}
		}
	}
	if !covered {
		t.Fatalf("expected caller-saved save/restore around indirect call\n%s", asm)
	}
	if got := assembleAndExitCode(t, asm); got != 212 {
		t.Fatalf("exit = %d, want 212", got)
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

func TestCoreX64VectorReductionRuntimeBound(t *testing.T) {
	var a [16]int32
	for i := range a {
		a[i] = int32((i*7 + 3) & 15)
	}
	acc := int32(0)
	for n := 0; n <= 13; n++ {
		s := int32(0)
		for i := 0; i < n; i++ {
			s += a[i] * int32(i&3)
		}
		acc = acc*7 + s
	}
	coreRunExit(t, `
int sum(int *p, int n) {
    int s = 0;
    int i;
    for (i = 0; i < n; i++) s = s + p[i] * (i & 3);
    return s;
}
int main(void) {
    int a[16];
    int i;
    int n;
    int acc = 0;
    for (i = 0; i < 16; i++) a[i] = (i * 7 + 3) & 15;
    for (n = 0; n <= 13; n++) acc = acc * 7 + sum(a, n);
    return acc & 255;
}`, int(acc&255))
}

func TestCoreX64VectorStoreOpsRuntimeBound(t *testing.T) {
	var want int32
	var a [20]int32
	for n := 0; n <= 17; n++ {
		for i := 0; i < n; i++ {
			a[i] = ((int32(i) << 2) ^ ((int32(i) - 9) >> 1)) - int32(i)*5 + 17
		}
		for i := 0; i < n; i++ {
			want = want*3 + a[i]
		}
	}
	coreRunExit(t, `
void fill(int *p, int n) {
    int i;
    for (i = 0; i < n; i++)
        p[i] = ((i << 2) ^ ((i - 9) >> 1)) - i * 5 + 17;
}
int main(void) {
    int acc = 0;
    int n;
    int i;
    for (n = 0; n <= 17; n++) {
        int a[20];
        fill(a, n);
        for (i = 0; i < n; i++) acc = acc * 3 + a[i];
    }
    return acc & 255;
}`, int(want&255))
}

func TestCoreX64VectorUnsigned(t *testing.T) {
	var a [16]uint32
	for i := range a {
		a[i] = (uint32(i) << 3) | (uint32(i) >> 1)
	}
	acc := uint32(0)
	for n := uint32(0); n <= 13; n++ {
		s := uint32(0)
		for i := uint32(0); i < n; i++ {
			s += a[i]
		}
		acc = (acc*7 + (s & 255)) & 255
	}
	coreRunExit(t, `
void ufill(unsigned *p, unsigned n) {
    unsigned i;
    for (i = 0; i < n; i++) p[i] = (i << 3) | (i >> 1);
}
unsigned usum(unsigned *p, unsigned n) {
    unsigned s = 0;
    unsigned i;
    for (i = 0; i < n; i++) s = s + p[i];
    return s;
}
int main(void) {
    unsigned a[16];
    unsigned i;
    unsigned n;
    unsigned acc = 0;
    for (i = 0; i < 16; i++) a[i] = (i << 3) | (i >> 1);
    for (n = 0; n <= 13; n++) acc = (acc * 7 + (usum(a, n) & 255u)) & 255u;
    return (int)acc;
}`, int(acc))
}

func TestCoreX64VectorConstantBoundAndNegativeConst(t *testing.T) {
	var want int32
	for i := 0; i < 131; i++ {
		want += int32(i)*(-3) + 100
	}
	coreRunExit(t, `
int a[135];
int main(void) {
    int i;
    int s = 0;
    for (i = 0; i < 131; i++) a[i] = i * (-3) + 100;
    for (i = 0; i < 131; i++) s = s + a[i];
    return s & 255;
}`, int(want&255))
}

func TestCoreX64LibraryIntegration(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win64 PE execution is Windows-only in this slice")
	}
	prog, err := parseCoreModule(t, `
#include <string.h>
int main(void) { return (int)strlen("hello"); }`)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleUnitWithLibrary(prog, false, "libtest")
	if err != nil {
		t.Fatal(err)
	}
	asm, err := EmitCoreX64(mod)
	if err != nil {
		t.Fatal(err)
	}
	if got := assembleAndExitCode(t, asm); got != 5 {
		t.Fatalf("strlen via goclib = %d, want 5", got)
	}
}

func TestCoreX64BoolIncrementAndConstantShift(t *testing.T) {
	coreRunExit(t, `
int main(void) {
    _Bool b = 1;
    b++;
    int s = 1 << 32;
    return (b == 1 && s == 0) ? 42 : 1;
}`, 42)
}

func TestCoreX64VectorizationOptGating(t *testing.T) {
	src := `
volatile int vn = 8;
int sum(int *p, int n) {
    int s = 0;
    int i;
    for (i = 0; i < n; i++) s = s + p[i];
    return s;
}
int main(void) {
    int a[8];
    int i;
    for (i = 0; i < 8; i++) a[i] = i + 1;
    return sum(a, vn);
}`
	emit := func(opts CoreX64Options) string {
		prog, err := parseCoreModule(t, src)
		if err != nil {
			t.Fatal(err)
		}
		mod, err := GenCoreModule(prog, false)
		if err != nil {
			t.Fatal(err)
		}
		asm, err := EmitCoreX64WithOptions(mod, opts)
		if err != nil {
			t.Fatal(err)
		}
		return asm
	}
	cases := []struct {
		name string
		opts CoreX64Options
		want bool
	}{
		{"default", CoreX64Options{}, true},
		{"explicit-O0", CoreX64Options{OptSet: true, OptLevel: 0}, false},
		{"explicit-O1", CoreX64Options{OptSet: true, OptLevel: 1}, false},
		{"explicit-Os", CoreX64Options{OptSet: true, OptLevel: 2}, false},
		{"explicit-O2", CoreX64Options{OptSet: true, OptLevel: 3}, true},
		{"explicit-O3", CoreX64Options{OptSet: true, OptLevel: 4}, true},
	}
	for _, tc := range cases {
		asm := emit(tc.opts)
		got := strings.Contains(asm, "movdqu")
		if got != tc.want {
			t.Errorf("%s: vectorized = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestCoreX64ObjectModeGoclibShared(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("linked Win64 execution is Windows-only")
	}
	mainSrc := `
#include <string.h>
extern int len2(const char *s);
int main(void) { return (int)strlen("abc") + len2("de"); }`
	libSrc := `
#include <string.h>
int len2(const char *s) { return (int)strlen(s); }`
	if got := linkCoreObjectsAndExit(t, mainSrc, libSrc); got != 5 {
		t.Fatalf("linked goclib objects exit = %d, want 5", got)
	}
}

func TestCoreX64ObjectModeVectorLoop(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("linked Win64 execution is Windows-only")
	}
	mainUnit := `
extern int vsum(int *p, int n);
volatile int vn = 9;
int main(void) {
    int a[12];
    int i;
    int n = vn;
    for (i = 0; i < 12; i++) a[i] = i * 2 + 1;
    return vsum(a, n) & 255;
}`
	sumUnit := `
int vsum(int *p, int n) {
    int s = 0;
    int i;
    for (i = 0; i < n; i++) s = s + p[i];
    return s;
}`
	if got := linkCoreObjectsAndExit(t, mainUnit, sumUnit); got != 81 {
		t.Fatalf("linked vector object exit = %d, want 81", got)
	}
}

func TestCoreX64VectorEmitsSSE2Body(t *testing.T) {
	asm := coreAsmFor(t, `
void fill(int *p, int n) {
    int i;
    for (i = 0; i < n; i++)
        p[i] = ((i << 2) ^ ((i - 9) >> 1)) - i * 5 + 17;
}
int main(void) { int a[8]; fill(a, 8); return a[0]; }`)
	for _, want := range []string{
		"movdqu", "paddd", "psubd", "pmuludq", "pxor",
		"pslld", "psrad", "pshufd", "shufps",
	} {
		if !strings.Contains(asm, want) {
			t.Fatalf("vector loop assembly lacks %q:\n%s", want, asm)
		}
	}
}

func TestCoreX64VectorSkipsSmallConstantLoops(t *testing.T) {
	asm := coreAsmFor(t, `
int a[64];
int main(void) {
    int i = 0;
    int s = 0;
    while (i < 64) { a[i] = i * 3; i++; }
    i = 0;
    while (i < 64) { s += a[i]; i++; }
    return s;
}`)
	if strings.Contains(asm, "movdqu") {
		t.Fatalf("small constant-bound loops should stay scalar:\n%s", asm)
	}
}

func TestCoreX64PeepholeLoadMemForms(t *testing.T) {
	m := &core.Module{Functions: []*core.Function{{Name: "f"}}}
	asm := "section .text\nf:\n\tmov r9d, dword [r8]\n\tcmp r9d, edi\n\tret\n" +
		"\tmov r10d, dword [rsi]\n\timul r11d, r10d\n\tret\n"
	got := peepholeCoreX64(asm, m)
	for _, want := range []string{
		"\tcmp dword [r8], edi",
		"\timul r11d, dword [rsi]",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("peephole did not emit %q:\n%s", want, got)
		}
	}
}

func TestCoreX64PointerIncDecStride(t *testing.T) {
	coreRunExit(t, `
int main(void) {
    unsigned int a[4] = {10, 20, 30, 40};
    unsigned int *p = a;
    p++;
    int r = (int)*p;
    p += 2;
    p--;
    r = r * 10 + (int)*p;
    return r;
}`, 230)
}

func coreLibraryRunExit(t *testing.T, src string, want int) {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleUnitWithLibrary(prog, false, "main")
	if err != nil {
		t.Fatalf("GenCoreModuleUnitWithLibrary: %v", err)
	}
	asm, err := EmitCoreX64(mod)
	if err != nil {
		t.Fatalf("EmitCoreX64: %v", err)
	}
	if runtime.GOOS != "windows" {
		dir := t.TempDir()
		exe := filepath.Join(dir, "prog.exe")
		if _, err := goa.AssembleWithObject(asm, nil, exe, false); err != nil {
			t.Fatalf("goa assemble: %v\n%s", err, asm)
		}
		return
	}
	if got := assembleAndExitCode(t, asm); got != want {
		t.Fatalf("exit code = %d, want %d\n%s", got, want, asm)
	}
}

func TestCoreX64BitIntArithmetic(t *testing.T) {
	coreLibraryRunExit(t, `
typedef unsigned _BitInt(128) U128;
typedef signed _BitInt(128) S128;
int main(void) {
    U128 a = (U128)0 - 1;
    a = a / 3;
    U128 b = 5;
    b = b << 100;
    b = b >> 100;
    S128 s = -5;
    S128 q = s / 2;
    int r = 0;
    if (b == 5) r += 1;
    if (q == -2) r += 2;
    if (!((U128)0)) r += 4;
    if (a != 0) r += 8;
    return r;
}`, 15)
}

func TestCoreX64FusedCompareWithEntryAlloca(t *testing.T) {
	src := `
int f(int x) {
    int a[4];
    a[0] = x;
    if (x == 2047) return a[0];
    return 0;
}
int main(void) { return f(2047); }`
	asm := coreAsmFor(t, src)
	if strings.Contains(asm, "sete") || !strings.Contains(asm, "\tcmp ") {
		t.Fatalf("compare should fuse into the branch despite entry allocas:\n%s", asm)
	}
	coreRunExit(t, src, 2047)
}

func TestCoreX64SelectedCompareAcrossCall(t *testing.T) {
	src := `
int id(int x) { return x; }
int main(void) {
    int x = 5;
    int c = (x == 5);
    int y = id(3);
    if (c) return y + 39;
    return y;
}`
	asm := coreAsmFor(t, src)
	if strings.Contains(asm, "sete") {
		t.Fatalf("non-adjacent compare should be selected into the branch:\n%s", asm)
	}
	coreRunExit(t, src, 42)
}

func TestCoreX64SharedSelectCompareFlags(t *testing.T) {
	asm := coreAsmFor(t, `
int f(int x) {
    int a = 0, b = 0;
    if (x < 0) { a = 1; b = 2; }
    return a * 10 + b;
}
int main(int argc, char **argv) { return f(argc - 2); }`)
	if strings.Contains(asm, "setl") || strings.Count(asm, "cmovl") < 2 {
		t.Fatalf("shared-condition selects should reuse comparison flags:\n%s", asm)
	}
}

func TestCoreX64FusedFCmpUnorderedBranch(t *testing.T) {
	coreRunExit(t, `
int main(void) {
    double n = 0.0 / 0.0;
    int r = 0;
    if (n != n) r += 1;
    if (!(n == n)) r += 2;
    if (n < 1.0) r += 4;
    if (n > 1.0) r += 8;
    return r;
}`, 3)
}

// Keep os imported for platforms where build tags prune the execution helper
// in future slices.
var _ = os.DevNull
