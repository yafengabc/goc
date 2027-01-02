package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goc/core/machine"
)

func TestParseArgsUnifiedStageFlags(t *testing.T) {
	old := os.Args
	defer func() { os.Args = old }()
	os.Args = []string{"goc"}

	cfg, _ := parseArgs([]string{"-target", "rv32", "-emit-ir", "-emit-mir", "-emit-asm", "-verify-mir", "-dump=core", "a.c"})
	if !cfg.riscv32 || cfg.linux || cfg.rir8 {
		t.Fatalf("target rv32 not captured: %+v", cfg)
	}
	if !cfg.coreIR || !cfg.emitRiscvMIR || !cfg.emitRiscvAsm {
		t.Fatalf("unified stage flags not mapped to rv32 paths: %+v", cfg)
	}
	if cfg.mirVerify != machine.VerifyFull {
		t.Fatalf("-verify-mir did not select VerifyFull: %v", cfg.mirVerify)
	}
	if cfg.dumpStages != "core" {
		t.Fatalf("-dump=core = %q", cfg.dumpStages)
	}

	// Order independence: target after selectors and default target x64.
	cfg, _ = parseArgs([]string{"-emit-mir", "-emit-asm", "-emit-obj", "a.c"})
	if cfg.riscv32 || !cfg.emitX64MIR || cfg.mode != "object" {
		t.Fatalf("default x64 selectors: %+v", cfg)
	}
	cfg, _ = parseArgs([]string{"-emit-mir", "-emit-disasm", "-target", "rv32", "a.c"})
	if !cfg.riscv32 || !cfg.emitRiscvMIR || !cfg.emitRiscvAsm || !cfg.emitDisasm {
		t.Fatalf("rv32 selector resolution: %+v", cfg)
	}
	cfg, _ = parseArgs([]string{"-target", "rir8", "-emit-bytecode", "a.c"})
	if !cfg.rir8 || !cfg.emitBytecode {
		t.Fatalf("rir8 reserved flags: %+v", cfg)
	}
	cfg, _ = parseArgs([]string{"-target", "bogus", "a.c"})
	if !strings.Contains(cfg.targetErr, "unsupported -target") {
		t.Fatalf("bad target diagnostic missing: %q", cfg.targetErr)
	}
	cfg, _ = parseArgs([]string{"-dump=mir", "a.c"})
	if cfg.dumpStages != "mir" {
		t.Fatalf("-dump=mir = %q", cfg.dumpStages)
	}
	cfg, _ = parseArgs([]string{"-dump", "a.c"})
	if cfg.dumpStages != "all" {
		t.Fatalf("-dump = %q", cfg.dumpStages)
	}
}

func TestUnifiedRV32EmitDeterministic(t *testing.T) {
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
	run([]string{"-target", "rv32", "-emit-mir"}, mir1)
	run([]string{"-emit-mir", "-target", "rv32"}, mir2)
	a, err := os.ReadFile(mir1)
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(mir2)
	if err != nil {
		t.Fatal(err)
	}
	if len(a) == 0 || string(a) != string(b) {
		t.Fatalf("rv32 MIR output is empty or non-deterministic (len %d vs %d)", len(a), len(b))
	}
	if !strings.Contains(string(a), "target=\"riscv32\"") || !strings.Contains(string(a), "func @main") {
		t.Fatalf("unexpected MIR text:\n%s", a)
	}

	dis := filepath.Join(dir, "t.dis")
	run([]string{"-target", "rv32", "-emit-disasm"}, dis)
	d, err := os.ReadFile(dis)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(d), "; rv32 disassembly:") || !strings.Contains(string(d), "<main>:") {
		t.Fatalf("unexpected rv32 disassembly:\n%s", d)
	}

	ir := filepath.Join(dir, "t.ll")
	run([]string{"-target", "rv32", "-emit-ir"}, ir)
	irb, err := os.ReadFile(ir)
	if err != nil {
		t.Fatal(err)
	}
	if len(irb) == 0 || !strings.Contains(string(irb), "func @main") {
		t.Fatalf("unexpected rv32 Core IR:\n%s", irb)
	}
}

func TestUnifiedUnsupportedOutputsDiagnose(t *testing.T) {
	cases := []struct {
		cfg  buildCfg
		want string
	}{
		{buildCfg{emitBytecode: true}, "requires -target rir8"},
		{buildCfg{emitDisasm: true}, "-emit-disasm supports -target rv32 or -target rir8"},
		{buildCfg{rir8: true, emitBytecode: true, emitDisasm: true}, "choose one of -emit-bytecode or -emit-disasm"},
		{buildCfg{rir8: true, mode: "object"}, "-target rir8 supports"},
		{buildCfg{rir8: true}, "-target rir8 requires one of"},
		{buildCfg{riscv32: true, mode: "object"}, "-target rv32 currently supports"},
		{buildCfg{targetErr: "goc: unsupported -target \"x\""}, "unsupported -target"},
	}
	for _, tc := range cases {
		_, err := emitProgram(nil, tc.cfg, false)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("cfg %+v: err=%v, want substring %q", tc.cfg, err, tc.want)
		}
	}
}
