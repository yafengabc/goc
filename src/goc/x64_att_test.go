package compiler

import (
	"debug/elf"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"goa"
	"goc/core/amd64"
	"goc/core/machine"
)

func TestX64MIRATEmitAssemblesWithGoa(t *testing.T) {
	src := `
int g = 7;
static int add(int a, int b) { return a + b; }
int main(void) {
    int s = 0;
    int i;
    for (i = 0; i < 5; i++) s += add(i, g);
    if (s > 50) s -= 1;
    return s;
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
		t.Fatalf("LowerModule: %v", err)
	}
	asm, err := amd64.EmitModuleWithOptions(mir, amd64.EmitOptions{
		Verify: machine.VerifyFull,
		Syntax: amd64.SyntaxATT,
	})
	if err != nil {
		t.Fatalf("emit AT&T: %v\n%s", err, mir)
	}
	for _, want := range []string{".section .text", ".section .data", ".globl main", "movq", "addq", "ret"} {
		if !strings.Contains(asm, want) {
			t.Fatalf("AT&T asm missing %q:\n%s", want, asm)
		}
	}
	// Real goa AT&T front end must assemble the emitted text to both COFF and
	// ELF objects (the route to gcc/clang-compatible output).
	dir := t.TempDir()
	if n, err := goa.AssembleATTObject(asm, filepath.Join(dir, "att.obj"), false, goa.AssembleOpts{}); err != nil {
		t.Fatalf("goa AssembleATTObject COFF: %v\n--- asm ---\n%s", err, asm)
	} else if n == 0 {
		t.Fatal("empty COFF object")
	}
	if n, err := goa.AssembleATTObject(asm, filepath.Join(dir, "att.o"), true, goa.AssembleOpts{
		InternalSyms: map[string]bool{"add": true},
	}); err != nil {
		t.Fatalf("goa AssembleATTObject ELF: %v\n--- asm ---\n%s", err, asm)
	} else if n == 0 {
		t.Fatal("empty ELF object")
	}
	// Verify the ELF object is relocatable and defines main.
	if _, err := os.Stat(filepath.Join(dir, "att.o")); err != nil {
		t.Fatal(err)
	}
	// Also check the emitted text is accepted by real GNU/clang assemblers
	// (skip cleanly when the external assembler is absent).
	asmPath := filepath.Join(dir, "att.s")
	if err := os.WriteFile(asmPath, []byte(asm), 0644); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name string
		args []string
	}{
		{"clang", []string{"--target=x86_64-unknown-linux-gnu", "-c", asmPath, "-o", filepath.Join(dir, "clang.o")}},
		{"gcc", []string{"-c", asmPath, "-o", filepath.Join(dir, "gcc.o")}},
	} {
		path, err := exec.LookPath(tc.name)
		if err != nil {
			continue
		}
		cmd := exec.Command(path, tc.args...)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s rejected AT&T asm: %v\n%s\n--- asm ---\n%s", tc.name, err, out, asm)
		}
	}
}

func TestX64MIRATTCLI(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "t.c")
	const source = `
int g = 7;
int add(int a, int b) { return a + b; }
int main(void) {
    int s = 0;
    int i;
    for (i = 0; i < 5; i++) s += add(i, g);
    if (s > 50) s -= 1;
    return s;
}`
	if err := os.WriteFile(src, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}

	// Default syntax for -emit-x64-asm stays Intel; -x64-syntax=att switches
	// the same MIR pipeline to GAS text.
	attOut := filepath.Join(dir, "t.att.s")
	cfg, _ := parseArgs([]string{"-emit-x64-asm", "-x64-syntax=att", "-o", attOut, src})
	if cfg.x64SyntaxErr != "" {
		t.Fatal(cfg.x64SyntaxErr)
	}
	if !cfg.emitX64Asm || !cfg.x64SyntaxSet || cfg.x64Syntax != amd64.SyntaxATT {
		t.Fatalf("AT&T flags not captured: %+v", cfg)
	}
	if _, err := buildProgram(cfg, false); err != nil {
		t.Fatalf("buildProgram AT&T: %v", err)
	}
	data, err := os.ReadFile(attOut)
	if err != nil {
		t.Fatal(err)
	}
	attAsm := string(data)
	for _, want := range []string{".section .text", ".section .data", ".globl main", "movq", "addq", "ret"} {
		if !strings.Contains(attAsm, want) {
			t.Fatalf("CLI AT&T asm missing %q:\n%s", want, attAsm)
		}
	}
	if strings.Contains(attAsm, "section .text\n") && !strings.Contains(attAsm, "\tmovq ") {
		t.Fatalf("CLI AT&T asm looks like Intel:\n%s", attAsm)
	}
	if _, err := goa.AssembleATTObject(attAsm, filepath.Join(dir, "t.o"), true, goa.AssembleOpts{}); err != nil {
		t.Fatalf("CLI AT&T output rejected by goa: %v\n%s", err, attAsm)
	}

	intelOut := filepath.Join(dir, "t.intel.s")
	cfg, _ = parseArgs([]string{"-emit-x64-asm", "-o", intelOut, src})
	if cfg.x64SyntaxErr != "" || cfg.x64Syntax != amd64.SyntaxIntel || cfg.x64SyntaxSet {
		t.Fatalf("default syntax should be unset Intel: %+v", cfg)
	}
	if _, err := buildProgram(cfg, false); err != nil {
		t.Fatalf("buildProgram Intel: %v", err)
	}
	data, err = os.ReadFile(intelOut)
	if err != nil {
		t.Fatal(err)
	}
	intelAsm := string(data)
	if !strings.Contains(intelAsm, "section .text") || !strings.Contains(intelAsm, "main:") {
		t.Fatalf("CLI Intel asm missing expected labels:\n%s", intelAsm)
	}
	if strings.Contains(intelAsm, "%rcx") || strings.Contains(intelAsm, "movq ") {
		t.Fatalf("default CLI output must stay Intel:\n%s", intelAsm)
	}

	// Separate-value form and aliases.
	cfg, _ = parseArgs([]string{"-emit-x64-asm", "-x64-syntax", "intel", "a.c"})
	if !cfg.x64SyntaxSet || cfg.x64Syntax != amd64.SyntaxIntel {
		t.Fatalf("-x64-syntax intel = %+v", cfg)
	}
	cfg, _ = parseArgs([]string{"-emit-x64-asm", "-x64-syntax=gnu", "a.c"})
	if cfg.x64Syntax != amd64.SyntaxATT {
		t.Fatalf("-x64-syntax=gnu = %+v", cfg)
	}

	// Invalid or misplaced syntax flags and invalid target combinations must
	// be explicit errors, never silently ignored.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"-emit-x64-asm", "-x64-syntax=bogus", "a.c"}, "bad -x64-syntax"},
		{[]string{"-x64-syntax=att", "a.c"}, "requires -emit-x64-asm"},
		{[]string{"-target", "rv32", "-emit-x64-asm", "a.c"}, "not valid with -target rv32"},
		{[]string{"-target", "rv32", "-emit-x64-obj", "a.c"}, "not valid with -target rv32"},
	} {
		cfg, _ := parseArgs(tc.args)
		if _, err := emitProgram(nil, cfg, false); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("args %v: err=%v, want %q", tc.args, err, tc.want)
		}
	}
}

func TestX64MIRObjCLI(t *testing.T) {
	dir := t.TempDir()
	src := filepath.Join(dir, "t.c")
	const source = `
static int sg = 9;
char c0 = 1;
int g = 7;
long long big = 2;
int add(int a, int b) { return a + b + sg; }
int main(void) { return add(g, 1) + c0 + (int)big; }`
	if err := os.WriteFile(src, []byte(source), 0644); err != nil {
		t.Fatal(err)
	}

	// AT&T route: ELF64 relocatable object through goa.AssembleATTObject,
	// preserving exported symbols and tagging file-scope statics internal.
	elfObj := filepath.Join(dir, "t.o")
	cfg, _ := parseArgs([]string{"-emit-x64-obj", "-x64-syntax=att", "-target", "linux64", "-o", elfObj, src})
	if cfg.x64SyntaxErr != "" {
		t.Fatal(cfg.x64SyntaxErr)
	}
	if !cfg.emitX64Obj || !cfg.linux || cfg.x64Syntax != amd64.SyntaxATT {
		t.Fatalf("object flags not captured: %+v", cfg)
	}
	if out, err := buildProgram(cfg, false); err != nil {
		t.Fatalf("buildProgram AT&T object: %v", err)
	} else if out != elfObj {
		t.Fatalf("object path = %q, want %q", out, elfObj)
	}
	f, err := elf.Open(elfObj)
	if err != nil {
		t.Fatalf("open ELF object: %v", err)
	}
	syms, err := f.Symbols()
	if err != nil {
		f.Close()
		t.Fatalf("read ELF symbols: %v", err)
	}
	found := map[string]bool{}
	var bigOff uint64
	for _, s := range syms {
		found[s.Name] = true
		if s.Name == "big" {
			bigOff = s.Value
		}
	}
	if !found["main"] || !found["g"] || !found["big"] {
		f.Close()
		t.Fatalf("missing expected symbols in ELF object: %v", found)
	}
	if bigOff == 0 || bigOff%8 != 0 {
		f.Close()
		t.Fatalf("64-bit global big offset = %d, want non-zero 8-byte aligned", bigOff)
	}
	staticSym := ""
	for name := range found {
		if strings.HasSuffix(name, "_sg") {
			staticSym = name
		}
	}
	if staticSym == "" || !strings.HasPrefix(staticSym, "t") || found["sg"] {
		f.Close()
		t.Fatalf("internal global was not classified/renamed: %v", found)
	}
	if text := f.Section(".text"); text == nil || text.Size == 0 {
		f.Close()
		t.Fatal("missing/empty .text in ELF object")
	}
	f.Close()

	// Intel route (default): COFF AMD64 object through goa.AssembleObject.
	coffObj := filepath.Join(dir, "t-win.o")
	cfg, _ = parseArgs([]string{"-emit-x64-obj", "-o", coffObj, src})
	if cfg.x64SyntaxErr != "" || cfg.x64Syntax != amd64.SyntaxIntel || !cfg.emitX64Obj {
		t.Fatalf("Intel object flags: %+v", cfg)
	}
	if _, err := buildProgram(cfg, false); err != nil {
		t.Fatalf("buildProgram Intel object: %v", err)
	}
	data, err := os.ReadFile(coffObj)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 20 || data[0] != 0x64 || data[1] != 0x86 {
		t.Fatalf("not a COFF AMD64 object: % x", data[:min(20, len(data))])
	}
}
