package compiler

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"goc/core"
	"goc/core/rir8"
)

func rir8ModuleForSrc(t *testing.T, src string) *core.Module {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModuleTarget(prog, core.RIR8(), "u")
	if err != nil {
		t.Fatalf("GenCoreModuleTarget: %v", err)
	}
	if err := optimizeCoreForMIR(mod); err != nil {
		t.Fatalf("optimizeCoreForMIR: %v", err)
	}
	return mod
}

func rir8RunModule(t *testing.T, mod *core.Module) uint64 {
	t.Helper()
	ir, err := rir8.LowerModule(mod)
	if err != nil {
		t.Fatalf("rir8.LowerModule: %v", err)
	}
	if err := rir8.Optimize(ir); err != nil {
		t.Fatalf("rir8.Optimize: %v", err)
	}
	data, err := rir8.Encode(ir)
	if err != nil {
		t.Fatalf("rir8.Encode: %v", err)
	}
	img, err := rir8.DecodeImage(data)
	if err != nil {
		t.Fatalf("rir8.DecodeImage: %v", err)
	}
	if err := rir8.VerifyImage(img); err != nil {
		t.Fatalf("rir8.VerifyImage: %v", err)
	}
	if _, err := rir8.DisassembleImage(img); err != nil {
		t.Fatalf("rir8.DisassembleImage: %v", err)
	}
	res, err := rir8.RunImage(data, rir8.Options{})
	if err != nil {
		t.Fatalf("rir8 VM: %v\n%s", err, ir)
	}
	return res.Value
}

func TestRIR8CoreMatchesInterpreterAndRV32(t *testing.T) {
	cases := []struct {
		name string
		src  string
	}{
		{"loops_globals", `
int g[4] = {10, 0, 30, 0};
int main(void) {
    int i; int s = 0;
    for (i = 0; i < 4; i++) s += g[i] * (i & 3);
    return s;
}`},
		{"casts_and_unsigned", `
int main(void) {
    unsigned char uc = 250;
    signed char sc = -5;
    unsigned short us = 65000;
    short ss = -1000;
    unsigned u = 4000000000u;
    long long big = -1234567890123LL;
    int s = uc + sc + us + ss;
    s += (int)(u / 7u) + (int)(u % 11u);
    s += (int)(big / 1000LL) + (int)(big % 97LL);
    return s;
}`},
		{"switch_and_select", `
int f(int x) {
    switch (x) {
    case 0: return 10;
    case 1:
    case 2: return 20;
    case 3: x += 5; break;
    default: return 99;
    }
    return x > 4 ? x * 2 : x;
}
int main(void) { int s = 0; for (int i = -1; i < 7; i++) s += f(i); return s; }`},
		{"struct_sret", `
struct Pair { long long a; long long b; };
struct Pair mkpair(long long x, long long y) { struct Pair p; p.a = x; p.b = y; return p; }
long long use_pair(struct Pair p) { return p.a * 3 + p.b; }
int main(void) { struct Pair p = mkpair(10, 4); return (int)use_pair(p); }`},
		{"fib_recursion", `
int fib(int n) { if (n < 2) return n; return fib(n - 1) + fib(n - 2); }
int main(void) { return fib(12); }`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mod := rir8ModuleForSrc(t, tc.src)
			got := int32(rir8RunModule(t, mod))
			want := int32(interpCoreModuleMain(t, mod))
			if got != want {
				t.Fatalf("rir8 returned %d, interpreter %d", got, want)
			}
			rv := int32(runRiscvCoreSrc(t, tc.src))
			if got != rv {
				t.Fatalf("rir8 returned %d, rv32 %d", got, rv)
			}
		})
	}
}

func TestRIR8BenchmarksMatchOracles(t *testing.T) {
	root := filepath.Join("..", "..")
	var files []string
	for _, name := range []string{"array_sum.c", "calls_input.c", "sort_input.c"} {
		files = append(files, filepath.Join(root, "bench", "input", name))
	}
	toscc, err := filepath.Glob(filepath.Join(root, "bench", "toscc", "*.c"))
	if err != nil {
		t.Fatal(err)
	}
	files = append(files, toscc...)
	if len(files) < 15 {
		t.Fatalf("expected at least 15 benchmark sources, found %d", len(files))
	}
	for _, path := range files {
		name := strings.TrimSuffix(filepath.Base(path), ".c")
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile(path)
			if err != nil {
				t.Skipf("benchmark input unavailable: %v", err)
			}
			src := string(raw)
			mod := rir8ModuleForSrc(t, src)
			gotU := rir8RunModule(t, mod)
			got := int32(gotU)
			want := int32(interpCoreModuleMain(t, mod))
			if got != want {
				t.Fatalf("rir8 returned %d, interpreter %d", got, want)
			}
			if name == "array_sum" || name == "calls_input" || name == "sort_input" {
				if rv := int32(runRiscvCoreSrc(t, src)); got != rv {
					t.Fatalf("rir8 returned %d, rv32 %d", got, rv)
				}
				if runtime.GOOS == "windows" {
					asm := coreAsmFor(t, src)
					x64 := assembleAndExitCode(t, asm)
					if uint32(x64) != uint32(gotU) {
						t.Fatalf("rir8 returned %d (0x%x), core x64 exit %d (0x%x)", got, uint32(gotU), x64, uint32(x64))
					}
				}
			}
		})
	}
}

func TestUnifiedRIR8EmitDeterministic(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "t.c")
	if err := os.WriteFile(src, []byte("int add(int a, int b) { return a + b; }\nint main(void) { return add(20, 22); }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	run := func(flags []string, out string) {
		t.Helper()
		args := append(flags, "-o", out, src)
		cfg, _ := parseArgs(args)
		if cfg.targetErr != "" {
			t.Fatal(cfg.targetErr)
		}
		if _, err := buildProgram(cfg, false); err != nil {
			t.Fatalf("%v: %v", flags, err)
		}
	}
	mir1, mir2 := filepath.Join(dir, "a.mir"), filepath.Join(dir, "b.mir")
	run([]string{"-target", "rir8", "-emit-mir"}, mir1)
	run([]string{"-emit-mir", "-target", "rir8"}, mir2)
	a, err := os.ReadFile(mir1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(mir2)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) == 0 || string(a) != string(b) {
		t.Fatalf("rir8 MIR output is empty or non-deterministic (len %d vs %d)", len(a), len(b))
	}
	if !strings.Contains(string(a), "rir8/v2 module") || !strings.Contains(string(a), "func #") {
		t.Fatalf("unexpected rir8 MIR text:\n%s", a)
	}

	dis := filepath.Join(dir, "t.dis")
	run([]string{"-target", "rir8", "-emit-disasm"}, dis)
	d, err := os.ReadFile(dis)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(d), "rir8/v2 image") || !strings.Contains(string(d), "func #0 @main") {
		t.Fatalf("unexpected rir8 disassembly:\n%s", d)
	}

	bc := filepath.Join(dir, "t.rir8")
	run([]string{"-target", "rir8", "-emit-bytecode"}, bc)
	data, err := os.ReadFile(bc)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(data), "RIR8") {
		t.Fatalf("bytecode lacks RIR8 magic: % x", data[:min(len(data), 16)])
	}
	res, err := rir8.RunImage(data, rir8.Options{})
	if err != nil {
		t.Fatalf("run emitted bytecode: %v", err)
	}
	if uint32(res.Value) != 42 {
		t.Fatalf("emitted bytecode returned %d, want 42", res.Value)
	}

	ir := filepath.Join(dir, "t.ll")
	run([]string{"-target", "rir8", "-emit-ir"}, ir)
	irb, err := os.ReadFile(ir)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(irb), `target "rir8"`) || !strings.Contains(string(irb), "func @main") {
		t.Fatalf("unexpected rir8 Core IR:\n%s", irb)
	}

	floatSrc := filepath.Join(dir, "f.c")
	if err := os.WriteFile(floatSrc, []byte("float f(float x) { return x + 1.0f; }\nint main(void) { return (int)f(1.0f); }\n"), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, _ := parseArgs([]string{"-target", "rir8", "-emit-bytecode", "-o", filepath.Join(dir, "f.rir8"), floatSrc})
	if _, err := buildProgram(cfg, false); err == nil || !strings.Contains(err.Error(), "floating-point") {
		t.Fatalf("float program: got %v, want explicit floating-point diagnostic", err)
	}
}
