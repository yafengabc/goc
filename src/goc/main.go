package compiler

import (
	"errors"
	"fmt"
	"goa"
	"goc/common"
	"goc/core"
	"goc/core/amd64"
	"goc/core/machine"
	"goc/core/rir8"
	"goc/core/riscv"
	"goc/frontend"
	"gocld"
	"hash/fnv"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// goc: a tiny C compiler.
//
// Pipeline: lex -> parse -> generate x86-64 assembly (Intel syntax) ->
// goa assembles it straight into a native executable. No gcc, no libc.
//
//   - default (Windows): PE32+, kernel32 only
//   - -target linux:     static ELF64, raw syscalls only
//
// goc also accepts a large subset of the gcc/clang command line so it can drop
// into existing build scripts as a drop-in `cc`. Unknown options that have no
// meaning for this compiler (optimisation levels, warning flags, standard
// selection, machine flags, ...) are accepted and ignored rather than
// rejected.
//
// There IS a separate linking stage (see src/gocld): -c writes a real
// relocatable object per translation unit -- PE COFF or Linux ELF64, decided
// by -target -- and any command line containing a .o goes to the linker, which
// resolves the relocations and writes one executable. `goc a.c b.c` still
// compiles several translation units and links them in one step; `goc -c a.c
// b.c` then `goc a.o b.o -o app` is the same build split into two.
//
// Usage (goc convenience front-end):
//
//	goc file.c                 compile and link (emit file.exe)
//	goc a.c b.c                compile several translation units into one exe
//	goc run file.c [args...]   compile to a temp dir, run with args (go run)
//	goc -c file.c              compile to a relocatable object (emit file.o)
//	goc a.o b.o -o app         link objects into one executable
//	goc -S file.c              emit assembly only (produce file.asm)
//	goc -o app file.c          write the executable to app(..exe)
//	goc -target linux file.c   produce a Linux ELF64 instead
//
// gcc/clang-compatible subset:
//
//	goc  -c|-S|-E -O* -Wall -Werror -Wl,* -std=* -m* -g -static -pthread
//	     -f* -s -pipe -v -DNAME[=val] -I<dir> -L<dir> -l<lib> -o <file>
//	     -target <win|linux> [-shared -M* -MD -MP]
//
// Since 2026-10-02 plain `goc file.c` also compiles without auto-running
// (use `goc run file.c` to execute), so the `cc`/`cc.exe` personality no
// longer differs from the default: both just emit the executable.
// Main is the compiler's command line, as a library entry point. It takes the
// arguments a command would get and returns the process exit code instead of
// calling os.Exit, so an embedding program -- one that embeds the C library to
// produce a self-contained binary -- can run it and decide what to do next.
//
// Every os.Exit in this function was a decision the caller could reasonably
// make differently: a build tool driving several compiles wants a diagnostic
// and a continue, not a dead process. Errors reach the caller as
// (code, message) rather than as a printed line.
func Main(args []string) int {
	// The C library has to be compiled before anything is preprocessed: the
	// preprocessor resolves `#include <stdio.h>` out of it, so a nil library
	// here is a nil dereference in the middle of cpp.go rather than a
	// diagnostic. The load itself is lazy (see codegen.go) so that an entry
	// point can install its own library first; this call is what makes the
	// default path safe.
	ensureLib()

	if len(args) > 1 && args[0] == "run" {
		return runCmd(args[1:])
	}

	cfg, isCC := parseArgs(args)

	if len(cfg.inputs) == 0 {
		fmt.Fprintln(os.Stderr, "goc: no input files")
		return 1
	}

	// Inputs that are already objects go straight to the linker, and a mixed
	// command line (`goc a.o b.c`) is a link stage with a compile stage in
	// front of it -- which is what a build system does when only some of the
	// sources changed.
	if cfg.link || hasObjectInput(cfg.inputs) {
		out, err := linkObjects(cfg, isCC)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		if cfg.mode == "run" && out != "" {
			return runLinked(out)
		}
		return 0
	}

	outPath, err := buildProgram(cfg, isCC)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if outPath == "" || cfg.mode != "run" {
		return 0
	}

	if cfg.linux {
		// The output cannot run here; elfcheck loads and interprets it so the
		// result is still verified rather than merely hoped for.
		if !isCC {
			fmt.Println("(ELF binary: run it on Linux)")
		}
		return 0
	}

	abs, err := filepath.Abs(outPath)
	if err != nil {
		abs = outPath
	}
	rcmd := exec.Command(abs)
	rcmd.Stdout = os.Stdout
	rcmd.Stderr = os.Stderr
	if err := rcmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			fmt.Printf("(program exited with code %d)\n", ee.ExitCode())
			return ee.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "run failed:", err)
		return 1
	}
	return 0
}

// hasObjectInput reports whether any input is an object file rather than a C
// source. One is enough to send the whole command to the linker stage, because
// the outputs have to be linked together regardless of how many sources took
// part: `goc a.o b.c` has to compile b.c and link the result with a.o, and
// treating the sources as a separate single-unit build would silently drop
// everything a.o already defined.
func hasObjectInput(inputs []string) bool {
	for _, in := range inputs {
		if strings.EqualFold(filepath.Ext(in), ".o") {
			return true
		}
	}
	return false
}

// linkObjects runs the link stage: every .c input is compiled to an object
// beside its source, and the objects are linked into one executable.
//
// The C files are not linked from their in-memory images -- they go through
// the object file, like any other input. That is the point of having a linker:
// the intermediate is a real, inspectable, linkable artifact rather than
// something that exists only inside one process.
func linkObjects(cfg buildCfg, isCC bool) (string, error) {
	// Split the inputs. A .c becomes an object next to itself; a .o is taken as
	// it is. Anything else is passed through, so an .asm or a .s reaches the
	// assembler rather than being mistaken for a source.
	var objs []string
	var temps []string
	cleanup := func() {
		for _, t := range temps {
			// The whole directory, not just the object: each one gets its own
			// os.MkdirTemp, so removing the file would leave an empty directory
			// behind in the temp area for every mixed build.
			os.RemoveAll(filepath.Dir(t))
		}
	}
	for _, in := range cfg.inputs {
		ext := strings.ToLower(filepath.Ext(in))
		switch ext {
		case ".c", ".i":
			obj, err := compileToObject(in, cfg, isCC)
			if err != nil {
				cleanup()
				return "", err
			}
			// compileToObject always writes to a temporary directory, so the
			// object does not outlive the link. Removing it keeps a build tree
			// free of the intermediate the caller never asked to keep.
			temps = append(temps, obj)
			objs = append(objs, obj)
		default:
			objs = append(objs, in)
		}
	}
	if len(objs) == 0 {
		return "", errors.New("goc: nothing to link")
	}

	out := cfg.outFile
	if out == "" {
		base := strings.TrimSuffix(cfg.inputs[0], filepath.Ext(cfg.inputs[0]))
		if cfg.linux {
			out = base
		} else {
			out = base + ".exe"
		}
	}
	if dir := filepath.Dir(out); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			cleanup()
			return "", err
		}
	}

	img := gocld.NewImage(gocld.TargetPE)
	if cfg.linux {
		img.Target = gocld.TargetELF
	}
	// Several objects may be going in, so a name one of them leaves undefined
	// may be defined by another. Ingest holds those names back rather than
	// reporting them, and Resolve settles the set once every object has been
	// read -- otherwise linking a.o and b.o would fail on a symbol b.o defines.
	img.DeferUndefined(true)
	for _, o := range objs {
		data, err := os.ReadFile(o)
		if err != nil {
			cleanup()
			return "", err
		}
		if cfg.linux {
			err = img.IngestELFBytes(data)
		} else {
			err = img.IngestCOFFBytes(data)
		}
		if err != nil {
			cleanup()
			return "", fmt.Errorf("%s: %w", o, err)
		}
	}
	if err := img.Resolve(); err != nil {
		cleanup()
		return "", err
	}
	img.Subsystem = subsysFor(cfg)
	img.Entry = entryFor(img)

	n, err := gocld.LinkObject(img, nil, out, cfg.linux)
	cleanup()
	if err != nil {
		return "", err
	}
	if !isCC {
		fmt.Printf("linked %d object%s -> %s (%d bytes)\n", len(objs), pluralS(len(objs)), out, n)
	}
	return out, nil
}

func pluralS(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

// entryFor picks the program's entry symbol. A COFF object has no entry-point
// field -- that belongs to the linked image -- so it is recovered by name.
func entryFor(img *gocld.Image) string {
	for _, name := range []string{"_start", "__goc_start", "main"} {
		if _, ok := img.Syms[name]; ok {
			return name
		}
	}
	return ""
}

func subsysFor(cfg buildCfg) uint16 {
	if cfg.winGUI {
		return 2 // IMAGE_SUBSYSTEM_WINDOWS_GUI
	}
	return 3 // IMAGE_SUBSYSTEM_WINDOWS_CUI
}

// compileToObject compiles one C file to a relocatable object and returns its
// path. The object is always temporary: reaching here means the command line
// asked for an executable and mixed an already-compiled object in, so -o names
// the executable, not this object. Leaving a .o beside the source would be a
// surprise the caller never asked for.
func compileToObject(src string, cfg buildCfg, isCC bool) (string, error) {
	tmp, err := os.MkdirTemp("", "goc-obj-")
	if err != nil {
		return "", err
	}
	base := strings.TrimSuffix(filepath.Base(src), filepath.Ext(src))
	obj := filepath.Join(tmp, base+".o")

	sub := cfg
	sub.mode = "object"
	sub.inputs = []string{src}
	sub.outFile = obj
	if _, err := buildProgram(sub, isCC); err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	return obj, nil
}

// runLinked executes a freshly linked program, passing through its exit code.
func runLinked(out string) int {
	abs, err := filepath.Abs(out)
	if err != nil {
		abs = out
	}
	rcmd := exec.Command(abs)
	rcmd.Stdout = os.Stdout
	rcmd.Stderr = os.Stderr
	if err := rcmd.Run(); err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return ee.ExitCode()
		}
		fmt.Fprintln(os.Stderr, "run failed:", err)
		return 1
	}
	return 0
}

// buildProgram runs the preprocess -> parse -> check -> gen -> goa pipeline
// for cfg's single input and returns the executable path. The -E and -S
// modes write their own outputs and return "". Compile errors terminate the
// process (exit 1), matching the historical behaviour.
func buildProgram(cfg buildCfg, isCC bool) (string, error) {
	for _, p := range cfg.inputs {
		// An object or archive is a link-stage input, not a source. Reaching
		// this function with one means the caller sent it down the compile path
		// anyway, so the diagnostic names the right stage instead of failing
		// later as a parse error on binary bytes.
		if ext := strings.ToLower(filepath.Ext(p)); ext == ".o" || ext == ".obj" ||
			ext == ".a" || ext == ".lib" {
			return "", fmt.Errorf("goc: %s is an object file -- it goes to the link stage, not the compiler", p)
		}
	}
	if cfg.rtdiag {
		// Must happen BEFORE injectDefines/Preprocess so the macro reaches the
		// user translation unit too -- that is what makes the <rt.h> diagnostic
		// API (goc_rt_stats_t, __goc_rt_print, ...) visible to user code.
		cfg.defines = append(cfg.defines, "GOC_RTDIAG=1")
		SetRtdiag(true)
	}
	// Target-specific long double layout: the new core x64 backend matches
	// MSVC on Windows (long double == double, 8/8). The old backend and Linux
	// keep the historical 16/16 target layout.
	if (cfg.coreIR || cfg.coreX64 || cfg.coreMIRX64) && !cfg.linux {
		frontend.SetLongDoubleABI(8, 8)
	} else {
		frontend.SetLongDoubleABI(16, 16)
	}
	// Several .c files: each is its own translation unit (its own macros and
	// type names), and the merged program is compiled as one executable.
	//
	// -c is the exception. Merging is right when the sources are one program,
	// but -c asks for objects, and an object is per translation unit -- merging
	// would emit one .o holding every source's code, which defeats the point of
	// the flag and cannot be linked against anything else. So each source is
	// compiled on its own, named after itself.
	if len(cfg.inputs) > 1 {
		if cfg.mode == "object" {
			// -o naming one output file is only meaningful for a single
			// source; with several, each object is named after its own source.
			// But a *directory* is a different thing: gcc puts every object
			// inside it, and so must we, or `-c a.c b.c -o build/` would
			// scatter .o files next to the sources and leave build/ empty.
			// gcc spells this -o is a directory iff it exists as one or ends
			// in a separator, and outputPaths already implements that rule --
			// it just needs the path handed through instead of dropped.
			multiOut := ""
			if cfg.outFile != "" && (strings.HasSuffix(cfg.outFile, string(os.PathSeparator)) || isDir(cfg.outFile)) {
				multiOut = cfg.outFile
			}
			for _, in := range cfg.inputs {
				sub := cfg
				sub.inputs = []string{in}
				sub.outFile = multiOut
				if _, err := buildProgram(sub, isCC); err != nil {
					return "", err
				}
			}
			return "", nil
		}
		return buildMulti(cfg, isCC)
	}

	srcPath := cfg.inputs[0]
	src, err := os.ReadFile(srcPath)
	if err != nil {
		return "", err
	}
	src = []byte(common.InjectDefines(string(src), cfg.defines))

	toks, err := common.PreprocessTarget(string(src), srcPath, cfg.linux, cfg.incDirs...)
	if err != nil {
		return "", fmt.Errorf("preprocess error: %w", err)
	}

	// -E: preprocess only, emit the (directives-stripped, macro-expanded)
	// translation unit and stop.
	if cfg.mode == "preprocess" {
		out := common.SerializeTokens(toks)
		if cfg.outFile != "" && !isDir(cfg.outFile) {
			if err := os.WriteFile(cfg.outFile, []byte(out), 0644); err != nil {
				return "", err
			}
		} else {
			os.Stdout.WriteString(out)
			if len(out) == 0 || out[len(out)-1] != '\n' {
				os.Stdout.WriteString("\n")
			}
		}
		return "", nil
	}

	prog, err := frontend.Parse(toks)
	if err != nil {
		return "", fmt.Errorf("parse error: %w", err)
	}
	return emitProgram(prog, cfg, isCC)
}

// insertX64MIREntryStub adds the Win64 process-entry stub for the
// -core-mir-x64 executable path. MIR functions are ordinary C functions; the
// PE loader still needs _start to align the stack, call main and terminate.
func insertX64MIREntryStub(asm string, mir *machine.Module) (string, error) {
	if mir == nil {
		return asm, fmt.Errorf("nil x64 MIR module")
	}
	mainFn := mir.Function("main")
	if mainFn == nil || mainFn.External {
		return asm, nil
	}
	if len(mainFn.Params) > 0 {
		return asm, fmt.Errorf("main(argc, argv) is not supported by the -core-mir-x64 entry stub yet")
	}
	hasExit := false
	if fn := mir.Function("exit"); fn != nil && !fn.External {
		hasExit = true
	}
	const needle = "section .text\n"
	pos := strings.Index(asm, needle)
	if pos < 0 {
		return asm, fmt.Errorf("x64 MIR assembly has no .text section")
	}
	var stub strings.Builder
	stub.WriteString(needle)
	stub.WriteString("global _start\n")
	stub.WriteString("_start:\n")
	stub.WriteString("\tand rsp, -16\n")
	stub.WriteString("\tsub rsp, 32\n")
	stub.WriteString("\txor ecx, ecx\n")
	stub.WriteString("\txor edx, edx\n")
	stub.WriteString("\tcall main\n")
	stub.WriteString("\tmov ecx, eax\n")
	if hasExit {
		stub.WriteString("\tcall exit\n")
	} else {
		stub.WriteString("\tcall ExitProcess\n")
	}
	asm = asm[:pos] + stub.String() + asm[pos+len(needle):]
	if !hasExit && !strings.Contains(asm, "extern ExitProcess") {
		asm = "extern ExitProcess, kernel32\n" + asm
	}
	return asm, nil
}

func optimizeCoreForMIR(mod *core.Module) error {
	return optimizeCoreForMIRWithStats(mod, nil)
}

func optimizeCoreForMIRWithStats(mod *core.Module, collector *statsCollector) error {
	collector.addCoreStage("initial", mod)
	if err := core.ScalarReplaceAllocas(mod); err != nil {
		return fmt.Errorf("core SROA: %w", err)
	}
	collector.addCoreStage("sroa", mod)
	if err := core.PromoteAllocas(mod); err != nil {
		return fmt.Errorf("core promote allocas: %w", err)
	}
	collector.addCoreStage("promote-allocas", mod)
	if err := core.Simplify(mod); err != nil {
		return fmt.Errorf("core simplify: %w", err)
	}
	collector.addCoreStage("simplify", mod)
	inlined, err := core.InlineSimpleCalls(mod)
	if err != nil {
		return fmt.Errorf("core inline: %w", err)
	}
	collector.addCoreStage("inline", mod)
	if inlined {
		if err := core.Simplify(mod); err != nil {
			return fmt.Errorf("core simplify after inline: %w", err)
		}
		collector.addCoreStage("simplify-after-inline", mod)
	}
	core.PruneUnreachableFunctions(mod)
	collector.addCoreStage("prune-unreachable", mod)
	core.LayoutBlocks(mod)
	collector.addCoreStage("layout-blocks", mod)
	return mod.Verify()
}

// emitProgram is everything that happens after parsing: type-check the whole
// program, generate assembly, and hand it to goa. Shared by the single-file
// path and the multi-file one (which parses each .c separately and merges the
// translation units before calling this).
func emitProgram(prog *frontend.Program, cfg buildCfg, isCC bool) (string, error) {
	if cfg.targetErr != "" {
		return "", errors.New(cfg.targetErr)
	}
	if cfg.x64SyntaxErr != "" {
		return "", errors.New(cfg.x64SyntaxErr)
	}
	if cfg.x64SyntaxSet && !(cfg.emitX64Asm || cfg.emitX64Obj) {
		return "", errors.New("goc: -x64-syntax requires -emit-x64-asm or -emit-x64-obj (legacy -emit-asm/-S stays Intel syntax)")
	}
	if (cfg.emitX64Asm || cfg.emitX64Obj) && cfg.riscv32 {
		return "", errors.New("goc: -emit-x64-asm/-emit-x64-obj is not valid with -target rv32")
	}
	if cfg.emitBytecode && !cfg.rir8 {
		return "", errors.New("goc: -emit-bytecode requires -target rir8")
	}
	if cfg.rir8 {
		if cfg.emitBytecode && cfg.emitDisasm {
			return "", errors.New("goc: choose one of -emit-bytecode or -emit-disasm with -target rir8")
		}
		if cfg.mode == "asm" || cfg.mode == "object" || cfg.emitX64MIR || cfg.emitRiscvMIR || cfg.emitRiscvAsm || cfg.emitX64Asm || cfg.emitX64Obj {
			return "", errors.New("goc: -target rir8 supports -emit-ir, -emit-mir, -emit-bytecode and -emit-disasm (no native asm/object output)")
		}
		if !(cfg.emitBytecode || cfg.emitDisasm || cfg.emitRir8MIR || cfg.coreIR) {
			return "", errors.New("goc: -target rir8 requires one of -emit-ir, -emit-mir, -emit-bytecode or -emit-disasm")
		}
	}
	if cfg.coreMIRX64 && cfg.linux {
		return "", errors.New("goc: -core-mir-x64 currently emits Windows x64 executables/objects; use -emit-x64-obj -target linux64 for Linux objects")
	}
	if cfg.emitDisasm && !cfg.riscv32 && !cfg.rir8 {
		return "", errors.New("goc: -emit-disasm supports -target rv32 or -target rir8")
	}
	if cfg.riscv32 && !(cfg.emitRiscvAsm || cfg.emitRiscvMIR || cfg.coreIR) {
		return "", errors.New("goc: -target rv32 currently supports -emit-ir, -emit-mir, -emit-asm and -emit-disasm (native RV32 object/link emission is not implemented yet)")
	}
	// An object file is one translation unit of several, so it is checked as
	// one: main may live in a sibling, and the link is what settles the entry.
	check := frontend.Check
	if cfg.mode == "object" || cfg.coreIR || cfg.emitRiscvMIR || cfg.emitRiscvAsm || cfg.emitX64MIR || cfg.emitX64Asm || cfg.emitX64Obj || cfg.rir8 {
		check = frontend.CheckUnit
	}
	if errs := check(prog); len(errs) > 0 {
		var b strings.Builder
		b.WriteString("type error(s):")
		for _, e := range errs {
			fmt.Fprintf(&b, "\n  %s", e.Error())
		}
		return "", errors.New(b.String())
	}
	coreUnit := coreUnitLabel(cfg.inputs[0])
	if cfg.coreIR {
		var mod *core.Module
		var err error
		if cfg.rir8 {
			mod, err = GenCoreModuleTarget(prog, core.RIR8(), coreUnit)
		} else if cfg.riscv32 {
			mod, err = GenCoreModuleTarget(prog, core.RV32(), coreUnit)
		} else {
			mod, err = GenCoreModuleUnit(prog, cfg.linux, coreUnit)
		}
		if err != nil {
			return "", fmt.Errorf("core IR: %w", err)
		}
		text := mod.String()
		if cfg.outFile != "" && !isDir(cfg.outFile) {
			if err := os.WriteFile(cfg.outFile, []byte(text), 0644); err != nil {
				return "", err
			}
		} else {
			os.Stdout.WriteString(text)
		}
		return "", nil
	}
	if cfg.rir8 {
		collector := newStatsCollector(cfg)
		collector.setTarget("rir8")
		mod, err := GenCoreModuleTarget(prog, core.RIR8(), coreUnit)
		if err != nil {
			return "", fmt.Errorf("core IR: %w", err)
		}
		if err := optimizeCoreForMIRWithStats(mod, collector); err != nil {
			return "", err
		}
		dumpStage(cfg, "core", "rir8", mod.String())
		ir, err := rir8.LowerModule(mod)
		if err != nil {
			return "", fmt.Errorf("rir8 lowering: %w", err)
		}
		if err := rir8.Optimize(ir); err != nil {
			return "", fmt.Errorf("rir8 optimize: %w", err)
		}
		dumpStage(cfg, "mir", "rir8", ir.String())
		if cfg.emitRir8MIR {
			collector.flush()
			text := ir.String()
			if cfg.outFile != "" && !isDir(cfg.outFile) {
				if err := os.WriteFile(cfg.outFile, []byte(text), 0644); err != nil {
					return "", err
				}
			} else {
				os.Stdout.WriteString(text)
			}
			return "", nil
		}
		data, err := rir8.Encode(ir)
		if err != nil {
			return "", fmt.Errorf("rir8 encode: %w", err)
		}
		outBytes := data
		if cfg.emitDisasm {
			img, err := rir8.DecodeImage(data)
			if err != nil {
				return "", fmt.Errorf("rir8 decode: %w", err)
			}
			if err := rir8.VerifyImage(img); err != nil {
				return "", fmt.Errorf("rir8 image verify: %w", err)
			}
			text, err := rir8.DisassembleImage(img)
			if err != nil {
				return "", fmt.Errorf("rir8 disasm: %w", err)
			}
			outBytes = []byte(text)
		}
		collector.flush()
		if cfg.outFile != "" && !isDir(cfg.outFile) {
			if err := os.WriteFile(cfg.outFile, outBytes, 0644); err != nil {
				return "", err
			}
		} else {
			os.Stdout.Write(outBytes)
		}
		return "", nil
	}
	if cfg.emitRiscvAsm {
		collector := newStatsCollector(cfg)
		collector.setTarget("riscv32")
		mod, err := GenCoreModuleTarget(prog, core.RV32(), coreUnit)
		if err != nil {
			return "", fmt.Errorf("core IR: %w", err)
		}
		if err := optimizeCoreForMIRWithStats(mod, collector); err != nil {
			return "", err
		}
		dumpStage(cfg, "core", "riscv32", mod.String())
		mir, err := riscv.LowerModuleWithOptions(mod, riscv.LowerOptions{Verify: cfg.mirVerify})
		if err != nil {
			return "", fmt.Errorf("riscv MIR: %w", err)
		}
		collector.addMIRStage("after-lower", mir, nil)
		reports := optimizeMIRModuleForStats(mir, cfg, "riscv-mir-opt", false)
		collector.addMIRStage("after-opt", mir, reports)
		dumpStage(cfg, "mir", "riscv32", mir.String())
		var text string
		if collector != nil {
			res, err := riscv.EmitModuleWithStats(mir, riscv.EmitOptions{Verify: cfg.mirVerify})
			if err != nil {
				return "", fmt.Errorf("riscv asm: %w", err)
			}
			text = res.Text
			collector.report.RiscvEmit = res.Functions
		} else {
			text, err = riscv.EmitModuleWithOptions(mir, riscv.EmitOptions{Verify: cfg.mirVerify})
			if err != nil {
				return "", fmt.Errorf("riscv asm: %w", err)
			}
		}
		if cfg.emitDisasm {
			dis, derr := riscv.Disassemble(text)
			if derr != nil {
				return "", fmt.Errorf("rv32 disasm: %w", derr)
			}
			text = dis
		}
		collector.flush()
		if cfg.outFile != "" && !isDir(cfg.outFile) {
			if err := os.WriteFile(cfg.outFile, []byte(text), 0644); err != nil {
				return "", err
			}
		} else {
			os.Stdout.WriteString(text)
		}
		return "", nil
	}
	if cfg.emitRiscvMIR {
		collector := newStatsCollector(cfg)
		collector.setTarget("riscv32")
		mod, err := GenCoreModuleTarget(prog, core.RV32(), coreUnit)
		if err != nil {
			return "", fmt.Errorf("core IR: %w", err)
		}
		if err := optimizeCoreForMIRWithStats(mod, collector); err != nil {
			return "", err
		}
		dumpStage(cfg, "core", "riscv32", mod.String())
		mir, err := riscv.LowerModuleWithOptions(mod, riscv.LowerOptions{Verify: cfg.mirVerify})
		if err != nil {
			return "", fmt.Errorf("riscv MIR: %w", err)
		}
		collector.addMIRStage("after-lower", mir, nil)
		if cfg.riscvMIROpt {
			reports := optimizeMIRModuleForStats(mir, cfg, "riscv-mir-opt", true)
			collector.addMIRStage("after-opt", mir, reports)
			if err := mir.VerifyLevel(cfg.mirVerify); err != nil {
				return "", fmt.Errorf("riscv MIR verify after passes: %w", err)
			}
		}
		dumpStage(cfg, "mir", "riscv32", mir.String())
		collector.flush()
		text := mir.String()
		if cfg.outFile != "" && !isDir(cfg.outFile) {
			if err := os.WriteFile(cfg.outFile, []byte(text), 0644); err != nil {
				return "", err
			}
		} else {
			os.Stdout.WriteString(text)
		}
		return "", nil
	}
	if cfg.emitX64Asm || cfg.emitX64Obj {
		collector := newStatsCollector(cfg)
		ti := core.X86_64Windows()
		if cfg.linux {
			ti = core.X86_64Linux()
		}
		collector.setTarget(ti.Name)
		mod, err := GenCoreModuleTarget(prog, ti, coreUnit)
		if err != nil {
			return "", fmt.Errorf("core IR: %w", err)
		}
		if err := optimizeCoreForMIRWithStats(mod, collector); err != nil {
			return "", err
		}
		dumpStage(cfg, "core", ti.Name, mod.String())
		mir, err := amd64.LowerModuleWithOptions(mod, amd64.LowerOptions{Verify: cfg.mirVerify})
		if err != nil {
			return "", fmt.Errorf("x64 MIR: %w", err)
		}
		collector.addMIRStage("after-lower", mir, nil)
		if cfg.x64MIROpt {
			reports := optimizeMIRModuleForStats(mir, cfg, "x64-mir-opt", true)
			collector.addMIRStage("after-opt", mir, reports)
			if err := mir.VerifyLevel(cfg.mirVerify); err != nil {
				return "", fmt.Errorf("x64 MIR verify after passes: %w", err)
			}
		}
		dumpStage(cfg, "mir", ti.Name, mir.String())
		text, err := amd64.EmitModuleWithOptions(mir, amd64.EmitOptions{
			Verify: cfg.mirVerify,
			Syntax: cfg.x64Syntax,
		})
		if err != nil {
			return "", fmt.Errorf("x64 asm: %w", err)
		}
		collector.flush()
		if cfg.emitX64Obj {
			_, outPath := outputPaths(cfg.inputs[0], cfg.outFile, cfg.linux, false)
			objPath := outPath
			if objPath == "" || !strings.HasSuffix(strings.ToLower(objPath), ".o") {
				objPath = strings.TrimSuffix(objPath, filepath.Ext(objPath)) + ".o"
			}
			if dir := filepath.Dir(objPath); dir != "" && dir != "." {
				if err := os.MkdirAll(dir, 0755); err != nil {
					return "", err
				}
			}
			libSyms, err := CoreLibrarySymbols(prog, cfg.linux)
			if err != nil {
				return "", fmt.Errorf("core library symbols: %w", err)
			}
			opts := goa.AssembleOpts{
				InternalSyms: amd64.InternalSymbols(mir),
				LibSyms:      libSyms,
			}
			var n int64
			if cfg.x64Syntax == amd64.SyntaxATT {
				n, err = goa.AssembleATTObject(text, objPath, cfg.linux, opts)
			} else {
				n, err = goa.AssembleObject(text, objPath, cfg.linux, opts)
			}
			if err != nil {
				return "", fmt.Errorf("x64 object: %w", err)
			}
			if !isCC {
				fmt.Printf("compiled %s -> %s (%d bytes, x64 MIR)\n", cfg.inputs[0], objPath, n)
			}
			return objPath, nil
		}
		if cfg.outFile != "" && !isDir(cfg.outFile) {
			if err := os.WriteFile(cfg.outFile, []byte(text), 0644); err != nil {
				return "", err
			}
		} else {
			os.Stdout.WriteString(text)
		}
		return "", nil
	}
	if cfg.emitX64MIR {
		collector := newStatsCollector(cfg)
		ti := core.X86_64Windows()
		if cfg.linux {
			ti = core.X86_64Linux()
		}
		collector.setTarget(ti.Name)
		mod, err := GenCoreModuleTarget(prog, ti, coreUnit)
		if err != nil {
			return "", fmt.Errorf("core IR: %w", err)
		}
		if err := optimizeCoreForMIRWithStats(mod, collector); err != nil {
			return "", err
		}
		dumpStage(cfg, "core", ti.Name, mod.String())
		mir, err := amd64.LowerModuleWithOptions(mod, amd64.LowerOptions{Verify: cfg.mirVerify})
		if err != nil {
			return "", fmt.Errorf("x64 MIR: %w", err)
		}
		collector.addMIRStage("after-lower", mir, nil)
		if cfg.x64MIROpt {
			reports := optimizeMIRModuleForStats(mir, cfg, "x64-mir-opt", true)
			collector.addMIRStage("after-opt", mir, reports)
			if err := mir.VerifyLevel(cfg.mirVerify); err != nil {
				return "", fmt.Errorf("x64 MIR verify after passes: %w", err)
			}
		}
		dumpStage(cfg, "mir", ti.Name, mir.String())
		collector.flush()
		text := mir.String()
		if cfg.outFile != "" && !isDir(cfg.outFile) {
			if err := os.WriteFile(cfg.outFile, []byte(text), 0644); err != nil {
				return "", err
			}
		} else {
			os.Stdout.WriteString(text)
		}
		return "", nil
	}
	if cfg.coreMIRX64 {
		collector := newStatsCollector(cfg)
		collector.setTarget("x86_64-windows")
		mod, err := GenCoreModuleUnitWithLibrary(prog, cfg.linux, coreUnit)
		if err != nil {
			return "", fmt.Errorf("core IR: %w", err)
		}
		collector.addCoreStage("initial", mod)
		if err := optimizeCoreForMIRWithStats(mod, collector); err != nil {
			return "", err
		}
		dumpStage(cfg, "core", "x86_64", mod.String())
		mir, err := amd64.LowerModuleWithOptions(mod, amd64.LowerOptions{Verify: cfg.mirVerify})
		if err != nil {
			return "", fmt.Errorf("x64 MIR: %w", err)
		}
		collector.addMIRStage("after-lower", mir, nil)
		if cfg.x64MIROpt {
			reports := optimizeMIRModuleForStats(mir, cfg, "x64-mir-opt", true)
			collector.addMIRStage("after-opt", mir, reports)
			if err := mir.VerifyLevel(cfg.mirVerify); err != nil {
				return "", fmt.Errorf("x64 MIR verify after passes: %w", err)
			}
		}
		dumpStage(cfg, "mir", "x86_64", mir.String())
		asm, err := amd64.EmitModuleWithOptions(mir, amd64.EmitOptions{
			Verify: machine.VerifyFull,
			Syntax: amd64.SyntaxIntel,
		})
		if err != nil {
			return "", fmt.Errorf("x64 MIR emitter: %w", err)
		}
		asm, err = insertX64MIREntryStub(asm, mir)
		if err != nil {
			return "", fmt.Errorf("x64 MIR entry stub: %w", err)
		}
		collector.flush()
		asmPath, outPath := outputPaths(cfg.inputs[0], cfg.outFile, cfg.linux, cfg.mode == "asm")
		if asmPath != "" {
			if dir := filepath.Dir(asmPath); dir != "" && dir != "." {
				if err := os.MkdirAll(dir, 0755); err != nil {
					return "", err
				}
			}
			if err := os.WriteFile(asmPath, []byte(asm), 0644); err != nil {
				return "", err
			}
		}
		if cfg.mode == "asm" {
			if !isCC {
				fmt.Printf("assembly written to %s\n", asmPath)
			}
			return "", nil
		}
		if cfg.mode == "object" {
			objPath := outPath
			if objPath == "" || !strings.HasSuffix(strings.ToLower(objPath), ".o") {
				objPath = strings.TrimSuffix(objPath, filepath.Ext(objPath)) + ".o"
			}
			if dir := filepath.Dir(objPath); dir != "" && dir != "." {
				if err := os.MkdirAll(dir, 0755); err != nil {
					return "", err
				}
			}
			libSyms, err := CoreLibrarySymbols(prog, cfg.linux)
			if err != nil {
				return "", fmt.Errorf("core library symbols: %w", err)
			}
			n, err := goa.AssembleObject(asm, objPath, cfg.linux, goa.AssembleOpts{
				InternalSyms: amd64.InternalSymbols(mir),
				LibSyms:      libSyms,
			})
			if err != nil {
				return "", fmt.Errorf("goa (core MIR x64 object): %w", err)
			}
			if !isCC {
				fmt.Printf("compiled %s -> %s (%d bytes, core MIR x64)\n", cfg.inputs[0], objPath, n)
			}
			return objPath, nil
		}
		if dir := filepath.Dir(outPath); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0755); err != nil {
				return "", err
			}
		}
		if _, err := goa.AssembleWithObject(asm, nil, outPath, false); err != nil {
			return "", fmt.Errorf("goa (core MIR x64): %w", err)
		}
		if !isCC {
			fmt.Printf("compiled %s -> %s (core MIR x64)\n", cfg.inputs[0], outPath)
		}
		return outPath, nil
	}
	if cfg.coreX64 {
		collector := newStatsCollector(cfg)
		collector.setTarget("x86_64-windows")
		mod, err := GenCoreModuleUnitWithLibrary(prog, cfg.linux, coreUnit)
		if err != nil {
			return "", fmt.Errorf("core IR: %w", err)
		}
		dumpStage(cfg, "core", "x86_64", mod.String())
		collector.addCoreStage("initial", mod)
		opts := CoreX64Options{
			Relocatable: cfg.mode == "object",
			OptLevel:    cfg.opt,
			OptSet:      cfg.optSet,
			NoPeephole:  cfg.coreNoPeephole,
		}
		var asm string
		if collector != nil {
			var xstats CoreX64EmitStats
			asm, xstats, err = EmitCoreX64WithStats(mod, opts)
			collector.report.X64ASM = &xstats
		} else {
			asm, err = EmitCoreX64WithOptions(mod, opts)
		}
		if err != nil {
			return "", fmt.Errorf("core x64 backend: %w", err)
		}
		collector.flush()
		asmPath, outPath := outputPaths(cfg.inputs[0], cfg.outFile, cfg.linux, cfg.mode == "asm")
		if asmPath != "" {
			if dir := filepath.Dir(asmPath); dir != "" && dir != "." {
				if err := os.MkdirAll(dir, 0755); err != nil {
					return "", err
				}
			}
			if err := os.WriteFile(asmPath, []byte(asm), 0644); err != nil {
				return "", err
			}
		}
		if cfg.mode == "asm" {
			if !isCC {
				fmt.Printf("assembly written to %s\n", asmPath)
			}
			return "", nil
		}
		if cfg.mode == "object" {
			objPath := outPath
			if objPath == "" || !strings.HasSuffix(strings.ToLower(objPath), ".o") {
				objPath = strings.TrimSuffix(objPath, filepath.Ext(objPath)) + ".o"
			}
			if dir := filepath.Dir(objPath); dir != "" && dir != "." {
				if err := os.MkdirAll(dir, 0755); err != nil {
					return "", err
				}
			}
			libSyms, err := CoreLibrarySymbols(prog, cfg.linux)
			if err != nil {
				return "", fmt.Errorf("core library symbols: %w", err)
			}
			n, err := goa.AssembleObject(asm, objPath, false, goa.AssembleOpts{
				InternalSyms: CoreX64InternalSymbols(mod),
				LibSyms:      libSyms,
			})
			if err != nil {
				return "", fmt.Errorf("goa (core x64 object): %w", err)
			}
			if !isCC {
				fmt.Printf("compiled %s -> %s (%d bytes, core x64)\n", cfg.inputs[0], objPath, n)
			}
			return objPath, nil
		}
		if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
			return "", err
		}
		if _, err := goa.AssembleWithObject(asm, nil, outPath, false); err != nil {
			return "", fmt.Errorf("goa (core x64): %w", err)
		}
		if !isCC {
			fmt.Printf("compiled %s -> %s (core x64)\n", cfg.inputs[0], outPath)
		}
		return outPath, nil
	}
	asm, cg, err := genOptsCG(prog, genConfig{
		linux:       cfg.linux,
		opt:         cfg.opt,
		winGUI:      cfg.winGUI,
		relocatable: cfg.mode == "object",
		unit:        cfg.inputs[0],
	})
	if err != nil {
		return "", fmt.Errorf("codegen error: %w", err)
	}
	// outputPaths names the outputs after the first input; a multi-file build
	// produces one program, so that is the right base name.
	asmPath, outPath := outputPaths(cfg.inputs[0], cfg.outFile, cfg.linux, cfg.mode == "asm")
	if err := os.MkdirAll(filepath.Dir(asmPath), 0755); err != nil {
		return "", err
	}

	if err := os.WriteFile(asmPath, []byte(asm), 0644); err != nil {
		return "", err
	}

	if cfg.mode == "asm" {
		if !isCC {
			fmt.Printf("assembly written to %s\n", asmPath)
		}
		return "", nil
	}

	// -c stops here and writes a relocatable object instead of an executable.
	// This is the gcc meaning of the flag and the whole point of having one:
	// the object holds the machine code, the symbols this unit defines and the
	// relocations still to apply, and nothing has decided an address yet. A
	// later `gocld a.o b.o` (or `goc a.o b.o`) resolves them.
	//
	// Nothing is lost by stopping before the entry stub is placed: the stub
	// lives in whichever object ends up providing the entry, and the linker
	// picks it by name.
	if cfg.mode == "object" {
		objPath := outPath
		if objPath == "" || !strings.HasSuffix(strings.ToLower(objPath), ".o") {
			objPath = strings.TrimSuffix(objPath, filepath.Ext(objPath)) + ".o"
		}
		if dir := filepath.Dir(objPath); dir != "" && dir != "." {
			if err := os.MkdirAll(dir, 0755); err != nil {
				return "", err
			}
		}
		n, err := goa.AssembleObject(asm, objPath, cfg.linux, goa.AssembleOpts{
			LibSyms:      cg.LibSyms(),
			InternalSyms: cg.InternalSyms(),
		})
		if err != nil {
			return "", fmt.Errorf("goa failed: %w", err)
		}
		if !isCC {
			// A temporary object is an intermediate the caller never sees, so
			// only the source is worth naming -- printing a temp path is noise.
			dst := objPath
			if strings.HasPrefix(filepath.Dir(objPath), os.TempDir()) {
				dst = filepath.Base(objPath)
			}
			fmt.Printf("compiled %s -> %s (%d bytes)\n", cfg.inputs[0], dst, n)
		}
		return objPath, nil
	}

	// Hand the assembly to goa, our own assembler -- linked into this binary,
	// so there is no external goa process and nothing to find on disk. With
	// -fllvm the object's code goes into the same image.
	// The LLVM back end is a separate compiler now (src/gocl), so there is no
	// object to link here: the assembly below is the whole program.
	var obj []byte
	if err := assemble(asm, outPath, cfg.linux, cfg.inputs[0], isCC, obj); err != nil {
		return "", err
	}
	return outPath, nil
}

// assemble runs the in-process goa assembler over asm text and writes the
// executable to outPath. It reports the same one-line summary the goa CLI
// used to print (silently, when acting as cc, because gcc is silent).
func assemble(asm, outPath string, linux bool, srcPath string, isCC bool, obj []byte) error {
	n, err := goa.AssembleWithObject(asm, obj, outPath, linux)
	if err != nil {
		return fmt.Errorf("goa failed: %w", err)
	}
	if !isCC {
		if n > 0 {
			fmt.Printf("compiled %s -> %s (%d bytes)\n", srcPath, outPath, n)
		} else {
			fmt.Printf("compiled %s -> %s\n", srcPath, outPath)
		}
	}
	return nil
}

// splitRunArgs divides `goc run` arguments into build flags, the source
// file(s) and the program arguments: everything up to the first bare token is
// a build flag (known separate-value flags swallow their value so it is not
// mistaken for the source); the first bare token is a source file, and any
// immediately following bare token that looks like a C source joins it (so
// `goc run a.c b.c` builds both); everything after that goes to the compiled
// program verbatim -- the go run contract.
func splitRunArgs(args []string) (buildArgs []string, inputs []string, progArgs []string) {
	takesValue := map[string]bool{
		"-o": true, "-D": true, "-I": true, "-target": true,
		"-MF": true, "-MT": true, "-MQ": true, "-include": true,
	}
	i := 0
	for ; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			break
		}
		if takesValue[a] {
			i++ // skip the flag's separate value
		}
		// Attached forms (-ofile, -O2, -Wall) carry no separate value.
	}
	if i >= len(args) {
		return args, nil, nil
	}
	inputs = append(inputs, args[i])
	j := i + 1
	// Extra translation units: `goc run a.c b.c -- args to the program`.
	for ; j < len(args); j++ {
		if strings.HasPrefix(args[j], "-") && args[j] != "-" {
			break
		}
		if !isCSource(args[j]) {
			break
		}
		inputs = append(inputs, args[j])
	}
	return args[:i], inputs, args[j:]
}

// isCSource reports whether a bare `goc run` argument is another C source
// file rather than an argument for the compiled program.
func isCSource(p string) bool {
	switch strings.ToLower(filepath.Ext(p)) {
	case ".c", ".i":
		return true
	}
	return false
}

// runCmd implements `goc run [build-flags] file.c [program-args...]`:
// compile into a temporary directory, execute with the given arguments and
// inherited stdio, pass the program's exit code through, and clean up.
// The program's own argc/argv come from the OS (Windows rebuilds them from
// GetCommandLineA, Linux reads [rsp] at entry), so exec-ing with progArgs is
// all the forwarding needed.
// runCmd implements `goc run`: compile into a temporary directory, execute the
// result with the remaining arguments, and pass its exit status through. The
// return value is the process exit code, for the same reason Main returns one.
func runCmd(args []string) int {
	buildArgs, inputs, progArgs := splitRunArgs(args)
	if len(inputs) == 0 {
		fmt.Fprintln(os.Stderr, "goc run: no input files")
		fmt.Fprintln(os.Stderr, "usage: goc run [-O*] [-Dname[=val]] [-Idir] file.c [file2.c...] [args...]")
		return 1
	}

	cfg, _ := parseArgs(buildArgs)
	cfg.inputs = inputs
	cfg.mode = "link" // produce an executable; running it is the job below
	if cfg.linux {
		fmt.Fprintln(os.Stderr, "goc run: cannot execute a Linux ELF on this host (drop -target linux, or use -c and run it on Linux)")
		return 1
	}

	tmp, err := os.MkdirTemp("", "goc-run-")
	if err != nil {
		fmt.Fprintln(os.Stderr, "goc run:", err)
		return 1
	}
	defer os.RemoveAll(tmp)
	cfg.outFile = tmp

	code := 0
	func() {
		// defer (not a bare os.Exit path) so the temp dir is removed on
		// every exit from here, compile errors included.
		defer os.RemoveAll(tmp)

		outPath, err := buildProgram(cfg, false)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			code = 1
			return
		}
		abs, err := filepath.Abs(outPath)
		if err != nil {
			abs = outPath
		}
		cmd := exec.Command(abs, progArgs...)
		cmd.Stdin = os.Stdin
		cmd.Stdout = os.Stdout
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			if ee, ok := err.(*exec.ExitError); ok {
				// Pass the program's exit status through, go-run style.
				if c := ee.ExitCode(); c >= 0 {
					code = c
					return
				}
			} else {
				fmt.Fprintln(os.Stderr, "goc run:", err)
			}
			code = 1
		}
	}()
	return code
}

// dumpStage prints a deterministic stage snapshot to stderr for -dump.
func dumpStage(cfg buildCfg, stage, label, text string) {
	if cfg.dumpStages == "" {
		return
	}
	if cfg.dumpStages != "all" && cfg.dumpStages != stage {
		return
	}
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	fmt.Fprintf(os.Stderr, "== goc dump %s @%s ==\n%s", stage, label, text)
}

// buildCfg holds the result of parsing the command line.
type buildCfg struct {
	mode   string // link (default) | object (-c) | asm | preprocess | run
	link   bool   // inputs are objects: link them instead of compiling
	linux  bool
	winGUI bool // -mwindows: PE subsystem 2 (GUI), no console window
	opt    int  // optimisation level from -O<level> (0 = none)
	optSet bool // an explicit -O flag was supplied (even -O0)
	// llvm selects the LLVM back end: the user's own functions are compiled by
	// LLVM from IR, while the entry stub, the globals and the C runtime still
	// come from goa's own assembler. Requires a libLLVM shared library at run
	// time; without one the build fails with an explanation rather than
	// silently falling back, so a missing library is never mistaken for a
	// successful build.
	llvm           bool
	dumpIR         bool                // -dump-ir: keep the LLVM IR (and object) beside the output
	coreIR         bool                // -emit-core-ir: dump the new typed SSA core IR instead of codegen
	emitRiscvMIR   bool                // -emit-riscv-mir: lower for rv32 and dump MachineIR
	emitRiscvAsm   bool                // -emit-riscv-asm: lower, allocate and emit RV32 assembly text
	riscvMIROpt    bool                // -riscv-mir-opt: run MachineIR passes with stats
	emitX64MIR     bool                // -emit-x64-mir: lower for x64 and dump MachineIR
	emitX64Asm     bool                // -emit-x64-asm: lower, allocate and emit x64 MachineIR assembly
	emitX64Obj     bool                // -emit-x64-obj: lower, allocate, emit and assemble an x64 MachineIR object
	x64MIROpt      bool                // -x64-mir-opt: run MachineIR passes with stats
	x64Syntax      amd64.OutputSyntax  // -x64-syntax=att|intel (default Intel)
	x64SyntaxSet   bool                // -x64-syntax was supplied explicitly
	x64SyntaxErr   string              // invalid -x64-syntax diagnostic, reported by emitProgram
	riscv32        bool                // -target rv32: RV32 target for unified -emit-* selectors
	rir8           bool                // -target rir8: RIR8/V2 bytecode target
	emitRir8MIR    bool                // -emit-mir with -target rir8: dump structured bytecode IR
	emitDisasm     bool                // -emit-disasm: RV32 disassembly text
	emitBytecode   bool                // -emit-bytecode: RIR8 bytecode output (P3, explicit error for now)
	dumpStages     string              // -dump[=core|mir|all]: deterministic stage dumps to stderr
	targetErr      string              // invalid -target diagnostic, reported after parsing
	mirVerify      machine.VerifyLevel // -mir-verify=off|light|full (production CLI default: light)
	coreX64        bool                // -core-x64: use the new core IR + x64 backend (M2 initial)
	coreMIRX64     bool                // -core-mir-x64: use Core IR + x64 MachineIR emitter
	coreNoPeephole bool                // -core-no-peephole: disable final asm peephole (diagnostics)
	stats          bool                // -stats: print layered pass/lowering stats to stderr
	statsJSON      bool                // -stats-json: print layered stats as JSON to stderr
	passTrace      bool                // -pass-trace: record per-pass MachineIR deltas
	rtdiag         bool                // -rtdiag: compile-time diagnostic runtime (memory tracker)
	outFile        string
	defines        []string
	incDirs        []string
	inputs         []string
}

// optFromSuffix maps the suffix of an -O flag to a numeric optimisation
// level (2026-10-02 real layering, T1.1):
//
//	1 = -O/-Og/-O1 : the full current pass set
//	2 = -Os/-Oz    : size-first; every cleanup pass runs, inlining (the only
//	                 pass that grows the program) does not
//	3 = -O2        : level 1 + constant-folding enhancements (T1.2 hook)
//	4 = -O3/-Ofast : level 3 + strength reduction / register caching (T1.3,
//	                 Tier 2 hooks)
//
// Levels 3 and 4 currently execute the same passes; the distinct numbers are
// the hook points future passes gate on. -1 means "not a level we model":
// the flag stays accepted-and-ignored, like every unimplemented gcc option.
func optFromSuffix(s string) int {
	switch s {
	case "", "g":
		return 1
	case "s", "z":
		return 2
	case "fast":
		return 4
	}
	if n, err := strconv.Atoi(s); err == nil && n >= 0 && n <= 4 {
		switch n {
		case 2:
			return 3
		case 3:
			return 4
		}
		return n
	}
	return -1
}

// parseArgs turns os.Args[1:] into a buildCfg, tolerating gcc/clang options.
func parseArgs(args []string) (buildCfg, bool) {
	// "link" is the default: compile every input and link one executable.
	//
	// It has to be a value of its own, distinct from the -c mode below. Both
	// used to be "compile", back when -c only meant "do not run the result" --
	// so the two paths were the same path. Now -c stops after the object and
	// this goes on to link it, and one name for both silently turns every
	// plain `goc hello.c` into an object-file build.
	cfg := buildCfg{mode: "link", mirVerify: machine.VerifyLight}
	self := filepath.Base(os.Args[0])
	isCC := self == "cc" || self == "cc.exe" || strings.HasPrefix(self, "cc.")
	wantEmitMIR, wantEmitASM, wantEmitObj, wantEmitDisasm := false, false, false, false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		// takeVal returns def if the flag carried an attached value (=form),
		// otherwise consumes the next argument.
		takeVal := func(def string) string {
			if def != "" {
				return def
			}
			i++
			if i >= len(args) {
				fmt.Fprintf(os.Stderr, "goc: %s needs an argument\n", arg)
				os.Exit(1)
			}
			return args[i]
		}

		if strings.HasPrefix(arg, "--") {
			body := strings.TrimPrefix(arg, "--")
			switch {
			case body == "version":
				fmt.Println("goc (Go-of-C)", versionInfo())
				os.Exit(0)
			case body == "help":
				printHelp()
				os.Exit(0)
			case body == "emit-core-ir":
				cfg.coreIR = true
			default:
				// Unknown long option: accept and ignore.
			}
			continue
		}
		if !strings.HasPrefix(arg, "-") || arg == "-" {
			cfg.inputs = append(cfg.inputs, arg)
			continue
		}
		// Attached-value single-letter forms: -ofile -Dname -Ipath -lfoo -Ldir,
		// plus whole families we accept-and-ignore: -W -m -f -g -s. (-O is
		// parsed for real: see optFromSuffix.)
		// -mwindows is the one machine flag goc honours: it switches the PE
		// subsystem to 2 (windows GUI) so no console window is allocated.
		// Every other -m* stays accepted-and-ignored below.
		if arg == "-mwindows" {
			cfg.winGUI = true
			continue
		}
		// -fllvm selects the LLVM back end. It has to be recognised before the
		// single-letter pass below, which sees the "f" and treats the whole
		// thing as an ignored -f option -- so a case in the long-flag switch
		// further down is never reached and the flag silently does nothing.
		if arg == "-fllvm" || arg == "--llvm" {
			cfg.llvm = true
			continue
		}
		// -dump-ir writes the generated LLVM IR next to the output as <base>.ll
		// (and keeps the intermediate object as <base>.obj). It is the first
		// thing to reach for when the IR is rejected or the result misbehaves:
		// the whole point of the LLVM path is that the module it hands over can
		// be read, and running the C compiler's optimiser over it by hand is the
		// quickest way to see what the front end actually produced. The default
		// back end has no equivalent, so the flag is accepted only with -fllvm.
		if arg == "-dump-ir" || arg == "--dump-ir" {
			cfg.dumpIR = true
			continue
		}
		if arg == "-emit-core-ir" || arg == "--emit-core-ir" || arg == "-emit-ir" || arg == "--emit-ir" {
			cfg.coreIR = true
			continue
		}
		if arg == "-emit-mir" || arg == "--emit-mir" {
			wantEmitMIR = true
			continue
		}
		if arg == "-emit-asm" || arg == "--emit-asm" {
			wantEmitASM = true
			continue
		}
		if arg == "-emit-obj" || arg == "--emit-obj" {
			wantEmitObj = true
			continue
		}
		if arg == "-emit-disasm" || arg == "--emit-disasm" {
			cfg.emitDisasm = true
			wantEmitDisasm = true
			continue
		}
		if arg == "-emit-bytecode" || arg == "--emit-bytecode" {
			cfg.emitBytecode = true
			continue
		}
		if arg == "-verify-mir" || arg == "--verify-mir" {
			cfg.mirVerify = machine.VerifyFull
			continue
		}
		if arg == "-dump" || strings.HasPrefix(arg, "-dump=") || arg == "--dump" || strings.HasPrefix(arg, "--dump=") {
			val := ""
			if eq := strings.IndexByte(arg, '='); eq >= 0 {
				val = arg[eq+1:]
			}
			switch val {
			case "", "all", "core+mir":
				cfg.dumpStages = "all"
			case "core", "ir":
				cfg.dumpStages = "core"
			case "mir":
				cfg.dumpStages = "mir"
			default:
				fmt.Fprintf(os.Stderr, "goc: bad -dump selector %q (want core|mir|all)\n", val)
				os.Exit(1)
			}
			continue
		}
		if arg == "-core-x64" || arg == "--core-x64" {
			cfg.coreX64 = true
			continue
		}
		if arg == "-core-mir-x64" || arg == "--core-mir-x64" {
			cfg.coreMIRX64 = true
			continue
		}
		if arg == "-core-no-peephole" || arg == "--core-no-peephole" {
			cfg.coreNoPeephole = true
			continue
		}
		if arg == "-emit-riscv-mir" || arg == "--emit-riscv-mir" {
			cfg.emitRiscvMIR = true
			continue
		}
		if arg == "-riscv-mir-opt" || arg == "--riscv-mir-opt" {
			cfg.emitRiscvMIR = true
			cfg.riscvMIROpt = true
			continue
		}
		if arg == "-emit-riscv-asm" || arg == "--emit-riscv-asm" {
			cfg.emitRiscvAsm = true
			continue
		}
		if arg == "-stats" || arg == "--stats" {
			cfg.stats = true
			continue
		}
		if arg == "-stats-json" || arg == "--stats-json" {
			cfg.statsJSON = true
			continue
		}
		if arg == "-pass-trace" || arg == "--pass-trace" {
			cfg.passTrace = true
			continue
		}
		if arg == "-mir-verify" || strings.HasPrefix(arg, "-mir-verify=") {
			val := ""
			if eq := strings.IndexByte(arg, '='); eq >= 0 {
				val = arg[eq+1:]
			} else {
				val = takeVal("")
			}
			switch val {
			case "off", "none", "0":
				cfg.mirVerify = machine.VerifyOff
			case "light", "basic", "1":
				cfg.mirVerify = machine.VerifyLight
			case "full", "strong", "2":
				cfg.mirVerify = machine.VerifyFull
			default:
				fmt.Fprintf(os.Stderr, "goc: bad -mir-verify level %q (want off|light|full)\n", val)
				os.Exit(1)
			}
			continue
		}
		if arg == "-emit-x64-mir" || arg == "--emit-x64-mir" {
			cfg.emitX64MIR = true
			continue
		}
		if arg == "-emit-x64-asm" {
			cfg.emitX64Asm = true
			continue
		}
		if arg == "-emit-x64-obj" {
			cfg.emitX64Obj = true
			continue
		}
		if arg == "-x64-syntax" || strings.HasPrefix(arg, "-x64-syntax=") {
			val := ""
			if eq := strings.IndexByte(arg, '='); eq >= 0 {
				val = arg[eq+1:]
			} else {
				val = takeVal("")
			}
			cfg.x64SyntaxSet = true
			switch strings.ToLower(val) {
			case "att", "gas", "gnu", "at&t":
				cfg.x64Syntax = amd64.SyntaxATT
			case "intel", "nasm", "goa":
				cfg.x64Syntax = amd64.SyntaxIntel
			default:
				cfg.x64SyntaxErr = fmt.Sprintf("goc: bad -x64-syntax %q (want att|intel)", val)
			}
			continue
		}
		if arg == "-x64-mir-opt" || arg == "--x64-mir-opt" {
			cfg.emitX64MIR = true
			cfg.x64MIROpt = true
			continue
		}
		if len(arg) > 2 {
			switch arg[1] {
			case 'o':
				cfg.outFile = arg[2:]
				continue
			case 'D':
				cfg.defines = append(cfg.defines, arg[2:])
				continue
			case 'I':
				cfg.incDirs = append(cfg.incDirs, arg[2:])
				continue
			case 'O':
				// -O0/-O1/-O2/-O3/-Os/-Og/-Ofast: the level selects the
				// optimisation pipeline. Unknown suffixes stay
				// accepted-and-ignored, like every unimplemented gcc option.
				if lvl := optFromSuffix(arg[2:]); lvl >= 0 {
					cfg.opt = lvl
					cfg.optSet = true
				}
				continue
			case 'l', 'L', 'm', 'W', 'f', 'g', 's':
				// link lib / lib dir / machine / optimise / warning / feature /
				// debug / strip: ignored.
				continue
			}
		}
		// Flag with an optional "=value" or a separate value.
		name, val := arg, ""
		if eq := strings.IndexByte(arg, '='); eq >= 0 {
			name, val = arg[:eq], arg[eq+1:]
		}
		switch name {
		case "-c":
			cfg.mode = "object"
		case "-S":
			cfg.mode = "asm"
		case "-E":
			cfg.mode = "preprocess"
		case "-o":
			cfg.outFile = takeVal(val)
		case "-D":
			cfg.defines = append(cfg.defines, takeVal(val))
		case "-I":
			cfg.incDirs = append(cfg.incDirs, takeVal(val))
		case "-target":
			v := strings.ToLower(takeVal(val))
			switch v {
			case "win", "win64", "windows", "pe", "x64", "x86_64", "x86_64-windows", "windows-x64":
				cfg.linux, cfg.riscv32, cfg.rir8 = false, false, false
			case "linux", "linux64", "elf", "elf64", "x86_64-linux", "linux-x64":
				cfg.linux, cfg.riscv32, cfg.rir8 = true, false, false
			case "rv32", "riscv", "riscv32", "rv32im":
				cfg.linux, cfg.riscv32, cfg.rir8 = false, true, false
			case "rir8", "rir8v2", "rir8/v2":
				cfg.linux, cfg.riscv32, cfg.rir8 = false, false, true
			default:
				cfg.targetErr = fmt.Sprintf("goc: unsupported -target %q (want win64|linux64|rv32|rir8)", v)
			}
		case "-rt", "-rtdiag":
			// Compile-time optional diagnostic runtime: instruments malloc/free
			// with a heap-object tracker, redzone OOB detection and (on Windows)
			// a crash handler that dumps live allocations. No separate value.
			cfg.rtdiag = true
		// The following are accepted and ignored: they only make sense for a
		// real multi-stage toolchain (separate linking, full warnings,
		// alternate standards, ...). goc is a single-pass compiler.
		case "-O":
			// Bare -O means -O1 (gcc); an "=level" value is honoured too.
			if lvl := optFromSuffix(val); lvl >= 0 {
				cfg.opt = lvl
				cfg.optSet = true
			}
		case "-Wall", "-Wextra", "-Werror", "-Wshadow", "-w",
			"-std", "-m", "-g", "-static", "-shared", "-pthread",
			"-pipe", "-v", "-pedantic", "-ansi", "-M", "-MM", "-MD", "-MP",
			"-MF", "-MT", "-MQ",
			"-save-temps", "-ffreestanding", "-fno-builtin", "-fPIC", "-fpic",
			"-fno-stack-protector", "-nostdlib", "-nodefaultlibs", "-nolibc":
			// swallow a possible separate value for -MF/-MT/-MQ style flags
			if name == "-MF" || name == "-MT" || name == "-MQ" {
				if val == "" {
					i++ // consume the dependency-file argument
				}
			}
		default:
			// Any other -flag: accept and ignore (covers -Wl,--foo, -fsanitize,
			// and anything future gcc adds) so foreign build commands don't break.
		}
	}
	// Resolve the target-independent stage selectors after every flag has been
	// parsed, so `-emit-mir -target rv32` and `-target rv32 -emit-mir` mean the
	// same thing.
	if wantEmitMIR {
		if cfg.rir8 {
			cfg.emitRir8MIR = true
		} else if cfg.riscv32 {
			cfg.emitRiscvMIR = true
		} else {
			cfg.emitX64MIR = true
		}
	}
	if wantEmitASM {
		if cfg.riscv32 {
			cfg.emitRiscvAsm = true
		} else {
			cfg.mode = "asm"
		}
	}
	if wantEmitObj {
		cfg.mode = "object"
	}
	if wantEmitDisasm && cfg.riscv32 {
		cfg.emitRiscvAsm = true
	}
	return cfg, isCC
}

// injectDefines prepends `-D` macro definitions as real #define lines so the
// preprocessor sees them before any user code. A bare `-DNAME` expands to 1,
// matching gcc; `-DNAME=val` keeps the supplied value.

// outputPaths decides where the assembly and the final executable go.
//
//	outFile semantics mirror gcc: if it is an existing directory, outputs land
//	inside it named after the source (goc's historic behaviour); otherwise it
//	is the gcc-style output file name. On Windows the executable gets a .exe
//	suffix unless one is already present.
//
//	When asmMode is true and outFile is an explicit (non-directory) file, that
//	file is the assembly output directly (gcc: "cc -S -o file.s"), and the
//	executable path is unused.
//
//	With no -o, -c names the object after the source (a.c -> a.o) the way gcc
//	does. The caller turns the returned executable path into the .o path, so the
//	.exe suffix here is replaced rather than appended to.
//
//	An explicit name ending in .o is used verbatim for the object, so
//	`-c -o build/a.o` lands where it says.
//
// coreUnitLabel gives each translation-unit path a stable, link-unique suffix
// for internal symbol names (so two util.c files in different directories do
// not share generated static labels).
func coreUnitLabel(path string) string {
	base := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	h := fnv.New32a()
	_, _ = h.Write([]byte(path))
	return fmt.Sprintf("%s_%08x", base, h.Sum32())
}

func outputPaths(srcPath, outFile string, linux, asmMode bool) (asmPath, outPath string) {
	if outFile == "" {
		base := strings.TrimSuffix(srcPath, filepath.Ext(srcPath))
		if linux {
			return base + ".asm", base
		}
		return base + ".asm", base + ".exe"
	}
	// A trailing separator, or a path that already exists as a directory,
	// means "write the outputs inside this directory" (goc's historic -o dir
	// behaviour). Anything else is the gcc-style output file name.
	if strings.HasSuffix(outFile, string(os.PathSeparator)) || isDir(outFile) {
		base := filepath.Join(outFile, filepath.Base(strings.TrimSuffix(srcPath, filepath.Ext(srcPath))))
		if linux {
			return base + ".asm", base
		}
		return base + ".asm", base + ".exe"
	}
	// gcc-style output file.
	if asmMode {
		return outFile, "" // -S -o file.s: the file is the assembly itself
	}
	// -c -o file.o: the name is the object's, used verbatim. Adding .exe here and
	// stripping it again further down would be a round trip through a suffix
	// this output does not have.
	if strings.HasSuffix(strings.ToLower(outFile), ".o") {
		return outFile, outFile
	}
	if linux {
		return strings.TrimSuffix(outFile, filepath.Ext(outFile)) + ".asm", outFile
	}
	exe := outFile
	if !strings.HasSuffix(exe, ".exe") {
		exe += ".exe"
	}
	return strings.TrimSuffix(exe, ".exe") + ".asm", exe
}

func isDir(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func printHelp() {
	fmt.Print(`goc - a tiny C compiler (gcc/clang-compatible front-end)

Usage: goc [options] file.c [file2.c ...]
       goc run [build-flags] file.c [file2.c ...] [program-args...]

Several .c files are compiled as separate translation units (each with its own
macros and type names) and merged into one executable; static keeps a symbol
private to its file.

Options:
  run             compile to a temp dir, run with the given arguments;
                  the program's exit code is passed through
  -c              compile only: write a relocatable .o per translation unit,
                  no linking (PE and Linux ELF objects alike)
  -S              emit the back end's textual output only (native .asm, or
                  LLVM assembly .s when -fllvm is given); no linking
  -E              preprocess only, write the translation unit to stdout/-o
  -o <file>       output file (gcc semantics) or directory (legacy)
  -D<name>[=val]  predefine a macro (val defaults to 1)
  -I<dir>         add a header search directory
  -target win64|linux64|rv32|rir8
                  select the target (default win64; rir8 is reserved for P3)
  -emit-ir        dump typed Core SSA IR (-emit-core-ir alias)
  -emit-mir       dump target MachineIR (x64 or rv32 by -target)
  -emit-asm       emit target assembly text (-S for x64, RV32 asm for rv32)
  -emit-obj       emit a relocatable object (-c alias)
  -emit-disasm    emit RV32 disassembly text (rv32 target; RIR8 in P3)
  -emit-bytecode  RIR8 bytecode output (not implemented yet; P3)
  -verify-mir     run full MachineIR verifier when a MIR path is used
  -dump[=core|mir|all]
                  dump deterministic Core/MIR stage snapshots to stderr
  -stats          print layered Core/MIR/RA/frame statistics to stderr
  -stats-json     print layered statistics as JSON to stderr
  -pass-trace     record per-pass MachineIR deltas (with -stats/-stats-json)
  -mwindows       PE subsystem 2 (windows GUI): no console window is
                  allocated; hInstance comes from GetModuleHandleA(NULL)
  -rt, -rtdiag    enable the diagnostic runtime (memory tracker, redzone OOB
                  detection, leak report; <rt.h> exposes runtime_stats() /
                  runtime_print() / runtime_dump() / runtime_scan())
  -O* -Wall -W* -std -m* -g -static -pthread -f* -s -l -L -Wl,*
                  accepted and ignored (goc is a single-pass compiler)
  --version       show version
  --help          show this help

Inputs may mix .c sources and .o objects. Any .o sends the command to the link
stage: the sources are compiled to temporary objects first, then everything is
linked into one executable.
`)
}

// The assembler used to be an external binary that goc located via $GOA /
// next to its own executable / PATH. Since 2026-10-04 it is the goa package
// linked into this binary (see assemble above), so there is nothing to find.
