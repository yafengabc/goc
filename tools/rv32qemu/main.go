// Command rv32qemu compiles a C file with goc's RV32 backend, assembles and
// links the emitted assembly with a freestanding startup/linker script, and
// runs the resulting ELF under qemu-system-riscv32 (virt machine). The return
// value of main is printed as 8 hex digits over the virt UART before the test
// finisher exits QEMU. When -oracle points at rv32run (or another runner that
// prints main's return value), the QEMU result is compared against it.
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

type options struct {
	goc     string
	cc      string
	qemu    string
	work    string
	keep    bool
	timeout time.Duration
	oracle  string
	helperC string
	expect  string
	cases   []string
}

type caseResult struct {
	Case         string
	Hex          string
	Value        uint32
	Output       string
	Oracle       uint32
	OracleOutput string
	HasOracle    bool
	Expected     uint32
	HasExpected  bool
	Match        bool
	OutputMatch  bool
	AsmBytes     int
	ElfBytes     int
	DurationMS   float64
}

// startupAsm is a freestanding entry stub for QEMU's virt machine:
//   - set up a 256 KiB stack in .bss
//   - call main
//   - print the 32-bit return value as 8 lowercase hex digits on UART0
//   - write FINISHER_PASS to the SiFive test device so QEMU exits 0
const startupAsm = `.section .text.init,"ax",@progbits
.globl _start
_start:
  la sp, _stack_top
  call main
  mv s0, a0
  li t0, 0x10000000
  li t3, 30
  sb t3, 0(t0)
  li t2, 28
.Lgoc_qemu_print_loop:
  srl t3, s0, t2
  andi t3, t3, 15
  li t4, 10
  blt t3, t4, .Lgoc_qemu_digit
  addi t3, t3, -10
  addi t3, t3, 97
  j .Lgoc_qemu_out
.Lgoc_qemu_digit:
  addi t3, t3, 48
.Lgoc_qemu_out:
  sb t3, 0(t0)
  addi t2, t2, -4
  bge t2, zero, .Lgoc_qemu_print_loop
  li t3, 10
  sb t3, 0(t0)
  li t0, 0x100000
  li t1, 0x5555
  sw t1, 0(t0)
.Lgoc_qemu_trap:
  j .Lgoc_qemu_trap

.section .bss,"aw",@nobits
.balign 16
_stack_bottom:
  .skip 262144
_stack_top:
`

const linkerScript = `ENTRY(_start)
SECTIONS
{
  . = 0x80000000;
  .text : { *(.text.init) *(.text .text.*) }
  .rodata : { *(.rodata .rodata.*) *(.sdata2 .sdata2.*) }
  .data : { *(.data .data.*) *(.sdata .sdata.*) }
  .bss : { *(.bss .bss.*) *(.sbss .sbss.*) *(COMMON) }
}
`

var hexLineRe = regexp.MustCompile(`(?m)^[ \t]*([0-9a-fA-F]{8})[ \t]*\r?$`)

// markerRe matches the startupAsm return marker: RS (0x1e) + 8 hex digits at
// the end of QEMU stdout. Everything before it is guest console output.
var markerRe = regexp.MustCompile("\x1e([0-9a-fA-F]{8})\\r?\\n?\\s*$")

// parseQEMUOutput extracts the 8-hex-digit return value printed by startupAsm
// and returns the guest console output that preceded the marker. The plain
// hex-line fallback keeps compatibility with hand-written fixtures/tests.
func parseQEMUOutput(output string) (uint32, string, string, error) {
	if loc := markerRe.FindStringSubmatchIndex(output); loc != nil {
		m := output[loc[2]:loc[3]]
		v, err := strconv.ParseUint(m, 16, 32)
		if err != nil {
			return 0, "", "", err
		}
		return uint32(v), strings.ToLower(m), output[:loc[0]], nil
	}
	matches := hexLineRe.FindAllStringSubmatch(output, -1)
	if len(matches) == 0 {
		return 0, "", "", fmt.Errorf("no return marker/8-hex-digit result in QEMU output %q", truncate(strings.TrimSpace(output), 200))
	}
	m := matches[len(matches)-1][1]
	v, err := strconv.ParseUint(m, 16, 32)
	if err != nil {
		return 0, "", "", err
	}
	return uint32(v), strings.ToLower(m), "", nil
}

func normalizeOutput(s string) string {
	return strings.ReplaceAll(s, "\r\n", "\n")
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "..."
}

func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	err := cmd.Run()
	out := buf.String()
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return out, fmt.Errorf("%s timed out", filepath.Base(name))
		}
		return out, fmt.Errorf("%s %s: %w\n%s", filepath.Base(name), strings.Join(args, " "), err, truncate(strings.TrimSpace(out), 2000))
	}
	return out, nil
}

func parseOracleOutput(output string) (uint32, error) {
	fields := strings.Fields(output)
	if len(fields) == 0 {
		return 0, fmt.Errorf("empty oracle output")
	}
	v, err := strconv.ParseInt(fields[len(fields)-1], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("bad oracle output %q: %w", output, err)
	}
	return uint32(int32(v)), nil
}

func runCase(opt options, input string) (*caseResult, error) {
	start := time.Now()
	base := strings.TrimSuffix(filepath.Base(input), filepath.Ext(input))
	root := opt.work
	var err error
	cleanup := false
	if root == "" {
		root, err = os.MkdirTemp("", "rv32qemu-")
		if err != nil {
			return nil, err
		}
		cleanup = true
	}
	if cleanup && !opt.keep {
		defer os.RemoveAll(root)
	}
	dir := root
	if len(opt.cases) > 1 || opt.work != "" {
		dir = filepath.Join(root, base)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, err
	}
	asmPath := filepath.Join(dir, base+".s")
	startPath := filepath.Join(dir, "start.S")
	runtimePath := filepath.Join(dir, "runtime.S")
	ldPath := filepath.Join(dir, "link.ld")
	elfPath := filepath.Join(dir, base+".elf")
	if err := os.WriteFile(startPath, []byte(startupAsm), 0644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(runtimePath, []byte(runtimeAsm), 0644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(ldPath, []byte(linkerScript), 0644); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), opt.timeout)
	defer cancel()
	if out, err := runCommand(ctx, opt.goc, "-target", "rv32", "-emit-asm", "-O1", "-o", asmPath, input); err != nil {
		return nil, fmt.Errorf("goc emit-asm: %w\n%s", err, truncate(out, 1000))
	}
	var helperObj string
	if opt.helperC != "" {
		helperObj = filepath.Join(dir, "helper.o")
		if out, err := runCommand(ctx, opt.cc, "-march=rv32im", "-mabi=ilp32", "-O1", "-ffreestanding",
			"-c", opt.helperC, "-o", helperObj); err != nil {
			return nil, fmt.Errorf("compile helper C: %w\n%s", err, truncate(out, 1000))
		}
	}
	linkArgs := []string{"-march=rv32im", "-mabi=ilp32",
		"-nostdlib", "-nostartfiles",
		"-Wl,-T," + ldPath, "-Wl,--build-id=none", "-Wl,-e,_start",
		startPath, runtimePath, asmPath}
	if helperObj != "" {
		linkArgs = append(linkArgs, helperObj)
	}
	linkArgs = append(linkArgs, "-o", elfPath)
	if out, err := runCommand(ctx, opt.cc, linkArgs...); err != nil {
		return nil, fmt.Errorf("assemble/link: %w\n%s", err, truncate(out, 1000))
	}
	qemuArgs := []string{"-machine", "virt", "-bios", "none", "-display", "none",
		"-monitor", "none", "-serial", "stdio", "-kernel", elfPath}
	out, err := runCommand(ctx, opt.qemu, qemuArgs...)
	if err != nil {
		return nil, fmt.Errorf("qemu: %w", err)
	}
	val, hex, guestOut, err := parseQEMUOutput(out)
	if err != nil {
		return nil, err
	}
	res := &caseResult{Case: base, Hex: hex, Value: val, Output: normalizeOutput(guestOut), Match: true, OutputMatch: true}
	if st, err := os.Stat(asmPath); err == nil {
		res.AsmBytes = int(st.Size())
	}
	if st, err := os.Stat(elfPath); err == nil {
		res.ElfBytes = int(st.Size())
	}
	if opt.expect != "" {
		want, err := strconv.ParseUint(opt.expect, 0, 32)
		if err != nil {
			return nil, fmt.Errorf("bad -expect value %q: %w", opt.expect, err)
		}
		res.HasExpected = true
		res.Expected = uint32(want)
		if val != res.Expected {
			res.Match = false
		}
	}
	if opt.oracle != "" {
		octx, ocancel := context.WithTimeout(context.Background(), opt.timeout)
		defer ocancel()
		resultFile := filepath.Join(dir, "oracle-result.txt")
		oout, err := runCommand(octx, opt.oracle, "-host-runtime", "-result-file", resultFile, "-entry", "main", asmPath)
		if err != nil {
			return nil, fmt.Errorf("oracle: %w", err)
		}
		res.OracleOutput = normalizeOutput(oout)
		rawResult := oout
		if data, rerr := os.ReadFile(resultFile); rerr == nil {
			rawResult = string(data)
		}
		oval, err := parseOracleOutput(rawResult)
		if err != nil {
			return nil, err
		}
		res.HasOracle = true
		res.Oracle = oval
		res.OutputMatch = res.Output == res.OracleOutput
		res.Match = oval == val && res.OutputMatch
		if res.HasExpected && val != res.Expected {
			res.Match = false
		}
	}
	res.DurationMS = float64(time.Since(start).Microseconds()) / 1000.0
	return res, nil
}

func resolveDefault(value string, fallbacks ...string) string {
	if value != "" {
		return value
	}
	for _, name := range fallbacks {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

func run() int {
	var opt options
	flag.StringVar(&opt.goc, "goc", "", "path to goc executable (default: goc in PATH)")
	flag.StringVar(&opt.cc, "cc", "", "RISC-V cross compiler/linker (default: riscv32-unknown-elf-gcc or riscv64-unknown-elf-gcc in PATH)")
	flag.StringVar(&opt.qemu, "qemu", "", "QEMU system binary (default: qemu-system-riscv32 in PATH)")
	flag.StringVar(&opt.work, "work", "", "working directory (default: fresh temp dir)")
	flag.BoolVar(&opt.keep, "keep", false, "keep intermediate .s/.elf files")
	flag.DurationVar(&opt.timeout, "timeout", 30*time.Second, "per-case timeout")
	flag.StringVar(&opt.oracle, "oracle", "", "optional rv32run executable; compare QEMU and oracle return values")
	flag.StringVar(&opt.helperC, "helper-c", "", "optional companion C helper compiled by the RISC-V cc and linked with the goc assembly (single input only)")
	flag.StringVar(&opt.expect, "expect", "", "optional expected 32-bit return value (decimal or 0x hex) to assert")
	flag.Parse()
	opt.cases = flag.Args()
	if len(opt.cases) == 0 {
		fmt.Fprintln(os.Stderr, "rv32qemu: no input C files")
		return 2
	}
	if opt.helperC != "" && len(opt.cases) != 1 {
		fmt.Fprintln(os.Stderr, "rv32qemu: -helper-c requires exactly one input C file")
		return 2
	}
	opt.goc = resolveDefault(opt.goc, "goc")
	opt.cc = resolveDefault(opt.cc, "riscv32-unknown-elf-gcc", "riscv64-unknown-elf-gcc")
	opt.qemu = resolveDefault(opt.qemu, "qemu-system-riscv32")
	if opt.goc == "" || opt.cc == "" || opt.qemu == "" {
		fmt.Fprintf(os.Stderr, "rv32qemu: missing tool (goc=%q cc=%q qemu=%q)\n", opt.goc, opt.cc, opt.qemu)
		return 2
	}
	failed := false
	for _, c := range opt.cases {
		res, err := runCase(opt, c)
		if err != nil {
			fmt.Fprintf(os.Stderr, "rv32qemu: FAIL %s: %v\n", c, err)
			failed = true
			continue
		}
		status := "ok"
		if !res.Match {
			status = "mismatch"
			failed = true
		}
		extra := ""
		if res.HasOracle {
			extra += fmt.Sprintf(" oracle=0x%08x out_match=%v match=%v output_bytes=%d", res.Oracle, res.OutputMatch, res.Match, len(res.Output))
		}
		if res.HasExpected {
			extra += fmt.Sprintf(" expect=0x%08x", res.Expected)
		}
		fmt.Printf("qemu: case=%s value=0x%08x status=%s asm=%d elf=%d ms=%.1f%s\n",
			res.Case, res.Value, status, res.AsmBytes, res.ElfBytes, res.DurationMS, extra)
		if !res.Match && res.HasExpected && res.Value != res.Expected {
			fmt.Fprintf(os.Stderr, "rv32qemu: %s return mismatch: qemu=0x%08x expect=0x%08x\n", res.Case, res.Value, res.Expected)
		}
		if !res.Match && res.HasOracle {
			if !res.OutputMatch {
				fmt.Fprintf(os.Stderr, "rv32qemu: %s output mismatch:\n--- qemu ---\n%s\n--- oracle ---\n%s\n", res.Case, res.Output, res.OracleOutput)
			} else if res.Oracle != res.Value {
				fmt.Fprintf(os.Stderr, "rv32qemu: %s return mismatch: qemu=0x%08x oracle=0x%08x\n", res.Case, res.Value, res.Oracle)
			}
		}
	}
	if failed {
		return 1
	}
	return 0
}

func main() {
	os.Exit(run())
}
