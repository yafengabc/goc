package compiler

import (
	"strings"
	"testing"

	"goc/core"
	"goc/core/amd64"
	"goc/core/machine"
)

func TestX64VariadicMIRLowering(t *testing.T) {
	src := `
int printf(const char *, ...);
int mix(int n, ...) {
    va_list ap;
    va_start(ap, n);
    int s = 0;
    s += va_arg(ap, int);
    s += va_arg(ap, double) > 0.0 ? 1 : 0;
    int *p = va_arg(ap, int *);
    s += *p;
    va_end(ap);
    return s + n;
}
int main(void) {
    int v = 3;
    int r = mix(2, 5, 1.5f, &v);
    double d = (double)v + 0.25;
    printf("%.2f\n", d);
    return r + (int)(d * 2.0);
}`
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModule(prog, false)
	if err != nil {
		t.Fatalf("GenCoreModule: %v", err)
	}
	mir, err := amd64.LowerModule(mod)
	if err != nil {
		t.Fatalf("amd64.LowerModule: %v", err)
	}
	if err := mir.Verify(); err != nil {
		t.Fatalf("MIR verify: %v\n%s", err, mir)
	}
	mix := mir.Function("mix")
	if mix == nil || !mix.Variadic {
		t.Fatalf("mix variadic metadata = %+v", mix)
	}
	vaStarts := 0
	for _, blk := range mix.Blocks {
		for _, in := range blk.Instrs {
			if in.Op == machine.OpVaStart {
				vaStarts++
				if in.Size != 1 {
					t.Fatalf("mix va_start fixed slots = %d, want 1", in.Size)
				}
			}
		}
	}
	if vaStarts != 1 {
		t.Fatalf("mix va_start count = %d\n%s", vaStarts, mix)
	}
	main := mir.Function("main")
	if main == nil {
		t.Fatal("missing main")
	}
	calls := map[string]int{}
	for _, blk := range main.Blocks {
		for _, in := range blk.Instrs {
			if in.Op == machine.OpCall && !in.Indirect {
				calls[in.Callee]++
			}
		}
	}
	if calls["mix"] != 1 || calls["printf"] != 1 {
		t.Fatalf("main calls = %+v\n%s", calls, main)
	}
	if !strings.Contains(mir.String(), "x64fconst") || !strings.Contains(mir.String(), "x64inttofp") {
		t.Fatalf("expected float constant/int-to-double ops in printf main:\n%s", mir)
	}
}

func TestX64VariadicMIRLoweringSysV(t *testing.T) {
	src := `
int printf(const char *, ...);
int sum(int n, ...) {
    va_list ap;
    va_start(ap, n);
    int s = 0;
    for (int i = 0; i < n; i++) s += va_arg(ap, int);
    double d = va_arg(ap, double);
    va_list aq;
    va_copy(aq, ap);
    double e = va_arg(ap, double) + va_arg(aq, double);
    va_end(ap);
    va_end(aq);
    return s + (int)(d + e);
}
int main(void) {
    int r = sum(3, 1, 2, 3, 1.5, 2.5, 4.0);
    printf("%.2f\n", 1.25);
    return r;
}`
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleTarget(prog, core.X86_64Linux(), "")
	if err != nil {
		t.Fatalf("GenCoreModuleTarget: %v", err)
	}
	if err := optimizeCoreForMIR(mod); err != nil {
		t.Fatalf("optimize: %v", err)
	}
	mir, err := amd64.LowerModule(mod)
	if err != nil {
		t.Fatalf("amd64.LowerModule: %v", err)
	}
	if err := mir.Verify(); err != nil {
		t.Fatalf("MIR verify: %v\n%s", err, mir)
	}
	sumFn := mir.Function("sum")
	if sumFn == nil || !sumFn.Variadic {
		t.Fatalf("sum variadic metadata = %+v", sumFn)
	}
	vaStarts, copies := 0, 0
	for _, blk := range sumFn.Blocks {
		for _, in := range blk.Instrs {
			if in.Op == machine.OpVaStart {
				vaStarts++
				if in.Size != 1 {
					t.Fatalf("sum va_start fixed slots = %d, want 1", in.Size)
				}
			}
			if in.Op == machine.OpAlloca && in.Size == 24 {
				copies++
			}
		}
	}
	if vaStarts != 1 || copies != 1 {
		t.Fatalf("SysV va_start=%d va_copy alloca=%d, want 1/1\n%s", vaStarts, copies, sumFn)
	}
	asm, err := amd64.EmitModuleWithOptions(mir, amd64.EmitOptions{
		Verify: machine.VerifyFull,
		Syntax: amd64.SyntaxATT,
	})
	if err != nil {
		t.Fatalf("emit AT&T: %v\n%s", err, mir)
	}
	for _, want := range []string{
		"movzbl %al, %r10d", "testl %r10d, %r10d", "movdqu %xmm0,",
		"movl $8,", "movl $48,", "$176", "movl $1, %eax", "call printf",
	} {
		if !strings.Contains(asm, want) {
			t.Fatalf("SysV variadic asm missing %q:\n%s", want, asm)
		}
	}
}
