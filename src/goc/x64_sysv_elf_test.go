package compiler

import (
	"context"
	"debug/elf"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"goa"

	"goc/core"
	"goc/core/amd64"
	"goc/core/machine"
)

func compileX64MIRLinuxObject(t *testing.T, dir, name, src string) string {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleTarget(prog, core.X86_64Linux(), name)
	if err != nil {
		t.Fatalf("GenCoreModuleTarget %s: %v", name, err)
	}
	if err := optimizeCoreForMIR(mod); err != nil {
		t.Fatalf("optimize %s: %v", name, err)
	}
	mir, err := amd64.LowerModule(mod)
	if err != nil {
		t.Fatalf("amd64.LowerModule %s: %v", name, err)
	}
	asm, err := amd64.EmitModuleWithOptions(mir, amd64.EmitOptions{
		Verify: machine.VerifyFull,
		Syntax: amd64.SyntaxATT,
	})
	if err != nil {
		t.Fatalf("emit %s: %v", name, err)
	}
	objPath := filepath.Join(dir, name+".o")
	if _, err := goa.AssembleATTObject(asm, objPath, true, goa.AssembleOpts{
		InternalSyms: amd64.InternalSymbols(mir),
	}); err != nil {
		t.Fatalf("goa.AssembleATTObject %s: %v\n%s", name, err, asm)
	}
	return objPath
}

// buildSysVElfRunner locates an executable able to run a Linux x86-64 ELF on
// the host. Native Linux runs directly; Windows hosts can use an explicit
// GOC_UCRUN, qemu-x86_64, or a best-effort build of tools/ucrun (requires gcc
// plus the Unicorn development files).
func buildSysVElfRunner(t *testing.T, dir string) ([]string, bool) {
	t.Helper()
	if runtime.GOOS == "linux" && runtime.GOARCH == "amd64" {
		return nil, true
	}
	if p := os.Getenv("GOC_UCRUN"); p != "" {
		if _, err := os.Stat(p); err == nil {
			return []string{p}, true
		}
	}
	for _, prog := range []string{"qemu-x86_64", "qemu-x86_64-static", "ucrun"} {
		if p, err := exec.LookPath(prog); err == nil {
			return []string{p}, true
		}
	}
	if runtime.GOOS == "windows" {
		src, err := filepath.Abs(filepath.Join("..", "..", "tools", "ucrun", "ucrun.c"))
		if err != nil {
			return nil, false
		}
		if _, err := os.Stat(src); err != nil {
			return nil, false
		}
		gcc := os.Getenv("GOC_GCC")
		if gcc == "" {
			gcc, err = exec.LookPath("gcc")
			if err != nil {
				return nil, false
			}
		}
		exe := filepath.Join(dir, "ucrun.exe")
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		if err := exec.CommandContext(ctx, gcc, src, "-o", exe, "-lunicorn").Run(); err != nil {
			return nil, false
		}
		return []string{exe}, true
	}
	return nil, false
}

func runSysVElf(t *testing.T, dir, exe string, runner []string) (int, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var cmd *exec.Cmd
	if runner == nil {
		cmd = exec.CommandContext(ctx, exe)
	} else {
		args := append(append([]string{}, runner[1:]...), exe)
		cmd = exec.CommandContext(ctx, runner[0], args...)
	}
	cmd.Dir = dir
	out, err := cmd.CombinedOutput()
	if ctx.Err() != nil {
		t.Fatalf("ELF run timed out: %v\n%s", ctx.Err(), out)
	}
	if err == nil {
		return 0, true
	}
	if ee, ok := err.(*exec.ExitError); ok {
		return ee.ExitCode(), true
	}
	t.Logf("ELF runner unavailable (%v): %s", err, out)
	return 0, false
}

// TestX64MIRSysVVarargsInterop compiles x64 MIR AT&T objects for the SysV64
// target and links them with clang ELF objects through goc's ELF linker. The
// generated executables are run on Linux, or on Windows through Unicorn/QEMU
// when available; otherwise the compile/link/symbol checks still run.
func TestX64MIRSysVVarargsInterop(t *testing.T) {
	clang := findExternalTool(t, "GOC_CLANG", "clang")
	const calleeSrc = `
int many(int n, ...) {
    va_list ap;
    va_start(ap, n);
    double s = 0.0;
    for (int i = 0; i < 9; i++) s += va_arg(ap, double);
    va_end(ap);
    return s;
}
double vcopy(int n, ...) {
    va_list ap, aq;
    va_start(ap, n);
    double x = va_arg(ap, double);
    va_copy(aq, ap);
    double y = va_arg(ap, double);
    double z = va_arg(aq, double);
    double w = va_arg(aq, double);
    va_end(ap); va_end(aq);
    return x + y + z + w;
}
double ext_vsum(int n, va_list ap);
double pass_through(int n, ...) {
    va_list ap;
    va_start(ap, n);
    double r = ext_vsum(n, ap);
    va_end(ap);
    return r;
}
long long tailnamed(int a, int b, int c, int d, int e, int f, int g, ...) {
    va_list ap; va_start(ap, g);
    long long sum = (long long)a + b + c + d + e + f + g;
    sum += va_arg(ap, int);
    sum += va_arg(ap, long long);
    sum += (long long)va_arg(ap, double);
    va_end(ap);
    return sum;
}
`
	const calleeMain = `
#include <stdarg.h>
double ext_vsum(int n, va_list ap) {
    double s = 0.0;
    for (int i = 0; i < n; i++) s += va_arg(ap, double);
    return s;
}
int many(int, ...);
double vcopy(int, ...);
double pass_through(int, ...);
long long tailnamed(int, int, int, int, int, int, int, ...);
static void exit_with(long r) { __asm__ volatile("syscall" :: "a"(60L), "D"(r) : "rcx", "r11", "memory"); __builtin_unreachable(); }
int main(void) {
    long r = 42;
    if (many(0, 1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, 9.5) != 45) r = 1;
    else if (vcopy(0, 1.0, 2.0, 3.0, 4.0) != 8.0) r = 2;
    else if (pass_through(10, 1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, 9.0, 10.0) != 55.0) r = 3;
    else if (tailnamed(1, 2, 3, 4, 5, 6, 7, 8, 9LL, 10.5) != 55) r = 4;
    exit_with(r);
}
`
	const callerSrc = `
double csum(int n, ...);
int finish(int code);
int main(void) {
    double s = csum(9, 1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 7.0, 8.0, 9.5);
    if (s != 45.5) return finish(1);
    return finish(42);
}
`
	const callerHelper = `
#include <stdarg.h>
double csum(int n, ...) {
    va_list ap; va_start(ap, n);
    double s = 0.0;
    for (int i = 0; i < n; i++) s += va_arg(ap, double);
    va_end(ap);
    return s;
}
int finish(int code) {
    __asm__ volatile("syscall" :: "a"(60L), "D"((long)code) : "rcx", "r11", "memory");
    __builtin_unreachable();
}
`

	dir := t.TempDir()
	runner, hasRunner := buildSysVElfRunner(t, dir)

	t.Run("callee", func(t *testing.T) {
		mirObj := compileX64MIRLinuxObject(t, dir, "sysv_callee", calleeSrc)
		cObj := compileExternalObject(t, clang, dir, "sysv_callee_main", calleeMain,
			"--target=x86_64-unknown-linux-gnu", "-O1", "-ffreestanding", "-fno-stack-protector")
		checkELFMagic(t, mirObj)
		f, err := elf.Open(mirObj)
		if err != nil {
			t.Fatal(err)
		}
		syms, err := f.Symbols()
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		defined := map[string]bool{}
		undef := map[string]bool{}
		for _, s := range syms {
			if s.Section == elf.SHN_UNDEF {
				undef[s.Name] = true
			} else {
				defined[s.Name] = true
			}
		}
		for _, name := range []string{"many", "vcopy", "pass_through", "tailnamed"} {
			if !defined[name] {
				t.Fatalf("MIR ELF object missing defined symbol %q", name)
			}
		}
		if !undef["ext_vsum"] {
			t.Fatalf("MIR ELF object missing undefined symbol ext_vsum")
		}
		exe := linkGocObjects(t, dir, []string{cObj, mirObj}, "sysv_callee.elf", false, true)
		checkELFMagic(t, exe)
		if !hasRunner {
			t.Log("no Linux ELF runner available; skipped runtime check")
			return
		}
		code, ok := runSysVElf(t, dir, exe, runner)
		if !ok {
			t.Skip("ELF runner could not execute the linked image")
		}
		if code != 42 {
			t.Fatalf("SysV variadic callee exited %d, want 42", code)
		}
	})

	t.Run("caller", func(t *testing.T) {
		mirObj := compileX64MIRLinuxObject(t, dir, "sysv_caller", callerSrc)
		cObj := compileExternalObject(t, clang, dir, "sysv_caller_helper", callerHelper,
			"--target=x86_64-unknown-linux-gnu", "-O1", "-ffreestanding", "-fno-stack-protector")
		checkELFMagic(t, mirObj)
		exe := linkGocObjects(t, dir, []string{mirObj, cObj}, "sysv_caller.elf", false, true)
		checkELFMagic(t, exe)
		if !hasRunner {
			t.Log("no Linux ELF runner available; skipped runtime check")
			return
		}
		code, ok := runSysVElf(t, dir, exe, runner)
		if !ok {
			t.Skip("ELF runner could not execute the linked image")
		}
		if code != 42 {
			t.Fatalf("SysV variadic caller exited %d, want 42", code)
		}
	})
}
