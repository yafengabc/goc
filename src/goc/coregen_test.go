package compiler

import (
	"strings"
	"testing"

	"goc/common"
	"goc/frontend"
)

func parseCoreModule(t *testing.T, src string) (*frontend.Program, error) {
	t.Helper()
	toks, err := common.Preprocess(src, "core_test.c")
	if err != nil {
		t.Fatalf("preprocess: %v", err)
	}
	prog, err := frontend.Parse(toks)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if errs := frontend.CheckUnit(prog); len(errs) > 0 {
		t.Fatalf("type check: %v", errs)
	}
	return prog, nil
}

func coreIRFor(t *testing.T, src string) string {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModule(prog, false)
	if err != nil {
		t.Fatalf("GenCoreModule: %v", err)
	}
	if err := mod.Verify(); err != nil {
		t.Fatalf("core verify: %v", err)
	}
	return mod.String()
}

func TestCoreGenSimpleIfAndCall(t *testing.T) {
	src := `
int add(int a, int b) { return a + b; }
int main(void) {
    int x = add(40, 2);
    if (x > 40) x = x - 1;
    return x;
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`module "goc" target "x86_64-windows"`,
		`func @add(i32 %a, i32 %b) -> i32 {`,
		`call i32 @add(40, 2)`,
		`icmp sgt`,
		`condbr`,
		`if_then:`,
		`if_merge:`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
	// The old codegen path must keep working on the same source (differential
	// oracle until the new backend lands in M2).
	if asm := genAsm(t, src); !strings.Contains(asm, "add") {
		t.Errorf("old goc codegen unexpectedly produced no add symbol")
	}
}

func TestCoreGenLoopArrayPointer(t *testing.T) {
	src := `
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
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`func @sum(*i32 %p, i32 %n) -> i32 {`,
		`alloca [4 x i32]`,
		`gep `,
		`load i32`,
		`for_cond:`,
		`while_cond:`,
		`call i32 @sum(`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenGlobalsExternRecursion(t *testing.T) {
	src := `
int putchar(int c);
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
    return bump(2) + fib(10) + putchar(65);
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @g : i32 = 5`,
		`func @bump(i32 %d) -> i32 {`,
		`store i32`,
		`@g`,
		`call i32 @fib(`,
		`declare func @putchar(i32) -> i32`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenLogicalAndConditional(t *testing.T) {
	src := `
int pick(int a, int b, int c) {
    int x = (a < b) && (b < c);
    int y = a ? b : c;
    return x + y;
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`logic_rhs:`,
		`logic_merge:`,
		`phi i1`,
		`cond_then:`,
		`cond_else:`,
		`cond_merge:`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenGlobalZeroAndPointer(t *testing.T) {
	src := `
int *gp;
int g;
int main(void) {
    int *p = 0;
    gp = p;
    g = 7;
    return g;
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @gp : *i32 = zeroinitializer`,
		`global @g : i32 = zeroinitializer`,
		`store *i32 null`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenSwitch(t *testing.T) {
	src := `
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
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`switch %`,
		`case 0: switch_case`,
		`switch_default:`,
		`switch_case2:`,
		`br switch_case3`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
	// classify has no default fallthrough and no break-to-exit, so the
	// unreachable exit block must have been dropped.
	if strings.Contains(ir, "switch_exit:") {
		t.Errorf("unexpected unreachable switch_exit block:\n%s", ir)
	}
	if asm := genAsm(t, src); !strings.Contains(asm, "classify") {
		t.Errorf("old goc codegen unexpectedly produced no classify symbol")
	}
}

func TestCoreGenSwitchLoopContinueAndBreak(t *testing.T) {
	src := `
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
int main(void) { return calc(); }`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`switch %`,
		`for_cond:`,
		`switch_exit:`,
		`br for_cond`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenRejectsUnsupportedFloat(t *testing.T) {
	prog, err := parseCoreModule(t, `double f(double x) { return x + 1.0; }`)
	if err != nil {
		t.Fatal(err)
	}
	if mod, err := GenCoreModule(prog, false); err == nil || mod != nil {
		t.Fatalf("expected M1 float rejection, got module=%v err=%v", mod, err)
	} else if !strings.Contains(err.Error(), "floating-point") {
		t.Fatalf("unexpected float error: %v", err)
	}
}
