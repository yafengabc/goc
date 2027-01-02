// Command testmatrix is the unified P1.6 test/snapshot runner.
//
// It composes the existing suites instead of replacing them:
//   - unit:       go test ./... for the compiler/core/tool modules
//   - smoke:      target x64/rv32 × verify off/light/full emit smoke + dump/disasm
//   - golden:     tools/coregolden (Windows execution of core-x64 goldens)
//   - diff:       Core interpreter and RV32/x64 differential tests
//   - abi:        clang/gcc object ABI interop tests (skip when tools are absent)
//   - snapshot:   compile bench cases and record .text/PE/asm size + compile time
//   - qemu:       optional external RV32 QEMU system-mode cross-check (skips if tools missing)
//
// Results are emitted as deterministic text lines and optionally JSON. Snapshot
// baselines live under tools/testmatrix/snapshots/<goos>-<goarch>.json; sizes
// must not grow by default, timing is recorded and gated only when -time-slack
// is explicitly set.
package main

import (
	"bytes"
	"context"
	"debug/elf"
	"debug/pe"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

type options struct {
	rootOverride string
	gocPath      string
	categories   []string
	targets      []string
	verifyLevels []string
	snapshotPath string
	update       bool
	timeSlack    float64
	jsonOnly     bool
	reportPath   string
	full         bool
	x64Target    string
	cellTimeout  time.Duration
}

type Cell struct {
	Name       string  `json:"name"`
	Target     string  `json:"target"`
	Category   string  `json:"category"`
	Verify     string  `json:"verify"`
	Status     string  `json:"status"`
	DurationMS float64 `json:"duration_ms"`
	Detail     string  `json:"detail,omitempty"`
}

type Regression struct {
	Case     string  `json:"case"`
	Metric   string  `json:"metric"`
	Baseline float64 `json:"baseline"`
	Current  float64 `json:"current"`
	Growth   float64 `json:"growth"`
}

type SnapshotReport struct {
	Path            string       `json:"path"`
	Status          string       `json:"status"` // ok|regressions|missing|updated|skipped|error
	X64Target       string       `json:"x64_target,omitempty"`
	Cases           int          `json:"cases"`
	X64TextBaseline int64        `json:"x64_text_baseline,omitempty"`
	X64TextCurrent  int64        `json:"x64_text_current,omitempty"`
	X64FileBaseline int64        `json:"x64_file_baseline,omitempty"`
	X64FileCurrent  int64        `json:"x64_file_current,omitempty"`
	RV32AsmBaseline int64        `json:"rv32_asm_baseline,omitempty"`
	RV32AsmCurrent  int64        `json:"rv32_asm_current,omitempty"`
	Regressions     []Regression `json:"regressions,omitempty"`
	Detail          string       `json:"detail,omitempty"`
}

type Report struct {
	Tool       string          `json:"tool"`
	Schema     int             `json:"schema"`
	Root       string          `json:"root"`
	GOOS       string          `json:"goos"`
	GOARCH     string          `json:"goarch"`
	Categories []string        `json:"categories"`
	Targets    []string        `json:"targets"`
	Verify     []string        `json:"verify_levels"`
	Cells      []Cell          `json:"cells"`
	Snapshot   *SnapshotReport `json:"snapshot,omitempty"`
	Pass       int             `json:"pass"`
	Fail       int             `json:"fail"`
	Skip       int             `json:"skip"`
}

type CaseSnap struct {
	Name          string  `json:"name"`
	Source        string  `json:"source"`
	X64Format     string  `json:"x64_format,omitempty"`
	X64FileBytes  int64   `json:"x64_file_bytes,omitempty"`
	X64TextBytes  int64   `json:"x64_text_bytes,omitempty"`
	X64CompileMS  float64 `json:"x64_compile_ms,omitempty"`
	RV32AsmBytes  int64   `json:"rv32_asm_bytes,omitempty"`
	RV32CompileMS float64 `json:"rv32_compile_ms,omitempty"`
	BytecodeBytes *int64  `json:"bytecode_bytes"`
}

type Snapshot struct {
	Schema    int        `json:"schema"`
	GOOS      string     `json:"goos"`
	GOARCH    string     `json:"goarch"`
	X64Target string     `json:"x64_target"`
	Cases     []CaseSnap `json:"cases"`
}

type runner struct {
	root         string
	goc          string
	opt          options
	tempDir      string
	progress     io.Writer
	cells        []Cell
	lastSnapshot *SnapshotReport
	ctxTimeout   time.Duration
}

func main() {
	var opt options
	var categoriesFlag, targetsFlag, verifyFlag string
	flag.StringVar(&opt.rootOverride, "root", "", "repository root (default: auto-detect from cwd)")
	flag.StringVar(&opt.gocPath, "goc", "", "path to goc executable (default: build current sources with go build -tags goc)")
	flag.StringVar(&categoriesFlag, "categories", "unit,smoke,golden,diff,abi,snapshot", "comma-separated categories: unit,smoke,golden,diff,abi,snapshot,qemu")
	flag.StringVar(&targetsFlag, "targets", "x64,rv32", "comma-separated targets: x64,rv32")
	flag.StringVar(&verifyFlag, "verify-levels", "off,light,full", "comma-separated MIR verify levels: off,light,full")
	flag.StringVar(&opt.snapshotPath, "snapshot", "", "snapshot baseline path (default: tools/testmatrix/snapshots/<goos>-<goarch>.json)")
	flag.BoolVar(&opt.update, "update", false, "write/update the snapshot baseline instead of checking it")
	flag.Float64Var(&opt.timeSlack, "time-slack", 0, "optional compile-time regression factor (e.g. 2.0); 0 records timing without gating")
	flag.BoolVar(&opt.jsonOnly, "json", false, "print only the JSON report on stdout (progress goes to stderr)")
	flag.StringVar(&opt.reportPath, "report", "", "also write the JSON report to this path")
	flag.BoolVar(&opt.full, "full", false, "also run the full src/goc unit-test package (slow, Windows-first)")
	flag.StringVar(&opt.x64Target, "x64-target", "", "x64 snapshot target: win64 or linux64 (default: host target)")
	flag.DurationVar(&opt.cellTimeout, "cell-timeout", 15*time.Minute, "timeout for a single test cell")
	flag.Parse()

	var err error
	if opt.categories, err = parseCategories(categoriesFlag); err != nil {
		fmt.Fprintln(os.Stderr, "testmatrix:", err)
		os.Exit(2)
	}
	if opt.targets, err = parseTargets(targetsFlag); err != nil {
		fmt.Fprintln(os.Stderr, "testmatrix:", err)
		os.Exit(2)
	}
	if opt.verifyLevels, err = parseVerifyLevels(verifyFlag); err != nil {
		fmt.Fprintln(os.Stderr, "testmatrix:", err)
		os.Exit(2)
	}
	if opt.x64Target == "" {
		if runtime.GOOS == "windows" {
			opt.x64Target = "win64"
		} else {
			opt.x64Target = "linux64"
		}
	}
	if opt.x64Target != "win64" && opt.x64Target != "linux64" {
		fmt.Fprintf(os.Stderr, "testmatrix: bad -x64-target %q (want win64|linux64)\n", opt.x64Target)
		os.Exit(2)
	}

	root, err := resolveRoot(opt.rootOverride)
	if err != nil {
		fmt.Fprintln(os.Stderr, "testmatrix:", err)
		os.Exit(2)
	}
	tempDir, err := os.MkdirTemp("", "goc-testmatrix-*")
	if err != nil {
		fmt.Fprintln(os.Stderr, "testmatrix:", err)
		os.Exit(2)
	}
	defer os.RemoveAll(tempDir)

	r := &runner{
		root:       root,
		opt:        opt,
		tempDir:    tempDir,
		progress:   os.Stdout,
		ctxTimeout: opt.cellTimeout,
	}
	if opt.jsonOnly {
		r.progress = os.Stderr
	}
	r.goc = opt.gocPath
	if r.goc == "" {
		r.goc = filepath.Join(tempDir, exeName("goc"))
		r.runCell("build:goc", "host", "build", "full", func() (string, error) {
			_, err := r.exec(filepath.Join(r.root, "src"), "go", "build", "-tags", "goc", "-o", r.goc, ".")
			if err != nil {
				return "", err
			}
			return "tags=goc", nil
		})
	} else if _, err := os.Stat(r.goc); err != nil {
		fmt.Fprintf(os.Stderr, "testmatrix: goc not found at %s\n", r.goc)
		os.Exit(2)
	}

	selectedCats := toSet(opt.categories)
	for _, cat := range catOrder {
		if !selectedCats[cat] {
			continue
		}
		switch cat {
		case "unit":
			r.runUnit()
		case "smoke":
			r.runSmoke()
		case "golden":
			r.runGolden()
		case "diff":
			r.runDiff()
		case "abi":
			r.runABI()
		case "snapshot":
			r.runSnapshot()
		case "qemu":
			r.runQEMU()
		}
	}

	report := Report{
		Tool:       "testmatrix",
		Schema:     1,
		Root:       root,
		GOOS:       runtime.GOOS,
		GOARCH:     runtime.GOARCH,
		Categories: opt.categories,
		Targets:    opt.targets,
		Verify:     opt.verifyLevels,
		Cells:      r.cells,
	}
	for _, c := range r.cells {
		switch c.Status {
		case "pass":
			report.Pass++
		case "fail":
			report.Fail++
		case "skip":
			report.Skip++
		}
	}
	if snap := r.lastSnapshot; snap != nil {
		report.Snapshot = snap
	}

	reportJSON, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, "testmatrix: encode report:", err)
		os.Exit(2)
	}
	reportJSON = append(reportJSON, '\n')
	if opt.reportPath != "" {
		if err := writeFile(opt.reportPath, reportJSON); err != nil {
			fmt.Fprintln(os.Stderr, "testmatrix: write report:", err)
			os.Exit(2)
		}
	}
	for _, c := range r.cells {
		fmt.Fprintf(r.progress, "[%-4s] %-32s target=%-5s category=%-8s verify=%-5s %7.1fms", c.Status, c.Name, c.Target, c.Category, c.Verify, c.DurationMS)
		if c.Detail != "" {
			fmt.Fprintf(r.progress, " %s", c.Detail)
		}
		fmt.Fprintln(r.progress)
	}
	if report.Snapshot != nil {
		s := report.Snapshot
		fmt.Fprintf(r.progress, "[snapshot] %s status=%s cases=%d", s.Path, s.Status, s.Cases)
		if s.X64TextCurrent > 0 {
			fmt.Fprintf(r.progress, " x64_text=%d", s.X64TextCurrent)
		}
		if s.X64FileCurrent > 0 {
			fmt.Fprintf(r.progress, " x64_file=%d", s.X64FileCurrent)
		}
		if s.RV32AsmCurrent > 0 {
			fmt.Fprintf(r.progress, " rv32_asm=%d", s.RV32AsmCurrent)
		}
		if s.Detail != "" {
			fmt.Fprintf(r.progress, " %s", s.Detail)
		}
		fmt.Fprintln(r.progress)
		for _, reg := range s.Regressions {
			fmt.Fprintf(r.progress, "REGRESSION case=%s metric=%s baseline=%.3f current=%.3f growth=%.3f\n",
				reg.Case, reg.Metric, reg.Baseline, reg.Current, reg.Growth)
		}
	}
	fmt.Fprintf(r.progress, "testmatrix: pass=%d fail=%d skip=%d (goos=%s goarch=%s)\n",
		report.Pass, report.Fail, report.Skip, runtime.GOOS, runtime.GOARCH)
	if opt.jsonOnly {
		os.Stdout.Write(reportJSON)
	}
	if report.Fail != 0 {
		os.Exit(1)
	}
}

var catOrder = []string{"unit", "smoke", "golden", "diff", "abi", "snapshot", "qemu"}

func parseCategories(s string) ([]string, error) {
	got, err := parseList(s)
	if err != nil {
		return nil, err
	}
	valid := toSet(catOrder)
	var out []string
	for _, c := range got {
		if !valid[c] {
			return nil, fmt.Errorf("unknown category %q (want unit,smoke,golden,diff,abi,snapshot,qemu)", c)
		}
		out = append(out, c)
	}
	// Canonical order keeps matrix output deterministic.
	var ordered []string
	sel := toSet(out)
	for _, c := range catOrder {
		if sel[c] {
			ordered = append(ordered, c)
		}
	}
	return ordered, nil
}

func parseTargets(s string) ([]string, error) {
	got, err := parseList(s)
	if err != nil {
		return nil, err
	}
	var out []string
	sel := map[string]bool{}
	for _, t := range got {
		if t != "x64" && t != "rv32" {
			return nil, fmt.Errorf("unknown target %q (want x64,rv32)", t)
		}
		if !sel[t] {
			sel[t] = true
			out = append(out, t)
		}
	}
	return out, nil
}

func parseVerifyLevels(s string) ([]string, error) {
	got, err := parseList(s)
	if err != nil {
		return nil, err
	}
	order := []string{"off", "light", "full"}
	sel := map[string]bool{}
	for _, v := range got {
		if v != "off" && v != "light" && v != "full" {
			return nil, fmt.Errorf("unknown verify level %q (want off,light,full)", v)
		}
		sel[v] = true
	}
	var out []string
	for _, v := range order {
		if sel[v] {
			out = append(out, v)
		}
	}
	return out, nil
}

func parseList(s string) ([]string, error) {
	var out []string
	for _, p := range strings.Split(s, ",") {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, errors.New("empty list")
	}
	return out, nil
}

func toSet(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}

func (r *runner) hasTarget(t string) bool { return toSet(r.opt.targets)[t] }

func (r *runner) runCell(name, target, category, verify string, fn func() (string, error)) Cell {
	start := time.Now()
	detail, err := fn()
	cell := Cell{
		Name: name, Target: target, Category: category, Verify: verify,
		Status: "pass", DurationMS: roundMS(time.Since(start)), Detail: detail,
	}
	if err != nil {
		cell.Status = "fail"
		cell.Detail = compactError(err)
	}
	r.cells = append(r.cells, cell)
	return cell
}

func (r *runner) skipCell(name, target, category, verify, detail string) {
	r.cells = append(r.cells, Cell{Name: name, Target: target, Category: category, Verify: verify, Status: "skip", Detail: detail})
}

func (r *runner) exec(dir, name string, args ...string) (string, error) {
	timeout := r.ctxTimeout
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	var out bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if ctx.Err() == context.DeadlineExceeded {
		return out.String(), fmt.Errorf("%s %s: timeout after %s", name, strings.Join(args, " "), timeout)
	}
	if err != nil {
		msg := strings.TrimSpace(out.String())
		if len(msg) > 600 {
			msg = msg[len(msg)-600:]
		}
		if msg != "" {
			return out.String(), fmt.Errorf("%s %s: %v: %s", name, strings.Join(args, " "), err, msg)
		}
		return out.String(), fmt.Errorf("%s %s: %v", name, strings.Join(args, " "), err)
	}
	return out.String(), nil
}

func compactError(err error) string {
	s := strings.ReplaceAll(err.Error(), "\r\n", "\n")
	s = strings.ReplaceAll(s, "\n", " | ")
	if len(s) > 900 {
		s = s[len(s)-900:]
	}
	return s
}

func roundMS(d time.Duration) float64 {
	return math.Round(float64(d.Microseconds())/10) / 100
}

func exeName(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func writeFile(path string, data []byte) error {
	if dir := filepath.Dir(path); dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return err
		}
	}
	return os.WriteFile(path, data, 0644)
}

func resolveRoot(explicit string) (string, error) {
	if explicit != "" {
		return filepath.Abs(explicit)
	}
	dir, err := os.Getwd()
	if err != nil {
		return "", err
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "src", "examples")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", errors.New("cannot find repo root (src/examples) from cwd")
		}
		dir = parent
	}
}

// ---------------------------------------------------------------------------
// Categories

func (r *runner) runUnit() {
	modules := []struct{ name, dir string }{
		{"unit:frontend", "src/frontend"},
		{"unit:core", "src/core"},
		{"unit:common", "src/common"},
		{"unit:gocld", "src/gocld"},
		{"unit:goa", "src/goa"},
		{"unit:tools", "tools"},
	}
	for _, m := range modules {
		m := m
		r.runCell(m.name, "x64+rv32", "unit", "full", func() (string, error) {
			_, err := r.exec(filepath.Join(r.root, m.dir), "go", "test", "./...")
			return "go test ./...", err
		})
	}
	r.runCell("unit:goc-cli", "x64+rv32", "unit", "full", func() (string, error) {
		_, err := r.exec(filepath.Join(r.root, "src", "goc"), "go", "test",
			"-run", "TestParseArgs|TestUnified", "-count=1", ".")
		return "go test -run TestParseArgs|TestUnified", err
	})
	if r.opt.full {
		r.runCell("unit:goc-full", "x64+rv32", "unit", "full", func() (string, error) {
			_, err := r.exec(filepath.Join(r.root, "src", "goc"), "go", "test", "./...")
			return "full src/goc go test ./...", err
		})
	} else {
		r.skipCell("unit:goc-full", "x64+rv32", "unit", "full", "use -full to run the full src/goc package")
	}
}

func (r *runner) runSmoke() {
	sample := filepath.Join(r.root, "bench", "input", "array_sum.c")
	if _, err := os.Stat(sample); err != nil {
		r.skipCell("smoke:sample", "x64+rv32", "smoke", "full", "bench/input/array_sum.c missing")
		return
	}
	for _, target := range r.opt.targets {
		for _, level := range r.opt.verifyLevels {
			target, level := target, level
			switch target {
			case "x64":
				r.runCell("smoke:x64-mir/"+level, "x64", "smoke", level, func() (string, error) {
					out := filepath.Join(r.tempDir, "smoke-x64-"+level+".mir")
					_, err := r.exec(r.root, r.goc, "-emit-mir", "-mir-verify="+level, "-o", out, sample)
					if err != nil {
						return "", err
					}
					fi, err := os.Stat(out)
					if err != nil {
						return "", err
					}
					return fmt.Sprintf("bytes=%d", fi.Size()), nil
				})
			case "rv32":
				r.runCell("smoke:rv32-asm/"+level, "rv32", "smoke", level, func() (string, error) {
					out := filepath.Join(r.tempDir, "smoke-rv32-"+level+".s")
					_, err := r.exec(r.root, r.goc, "-target", "rv32", "-emit-asm", "-mir-verify="+level, "-o", out, sample)
					if err != nil {
						return "", err
					}
					fi, err := os.Stat(out)
					if err != nil {
						return "", err
					}
					return fmt.Sprintf("bytes=%d", fi.Size()), nil
				})
			}
		}
	}
	if r.hasTarget("x64") {
		r.runCell("smoke:x64-mir-att", "x64", "smoke", "full", func() (string, error) {
			out := filepath.Join(r.tempDir, "smoke-x64-att.s")
			_, err := r.exec(r.root, r.goc, "-emit-x64-asm", "-x64-syntax=att", "-verify-mir", "-o", out, sample)
			if err != nil {
				return "", err
			}
			data, err := os.ReadFile(out)
			if err != nil {
				return "", err
			}
			text := string(data)
			if !strings.Contains(text, ".section .text") || !strings.Contains(text, "movq ") || !strings.Contains(text, "%r") {
				return "", fmt.Errorf("x64 MIR AT&T assembly missing expected GAS forms")
			}
			return fmt.Sprintf("bytes=%d", len(data)), nil
		})
		r.runCell("smoke:x64-mir-obj", "x64", "smoke", "full", func() (string, error) {
			out := filepath.Join(r.tempDir, "smoke-x64-att.o")
			_, err := r.exec(r.root, r.goc, "-emit-x64-obj", "-x64-syntax=att", "-target", "linux64", "-verify-mir", "-o", out, sample)
			if err != nil {
				return "", err
			}
			data, err := os.ReadFile(out)
			if err != nil {
				return "", err
			}
			if len(data) < 4 || string(data[:4]) != "\x7fELF" {
				return "", fmt.Errorf("x64 MIR AT&T object is not an ELF file")
			}
			return fmt.Sprintf("bytes=%d", len(data)), nil
		})
		r.runCell("smoke:x64-dump", "x64", "smoke", "full", func() (string, error) {
			out := filepath.Join(r.tempDir, "smoke-dump.mir")
			text, err := r.exec(r.root, r.goc, "-emit-mir", "-dump=core", "-verify-mir", "-o", out, sample)
			if err != nil {
				return "", err
			}
			if !strings.Contains(text, "== goc dump core @") {
				return "", fmt.Errorf("-dump=core did not emit core snapshot to stderr")
			}
			return "core dump present", nil
		})
	}
	if r.hasTarget("rv32") {
		r.runCell("smoke:rv32-disasm", "rv32", "smoke", "full", func() (string, error) {
			out := filepath.Join(r.tempDir, "smoke.dis")
			_, err := r.exec(r.root, r.goc, "-target", "rv32", "-emit-disasm", "-verify-mir", "-o", out, sample)
			if err != nil {
				return "", err
			}
			data, err := os.ReadFile(out)
			if err != nil {
				return "", err
			}
			if !strings.Contains(string(data), "; rv32 disassembly:") {
				return "", fmt.Errorf("disassembly header missing")
			}
			return fmt.Sprintf("bytes=%d", len(data)), nil
		})
	}
}

func (r *runner) runGolden() {
	if runtime.GOOS != "windows" {
		reason := "coregolden executes Windows PE binaries; skipped on " + runtime.GOOS
		r.skipCell("golden:core-x64", "x64", "golden", "full", reason)
		r.skipCell("golden:core-mir-x64", "x64", "golden", "full", reason)
		return
	}
	if !r.hasTarget("x64") {
		r.skipCell("golden:core-x64", "x64", "golden", "full", "x64 target not selected")
		r.skipCell("golden:core-mir-x64", "x64", "golden", "full", "x64 target not selected")
		return
	}
	tool := filepath.Join(r.tempDir, exeName("coregolden"))
	r.runCell("golden:core-x64", "x64", "golden", "full", func() (string, error) {
		if _, err := r.exec(filepath.Join(r.root, "tools"), "go", "build", "-o", tool, "./coregolden"); err != nil {
			return "", err
		}
		out, err := r.exec(filepath.Join(r.root, "tools"), tool, "-goc", r.goc)
		if err != nil {
			return "", err
		}
		return lastNonEmptyLine(out), nil
	})
	r.runCell("golden:core-mir-x64", "x64", "golden", "full", func() (string, error) {
		if _, err := os.Stat(tool); err != nil {
			if _, err := r.exec(filepath.Join(r.root, "tools"), "go", "build", "-o", tool, "./coregolden"); err != nil {
				return "", err
			}
		}
		out, err := r.exec(filepath.Join(r.root, "tools"), tool, "-goc", r.goc, "-mir-x64")
		if err != nil {
			return "", err
		}
		return lastNonEmptyLine(out), nil
	})
}

func (r *runner) runDiff() {
	r.runCell("diff:core-interp", "x64+rv32", "diff", "full", func() (string, error) {
		_, err := r.exec(filepath.Join(r.root, "src", "core"), "go", "test", "-count=1", "./interp")
		return "go test ./interp", err
	})
	r.runCell("diff:goc-interp", "x64+rv32", "diff", "full", func() (string, error) {
		_, err := r.exec(filepath.Join(r.root, "src", "goc"), "go", "test",
			"-run", "TestInterp|TestPassDiff", "-count=1", ".")
		return "go test -run TestInterp|TestPassDiff", err
	})
}

func (r *runner) runABI() {
	if !r.hasTarget("x64") {
		r.skipCell("abi:cross-toolchain", "x64", "abi", "full", "x64 target not selected")
		return
	}
	r.runCell("abi:cross-toolchain", "x64", "abi", "full", func() (string, error) {
		_, err := r.exec(filepath.Join(r.root, "src", "goc"), "go", "test",
			"-run", "TestABIInteropWin64|TestABIInteropCoreX64ScalarSubset|TestABIInteropX64MIR|TestABIInteropX64MIRFloat|TestX64MIRSysVVarargsInterop|TestCOFFObjectSymbolsRelocationsLinkRun|TestELFCrossObjectLinkAndRun",
			"-count=1", ".")
		return "clang/gcc ABI + COFF/ELF interop", err
	})
}

func (r *runner) runSnapshot() {
	path := r.opt.snapshotPath
	if path == "" {
		path = filepath.Join(r.root, "tools", "testmatrix", "snapshots", runtime.GOOS+"-"+runtime.GOARCH+".json")
	} else if !filepath.IsAbs(path) {
		path = filepath.Join(r.root, path)
	}
	cur, err := r.buildSnapshot()
	if err != nil {
		r.lastSnapshot = &SnapshotReport{Path: path, Status: "error", Detail: err.Error()}
		r.cells = append(r.cells, Cell{Name: "snapshot:bench", Target: "x64+rv32", Category: "snapshot", Verify: "full", Status: "fail", Detail: compactError(err)})
		return
	}
	base, baseErr := loadSnapshot(path)
	if baseErr == nil && base.X64Target != "" && cur.X64Target != "" && base.X64Target != cur.X64Target {
		msg := fmt.Sprintf("snapshot baseline %s targets %s but current run targets %s; use a separate -snapshot file or matching -x64-target", path, base.X64Target, cur.X64Target)
		r.lastSnapshot = &SnapshotReport{Path: path, Status: "error", Detail: msg}
		r.cells = append(r.cells, Cell{Name: "snapshot:bench", Target: "x64+rv32", Category: "snapshot", Verify: "full", Status: "fail", Detail: msg})
		return
	}
	if r.opt.update {
		merged := cur
		if baseErr == nil {
			merged = mergeSnapshot(base, cur)
		}
		data, err := json.MarshalIndent(merged, "", "  ")
		if err != nil {
			msg := "encode snapshot: " + err.Error()
			r.lastSnapshot = &SnapshotReport{Path: path, Status: "error", Detail: msg}
			r.cells = append(r.cells, Cell{Name: "snapshot:bench", Target: "x64+rv32", Category: "snapshot", Verify: "full", Status: "fail", Detail: msg})
			return
		}
		if err := writeFile(path, append(data, '\n')); err != nil {
			msg := "write snapshot: " + err.Error()
			r.lastSnapshot = &SnapshotReport{Path: path, Status: "error", Detail: msg}
			r.cells = append(r.cells, Cell{Name: "snapshot:bench", Target: "x64+rv32", Category: "snapshot", Verify: "full", Status: "fail", Detail: msg})
			return
		}
		rep := summarizeSnapshot(path, base, cur, nil)
		rep.Status = "updated"
		r.lastSnapshot = &rep
		r.cells = append(r.cells, Cell{Name: "snapshot:bench", Target: "x64+rv32", Category: "snapshot", Verify: "full", Status: "pass", Detail: fmt.Sprintf("updated %s (%d cases)", path, len(cur.Cases))})
		return
	}
	if baseErr != nil {
		rep := summarizeSnapshot(path, Snapshot{}, cur, nil)
		rep.Status = "missing"
		rep.Detail = "baseline missing or unreadable; run with -update to create it"
		r.lastSnapshot = &rep
		r.cells = append(r.cells, Cell{Name: "snapshot:bench", Target: "x64+rv32", Category: "snapshot", Verify: "full", Status: "pass", Detail: rep.Detail})
		return
	}
	regs := compareSnapshots(base, cur, r.opt.timeSlack)
	rep := summarizeSnapshot(path, base, cur, regs)
	if len(regs) > 0 {
		rep.Status = "regressions"
		r.cells = append(r.cells, Cell{Name: "snapshot:bench", Target: "x64+rv32", Category: "snapshot", Verify: "full", Status: "fail", Detail: fmt.Sprintf("%d regression(s)", len(regs))})
	} else {
		rep.Status = "ok"
		r.cells = append(r.cells, Cell{Name: "snapshot:bench", Target: "x64+rv32", Category: "snapshot", Verify: "full", Status: "pass", Detail: "baseline matched"})
	}
	r.lastSnapshot = &rep
}

// buildSnapshot compiles every bench/input and bench/toscc source for the
// selected targets and returns a sorted snapshot.
func (r *runner) buildSnapshot() (Snapshot, error) {
	var sources []string
	for _, pat := range []string{filepath.Join(r.root, "bench", "input", "*.c"), filepath.Join(r.root, "bench", "toscc", "*.c")} {
		m, err := filepath.Glob(pat)
		if err != nil {
			return Snapshot{}, err
		}
		sources = append(sources, m...)
	}
	sort.Strings(sources)
	if len(sources) == 0 {
		return Snapshot{}, errors.New("no benchmark sources under bench/input or bench/toscc")
	}
	work := filepath.Join(r.tempDir, "snap")
	if err := os.MkdirAll(work, 0755); err != nil {
		return Snapshot{}, err
	}
	// Label the snapshot by the measured x64 target when one is selected, so
	// cross-generated baselines (e.g. -x64-target linux64 on Windows) match
	// the default <goos>-<goarch>.json filename used on the target host.
	goos := runtime.GOOS
	if r.hasTarget("x64") {
		if r.opt.x64Target == "linux64" {
			goos = "linux"
		} else {
			goos = "windows"
		}
	}
	snap := Snapshot{Schema: 1, GOOS: goos, GOARCH: runtime.GOARCH, X64Target: r.opt.x64Target}
	for _, src := range sources {
		name := strings.TrimSuffix(filepath.Base(src), ".c")
		rel, _ := filepath.Rel(r.root, src)
		cs := CaseSnap{Name: name, Source: filepath.ToSlash(rel)}
		x64Ext := ""
		if r.opt.x64Target == "win64" {
			x64Ext = ".exe"
		}
		if r.hasTarget("x64") {
			out := filepath.Join(work, name+x64Ext)
			start := time.Now()
			args := []string{"-O1", "-target", r.opt.x64Target, "-o", out, src}
			if r.opt.x64Target == "win64" {
				// Core x64 is the shipping Win64 backend; the legacy x64
				// backend has no Win64 object path here, so PE snapshots
				// always go through -core-x64.
				args = append([]string{"-core-x64"}, args...)
			}
			// SysV/Linux64 stays on the legacy backend until the core x64
			// backend grows a Linux object emitter (P2 MachineIR work).
			_, err := r.exec(r.root, r.goc, args...)
			cs.X64CompileMS = roundMS(time.Since(start))
			if err != nil {
				return Snapshot{}, fmt.Errorf("snapshot x64 %s: %w", name, err)
			}
			data, err := os.ReadFile(out)
			if err != nil {
				return Snapshot{}, err
			}
			textBytes, format, err := objectTextBytes(data)
			if err != nil {
				return Snapshot{}, fmt.Errorf("snapshot parse %s: %w", name, err)
			}
			cs.X64Format = format
			cs.X64FileBytes = int64(len(data))
			cs.X64TextBytes = textBytes
		}
		if r.hasTarget("rv32") {
			out := filepath.Join(work, name+".s")
			start := time.Now()
			_, err := r.exec(r.root, r.goc, "-target", "rv32", "-emit-asm", "-O1", "-o", out, src)
			cs.RV32CompileMS = roundMS(time.Since(start))
			if err != nil {
				return Snapshot{}, fmt.Errorf("snapshot rv32 %s: %w", name, err)
			}
			fi, err := os.Stat(out)
			if err != nil {
				return Snapshot{}, err
			}
			cs.RV32AsmBytes = fi.Size()
			if err := os.Remove(out); err != nil {
				return Snapshot{}, err
			}
		}
		// bytecode_bytes stays JSON null until RIR8/V2 exists (P3).
		cs.BytecodeBytes = nil
		if r.hasTarget("x64") {
			_ = os.Remove(filepath.Join(work, name+x64Ext))
		}
		snap.Cases = append(snap.Cases, cs)
	}
	sort.Slice(snap.Cases, func(i, j int) bool { return snap.Cases[i].Name < snap.Cases[j].Name })
	return snap, nil
}

func loadSnapshot(path string) (Snapshot, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Snapshot{}, err
	}
	var s Snapshot
	if err := json.Unmarshal(data, &s); err != nil {
		return Snapshot{}, err
	}
	if s.Schema != 1 {
		return Snapshot{}, fmt.Errorf("unsupported snapshot schema %d", s.Schema)
	}
	return s, nil
}

func mergeSnapshot(base, cur Snapshot) Snapshot {
	byName := map[string]CaseSnap{}
	for _, c := range base.Cases {
		byName[c.Name] = c
	}
	for _, c := range cur.Cases {
		old, ok := byName[c.Name]
		if !ok {
			byName[c.Name] = c
			continue
		}
		if c.X64FileBytes != 0 {
			old.X64Format, old.X64FileBytes, old.X64TextBytes, old.X64CompileMS = c.X64Format, c.X64FileBytes, c.X64TextBytes, c.X64CompileMS
		}
		if c.RV32AsmBytes != 0 {
			old.RV32AsmBytes, old.RV32CompileMS = c.RV32AsmBytes, c.RV32CompileMS
		}
		if c.Source != "" {
			old.Source = c.Source
		}
		byName[c.Name] = old
	}
	out := base
	if cur.X64Target != "" {
		out.X64Target = cur.X64Target
	}
	out.GOOS, out.GOARCH = cur.GOOS, cur.GOARCH
	out.Cases = out.Cases[:0]
	for _, c := range byName {
		out.Cases = append(out.Cases, c)
	}
	sort.Slice(out.Cases, func(i, j int) bool { return out.Cases[i].Name < out.Cases[j].Name })
	return out
}

func compareSnapshots(base, cur Snapshot, timeSlack float64) []Regression {
	baseByName := map[string]CaseSnap{}
	for _, c := range base.Cases {
		baseByName[c.Name] = c
	}
	var regs []Regression
	for _, c := range cur.Cases {
		b, ok := baseByName[c.Name]
		if !ok {
			continue
		}
		checkSize := func(metric string, baseVal, curVal int64) {
			if baseVal > 0 && curVal > 0 && curVal > baseVal {
				regs = append(regs, Regression{Case: c.Name, Metric: metric, Baseline: float64(baseVal), Current: float64(curVal), Growth: float64(curVal - baseVal)})
			}
		}
		checkSize("x64_file_bytes", b.X64FileBytes, c.X64FileBytes)
		checkSize("x64_text_bytes", b.X64TextBytes, c.X64TextBytes)
		checkSize("rv32_asm_bytes", b.RV32AsmBytes, c.RV32AsmBytes)
		if b.BytecodeBytes != nil && c.BytecodeBytes != nil {
			checkSize("bytecode_bytes", *b.BytecodeBytes, *c.BytecodeBytes)
		}
		if timeSlack > 0 {
			checkTime := func(metric string, baseVal, curVal float64) {
				if baseVal > 0 && curVal > 0 && curVal > baseVal*timeSlack+100 {
					regs = append(regs, Regression{Case: c.Name, Metric: metric, Baseline: baseVal, Current: curVal, Growth: curVal - baseVal})
				}
			}
			checkTime("x64_compile_ms", b.X64CompileMS, c.X64CompileMS)
			checkTime("rv32_compile_ms", b.RV32CompileMS, c.RV32CompileMS)
		}
	}
	sortRegression(regs)
	return regs
}

func sortRegression(regs []Regression) {
	sort.Slice(regs, func(i, j int) bool {
		if regs[i].Case != regs[j].Case {
			return regs[i].Case < regs[j].Case
		}
		return regs[i].Metric < regs[j].Metric
	})
}

func summarizeSnapshot(path string, base, cur Snapshot, regs []Regression) SnapshotReport {
	rep := SnapshotReport{Path: path, Cases: len(cur.Cases), Regressions: regs, X64Target: cur.X64Target}
	for _, c := range cur.Cases {
		rep.X64TextCurrent += c.X64TextBytes
		rep.X64FileCurrent += c.X64FileBytes
		rep.RV32AsmCurrent += c.RV32AsmBytes
	}
	if base.Schema == 1 {
		for _, c := range base.Cases {
			rep.X64TextBaseline += c.X64TextBytes
			rep.X64FileBaseline += c.X64FileBytes
			rep.RV32AsmBaseline += c.RV32AsmBytes
		}
	}
	if rep.X64TextBaseline != 0 && rep.X64TextBaseline != rep.X64TextCurrent {
		rep.Detail = fmt.Sprintf("x64_text_delta=%+d", rep.X64TextCurrent-rep.X64TextBaseline)
	}
	return rep
}

func objectTextBytes(data []byte) (int64, string, error) {
	if len(data) >= 4 && data[0] == 0x7f && string(data[1:4]) == "ELF" {
		f, err := elf.NewFile(bytes.NewReader(data))
		if err != nil {
			return 0, "", err
		}
		var total int64
		for _, s := range f.Sections {
			if isTextSection(s.Name) {
				total += int64(s.Size)
			}
		}
		return total, "elf", nil
	}
	f, err := pe.NewFile(bytes.NewReader(data))
	if err != nil {
		return 0, "", err
	}
	var total int64
	for _, s := range f.Sections {
		if isTextSection(s.Name) {
			if s.VirtualSize != 0 {
				total += int64(s.VirtualSize)
			} else {
				total += int64(s.Size)
			}
		}
	}
	return total, "pe", nil
}

// isTextSection reports whether a COFF/PE section name (which is space- or
// NUL-padded on disk) belongs to the executable text aggregate.
func isTextSection(name string) bool {
	name = strings.TrimRight(name, " \x00")
	return name == ".text" || strings.HasPrefix(name, ".text$") || strings.HasPrefix(name, ".text.")
}

func lastNonEmptyLine(s string) string {
	lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if t := strings.TrimSpace(lines[i]); t != "" {
			if len(t) > 200 {
				t = t[:200]
			}
			return t
		}
	}
	return ""
}

func lookExternalTool(env string, names ...string) string {
	if env != "" {
		if p := strings.TrimSpace(os.Getenv(env)); p != "" {
			return p
		}
	}
	for _, name := range names {
		if p, err := exec.LookPath(name); err == nil {
			return p
		}
	}
	return ""
}

// runQEMU is the optional external RV32 cross-check. It assembles and links
// goc's RV32 assembly with a freestanding startup/linker script and runs the
// resulting ELF under qemu-system-riscv32 (virt machine), comparing each bench
// case's return value with the in-repo rv32run interpreter. External tools are
// looked up from GOC_RISCV32_CC / GOC_QEMU_RISCV32 or PATH; missing tools skip
// this cell rather than failing the matrix.
func (r *runner) runQEMU() {
	if !r.hasTarget("rv32") {
		r.skipCell("qemu:rv32-bench", "rv32", "qemu", "full", "rv32 target not selected")
		return
	}
	cc := lookExternalTool("GOC_RISCV32_CC", "riscv32-unknown-elf-gcc", "riscv64-unknown-elf-gcc")
	qemu := lookExternalTool("GOC_QEMU_RISCV32", "qemu-system-riscv32")
	if cc == "" || qemu == "" {
		r.skipCell("qemu:rv32-bench", "rv32", "qemu", "full",
			fmt.Sprintf("external QEMU toolchain unavailable (cc=%q qemu=%q)", cc, qemu))
		return
	}
	var cases []string
	for _, pat := range []string{"bench/toscc/*.c", "bench/input/*.c", "tools/rv32qemu/testdata/*.c"} {
		matches, _ := filepath.Glob(filepath.Join(r.root, filepath.FromSlash(pat)))
		cases = append(cases, matches...)
	}
	sort.Strings(cases)
	if len(cases) == 0 {
		r.skipCell("qemu:rv32-bench", "rv32", "qemu", "full", "no bench cases found")
		return
	}
	tool := filepath.Join(r.tempDir, exeName("rv32qemu"))
	oracle := filepath.Join(r.tempDir, exeName("rv32run"))
	r.runCell("qemu:rv32-bench", "rv32", "qemu", "full", func() (string, error) {
		if out, err := r.exec(filepath.Join(r.root, "tools"), "go", "build", "-o", tool, "./rv32qemu"); err != nil {
			return out, err
		}
		if out, err := r.exec(filepath.Join(r.root, "src", "core"), "go", "build", "-o", oracle, "./cmd/rv32run"); err != nil {
			return out, err
		}
		args := []string{"-goc", r.goc, "-cc", cc, "-qemu", qemu, "-oracle", oracle}
		args = append(args, cases...)
		out, err := r.exec(r.root, tool, args...)
		if err != nil {
			return out, err
		}
		return fmt.Sprintf("cases=%d qemu==rv32run", len(cases)), nil
	})
	interopMain := filepath.Join(r.root, "tools", "rv32qemu", "testdata", "abi", "main.c")
	interopHelper := filepath.Join(r.root, "tools", "rv32qemu", "testdata", "abi", "helper.c")
	if _, err := os.Stat(interopMain); err == nil {
		r.runCell("qemu:rv32-abi-interop", "rv32", "qemu", "full", func() (string, error) {
			if out, err := r.exec(filepath.Join(r.root, "tools"), "go", "build", "-o", tool, "./rv32qemu"); err != nil {
				return out, err
			}
			args := []string{"-goc", r.goc, "-cc", cc, "-qemu", qemu,
				"-helper-c", interopHelper, "-expect", "2801", interopMain}
			out, err := r.exec(r.root, tool, args...)
			if err != nil {
				return out, err
			}
			return "goc<->external cc RV32 psABI/varargs interop", nil
		})
	}
}
