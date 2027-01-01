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

func TestCoreGenStaticLocals(t *testing.T) {
	src := `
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
    return next() + other() + bump(0);
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @__goc_static_0_n : i32 = 0`,
		`global @__goc_static_1_n : i32 = 10`,
		`global @__goc_static_2_a : [3 x i32] = zeroinitializer`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
	// The static array is a global object, not a per-call alloca.
	if strings.Contains(ir, `alloca [3 x i32]`) {
		t.Errorf("static array unexpectedly produced a local alloca:\n%s", ir)
	}
}

func TestCoreGenLocalArrayInitializers(t *testing.T) {
	src := `
int main(void) {
    int a[5] = {1, 2, 3};
    int b[] = {10, 20, 30, 40};
    int m[2][2] = {{1, 2}, {[1] = 5}};
    int z[3] = {};
    int x = {7};
    int y = {};
    return a[0] + b[3] + m[1][1] + z[0] + x + y;
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`alloca [5 x i32]`,
		`alloca [4 x i32]`,
		`alloca [2 x [2 x i32]]`,
		`store i32 1,`,
		`store i32 3,`,
		`store i32 5,`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenGlobalAndStaticArrayInitializers(t *testing.T) {
	src := `
int ga[5] = {1, 2, 3};
int gb[5] = {[2] = 9, [4] = 10};
int gm[2][2] = {{1, 2}, {[1] = 7}};
int gz[3] = {};
int sf(void) { static int s[4] = {5, 6}; return s[2]; }
int main(void) { return ga[0] + gb[2] + gm[1][1] + gz[0] + sf(); }`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @ga : [5 x i32] = [1, 2, 3, 0, 0]`,
		`global @gb : [5 x i32] = [0, 0, 9, 0, 10]`,
		`global @gm : [2 x [2 x i32]] = [1, 2, 0, 7]`,
		`global @gz : [3 x i32] = zeroinitializer`,
		`global @__goc_static_0_s : [4 x i32] = [5, 6, 0, 0]`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenRejectsNonConstantStaticArrayInit(t *testing.T) {
	prog, err := parseCoreModule(t, `int g(void) { return 1; } int main(void) { static int a[2] = {g(), 2}; return a[0]; }`)
	if err != nil {
		t.Fatal(err)
	}
	if mod, err := GenCoreModule(prog, false); err == nil || mod != nil {
		t.Fatalf("expected non-constant static array initializer rejection, got module=%v err=%v", mod, err)
	} else if !strings.Contains(err.Error(), "initializer") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCoreGenFunctionPointers(t *testing.T) {
	src := `
int add(int a, int b) { return a + b; }
int mul(int a, int b) { return a * b; }
int apply(int (*f)(int, int), int a, int b) { return f(a, b); }
int (*gp)(int, int);
int main(void) {
    int (*fp)(int, int) = add;
    gp = mul;
    int (*ops[2])(int, int) = {add, mul};
    return fp(40, 2) + (*fp)(1, 2) + apply(gp, 3, 4) + ops[0](5, 6) + ops[1](2, 3);
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`func @apply(*(i32, i32) -> i32 %f, i32 %a, i32 %b) -> i32 {`,
		`alloca *(i32, i32) -> i32`,
		`store *(i32, i32) -> i32 @add,`,
		`store *(i32, i32) -> i32 @mul, @gp`,
		`call i32 %`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenInternalLinkageMetadata(t *testing.T) {
	src := `
static int sg = 5;
static int sf(void) { return sg; }
int pub(void) { static int local = 2; return sf() + local; }`
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleUnit(prog, false, "u")
	if err != nil {
		t.Fatal(err)
	}
	internals := mod.InternalSymbols()
	for _, name := range []string{"__goc_static_u_0_sg", "__goc_static_fn_u_sf", "__goc_static_u_1_local"} {
		if !internals[name] {
			t.Errorf("internal symbol %q missing from %v", name, internals)
		}
	}
	if internals["pub"] {
		t.Errorf("public function pub incorrectly marked internal")
	}
}

func TestCoreGenFunctionPointerInitializers(t *testing.T) {
	src := `
int add(int a, int b) { return a + b; }
int mul(int a, int b) { return a * b; }
int (*gp)(int, int) = add;
int (*gops[2])(int, int) = {add, mul};
static int (*sp)(int, int) = &mul;
int main(void) {
    static int (*fp)(int, int) = add;
    return gp(1, 2) + gops[1](3, 4) + sp(2, 3) + fp(4, 5);
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @gp : *(i32, i32) -> i32 = @add`,
		`global @gops : [2 x *(i32, i32) -> i32] = [@add, @mul]`,
		`global @sp : *(i32, i32) -> i32 = @mul`,
		`global @__goc_static_0_fp : *(i32, i32) -> i32 = @add`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenGlobalWin32FuncPtrInit(t *testing.T) {
	src := `
extern int GetCurrentProcessId(void), kernel32;
extern int GetCurrentThreadId(void), kernel32;
int (*gp)(void) = GetCurrentProcessId;
int (*gaps[2])(void) = {GetCurrentProcessId, GetCurrentThreadId};
int main(void) {
    return gp() > 0 && gaps[0]() > 0 && gaps[1]() > 0 ? 7 : 9;
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @gp : *() -> i32 = @GetCurrentProcessId`,
		`global @gaps : [2 x *() -> i32] = [@GetCurrentProcessId, @GetCurrentThreadId]`,
		`declare func @GetCurrentProcessId() -> i32 import "kernel32"`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenGlobalAddressInitializers(t *testing.T) {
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
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @g : i32 = 40`,
		`global @p : *i32 = @g`,
		`global @arr : [2 x *i32] = [@g, null]`,
		`global @sp : *i32 = @g`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenGlobalArrayDecayInitializers(t *testing.T) {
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
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @ga : [3 x i32] = [10, 20, 30]`,
		`global @p : *i32 = @ga`,
		`global @q : *i32 = @ga`,
		`global @arr : [2 x *i32] = [@ga, @ga]`,
		`global @sp : *i32 = @ga`,
		`global @__goc_static_0_lp : *i32 = @ga`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenNonZeroArrayElementInitializers(t *testing.T) {
	src := `
int ga[4] = {10, 20, 30, 40};
int *p = &ga[1 + 1];
int *arr[2] = {&ga[1], &ga[3]};
static int *sp = &ga[1];
int main(void) {
    static int *lp = &ga[3];
    return *p + *arr[0] + *arr[1] + *sp + *lp;
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @p : *i32 = @ga+8`,
		`global @arr : [2 x *i32] = [@ga+4, @ga+12]`,
		`global @sp : *i32 = @ga+4`,
		`global @__goc_static_0_lp : *i32 = @ga+12`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenNestedAndPointerArithmeticInitializers(t *testing.T) {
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
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @p0 : *i32 = @m+8`,
		`global @p1 : *i32 = @m+12`,
		`global @p2 : *i32 = @m+12`,
		`global @row : *[2 x i32] = @m+8`,
		`global @pa : [3 x *i32] = [@m+8, @m+12, @m+4]`,
		`global @sp : *i32 = @m+12`,
		`global @__goc_static_0_lp : *i32 = @m+12`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenRejectsPointerBeforeGlobal(t *testing.T) {
	prog, err := parseCoreModule(t, `int ga[3]; int *p = &ga[0] - 1; int main(void) { return p[0]; }`)
	if err != nil {
		t.Fatal(err)
	}
	if mod, err := GenCoreModule(prog, false); err == nil || mod != nil {
		t.Fatalf("expected pointer-before-global rejection, got module=%v err=%v", mod, err)
	} else if !strings.Contains(err.Error(), "before global") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCoreGenRejectsOutOfRangeArrayElementStaticInit(t *testing.T) {
	prog, err := parseCoreModule(t, `int ga[3]; int *p = &ga[4]; int main(void) { return p[0]; }`)
	if err != nil {
		t.Fatal(err)
	}
	if mod, err := GenCoreModule(prog, false); err == nil || mod != nil {
		t.Fatalf("expected &ga[4] static initializer rejection, got module=%v err=%v", mod, err)
	} else if !strings.Contains(err.Error(), "out of range") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCoreGenRejectsNonConstantArrayElementStaticInit(t *testing.T) {
	prog, err := parseCoreModule(t, `int ga[3]; int i = 1; int *p = &ga[i]; int main(void) { return p[0]; }`)
	if err != nil {
		t.Fatal(err)
	}
	if mod, err := GenCoreModule(prog, false); err == nil || mod != nil {
		t.Fatalf("expected &ga[i] static initializer rejection, got module=%v err=%v", mod, err)
	} else if !strings.Contains(err.Error(), "constant index") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCoreGenStringLiterals(t *testing.T) {
	src := `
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
         + gs[0] + garr[0][0] + ssa[1] + sa[2];
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @__goc_str_0 : [3 x i8] = bytes [104, 105, 0]`,
		`global @gp : *i8 = @__goc_str_0`,
		`global @garr : [2 x *i8] = [@__goc_str_1, @__goc_str_2]`,
		`global @__goc_str_1 : [3 x i8] = bytes [97, 98, 0]`,
		`global @__goc_str_2 : [3 x i8] = bytes [99, 100, 0]`,
		`global @gs : [3 x i8] = bytes [120, 121, 0]`,
		`global @ssa : [4 x i8] = bytes [122, 122, 0, 0]`,
		`global @__goc_static_0_sp : *i8 = @__goc_str_4`,
		`global @__goc_str_4 : [4 x i8] = bytes [97, 98, 99, 0]`,
		`global @__goc_static_1_sa : [4 x i8] = bytes [122, 122, 0, 0]`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenUnions(t *testing.T) {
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
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @gu : @U union{i: i32, f: f32, u: u32} = zeroinitializer`,
		`alloca @U union{i: i32, f: f32, u: u32}`,
		`alloca @Box {tag: i32, val: @U union{i: i32, f: f32, u: u32}}`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenGlobalAggregateInitializers(t *testing.T) {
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
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @gp : @P {x: i32, y: i32} = bytes [3, 0, 0, 0, 4, 0, 0, 0]`,
		`global @gq : @Q {c: i8, d: f64, a: [2 x i32]} = bytes [65, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 248, 63, 7, 0, 0, 0, 8, 0, 0, 0]`,
		`global @gu : @U union{i: i32, d: f64} = bytes [42, 0, 0, 0, 0, 0, 0, 0]`,
		`global @__goc_static_0_sp : @P {x: i32, y: i32} = bytes [5, 0, 0, 0, 6, 0, 0, 0]`,
		`bitcast %t1 to *i8`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenBitFields(t *testing.T) {
	src := `
struct B { unsigned int a:3; unsigned int b:5; int c:6; int d:10; unsigned char e:4; unsigned char f:4; };
int main(void) {
    struct B s;
    s.a = 5; s.b = 17; s.c = -5; s.d = 300; s.e = 10; s.f = 3;
    int r = s.a + s.b + s.c + s.d + s.e + s.f;
    s.a += 2; s.c -= 1; s.e++;
    return r + s.e;
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`alloca @B {a: u32, b: u32, c: i32, d: i32, e: u8, f: u8}`,
		`lshr`,
		`ashr`,
		`shl`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenAggregateByValue(t *testing.T) {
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
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`func @make(*@P {x: i32, y: i32} %__sret, i32 %a, i32 %b) -> void {`,
		`func @sum(*@P {x: i32, y: i32} %p) -> i32 {`,
		`func @add(*@P {x: i32, y: i32} %__sret, *@P {x: i32, y: i32} %a, *@P {x: i32, y: i32} %b) -> void {`,
		`call void @make(`,
		`call i32 @sum(`,
		`call void %`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenGotoLabels(t *testing.T) {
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
int dead(int x) {
    return 1;
    x = 9;
}
int main(void) {
    int k = 0;
again:
    k++;
    if (k < 3) goto again;
    return sum_to(5) + nested(0) + dead(0) + k;
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`br label_cond`,
		`label_body:`,
		`label_cond:`,
		`br label_body`,
		`br label_L`,
		`label_L:`,
		`br label_again`,
		`label_again:`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
	if strings.Contains(ir, "\ndead:") {
		t.Errorf("pruned unreachable block survived in IR:\n%s", ir)
	}
}

func TestCoreGenRejectsDuplicateLabel(t *testing.T) {
	prog, err := parseCoreModule(t, `
int main(void) {
L:
    return 1;
L:
    return 2;
}`)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := GenCoreModule(prog, false); err == nil || !strings.Contains(err.Error(), "duplicate label") {
		t.Fatalf("duplicate label error = %v", err)
	}
}

func TestCoreGenVarArgsBuiltins(t *testing.T) {
	src := `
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
int copy(int n, ...) {
    va_list a, b;
    va_start(a, n);
    va_copy(b, a);
    int x = va_arg(a, int);
    int y = va_arg(b, int);
    va_end(a);
    return x * 10 + y;
}
int main(void) {
    int v = 3;
    return mix(2, 5, 1.5f, &v) + copy(2, 4, 7);
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`func @mix(i32 %n, ...) -> i32 {`,
		`va_start`,
		`bitcast`,
		`fpext`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenAggregateVarArg(t *testing.T) {
	src := `
struct P { int x; int y; };
struct Q { int x; int y; int z; };
int f(int n, ...);
extern int g(int n, ...), user32;
int use(int n, ...) {
    va_list ap;
    va_start(ap, n);
    struct P p = va_arg(ap, struct P);
    struct Q q = va_arg(ap, struct Q);
    va_end(ap);
    return p.x + q.z;
}
int main(void) {
    struct P p = {1, 2};
    struct Q q = {3, 4, 5};
    return f(1, p) + use(2, p, q) + g(1, p, q);
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`func @use(i32 %n, ...) -> i32 {`,
		`va_start`,
		`inttoptr`,
		`declare func @g(i32, ...) -> i32 import "user32"`,
		`call i32 @g(`,
		`load u64`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenDLLAggregateABI(t *testing.T) {
	src := `
struct P { int x; int y; };
struct Q { int x; int y; int z; };
struct B { char c; };
struct S2 { short a; short b; };
extern struct P getp(int a, int b), user32;
extern struct B getb(void), user32;
extern struct S2 gets2(void), user32;
extern struct Q getq(int a, int b), user32;
extern int usep(struct Q q, struct B b, struct S2 s), user32;
int main(void) {
    struct P p = getp(1, 2);
    struct Q q = {1, 2, 3};
    struct B b = getb();
    struct S2 s = gets2();
    q = getq(4, 5);
    return p.x + usep(q, b, s);
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`declare func @getp(i32, i32) -> u64 import "user32"`,
		`declare func @getb() -> u8 import "user32"`,
		`declare func @gets2() -> u32 import "user32"`,
		`declare func @getq(*@Q {x: i32, y: i32, z: i32}, i32, i32) -> void import "user32"`,
		`declare func @usep(*@Q {x: i32, y: i32, z: i32}, u8, u32) -> i32 import "user32"`,
		`call u64 @getp(1, 2)`,
		`call void @getq(`,
		`store u64`,
		`load u8`,
		`load u32`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenImportedAggregateWrapper(t *testing.T) {
	src := `
struct P { int x; int y; };
struct Q { int x; int y; int z; };
extern struct P getp(int a, int b), user32;
extern int usep(struct Q q, struct P p), user32;
int main(void) {
    struct P (*gp)(int, int) = getp;
    int (*up)(struct Q, struct P) = usep;
    struct P p = gp(1, 2);
    struct Q q = {1, 2, 3};
    return up(q, p) + p.x;
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`func @__goc_dllagg_1_getp(*@P {x: i32, y: i32} %p0, i32 %p1, i32 %p2) -> void {`,
		`call u64 @getp(%p1, %p2)`,
		`store u64`,
		`call i32 @usep(%p0, `,
		`declare func @getp(i32, i32) -> u64 import "user32"`,
		`declare func @usep(*@Q {x: i32, y: i32, z: i32}, u64) -> i32 import "user32"`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenImportedAggregateVariadicAddress(t *testing.T) {
	src := `
struct P { int x; int y; };
extern struct P getp(int a, ...), user32;
int main(void) {
    struct P (*fp)(int, ...) = getp;
    return fp != 0 ? 42 : 1;
}`
	ir := coreIRFor(t, src)
	if strings.Contains(ir, "__goc_dllagg_") {
		t.Errorf("variadic imported aggregate function should use Win64 ABI directly, got wrapper:\n%s", ir)
	}
	for _, want := range []string{
		`declare func @getp(i32, ...) -> u64 import "user32"`,
		`@getp`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenInlineAsm(t *testing.T) {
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
    __asm {
        mov eax, x
        mov g, eax
    }
    return addasm(g, 2);
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`inline_asm`,
		`b=%`,
		`x=%`,
		`g=@g`,
		`mov eax, 40`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenWideStrings(t *testing.T) {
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
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @wp : *u16 = @__goc_str_0`,
		`global @__goc_str_0 : [3 x u16] = bytes [104, 0, 105, 0, 0, 0]`,
		`global @wa : [3 x u16] = bytes [65, 0, 66, 0, 0, 0]`,
		`global @wsa : [4 x u16] = bytes [120, 0, 121, 0, 0, 0, 0, 0]`,
		`global @gw : @W {s: [3 x u16]} = bytes [81, 0, 0, 0, 0, 0]`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenAnonymousMembers(t *testing.T) {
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
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @go : @Outer`,
		`alloca @Outer`,
		`gep `,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenExternalImportLibrary(t *testing.T) {
	src := `
extern int GetCurrentProcessId(void), kernel32;
int main(void) { return GetCurrentProcessId() > 0 ? 7 : 9; }`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`call i32 @GetCurrentProcessId()`,
		`declare func @GetCurrentProcessId() -> i32 import "kernel32"`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenFloatAndStructIR(t *testing.T) {
	src := `
struct Pair { int a; double b; };
struct Pair gp;
double f(double x, float y) { return x + y * 2.0; }
int main(void) {
    struct Pair p = {3, 1.5};
    p.b = f(p.b, 2.0f);
    return p.a + (int)p.b;
}`
	ir := coreIRFor(t, src)
	for _, want := range []string{
		`global @gp : @Pair {a: i32, b: f64} = zeroinitializer`,
		`func @f(f64 %x, f32 %y) -> f64 {`,
		`fpext %t5 to f64`,
		`fmul %t7, 2`,
		`fadd %t4, %t8`,
		`alloca @Pair {a: i32, b: f64}`,
		`gep %t0, 0, 1`,
		`store f64 1.5, %t15`,
		`fptosi %t33 to i32`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenLongDoubleMSVC(t *testing.T) {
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
	ir := coreIRFor(t, src)
	if strings.Contains(ir, "f80") || strings.Contains(ir, "f128") {
		t.Errorf("Windows MSVC long double should lower to f64:\n%s", ir)
	}
	for _, want := range []string{
		`func @mix(f64 %a, f64 %b) -> f64 {`,
		`global @g : f64 = 1.5`,
		`alloca @S {c: i8, d: f64}`,
	} {
		if !strings.Contains(ir, want) {
			t.Errorf("IR missing %q:\n%s", want, ir)
		}
	}
}

func TestCoreGenRejectsLinuxLongDouble(t *testing.T) {
	prog, err := parseCoreModule(t, `int main(void) { long double x = 1.0L; return (int)x; }`)
	if err != nil {
		t.Fatal(err)
	}
	if mod, err := GenCoreModule(prog, true); err == nil || mod != nil {
		t.Fatalf("expected Linux long double rejection, got module=%v err=%v", mod, err)
	} else if !strings.Contains(err.Error(), "long double") || !strings.Contains(err.Error(), "x87") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestCoreGenExternGlobalDeclarations(t *testing.T) {
	ir := coreIRFor(t, `
extern int shared_value;
int read(void) { return shared_value; }`)
	if !strings.Contains(ir, `declare global @shared_value : i32`) {
		t.Errorf("IR missing external global declaration:\n%s", ir)
	}

	// A definition in the same program wins; no conflicting declaration is
	// emitted alongside it.
	ir = coreIRFor(t, `
extern int shared_value;
int shared_value = 3;
int read(void) { return shared_value; }`)
	if strings.Contains(ir, `declare global @shared_value`) {
		t.Errorf("definition should suppress external declaration:\n%s", ir)
	}
	if !strings.Contains(ir, `global @shared_value : i32 = 3`) {
		t.Errorf("IR missing definition:\n%s", ir)
	}
}
