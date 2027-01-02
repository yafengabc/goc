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

func TestCoreRiscvAsmRunCrc32AndPointerWidth(t *testing.T) {
	crcSrc := `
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
}`
	if got := runRiscvCoreSrc(t, crcSrc); got != 1271955429 {
		t.Fatalf("rv32 crc32 returned %d, want 1271955429", got)
	}
	ptrSrc := `
int a[5];
int main(void) {
    int *p;
    int *q;
    p = &a[0];
    q = &a[4];
    return (int)(q - p) + (int)sizeof(a);
}`
	if got := runRiscvCoreSrc(t, ptrSrc); got != 24 {
		t.Fatalf("rv32 pointer-width test returned %d, want 24", got)
	}
}

func TestCoreRiscvAsmRunI64Pairs(t *testing.T) {
	src := `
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
}`
	// Reference computed by host gcc for the same source (see docs log).
	if got := runRiscvCoreSrc(t, src); got != 19296 {
		t.Fatalf("rv32 i64 pair program returned %d, want 19296", got)
	}
}

func TestCoreRiscvAsmRunI64ParamsAndCalls(t *testing.T) {
	src := `
long long mix(int a, long long b, int c) {
    long long x;
    x = b * 3LL + (long long)a - (long long)c;
    x = x ^ 0x123456789aLL;
    return x;
}
long long addpair(long long a, long long b) { return a + b; }
int main(void) {
    long long r;
    r = addpair(mix(5, 1000000000000LL, 7), 0x7000000000LL);
    return (int)(r & 65535) + (int)((r >> 40) & 15);
}`
	if got := runRiscvCoreSrc(t, src); got != 22375 {
		t.Fatalf("rv32 i64 param/call program returned %d, want 22375", got)
	}
}

func TestCoreRiscvAsmRunI64Spills(t *testing.T) {
	src := `
int many(int n) {
  long long a0=n+1LL; long long a1=n+2LL; long long a2=n+3LL; long long a3=n+4LL;
  long long a4=n+5LL; long long a5=n+6LL; long long a6=n+7LL; long long a7=n+8LL;
  long long a8=n+9LL; long long a9=n+10LL; long long a10=n+11LL; long long a11=n+12LL;
  long long a12=n+13LL; long long a13=n+14LL; long long a14=n+15LL; long long a15=n+16LL;
  long long s;
  s = a0*3LL + a1*5LL + a2*7LL + a3*11LL + a4*13LL + a5*17LL + a6*19LL + a7*23LL;
  s = s + a8*29LL + a9*31LL + a10*37LL + a11*41LL + a12*43LL + a13*47LL + a14*53LL + a15*59LL;
  return (int)(s & 0x7fffffff) % 100000;
}
int main(void){ return many(7); }`
	if got := runRiscvCoreSrc(t, src); got != 8054 {
		t.Fatalf("rv32 i64 spill program returned %d, want 8054", got)
	}
}

func TestCoreRiscvAsmRunI64DivRemAndSwitch(t *testing.T) {
	divSrc := `
unsigned long long ua[5] = {0ULL, 1ULL, 0xffffffffffffffffULL, 0x8000000000000000ULL, 12345678901234567ULL};
unsigned long long ub[4] = {1ULL, 3ULL, 0x100000000ULL, 0x7fffffffffffffffULL};
long long sa[5] = {0LL, 1LL, -1LL, -9223372036854775807LL - 1LL, -12345678901234567LL};
long long sb[4] = {1LL, -3LL, -4294967296LL, 9223372036854775807LL};
int main(void) {
    unsigned long long uaacc;
    unsigned long long acc;
    int i;
    int j;
    uaacc = 0ULL;
    for (i = 0; i < 5; i++) {
        for (j = 0; j < 4; j++) {
            unsigned long long q;
            unsigned long long r;
            q = ua[i] / ub[j];
            r = ua[i] % ub[j];
            uaacc = uaacc * 131ULL + q * 17ULL + r;
        }
    }
    acc = 0ULL;
    for (i = 0; i < 5; i++) {
        for (j = 0; j < 4; j++) {
            long long q;
            long long r;
            q = sa[i] / sb[j];
            r = sa[i] % sb[j];
            acc = acc * 131ULL + (unsigned long long)q * 17ULL + (unsigned long long)r;
        }
    }
    return (int)((uaacc ^ (uaacc >> 32) ^ acc ^ (acc >> 32)) & 65535);
}`
	if got := runRiscvCoreSrc(t, divSrc); got != 53438 {
		t.Fatalf("rv32 i64 div/rem program returned %d, want 53438", got)
	}
	switchSrc := `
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
}`
	if got := runRiscvCoreSrc(t, switchSrc); got != 600 {
		t.Fatalf("rv32 i64 switch program returned %d, want 600", got)
	}
}

func TestCoreRiscvAsmRunSoftFloat(t *testing.T) {
	src := `
double da[4] = {1.5, -2.25, 3.75, 0.0};
float fa[4] = {0.5f, 1.25f, -3.5f, 2.0f};
double gd = 10.5;
int id = -7;
unsigned int uid = 4000000000u;
long long lid = -1234567890123LL;
unsigned long long ulid = 12345678901234567890ULL;
int test(double a, double b, float c, float d) {
    int r;
    r = 0;
    if (a == b) r += 1;
    if (a != b) r += 2;
    if (a < b) r += 4;
    if (a <= b) r += 8;
    if (a > b) r += 16;
    if (a >= b) r += 32;
    if (c == d) r += 64;
    if (c != d) r += 128;
    if (c < d) r += 256;
    if (c <= d) r += 512;
    if (c > d) r += 1024;
    if (c >= d) r += 2048;
    return r;
}
int main(void) {
    int r;
    double x;
    float y;
    long long l;
    unsigned long long u;
    x = (double)id + (double)uid;
    y = (float)id + (float)uid;
    l = (long long)(x * 100.0) + (long long)(y / 4.0f);
    u = (unsigned long long)ulid;
    x = x + da[0] + da[1] - da[2] + (double)fa[2] + gd;
    y = y * fa[0] + fa[1] / fa[3];
    r = test(x, gd, y, 3.25f);
    x = (double)lid + (double)u + (double)ulid;
    return (int)(x / 1000000000000000.0) + (int)(l % 1000LL) + r;
}`
	if got := runRiscvCoreSrc(t, src); got != 28241 {
		t.Fatalf("rv32 soft-float program returned %d, want 28241", got)
	}
}

func TestCoreRiscvAsmRunStructByValue(t *testing.T) {
	src := `
struct P { int a; int b; };
struct Q { long long x; int y; };
struct Big { int a[8]; double d; long long z; };
struct P mkp(int a, int b) { struct P p; p.a = a; p.b = b; return p; }
struct Q mkq(long long x, int y) { struct Q q; q.x = x; q.y = y; return q; }
struct Big mkbig(int base) {
    struct Big b; int i;
    for (i = 0; i < 8; i++) b.a[i] = base + i;
    b.d = 2.5; b.z = 100000000000LL;
    return b;
}
long long use(struct P p, struct Q q, int z) {
    struct P r;
    r = mkp(p.a + z, p.b - z);
    return r.a + r.b + q.x + q.y;
}
long long sumbig(struct Big b, int k) {
    int i; long long s = 0;
    b.a[0] += k;
    for (i = 0; i < 8; i++) s += b.a[i];
    s += (long long)(b.d * 4.0);
    s += b.z;
    return s;
}
int main(void) {
    struct P p; struct Q q; struct Big b; long long r;
    p.a = 4; p.b = 9; q.x = 1000LL; q.y = -2;
    r = use(p, q, 3);
    b = mkbig(10);
    r += sumbig(b, 100);
    r += (long long)b.a[0] * 1000;
    return (int)(r % 100000);
}`
	if got := runRiscvCoreSrc(t, src); got != 11229 {
		t.Fatalf("rv32 struct-by-value program returned %d, want 11229", got)
	}
}

func TestCoreRiscvAsmRunAggregateVaArg(t *testing.T) {
	src := `
#include <stdarg.h>
struct S8 { int a; int b; };
struct S4 { int a; };
struct S1 { char a; };
struct S2 { short a; };
struct L { long long x; int y; };
union U8 { long long x; int y; };
int sumv(int n, ...) {
    va_list ap; int i; int r = 0;
    struct S8 s8; struct S4 s4; struct S1 s1; struct S2 s2; struct L l; union U8 u;
    va_start(ap, n);
    for (i = 0; i < n; i++) {
        int k = va_arg(ap, int);
        if (k == 0) { s8 = va_arg(ap, struct S8); r += s8.a * 3 + s8.b; }
        else if (k == 1) { s4 = va_arg(ap, struct S4); r += s4.a; }
        else if (k == 2) { s1 = va_arg(ap, struct S1); r += s1.a; }
        else if (k == 3) { s2 = va_arg(ap, struct S2); r += s2.a; }
        else if (k == 4) { l = va_arg(ap, struct L); r += (int)l.x + l.y; }
        else if (k == 5) { u = va_arg(ap, union U8); r += (int)u.x + u.y; }
        else { r += va_arg(ap, double) > 2.0 ? 7 : 1; }
    }
    va_end(ap);
    return r;
}
int main(void) {
    struct S8 a; struct S4 b; struct S1 c; struct S2 d; struct L e; union U8 f;
    a.a = 10; a.b = 20; b.a = 5; c.a = 3; d.a = 4; e.x = 1000LL; e.y = 6; f.x = 2000LL; f.y = 9;
    return sumv(8, 0, a, 1, b, 2, c, 3, d, 4, e, 5, f, 6, 3.5, 7, 0.5);
}`
	if got := runRiscvCoreSrc(t, src); got != 1094 {
		t.Fatalf("rv32 aggregate va_arg program returned %d, want 1094", got)
	}
}

func TestCoreRiscvAsmRunVariadicFloatAlignment(t *testing.T) {
	src := `
#include <stdarg.h>
double v1(int a0, ...) { va_list ap; va_start(ap,a0); double d=va_arg(ap,double); va_end(ap); return d; }
long long v2(int a0, ...) { va_list ap; va_start(ap,a0); long long d=va_arg(ap,long long); va_end(ap); return d; }
int v3(int a0, ...) {
    va_list ap; va_start(ap,a0);
    int a=va_arg(ap,int); int b=va_arg(ap,int); int c=va_arg(ap,int);
    int d=va_arg(ap,int); int e=va_arg(ap,int); int f=va_arg(ap,int);
    long long g=va_arg(ap,long long); int h=va_arg(ap,int);
    va_end(ap);
    return a+b+c+d+e+f+(int)g+h;
}
int main(void) {
    int r;
    r = (int)(v1(1, 3.5) * 10.0);
    r += (int)(v1(1,2,3,4,5,6,7, 3.5) * 10.0);
    r += (int)(v2(1, 0x1122334455667788LL) & 1023);
    r += v3(0,1,2,3,4,5,6, 0x1122334455667788LL, 9);
    return r;
}`
	if got := runRiscvCoreSrc(t, src); got != 1432779601 {
		t.Fatalf("rv32 variadic alignment program returned %d, want 1432779601", got)
	}
}

func TestCoreRiscvAsmRunVariadicDefinitions(t *testing.T) {
	src := `
typedef char *va_list;
int sum(int n, ...) {
    va_list ap;
    int i;
    int s;
    s = 0;
    va_start(ap, n);
    for (i = 0; i < n; i++) s = s + va_arg(ap, int);
    va_end(ap);
    return s;
}
long long sum64(int n, ...) {
    va_list ap;
    int i;
    long long s;
    s = 0;
    va_start(ap, n);
    for (i = 0; i < n; i++) s = s + va_arg(ap, long long);
    va_end(ap);
    return s;
}
int main(void) {
    long long q;
    q = sum64(6, 1LL, 2LL, 3LL, 4LL, 5LL, 6LL);
    return sum(10, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10) + (int)q;
}`
	if got := runRiscvCoreSrc(t, src); got != 76 {
		t.Fatalf("rv32 variadic program returned %d, want 76", got)
	}
}

func TestCoreRiscvAsmRunI64ComparesAndVariableShifts(t *testing.T) {
	src := `
long long va;
long long vb;
unsigned long long ua;
unsigned long long ub;
long long sa;
long long sb;
int sh;
int cmpall(void) {
    int r;
    r = 0;
    if (va == vb) r = r | 1;
    if (va != vb) r = r | 2;
    if (va < vb) r = r | 4;
    if (va <= vb) r = r | 8;
    if (va > vb) r = r | 16;
    if (va >= vb) r = r | 32;
    if (ua < ub) r = r | 64;
    if (ua <= ub) r = r | 128;
    if (ua > ub) r = r | 256;
    if (ua >= ub) r = r | 512;
    return r;
}
int main(void) {
    int r;
    va = -5; vb = 7; ua = 0xffffffff00000000ULL; ub = 0x0000000100000000ULL;
    r = cmpall();
    va = -5; vb = -5; ua = 1234ULL; ub = 1234ULL;
    r = r ^ (cmpall() << 3);
    sh = 11;
    sa = -1234567890123LL; sb = 9876543210123LL;
    sa = sa >> sh;
    sb = sb >> sh;
    ua = 0xfedcba9876543210ULL; ub = 0x0123456789abcdefULL;
    ua = ua << sh;
    ub = ub >> sh;
    return r ^ (int)((sa ^ sb ^ (long long)ua ^ (long long)ub) & 0xffff);
}`
	if got := runRiscvCoreSrc(t, src); got != 39056 {
		t.Fatalf("rv32 i64 compare/shift program returned %d, want 39056", got)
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
