package compiler

import (
	"bytes"
	"context"
	"debug/elf"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// These tests link goc-produced objects with objects produced by the system
// clang/gcc.  The toolchains are environment dependencies, not part of the
// repository: set GOC_CLANG / GOC_GCC to override the executable, or make sure
// `clang` / `gcc` is on PATH.  Missing toolchains skip the corresponding
// subtest; when they are present failures are real ABI/linker failures.
//
// Verified with MSYS2 UCRT64 clang 23.1.4 and gcc 16.2.0 on
// x86_64-w64-windows-gnu (see docs/toolchain.md).

type externalToolchain struct {
	name    string
	path    string
	version string
}

func findExternalTool(t *testing.T, envVar, program string) externalToolchain {
	t.Helper()
	path := os.Getenv(envVar)
	if path == "" {
		p, err := exec.LookPath(program)
		if err != nil {
			t.Skipf("%s not found (set %s to override): %v", program, envVar, err)
		}
		path = p
	}
	out, err := exec.Command(path, "--version").CombinedOutput()
	if err != nil {
		t.Skipf("%s --version failed (%s): %v", program, envVar, err)
	}
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	version := strings.TrimSpace(lines[0])
	t.Logf("external toolchain: %s (%s)", version, path)
	return externalToolchain{name: program, path: path, version: version}
}

func writeTestSource(t *testing.T, dir, name, src string) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, []byte(src), 0644); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

// compileGocObject compiles one C source through the in-process goc driver.
func compileGocObject(t *testing.T, dir, name, src string, coreX64, linux bool) string {
	t.Helper()
	srcPath := writeTestSource(t, dir, name+".c", src)
	objPath := filepath.Join(dir, name+".o")
	cfg := buildCfg{
		mode:    "object",
		inputs:  []string{srcPath},
		outFile: objPath,
		opt:     1,
		coreX64: coreX64,
		linux:   linux,
		winGUI:  false,
	}
	if _, err := buildProgram(cfg, false); err != nil {
		t.Fatalf("goc compile %s: %v", name, err)
	}
	if _, err := os.Stat(objPath); err != nil {
		t.Fatalf("goc compile %s produced no object: %v", name, err)
	}
	return objPath
}

func compileExternalObject(t *testing.T, tc externalToolchain, dir, name, src string, extra ...string) string {
	t.Helper()
	srcPath := writeTestSource(t, dir, name+".c", src)
	objPath := filepath.Join(dir, name+".o")
	args := append([]string{"-c"}, extra...)
	args = append(args, srcPath, "-o", objPath)
	cmd := exec.Command(tc.path, args...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s compile %s failed: %v\n%s", tc.name, name, err, out)
	}
	return objPath
}

func linkGocObjects(t *testing.T, dir string, objects []string, outName string, coreX64, linux bool) string {
	t.Helper()
	outPath := filepath.Join(dir, outName)
	cfg := buildCfg{
		mode:    "link",
		inputs:  objects,
		outFile: outPath,
		coreX64: coreX64,
		linux:   linux,
	}
	if _, err := linkObjects(cfg, false); err != nil {
		t.Fatalf("goc link %v: %v", objects, err)
	}
	return outPath
}

func runNativeProgram(t *testing.T, dir, exe string) (int, string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe)
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("run %s timed out: %v\n%s", exe, ctx.Err(), out)
	}
	if err == nil {
		return 0, string(out)
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), string(out)
	}
	t.Fatalf("run %s: %v\n%s", exe, err, out)
	return -1, ""
}

func expectExit(t *testing.T, dir, exe string, want int) {
	t.Helper()
	got, out := runNativeProgram(t, dir, exe)
	if got != want {
		t.Fatalf("%s: exit code %d, want %d\n%s", filepath.Base(exe), got, want, out)
	}
}

// ---------------------------------------------------------------------------
// Win64 ABI interop sources
// ---------------------------------------------------------------------------

const abiExternalHelperC = `
struct Pair { int x; int y; };
struct Small4 { short x; short y; };
struct Small2 { char a; char b; };
struct One { char c; };
struct Big { long long a; long long b; long long c; long long d; };

int ext_sum8(int a, int b, int c, int d, int e, int f, int g, int h) {
    return a + 2*b + 3*c + 4*d + 5*e + 6*f + 7*g + 8*h;
}
double ext_mix(int a, double b, int c, double d, int e, int f, int g, int h, double i) {
    return a + b + c + d + e + f + g + h + i;
}
float ext_f32(float a, float b, int c) { return a * 2.0f + b + c; }
double ext_ret_f64(double x) { return x * 1.5 - 0.25; }
struct Pair ext_pair(struct Pair p, int add) {
    p.x += add;
    p.y *= 2;
    return p;
}
struct Small4 ext_small4(struct Small4 s, int add) {
    s.x += add;
    s.y *= 2;
    return s;
}
struct Small2 ext_small2(struct Small2 s, int d) {
    s.a += d;
    s.b -= d;
    return s;
}
struct One ext_one(struct One s, int d) {
    s.c += d;
    return s;
}
struct Big ext_big(struct Big b, int add) {
    b.a += add; b.b += add; b.c += add; b.d += add;
    return b;
}
int ext_var_sum(int n, ...) {
    __builtin_va_list ap;
    __builtin_va_start(ap, n);
    int s = 0;
    for (int i = 0; i < n; i++) s += __builtin_va_arg(ap, int);
    __builtin_va_end(ap);
    return s;
}
double ext_var_mix(int n, ...) {
    __builtin_va_list ap;
    __builtin_va_start(ap, n);
    double s = 0;
    for (int i = 0; i < n; i++) {
        int k = __builtin_va_arg(ap, int);
        double d = __builtin_va_arg(ap, double);
        s += k * d;
    }
    __builtin_va_end(ap);
    return s;
}
int ext_global = 17;
char ext_message[] = "external";
int ext_get_global(void) { return ext_global; }
char *ext_get_message(void) { return ext_message; }
int ext_strlen(const char *s) {
    const volatile unsigned char *p = (const volatile unsigned char *)s;
    int n = 0;
    while (p[n] != 0) n++;
    return n;
}
int ext_call_goc(int x);
int ext_bridge(int x) { return ext_call_goc(x) + 1; }
`

const abiExternalFrameC = `
int ext_shadow_spill(int a, int b, int c, int d, int e, int f) {
    volatile int buf[6];
    buf[0] = a; buf[1] = b; buf[2] = c; buf[3] = d; buf[4] = e; buf[5] = f;
    return buf[0] + 2*buf[1] + 3*buf[2] + 4*buf[3] + 5*buf[4] + 6*buf[5];
}
int ext_align_check(int a, double b, int c, double d) {
    unsigned long long sp;
    __asm__ volatile("mov %%rsp, %0" : "=r"(sp));
    if ((sp & 15ULL) != 0) return -1;
    return a + (int)b + c + (int)d;
}
`

const abiExternalImportC = `
__declspec(dllimport) unsigned long GetCurrentProcessId(void);
int ext_pid_nonzero(void) { return GetCurrentProcessId() != 0; }
`

const abiGocForwardMainC = `
struct Pair { int x; int y; };
struct Small4 { short x; short y; };
struct Small2 { char a; char b; };
struct One { char c; };
struct Big { long long a; long long b; long long c; long long d; };

int ext_sum8(int a, int b, int c, int d, int e, int f, int g, int h);
double ext_mix(int a, double b, int c, double d, int e, int f, int g, int h, double i);
float ext_f32(float a, float b, int c);
double ext_ret_f64(double x);
struct Pair ext_pair(struct Pair p, int add);
struct Small4 ext_small4(struct Small4 s, int add);
struct Small2 ext_small2(struct Small2 s, int d);
struct One ext_one(struct One s, int d);
struct Big ext_big(struct Big b, int add);
int ext_var_sum(int n, ...);
double ext_var_mix(int n, ...);
extern int ext_global;
char *ext_get_message(void);
int ext_get_global(void);
int ext_strlen(const char *s);
int ext_bridge(int x);
int ext_shadow_spill(int a, int b, int c, int d, int e, int f);
int ext_align_check(int a, double b, int c, double d);
int ext_pid_nonzero(void);

int goc_add(int a, int b) { return a * 10 + b; }
int ext_call_goc(int x) { return goc_add(x, 2); }

int main(void) {
    if (ext_sum8(1,2,3,4,5,6,7,8) != 204) return 101;
    double dm = ext_mix(1, 2.5, 3, 4.5, 5, 6, 7, 8, 9.5);
    if (dm != 46.5) return 102;
    if (ext_f32(1.5f, 2.25f, 3) != 8.25f) return 103;
    if (ext_ret_f64(2.0) != 2.75) return 104;
    struct Pair p = {3, 5};
    struct Pair q = ext_pair(p, 4);
    if (q.x != 7 || q.y != 10) return 105;
    if (p.x != 3 || p.y != 5) return 115;
    struct Big b = {1,2,3,4};
    struct Big c = ext_big(b, 10);
    if (c.a != 11 || c.b != 12 || c.c != 13 || c.d != 14) return 106;
    if (b.a != 1 || b.b != 2 || b.c != 3 || b.d != 4) return 116;
    struct Small4 s4 = {2, 3};
    struct Small4 r4 = ext_small4(s4, 4);
    if (r4.x != 6 || r4.y != 6) return 117;
    if (s4.x != 2 || s4.y != 3) return 118;
    struct Small2 s2 = {4, 9};
    struct Small2 r2 = ext_small2(s2, 3);
    if (r2.a != 7 || r2.b != 6) return 121;
    if (s2.a != 4 || s2.b != 9) return 122;
    struct One o = {5};
    struct One ro = ext_one(o, 3);
    if (ro.c != 8) return 123;
    if (o.c != 5) return 124;
    if (ext_var_sum(4, 10, 20, 30, 40) != 100) return 107;
    if (ext_var_mix(3, 2, 1.5, 3, 2.0, 4, 0.5) != 11.0) return 108;
    if (ext_global != 17) return 109;
    ext_global = 19;
    if (ext_get_global() != 19) return 112;
    if (ext_strlen("hello") != 5) return 113;
    char *msg = ext_get_message();
    if (msg[0] != 'e' || msg[7] != 'l' || msg[8] != 0) return 110;
    if (ext_bridge(4) != 43) return 111;
    if (ext_shadow_spill(1,2,3,4,5,6) != 91) return 114;
    if (ext_align_check(1, 2.0, 3, 4.0) != 10) return 120;
    if (!ext_pid_nonzero()) return 119;
    return 42;
}
`

// Reverse direction: external compiler produces main + checks, goc produces
// the library functions they call.
const abiGocReverseHelperC = `
#include <stdarg.h>
struct Pair { int x; int y; };
struct Small4 { short x; short y; };
struct Small2 { char a; char b; };
struct One { char c; };
struct Big { long long a; long long b; long long c; long long d; };

int goc_sum8(int a, int b, int c, int d, int e, int f, int g, int h) {
    return a + 2*b + 3*c + 4*d + 5*e + 6*f + 7*g + 8*h;
}
double goc_mix(int a, double b, int c, double d, int e, int f, int g, int h, double i) {
    return a + b + c + d + e + f + g + h + i;
}
float goc_f32(float a, float b, int c) { return a * 2.0f + b + c; }
double goc_f64(double x) { return x * 1.5 - 0.25; }
struct Pair goc_pair(struct Pair p, int add) {
    p.x += add;
    p.y *= 2;
    return p;
}
struct Small4 goc_small4(struct Small4 s, int add) {
    s.x += add;
    s.y *= 2;
    return s;
}
struct Small2 goc_small2(struct Small2 s, int d) {
    s.a += d;
    s.b -= d;
    return s;
}
struct One goc_one(struct One s, int d) {
    s.c += d;
    return s;
}
struct Big goc_big(struct Big b, int add) {
    b.a += add; b.b += add; b.c += add; b.d += add;
    return b;
}
int goc_var_sum(int n, ...) {
    va_list ap;
    va_start(ap, n);
    int s = 0;
    for (int i = 0; i < n; i++) s += va_arg(ap, int);
    va_end(ap);
    return s;
}
double goc_var_mix(int n, ...) {
    va_list ap;
    va_start(ap, n);
    double s = 0;
    for (int i = 0; i < n; i++) {
        int k = va_arg(ap, int);
        double d = va_arg(ap, double);
        s += k * d;
    }
    va_end(ap);
    return s;
}
int goc_global = 73;
char goc_text[] = "goc-text";
int goc_get_global(void) { return goc_global; }
char *goc_get_text(void) { return goc_text; }
`

const abiExternalReverseMainC = `
struct Pair { int x; int y; };
struct Small4 { short x; short y; };
struct Small2 { char a; char b; };
struct One { char c; };
struct Big { long long a; long long b; long long c; long long d; };

int goc_sum8(int a, int b, int c, int d, int e, int f, int g, int h);
double goc_mix(int a, double b, int c, double d, int e, int f, int g, int h, double i);
float goc_f32(float a, float b, int c);
double goc_f64(double x);
struct Pair goc_pair(struct Pair p, int add);
struct Small4 goc_small4(struct Small4 s, int add);
struct Small2 goc_small2(struct Small2 s, int d);
struct One goc_one(struct One s, int d);
struct Big goc_big(struct Big b, int add);
int goc_var_sum(int n, ...);
double goc_var_mix(int n, ...);
extern int goc_global;
char *goc_get_text(void);
int goc_get_global(void);

int bridge_run(void) {
    if (goc_sum8(1,2,3,4,5,6,7,8) != 204) return 101;
    double dm = goc_mix(1, 2.5, 3, 4.5, 5, 6, 7, 8, 9.5);
    if (dm != 46.5) return 102;
    if (goc_f32(1.5f, 2.25f, 3) != 8.25f) return 103;
    if (goc_f64(2.0) != 2.75) return 104;
    struct Pair p = {3, 5};
    struct Pair q = goc_pair(p, 4);
    if (q.x != 7 || q.y != 10) return 105;
    if (p.x != 3 || p.y != 5) return 115;
    struct Big b = {1,2,3,4};
    struct Big c = goc_big(b, 10);
    if (c.a != 11 || c.b != 12 || c.c != 13 || c.d != 14) return 106;
    if (b.a != 1 || b.b != 2 || b.c != 3 || b.d != 4) return 116;
    struct Small4 s4 = {2, 3};
    struct Small4 r4 = goc_small4(s4, 4);
    if (r4.x != 6 || r4.y != 6) return 113;
    if (s4.x != 2 || s4.y != 3) return 114;
    struct Small2 s2 = {4, 9};
    struct Small2 r2 = goc_small2(s2, 3);
    if (r2.a != 7 || r2.b != 6) return 117;
    if (s2.a != 4 || s2.b != 9) return 118;
    struct One o = {5};
    struct One ro = goc_one(o, 3);
    if (ro.c != 8) return 120;
    if (o.c != 5) return 121;
    if (goc_var_sum(4, 10, 20, 30, 40) != 100) return 107;
    if (goc_var_mix(3, 2, 1.5, 3, 2.0, 4, 0.5) != 11.0) return 108;
    if (goc_get_global() != 73) return 109;
    if (goc_global != 73) return 119;
    goc_global = 77;
    if (goc_get_global() != 77) return 112;
    char *msg = goc_get_text();
    if (msg[0] != 'g' || msg[3] != '-' || msg[8] != 0) return 110;
    return 42;
}
`

const abiGocReverseDriverC = `
int bridge_run(void);
int main(void) { return bridge_run(); }
`

const abiCoreX64MainC = `
int ext_sum8(int a, int b, int c, int d, int e, int f, int g, int h);
double ext_mix(int a, double b, int c, double d, int e, int f, int g, int h, double i);
float ext_f32(float a, float b, int c);
double ext_ret_f64(double x);
int ext_var_sum(int n, ...);
double ext_var_mix(int n, ...);
extern int ext_global;
char *ext_get_message(void);
int ext_get_global(void);
int ext_strlen(const char *s);
int ext_bridge(int x);
int ext_shadow_spill(int a, int b, int c, int d, int e, int f);
int ext_align_check(int a, double b, int c, double d);
int ext_pid_nonzero(void);

int goc_add(int a, int b) { return a * 10 + b; }
int ext_call_goc(int x) { return goc_add(x, 2); }

int main(void) {
    if (ext_sum8(1,2,3,4,5,6,7,8) != 204) return 101;
    if (ext_mix(1, 2.5, 3, 4.5, 5, 6, 7, 8, 9.5) != 46.5) return 102;
    if (ext_f32(1.5f, 2.25f, 3) != 8.25f) return 103;
    if (ext_ret_f64(2.0) != 2.75) return 104;
    if (ext_var_sum(4, 10, 20, 30, 40) != 100) return 107;
    if (ext_var_mix(3, 2, 1.5, 3, 2.0, 4, 0.5) != 11.0) return 108;
    if (ext_global != 17) return 109;
    ext_global = 19;
    if (ext_get_global() != 19) return 112;
    if (ext_strlen("hello") != 5) return 113;
    char *msg = ext_get_message();
    if (msg[0] != 'e' || msg[7] != 'l' || msg[8] != 0) return 110;
    if (ext_bridge(4) != 43) return 111;
    if (ext_shadow_spill(1,2,3,4,5,6) != 91) return 114;
    if (ext_align_check(1, 2.0, 3, 4.0) != 10) return 120;
    if (!ext_pid_nonzero()) return 119;
    return 42;
}
`

// ---------------------------------------------------------------------------
// Win64 ABI interop tests
// ---------------------------------------------------------------------------

func TestABIInteropWin64(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win64 COFF ABI interop test is Windows-only")
	}
	for _, tc := range []externalToolchain{
		findExternalTool(t, "GOC_CLANG", "clang"),
		findExternalTool(t, "GOC_GCC", "gcc"),
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()

			// Forward: goc main calls external functions, including callbacks
			// into goc code and a DLL-import bridge object.
			gocMain := compileGocObject(t, dir, "abo_forward_main", abiGocForwardMainC, false, false)
			extObj := compileExternalObject(t, tc, dir, "abo_ext_helper", abiExternalHelperC, "-O1")
			frameObj := compileExternalObject(t, tc, dir, "abo_ext_frame", abiExternalFrameC, "-O0")
			importObj := compileExternalObject(t, tc, dir, "abo_ext_import", abiExternalImportC, "-O1")
			exe := linkGocObjects(t, dir, []string{gocMain, extObj, frameObj, importObj}, "forward.exe", false, false)
			expectExit(t, dir, exe, 42)

			// Reverse: a goc entry driver calls an external-compiler object
			// whose bridge_run calls goc functions and reads/writes a public
			// goc global directly. (Keeping the entry in a goc object means the
			// project's own _start stub is present, matching the documented
			// mixed-object workflow.)
			gocLib := compileGocObject(t, dir, "abo_goc_helper", abiGocReverseHelperC, false, false)
			gocDriver := compileGocObject(t, dir, "abo_goc_driver", abiGocReverseDriverC, false, false)
			extMain := compileExternalObject(t, tc, dir, "abo_ext_bridge", abiExternalReverseMainC, "-O1")
			exe = linkGocObjects(t, dir, []string{gocLib, gocDriver, extMain}, "reverse.exe", false, false)
			expectExit(t, dir, exe, 42)
		})
	}
}

// abiX64MIRSourceC is compiled through x64 MachineIR to an AT&T object. It
// covers Win64 incoming register/stack arguments, a read of a public global,
// callee-saved preservation under register pressure, and an outgoing 5-argument
// call (shadow space + one stack argument).
const abiX64MIRSourceC = `
int g = 5;
int ext_mix(int a, int b, int c, int d, int e);

int mir_args(int a, int b, int c, int d, int e, int f) {
    int x1 = a + b;
    int x2 = c + d;
    int x3 = e + f;
    int y1 = a * c;
    int y2 = b * d;
    int y3 = e * f;
    return x1 + x2 + x3 + y1 + y2 + y3 + g;
}

int mir_through(int x) {
    return ext_mix(x, x + 1, x + 2, x + 3, x + 4) + g;
}

extern unsigned long GetCurrentProcessId(void), kernel32;
int mir_pid_nonzero(void) { return GetCurrentProcessId() != 0; }

int mir_big(int x) {
    int a[3000];
    a[0] = x;
    a[2999] = x + 1;
    a[1500] = a[0] + a[2999];
    return a[0] + a[2999] + a[1500];
}

long long mir_spill(long long *p) {
    long long v0 = p[0];
    long long v1 = p[1];
    long long v2 = p[2];
    long long v3 = p[3];
    long long v4 = p[4];
    long long v5 = p[5];
    long long v6 = p[6];
    long long v7 = p[7];
    long long v8 = p[8];
    long long v9 = p[9];
    long long v10 = p[10];
    long long v11 = p[11];
    return v0 + v1 + v2 + v3 + v4 + v5 + v6 + v7 + v8 + v9 + v10 + v11;
}
`

const abiX64MIRMainC = `
extern int g;
int mir_args(int a, int b, int c, int d, int e, int f);
int mir_through(int x);
long long mir_spill(long long *p);
int mir_big(int x);
int mir_pid_nonzero(void);

int ext_mix(int a, int b, int c, int d, int e) {
    return a + 2 * b + 3 * c + 4 * d + 5 * e;
}

int main(void) {
    g = 7;
    int a = mir_args(1, 2, 3, 4, 5, 6);
    int b = mir_through(2);
    long long arr[12];
    long long want = 0;
    for (int i = 0; i < 12; i++) {
        arr[i] = 10000000000LL * (i + 1) + i * 7 + 1;
        want += arr[i];
    }
    if (mir_spill(arr) != want) return 7;
    if (mir_big(20) != 82) return 8;
    if (!mir_pid_nonzero()) return 9;
    return (a + b) & 0xff;
}
`

func TestABIInteropX64MIR(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win64 COFF ABI interop test is Windows-only")
	}
	for _, tc := range []externalToolchain{
		findExternalTool(t, "GOC_CLANG", "clang"),
		findExternalTool(t, "GOC_GCC", "gcc"),
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			mirSrc := writeTestSource(t, dir, "mir_abi.c", abiX64MIRSourceC)
			mirObj := filepath.Join(dir, "mir_abi.o")
			cfg, _ := parseArgs([]string{"-emit-x64-obj", "-x64-syntax=att", "-o", mirObj, mirSrc})
			if cfg.x64SyntaxErr != "" {
				t.Fatal(cfg.x64SyntaxErr)
			}
			if _, err := buildProgram(cfg, false); err != nil {
				t.Fatalf("x64 MIR object: %v", err)
			}
			extObj := compileExternalObject(t, tc, dir, "mir_abi_main", abiX64MIRMainC, "-O1")
			exe := filepath.Join(dir, "mir_abi.exe")
			cmd := exec.Command(tc.path, extObj, mirObj, "-o", exe)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s link failed: %v\n%s", tc.name, err, out)
			}
			// mir_args(1..6) = 62 + g(7) = 69; mir_through(2) = 70 + 7 = 77.
			expectExit(t, dir, exe, (69+77)&0xff)
		})
	}
}

const abiX64MIRFloatCalleeC = `
double mir_fadd(double a, double b) { if (a == 0.0) return b; return a + b; }
double mir_fmix(int a, double b, int c, double d) {
    if (a == 0) return b;
    return (double)a * b + (double)c - d;
}
double mir_ftail(int a, double b, int c, double d, int e, double f) {
    if (e == 0) return b;
    return (double)a + b + (double)c + d + (double)e + f;
}
float mir_ff(float x, float y) { if (x == 0.0f) return y; return x * y - 1.25f; }
int mir_fcmp(double a, double b) { if (a < b) return 1; return 0; }
double mir_uitofp64(unsigned long long x) { if (x == 0) return 0.0; return (double)x; }
unsigned long long mir_fptoui64(double x) { if (x == 0.0) return 0; return (unsigned long long)x; }
int mir_vmix(int n, ...) {
    va_list ap;
    va_start(ap, n);
    int s = va_arg(ap, int);
    double d = va_arg(ap, double);
    va_end(ap);
    return s + n + (d > 0.0 ? 1 : 0);
}
double mir_fsum(double *p) {
    double v0 = p[0]; double v1 = p[1]; double v2 = p[2]; double v3 = p[3];
    double v4 = p[4]; double v5 = p[5]; double v6 = p[6]; double v7 = p[7];
    double v8 = p[8]; double v9 = p[9]; double v10 = p[10]; double v11 = p[11];
    return v0 + v1 + v2 + v3 + v4 + v5 + v6 + v7 + v8 + v9 + v10 + v11;
}
`

const abiX64MIRFloatMainC = `
double mir_fadd(double, double);
double mir_fmix(int, double, int, double);
double mir_ftail(int, double, int, double, int, double);
float mir_ff(float, float);
int mir_fcmp(double, double);
double mir_uitofp64(unsigned long long);
unsigned long long mir_fptoui64(double);
int mir_vmix(int, ...);
double mir_fsum(double *);
int main(void) {
    if (mir_fadd(1.5, 2.25) != 3.75) return 1;
    if (mir_fmix(2, 1.5, 3, 0.5) != 5.5) return 2;
    if (mir_ftail(1, 2.0, 3, 4.0, 5, 6.0) != 21.0) return 3;
    float r = mir_ff(2.0f, 3.0f);
    if (r != 4.75f) return 4;
    if (mir_fcmp(1.0, 2.0) != 1) return 5;
    if (mir_fcmp(2.0, 1.0) != 0) return 6;
    if (mir_uitofp64(9223372036854775808ULL) != 9223372036854775808.0) return 8;
    if (mir_fptoui64(18446744073709549568.0) != 18446744073709549568ULL) return 9;
    if (mir_vmix(2, 5, 1.5) != 8) return 10;
    double a[12];
    double want = 0.0;
    for (int i = 0; i < 12; i++) { a[i] = (double)i * 0.5 + 0.25; want += a[i]; }
    if (mir_fsum(a) != want) return 7;
    return 42;
}
`

const abiX64MIRFloatCallerC = `
double ext_fadd(double, double);
double ext_fmix(int, double, int, double);
float ext_ff(float, float);
int printf(const char *, ...);
int main(void) {
    if (ext_fadd(1.5, 2.25) != 3.75) return 1;
    if (ext_fmix(2, 1.5, 3, 0.5) != 5.5) return 2;
    float r = ext_ff(2.0f, 3.0f);
    if (r != 4.75f) return 3;
    if (printf("%.2f\n", 3.25) != 5) return 4;
    return 42;
}
`

const abiX64MIRFloatHelperC = `
double ext_fadd(double a, double b) { return a + b; }
double ext_fmix(int a, double b, int c, double d) { return (double)a * b + (double)c - d; }
float ext_ff(float x, float y) { return x * y - 1.25f; }
`

func TestABIInteropX64MIRFloat(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win64 COFF ABI interop test is Windows-only")
	}
	for _, tc := range []externalToolchain{
		findExternalTool(t, "GOC_CLANG", "clang"),
		findExternalTool(t, "GOC_GCC", "gcc"),
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			// MIR callee / external main (XMM params, stack params, XMM
			// callee-saved under pressure, float/double returns and fcmp).
			calleeSrc := writeTestSource(t, dir, "mir_float_callee.c", abiX64MIRFloatCalleeC)
			calleeObj := filepath.Join(dir, "mir_float_callee.o")
			cfg, _ := parseArgs([]string{"-emit-x64-obj", "-x64-syntax=att", "-o", calleeObj, calleeSrc})
			if cfg.x64SyntaxErr != "" {
				t.Fatal(cfg.x64SyntaxErr)
			}
			if _, err := buildProgram(cfg, false); err != nil {
				t.Fatalf("x64 MIR float callee object: %v", err)
			}
			mainObj := compileExternalObject(t, tc, dir, "mir_float_main", abiX64MIRFloatMainC, "-O1")
			exe := filepath.Join(dir, "mir_float_callee.exe")
			cmd := exec.Command(tc.path, mainObj, calleeObj, "-o", exe)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s link callee: %v\n%s", tc.name, err, out)
			}
			expectExit(t, dir, exe, 42)

			// MIR caller / external callee (XMM argument registers, float
			// return in XMM0).
			callerSrc := writeTestSource(t, dir, "mir_float_caller.c", abiX64MIRFloatCallerC)
			callerObj := filepath.Join(dir, "mir_float_caller.o")
			cfg, _ = parseArgs([]string{"-emit-x64-obj", "-x64-syntax=att", "-o", callerObj, callerSrc})
			if cfg.x64SyntaxErr != "" {
				t.Fatal(cfg.x64SyntaxErr)
			}
			if _, err := buildProgram(cfg, false); err != nil {
				t.Fatalf("x64 MIR float caller object: %v", err)
			}
			helperObj := compileExternalObject(t, tc, dir, "mir_float_helper", abiX64MIRFloatHelperC, "-O1")
			exe = filepath.Join(dir, "mir_float_caller.exe")
			cmd = exec.Command(tc.path, callerObj, helperObj, "-o", exe)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s link caller: %v\n%s", tc.name, err, out)
			}
			expectExit(t, dir, exe, 42)
		})
	}
}

func TestABIInteropCoreX64ScalarSubset(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("Win64 COFF ABI interop test is Windows-only")
	}
	for _, tc := range []externalToolchain{
		findExternalTool(t, "GOC_CLANG", "clang"),
		findExternalTool(t, "GOC_GCC", "gcc"),
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			gocMain := compileGocObject(t, dir, "abo_core_main", abiCoreX64MainC, true, false)
			extObj := compileExternalObject(t, tc, dir, "abo_core_ext", abiExternalHelperC, "-O1")
			frameObj := compileExternalObject(t, tc, dir, "abo_core_frame", abiExternalFrameC, "-O0")
			importObj := compileExternalObject(t, tc, dir, "abo_core_import", abiExternalImportC, "-O1")
			exe := linkGocObjects(t, dir, []string{gocMain, extObj, frameObj, importObj}, "core.exe", true, false)
			expectExit(t, dir, exe, 42)
			// Aggregate-by-value passing/returning on core-x64 is a tracked P2
			// parity item (docs/machine-ir-plan.md); only scalar/FP/varargs/
			// globals/strings/imports are gated here.
		})
	}
}

// ---------------------------------------------------------------------------
// COFF object / symbol / relocation coverage
// ---------------------------------------------------------------------------

const coffFeaturesHelperC = `
static int obj_static_mul(int x) { return x * 3; }
int obj_use_static(int x) { return obj_static_mul(x) + 1; }

int obj_target(int x) { return x + 2; }
int (*volatile obj_fn_slot)(int) = obj_target;
int obj_apply_slot(int x) { return obj_fn_slot(x); }

int obj_bss[4];
int obj_bss_sum(void) { return obj_bss[0] + obj_bss[1] + obj_bss[2] + obj_bss[3]; }
void obj_bss_set(int i, int v) { obj_bss[i] = v; }

double obj_scale(double x) { return x * 3.5 + 0.25; }

int obj_switch(int x) {
    switch (x) {
    case 0: return 10;
    case 1: return 21;
    case 2: return 32;
    case 3: return 43;
    case 4: return 54;
    case 5: return 65;
    case 6: return 76;
    case 7: return 87;
    default: return -1;
    }
}

long long obj_very_long_symbol_name_add_for_coff_string_table(long long left_value, long long right_value) {
    return left_value + right_value;
}
`

const coffFeaturesMainC = `
int obj_use_static(int x);
int obj_apply_slot(int x);
int obj_bss_sum(void);
void obj_bss_set(int i, int v);
double obj_scale(double x);
int obj_switch(int x);
long long obj_very_long_symbol_name_add_for_coff_string_table(long long left_value, long long right_value);

int main(void) {
    if (obj_use_static(4) != 13) return 1;
    if (obj_apply_slot(40) != 42) return 2;
    if (obj_bss_sum() != 0) return 3;
    obj_bss_set(2, 7);
    if (obj_bss_sum() != 7) return 4;
    if (obj_scale(2.0) != 7.25) return 5;
    if (obj_switch(0) != 10) return 6;
    if (obj_switch(5) != 65) return 7;
    if (obj_switch(7) != 87) return 8;
    if (obj_switch(99) != -1) return 9;
    if (obj_very_long_symbol_name_add_for_coff_string_table(20, 22) != 42) return 10;
    return 42;
}
`

func TestCOFFObjectSymbolsRelocationsLinkRun(t *testing.T) {
	if runtime.GOOS != "windows" {
		t.Skip("COFF object test is Windows-only")
	}
	for _, tc := range []externalToolchain{
		findExternalTool(t, "GOC_CLANG", "clang"),
		findExternalTool(t, "GOC_GCC", "gcc"),
	} {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			gocMain := compileGocObject(t, dir, "coff_main", coffFeaturesMainC, false, false)
			extObj := compileExternalObject(t, tc, dir, "coff_features", coffFeaturesHelperC, "-O1")
			exe := linkGocObjects(t, dir, []string{gocMain, extObj}, "coff.exe", false, false)
			expectExit(t, dir, exe, 42)
		})
	}
}

// ---------------------------------------------------------------------------
// ELF object / symbol / relocation / link-and-run coverage
// ---------------------------------------------------------------------------

const elfHelperC = `
const char l_tag[] = "elf-abi-42";
int l_global = 7;
int l_words[] = { 0x00666c65 };
int l_add(int a, int b) { return a + b; }
int l_get_global(void) { return l_global; }
int l_word(void) { return l_words[0]; }
`

// No branches: tools/elfcheck is a small x86-64 ELF evaluator, so these mains
// are written as straight-line expressions whose exit code is the checksum.
const elfGocReadMainC = `
int l_add(int a, int b);
int l_get_global(void);
int l_word(void);
int main(void) {
    return l_add(20, 22) + (l_get_global() - 7) + (l_word() - 0x00666c65);
}
`

const elfGocWriteMainC = `
extern int l_global;
int l_get_global(void);
int main(void) {
    l_global = 9;
    return l_get_global() - 9;
}
`

func checkELFMagic(t *testing.T, path string) {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if len(data) < 4 || !bytes.Equal(data[:4], []byte{0x7f, 'E', 'L', 'F'}) {
		t.Fatalf("%s is not an ELF file (magic % x)", filepath.Base(path), data[:minInt(len(data), 4)])
	}
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func buildElfCheck(t *testing.T, dir string) string {
	t.Helper()
	if _, err := exec.LookPath("go"); err != nil {
		t.Skipf("go tool unavailable to build tools/elfcheck: %v", err)
	}
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	toolsDir := filepath.Clean(filepath.Join(wd, "..", "..", "tools"))
	if _, err := os.Stat(filepath.Join(toolsDir, "elfcheck", "main.go")); err != nil {
		t.Skipf("tools/elfcheck not found at %s: %v", toolsDir, err)
	}
	exe := filepath.Join(dir, "elfcheck")
	if runtime.GOOS == "windows" {
		exe += ".exe"
	}
	cmd := exec.Command("go", "build", "-o", exe, "./elfcheck")
	cmd.Dir = toolsDir
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("build tools/elfcheck: %v\n%s", err, out)
	}
	return exe
}

// TestELFCrossObjectLinkAndRun compiles a goc Linux-target object and a clang
// ELF64 object, links them through goc's linker, checks ELF symbols/relocs and
// runs the resulting executable with the repository's tools/elfcheck evaluator.
func TestELFCrossObjectLinkAndRun(t *testing.T) {
	clang := findExternalTool(t, "GOC_CLANG", "clang")
	dir := t.TempDir()

	extObj := compileExternalObject(t, clang, dir, "elf_helper", elfHelperC,
		"--target=x86_64-unknown-linux-gnu", "-O1")
	gocReadObj := compileGocObject(t, dir, "elf_read_main", elfGocReadMainC, false, true)
	gocWriteObj := compileGocObject(t, dir, "elf_write_main", elfGocWriteMainC, false, true)
	for _, p := range []string{extObj, gocReadObj, gocWriteObj} {
		checkELFMagic(t, p)
	}

	// Object-level symbols: defined/undefined cross-object references.
	f, err := elf.Open(gocReadObj)
	if err != nil {
		t.Fatalf("open goc ELF object: %v", err)
	}
	syms, err := f.Symbols()
	if err != nil {
		f.Close()
		t.Fatalf("read goc ELF symbols: %v", err)
	}
	defined := map[string]bool{}
	undefined := map[string]bool{}
	for _, s := range syms {
		if s.Section == elf.SHN_UNDEF {
			if s.Name != "" {
				undefined[s.Name] = true
			}
		} else {
			defined[s.Name] = true
		}
	}
	if !defined["main"] {
		f.Close()
		t.Fatalf("goc ELF object does not define main")
	}
	for _, name := range []string{"l_add", "l_get_global", "l_word"} {
		if !undefined[name] {
			f.Close()
			t.Fatalf("goc ELF object missing undefined symbol %q", name)
		}
	}
	relaSections := 0
	for _, sec := range f.Sections {
		if sec.Type == elf.SHT_RELA && sec.Size > 0 {
			relaSections++
		}
	}
	f.Close()
	if relaSections == 0 {
		t.Fatalf("goc ELF object has no relocation entries")
	}

	ef, err := elf.Open(extObj)
	if err != nil {
		t.Fatalf("open clang ELF object: %v", err)
	}
	esyms, err := ef.Symbols()
	if err != nil {
		ef.Close()
		t.Fatalf("read clang ELF symbols: %v", err)
	}
	extDefined := map[string]bool{}
	for _, s := range esyms {
		if s.Section != elf.SHN_UNDEF {
			extDefined[s.Name] = true
		}
	}
	ef.Close()
	for _, name := range []string{"l_add", "l_get_global", "l_word", "l_global", "l_tag"} {
		if !extDefined[name] {
			t.Fatalf("clang ELF object missing defined symbol %q", name)
		}
	}

	// Link both directions through goc's ELF linker and verify data/symbol
	// content survived into the executable.
	readExe := linkGocObjects(t, dir, []string{gocReadObj, extObj}, "elf_read.elf", false, true)
	writeExe := linkGocObjects(t, dir, []string{gocWriteObj, extObj}, "elf_write.elf", false, true)
	for _, p := range []string{readExe, writeExe} {
		checkELFMagic(t, p)
		lf, err := elf.Open(p)
		if err != nil {
			t.Fatalf("open linked ELF: %v", err)
		}
		if lf.Type != elf.ET_EXEC {
			lf.Close()
			t.Fatalf("%s: ELF type %v, want ET_EXEC", filepath.Base(p), lf.Type)
		}
		lf.Close()
	}
	lf, err := elf.Open(readExe)
	if err != nil {
		t.Fatalf("open linked ELF: %v", err)
	}
	foundTag := false
	for _, sec := range lf.Sections {
		if sec.Type == elf.SHT_NOBITS || sec.Size == 0 {
			continue
		}
		data, err := sec.Data()
		if err == nil && bytes.Contains(data, []byte("elf-abi-42")) {
			foundTag = true
			break
		}
	}
	lf.Close()
	if !foundTag {
		t.Fatalf("linked ELF does not contain the external .rdata tag string")
	}

	checker := buildElfCheck(t, dir)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, checker, readExe)
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("elfcheck timed out: %v\n%s", ctx.Err(), out)
	}
	code := 0
	if err != nil {
		ee, ok := err.(*exec.ExitError)
		if !ok {
			t.Fatalf("run elfcheck: %v\n%s", err, out)
		}
		code = ee.ExitCode()
	}
	if code != 42 {
		t.Fatalf("ELF read test exited %d, want 42\n%s", code, out)
	}

	cmd = exec.CommandContext(ctx, checker, writeExe)
	out, err = cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("elfcheck timed out: %v\n%s", ctx.Err(), out)
	}
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			t.Fatalf("ELF write test exited %d, want 0\n%s", ee.ExitCode(), out)
		}
		t.Fatalf("run elfcheck: %v\n%s", err, out)
	}
}
