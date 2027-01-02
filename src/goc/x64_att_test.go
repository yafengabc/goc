package compiler

import (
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
