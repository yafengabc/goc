package compiler

import (
	"runtime"
	"testing"

	"goc/core"
	"goc/core/interp"
)

func interpCoreModuleMain(t *testing.T, mod *core.Module) int64 {
	t.Helper()
	vm, err := interp.New(mod, interp.Options{StackSize: 1 << 18})
	if err != nil {
		t.Fatalf("interp.New: %v", err)
	}
	got, err := vm.Main()
	if err != nil {
		t.Fatalf("interp main: %v\n%s", err, mod.String())
	}
	return got
}

func interpCoreSrcTarget(t *testing.T, src string, ti *core.TargetInfo, optimize bool) int64 {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleTarget(prog, ti, "u")
	if err != nil {
		t.Fatalf("GenCoreModuleTarget: %v", err)
	}
	if optimize {
		if err := optimizeCoreForMIR(mod); err != nil {
			t.Fatalf("optimizeCoreForMIR: %v", err)
		}
	}
	return interpCoreModuleMain(t, mod)
}

func TestInterpreterMatchesRV32(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"fp_recursion", `
int g = 7;
int *p = &g;
int add(int a, int b) { return a + b; }
int (*fp)(int, int) = add;
int fib(int n) { if (n < 2) return n; return fib(n - 1) + fib(n - 2); }
int main(void) { return *p + fp(2, 3) + fib(10); }`},
		{"crc32_loop", `
int data[64];
int main(void) {
    int i;
    int j;
    unsigned crc;
    i = 0;
    while (i < 64) {
        data[i] = (i * 37 + 5) & 255;
        i++;
    }
    crc = 4294967295u;
    i = 0;
    while (i < 64) {
        crc ^= data[i];
        j = 0;
        while (j < 8) {
            if (crc & 1u) crc = (crc >> 1) ^ 3988292384u;
            else crc >>= 1;
            j++;
        }
        i++;
    }
    return ~crc;
}`},
		{"i64_pairs", `
long long g;
long long sumto(int n) {
    long long acc = 0;
    int i;
    for (i = 0; i < n; i++) acc += (long long)i * 3LL;
    g = acc;
    if (acc > 100000000000LL) acc = acc - 1;
    else acc = acc + 1;
    return acc;
}
int main(void) {
    long long x;
    long long y;
    unsigned long long u;
    int c;
    long long t;
    x = sumto(100);
    y = x >> 3;
    u = (unsigned long long)x;
    u = u << 3;
    c = (x > y) + (u > (unsigned long long)x);
    t = x > y ? x : y;
    return (int)((x + y + (long long)u + t) & 65535) + c;
}`},
		{"i64_switch", `
int sw(long long x) {
    switch (x) {
    case 0: return 10;
    case 1099511627776LL: return 20;
    case -3: return 30;
    case 4886718345LL: return 40;
    default: return 50;
    }
}
int main(void) {
    return sw(0) + sw(1099511627776LL) * 2 + sw(-3) * 3 + sw(4886718345LL) * 4 + sw(1) * 5 + sw(4886718344LL);
}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			want := runRiscvCoreSrc(t, tc.src)
			raw := interpCoreSrcTarget(t, tc.src, core.RV32(), false)
			if uint32(raw) != want {
				t.Errorf("unoptimized interpreter = %d, rv32 = %d", raw, want)
			}
			opt := interpCoreSrcTarget(t, tc.src, core.RV32(), true)
			if uint32(opt) != want {
				t.Errorf("optimized interpreter = %d, rv32 = %d", opt, want)
			}
		})
	}
}

func TestInterpreterMatchesX64Native(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("x64 native execution requires Windows")
	}
	cases := []struct {
		name string
		src  string
	}{
		{"simple_if_call", `
int add(int a, int b) { return a + b; }
int main(void) {
    int x = add(40, 2);
    if (x > 40) x = x - 1;
    return x;
}`},
		{"loop_array_pointer", `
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
}`},
		{"globals_recursion", `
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
}`},
		{"switch", `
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
}`},
		{"varargs", `#include <stdarg.h>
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
}`},
		{"floats", `
double gd = 1.5;
double mix(double a, float b) { return a + b * 2.0; }
int main(void) {
    double x = 1.25;
    float y = 2.5f;
    double r = mix(x, y) + gd;
    return (int)(r * 10.0);
}`},
		{"mixed_struct_float", `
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
}`},
		{"aggregate_copy_global_init", `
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
}`},
		{"bitfields", `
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
}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			native := int64(assembleAndExitCode(t, coreAsmFor(t, tc.src)))
			got, err := interpCoreSrcX64(t, tc.src)
			if err != nil {
				t.Fatalf("interpreter: %v", err)
			}
			if got != native {
				t.Errorf("interpreter = %d, x64 native = %d", got, native)
			}
		})
	}
}

func interpCoreSrcX64(t *testing.T, src string) (int64, error) {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		return 0, err
	}
	mod, err := GenCoreModule(prog, false)
	if err != nil {
		return 0, err
	}
	vm, err := interp.New(mod, interp.Options{StackSize: 1 << 18})
	if err != nil {
		return 0, err
	}
	return vm.Main()
}
