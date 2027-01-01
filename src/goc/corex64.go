package compiler

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"

	"goc/core"
)

// EmitCoreX64 lowers a core IR module to a Win64 x86-64 assembly file in the
// Intel syntax understood by goa. This is the M2 initial backend: every SSA
// value lives in a stack slot, there is no register allocator or scheduled
// optimization yet, but all M1 integer/pointer/control/memory constructs are
// executable and can be differential-tested against old goc.
//
// M2 scope limit: Win64 ABI, at most four integer/pointer arguments, direct
// calls to module functions only (external calls and floats/aggregates come
// in later slices).

type x64Gen struct {
	mod          *core.Module
	ti           *core.TargetInfo
	out          strings.Builder
	labelSeq     int
	curFn        *core.Function
	nextBlock    *core.Block // block emitted immediately after the current one
	frameless    bool
	fnHasCall    bool
	slots        map[*core.Value]int
	objOff       map[*core.Instr]int
	useCount     map[*core.Value]int
	sel          *x64Selection
	regAlloc     *coreRegAllocResult
	remat        map[*core.Value]coreRematAddr
	saveSlots    map[string]int
	savedGPRs    []string
	pushRBPAlign bool
	frame        int
	callArea     int
	directRet    map[*core.Value]bool
	vectorize    bool
	vecPlans     map[vecEdge]*vecLoopPlan
	vecConsts    map[[4]uint32]string
	vecConstList []vecConstEntry
	f64Consts    map[uint64]string
	f32Consts    map[uint32]string
	fConstList   []fConstEntry
	tempSlot     int
	fnPrefix     string
	relocatable  bool
	iatThunks    map[*core.Function]string
	hasMain      bool
	needArgs     bool
	entryActive  bool
	hasExit      bool
	// flagsLive is true while materialising select arms between the flag
	// producer (cmp/test) and the cmov that consumes the flags. Operand loads
	// in that window must not clobber flags (so zero constants use mov r32, 0
	// instead of xor r32, r32).
	flagsLive bool
}

// CoreX64Options controls Windows x64 output. Relocatable omits the _start
// entry stub and emits cross-unit external references without requiring a DLL
// hint, so the assembly can be assembled into a COFF .o and linked later.
type CoreX64Options struct {
	Relocatable bool
	// OptLevel is the numeric goc optimisation level (0..4) and is only
	// consulted when OptSet is true. When no explicit -O flag was given
	// (OptSet false), the backend keeps its default pipeline.
	OptLevel   int
	OptSet     bool
	NoPeephole bool // disable the final assembly peephole (diagnostics/A-B)
}

// CoreX64InternalSymbols returns the emitted assembly symbol names for core
// globals/functions marked Internal. Globals get the backend's G_ prefix;
// functions use the sanitized function name. Object emission passes this map
// to goa.AssembleOpts.InternalSyms so COFF marks them IMAGE_SYM_CLASS_STATIC.
func CoreX64InternalSymbols(m *core.Module) map[string]bool {
	out := map[string]bool{}
	if m == nil {
		return out
	}
	for _, g := range m.Globals {
		if g != nil && g.Internal && g.Name != "" {
			out["G_"+asmIdent(g.Name)] = true
		}
	}
	for _, fn := range m.Functions {
		if fn != nil && !fn.External && fn.Internal && fn.Name != "" {
			out[asmIdent(fn.Name)] = true
		}
	}
	return out
}

// CoreX64EmitStats records the legacy x64 backend's assembly size before and
// after the textual peephole. Bytes are assembly text bytes, not final PE
// .text bytes; use an object file for the final code size.
type CoreX64EmitStats struct {
	PrePeepholeAsmInstrs  int  `json:"pre_peephole_asm_instrs"`
	PostPeepholeAsmInstrs int  `json:"post_peephole_asm_instrs"`
	PrePeepholeAsmBytes   int  `json:"pre_peephole_asm_bytes"`
	PostPeepholeAsmBytes  int  `json:"post_peephole_asm_bytes"`
	PeepholeDisabled      bool `json:"peephole_disabled"`
}

// EmitCoreX64 emits a complete Win64 PE assembly program for m.
func EmitCoreX64(m *core.Module) (string, error) {
	return EmitCoreX64WithOptions(m, CoreX64Options{})
}

// EmitCoreX64WithOptions emits Win64 assembly for m under opts.
func EmitCoreX64WithOptions(m *core.Module, opts CoreX64Options) (string, error) {
	text, _, err := emitCoreX64(m, opts, false)
	return text, err
}

// EmitCoreX64WithStats is EmitCoreX64WithOptions plus assembly-size stats
// around the textual peephole (useful for -core-no-peephole A/B diagnostics).
func EmitCoreX64WithStats(m *core.Module, opts CoreX64Options) (string, CoreX64EmitStats, error) {
	return emitCoreX64(m, opts, true)
}

func emitCoreX64(m *core.Module, opts CoreX64Options, collectStats bool) (string, CoreX64EmitStats, error) {
	var stats CoreX64EmitStats
	if m == nil || m.Target == nil {
		return "", stats, fmt.Errorf("core module has no target")
	}
	if m.Target.Name != "x86_64-windows" {
		return "", stats, fmt.Errorf("core x64 backend currently supports x86_64-windows only (got %s)", m.Target.Name)
	}
	if err := m.Verify(); err != nil {
		return "", stats, fmt.Errorf("core IR verification failed: %w", err)
	}
	// Split small non-escaping aggregate allocas into scalar field allocas
	// before mem2reg so local struct/array fields can become SSA values too.
	if err := core.ScalarReplaceAllocas(m); err != nil {
		return "", stats, fmt.Errorf("core SROA: %w", err)
	}
	// Run the scalar mem2reg pass before lowering. Codegen then sees SSA
	// phis instead of alloca/load/store traffic; array/escaped allocas remain
	// in memory. The pass is idempotent on already-promoted modules.
	if err := core.PromoteAllocas(m); err != nil {
		return "", stats, fmt.Errorf("core promote allocas: %w", err)
	}
	// Scalar simplification + dead pure instruction elimination before the
	// register allocator/back end sees the SSA values.
	if err := core.Simplify(m); err != nil {
		return "", stats, fmt.Errorf("core simplify: %w", err)
	}
	if inlined, err := core.InlineSimpleCalls(m); err != nil {
		return "", stats, fmt.Errorf("core inline: %w", err)
	} else if inlined {
		if err := core.Simplify(m); err != nil {
			return "", stats, fmt.Errorf("core simplify after inline: %w", err)
		}
	}
	if !opts.Relocatable {
		core.PruneUnreachableFunctions(m)
		if err := m.Verify(); err != nil {
			return "", stats, fmt.Errorf("core prune unreachable: %w", err)
		}
	}
	core.LayoutBlocks(m)
	if err := m.Verify(); err != nil {
		return "", stats, fmt.Errorf("core layout blocks: %w", err)
	}
	// Targeted SSE2 loop vectorization trades code size for speed, so explicit
	// size-oriented/disabled levels (-O0/-O1/-Os/-Oz) keep loops scalar;
	// -O2+ enables it. With no explicit -O, preserve the backend default.
	vectorize := !opts.OptSet || opts.OptLevel >= 3
	g := &x64Gen{mod: m, ti: m.Target, relocatable: opts.Relocatable, vectorize: vectorize}
	for _, fn := range m.Functions {
		if fn != nil && !fn.External && fn.Name == "main" {
			g.hasMain = true
			if len(fn.Params) > 0 {
				g.needArgs = true
			}
		}
		if fn != nil && !fn.External && fn.Name == "exit" {
			g.hasExit = true
		}
	}
	// A relocatable unit that defines main carries its own _start stub so the
	// linker's entryFor picks it and argc/argv reach main. Library units (no
	// main) stay stub-free.
	g.entryActive = !opts.Relocatable || g.hasMain
	g.collectIATThunks()
	g.out.WriteString("; generated by goc core -> x64 backend (M2 initial)\n")
	g.out.WriteString("section .text\n")
	if g.entryActive {
		g.out.WriteString("global _start\n")
	}
	g.out.WriteString("\n")
	// Entry always imports ExitProcess; external function declarations carry
	// their DLL import library hint from the C prototype (e.g. ", kernel32").
	// In a relocatable object a bare extern is a cross-unit symbol reference.
	imports := map[string]string{}
	if g.entryActive {
		imports["ExitProcess"] = "kernel32"
	}
	if g.needArgs {
		imports["GetCommandLineA"] = "kernel32"
	}
	for _, fn := range m.Functions {
		if !fn.External {
			continue
		}
		label := g.fnLabel(fn.Name)
		if fn.ImportLibrary == "" {
			if opts.Relocatable {
				if _, exists := imports[label]; !exists {
					imports[label] = ""
				}
			}
			continue
		}
		if old, ok := imports[label]; ok && old != "" && old != fn.ImportLibrary {
			return "", stats, fmt.Errorf("extern @%s imported from both %s and %s", fn.Name, old, fn.ImportLibrary)
		}
		imports[label] = fn.ImportLibrary
	}
	// Reference-only globals (C extern declarations without a definition in
	// this module) are external data symbols resolved by the linker. Emit a
	// bare extern for them; emitGlobals deliberately allocates no storage.
	for _, gl := range m.Globals {
		if gl == nil || !gl.External || gl.Name == "" {
			continue
		}
		label := g.glbRefLabel(gl)
		if _, exists := imports[label]; !exists {
			imports[label] = ""
		}
	}
	importNames := make([]string, 0, len(imports))
	for name := range imports {
		importNames = append(importNames, name)
	}
	sort.Strings(importNames)
	for _, name := range importNames {
		if dll := imports[name]; dll != "" {
			g.out.WriteString("extern " + name + ", " + dll + "\n")
		} else {
			g.out.WriteString("extern " + name + "\n")
		}
	}
	if len(importNames) > 0 {
		g.out.WriteString("\n")
	}
	if g.entryActive {
		g.emitEntry()
	}
	for _, fn := range m.Functions {
		if fn.External {
			continue
		}
		if err := g.emitFunction(fn); err != nil {
			return "", stats, err
		}
	}
	g.emitIATThunks()
	if g.needArgs {
		g.emitEntryArgsHelper()
	}
	g.emitVecConsts()
	if err := g.emitGlobals(); err != nil {
		return "", stats, err
	}
	raw := g.out.String()
	if collectStats {
		stats.PrePeepholeAsmInstrs, stats.PrePeepholeAsmBytes = asmLineStats(raw)
	}
	if opts.NoPeephole {
		if collectStats {
			stats.PeepholeDisabled = true
			stats.PostPeepholeAsmInstrs = stats.PrePeepholeAsmInstrs
			stats.PostPeepholeAsmBytes = stats.PrePeepholeAsmBytes
		}
		return raw, stats, nil
	}
	final := peepholeCoreX64(raw, m)
	if collectStats {
		stats.PostPeepholeAsmInstrs, stats.PostPeepholeAsmBytes = asmLineStats(final)
	}
	return final, stats, nil
}

// collectIATThunks finds imported DLL functions whose address is needed by a
// global/static data initializer. Such a data slot cannot hold the IAT slot
// address (that would point at data, not code), so each distinct function gets
// a tiny text thunk `jmp [rip+IAT:name]`; the data pointer relocates to the thunk.
func (g *x64Gen) collectIATThunks() {
	g.iatThunks = map[*core.Function]string{}
	add := func(v *core.Value) {
		if v == nil || v.Kind != core.VFunc || v.Func == nil {
			return
		}
		if !v.Func.External || v.Func.ImportLibrary == "" {
			return
		}
		if _, ok := g.iatThunks[v.Func]; !ok {
			g.iatThunks[v.Func] = "__goc_iat_thunk_" + asmIdent(v.Func.Name)
		}
	}
	for _, gl := range g.mod.Globals {
		add(gl.Init)
		for _, v := range gl.InitElems {
			add(v)
		}
	}
}

func (g *x64Gen) emitIATThunks() {
	if len(g.iatThunks) == 0 {
		return
	}
	for _, fn := range g.mod.Functions {
		label, ok := g.iatThunks[fn]
		if !ok {
			continue
		}
		fmt.Fprintf(&g.out, "%s:\n\tjmp [rip+IAT:%s]\n\n", label, g.fnLabel(fn.Name))
	}
}

func (g *x64Gen) nextLabel(prefix string) string {
	g.labelSeq++
	return fmt.Sprintf(".L%s_%d", prefix, g.labelSeq)
}

func asmIdent(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return "x"
	}
	out := b.String()
	if out[0] >= '0' && out[0] <= '9' {
		out = "_" + out
	}
	return out
}

func (g *x64Gen) fnLabel(name string) string  { return asmIdent(name) }
func (g *x64Gen) glbLabel(name string) string { return "G_" + asmIdent(name) }

// glbRefLabel is the symbol to use when addressing a global. Defined globals
// have an internal G_-prefixed storage label (with a bare C-name export alias
// for link interop); declaration-only extern globals have no storage here, so
// references must use the external object's real C name.
func (g *x64Gen) glbRefLabel(gl *core.Global) string {
	if gl != nil && gl.External {
		return asmIdent(gl.Name)
	}
	if gl == nil {
		return ""
	}
	return g.glbLabel(gl.Name)
}

func (g *x64Gen) emitEntry() {
	g.out.WriteString("_start:\n")
	g.out.WriteString("\tand rsp, -16\n")
	g.out.WriteString("\tsub rsp, 32\n")
	if g.needArgs {
		g.out.WriteString("\tcall __goc_core_get_args\n")
		g.out.WriteString("\tmov ecx, eax\n")
		g.out.WriteString("\txor r8d, r8d\n")
	} else {
		g.out.WriteString("\txor ecx, ecx\n")
		g.out.WriteString("\txor edx, edx\n")
	}
	g.out.WriteString("\tcall main\n")
	g.out.WriteString("\tmov ecx, eax\n")
	if g.hasExit {
		g.out.WriteString("\tcall exit\n\n")
	} else {
		g.out.WriteString("\tcall ExitProcess\n\n")
	}
}

// emitEntryArgsHelper emits the Windows argc/argv builder called by _start
// when main takes parameters. It reads GetCommandLineA(), splits on spaces and
// tabs (double quotes group whitespace and are removed), copies each argument
// into __goc_core_args_buf, and fills __goc_core_args_ptrs terminated by NULL.
// Returns argc in eax and argv in rdx. Capacity covers Windows' 32K command
// line and 8192 arguments; uses the Win64 shadow space for GetCommandLineA.
func (g *x64Gen) emitEntryArgsHelper() {
	g.out.WriteString(`__goc_core_get_args:
	push rbp
	mov rbp, rsp
	push rsi
	push rdi
	sub rsp, 32
	call GetCommandLineA
	mov rsi, rax
	lea rdi, [rip+__goc_core_args_buf]
	lea r9, [rip+__goc_core_args_ptrs]
	mov r11, r9
	xor r8d, r8d
.next_arg:
	movzx eax, byte [rsi]
	test eax, eax
	jz .done
	cmp eax, 32
	je .skip_sep
	cmp eax, 9
	je .skip_sep
	jmp .start_arg
.skip_sep:
	add rsi, 1
	jmp .next_arg
.start_arg:
	mov [r11], rdi
	add r11, 8
	add r8d, 1
	xor r10d, r10d
	xor edx, edx
.parse_char:
	movzx eax, byte [rsi]
	cmp eax, 92
	je .backslash
	cmp eax, 34
	je .quote
	jmp .other_char
.backslash:
	add rdx, 1
	add rsi, 1
	jmp .parse_char
.quote:
	mov eax, 92
.half_bs:
	cmp rdx, 2
	jb .half_done
	mov [rdi], al
	add rdi, 1
	sub rdx, 2
	jmp .half_bs
.half_done:
	cmp rdx, 1
	je .literal_quote
	xor edx, edx
	xor r10d, 1
	add rsi, 1
	jmp .parse_char
.literal_quote:
	mov eax, 34
	mov [rdi], al
	add rdi, 1
	xor edx, edx
	add rsi, 1
	jmp .parse_char
.other_char:
	mov eax, 92
.flush_bs:
	cmp rdx, 0
	je .flush_done
	mov [rdi], al
	add rdi, 1
	sub rdx, 1
	jmp .flush_bs
.flush_done:
	movzx eax, byte [rsi]
	test eax, eax
	jz .end_last
	test r10d, r10d
	jnz .store_char
	cmp eax, 32
	je .end_sep
	cmp eax, 9
	je .end_sep
.store_char:
	mov [rdi], al
	add rdi, 1
	add rsi, 1
	jmp .parse_char
.end_sep:
	xor eax, eax
	mov [rdi], al
	add rdi, 1
	jmp .next_arg
.end_last:
	xor eax, eax
	mov [rdi], al
	add rdi, 1
.done:
	xor eax, eax
	mov [r11], rax
	mov eax, r8d
	lea rdx, [rip+__goc_core_args_ptrs]
	add rsp, 32
	pop rdi
	pop rsi
	pop rbp
	ret

`)
}

func roundUpInt(n, align int) int {
	if align <= 1 {
		return n
	}
	return (n + align - 1) / align * align
}

// coreRematKind identifies a cheap address value that the emitter can rebuild
// on demand instead of keeping in a register or a spill slot.
type coreRematKind uint8

const (
	coreRematFrame coreRematKind = iota + 1
	coreRematGlobal
)

type coreRematAddr struct {
	kind   coreRematKind
	alloca *core.Instr // coreRematFrame: base alloca object
	global *core.Global
	offset int64 // byte offset from the alloca object / global base
}

// buildRematMap finds pointer values that are pure constant-offset addresses
// of a stack alloca or a global. They never need a register or a frame slot:
// memory operands fold them directly and other uses re-emit one lea. Functions
// with inline assembly keep the historical materialised pointer slots.
func (g *x64Gen) buildRematMap(fn *core.Function) map[*core.Value]coreRematAddr {
	out := map[*core.Value]coreRematAddr{}
	if fn == nil {
		return out
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && in.Op == core.OpInlineAsm {
				return out
			}
		}
	}
	resolved := map[*core.Value]coreRematAddr{}
	failed := map[*core.Value]bool{}
	visiting := map[*core.Value]bool{}
	var resolve func(v *core.Value) (coreRematAddr, bool)
	resolve = func(v *core.Value) (coreRematAddr, bool) {
		if v == nil {
			return coreRematAddr{}, false
		}
		if a, ok := resolved[v]; ok {
			return a, true
		}
		if failed[v] || visiting[v] {
			return coreRematAddr{}, false
		}
		visiting[v] = true
		defer delete(visiting, v)
		var addr coreRematAddr
		ok := false
		if v.Def != nil && v.Def.Result == v {
			switch v.Def.Op {
			case core.OpAlloca:
				addr = coreRematAddr{kind: coreRematFrame, alloca: v.Def}
				ok = true
			case core.OpGEP:
				args := v.Def.Args
				if len(args) >= 1 && args[0] != nil && args[0].Type != nil {
					var base coreRematAddr
					baseOK := false
					if args[0].Kind == core.VGlobal && args[0].Global != nil {
						base = coreRematAddr{kind: coreRematGlobal, global: args[0].Global, offset: args[0].Offset}
						baseOK = true
					} else if args[0].Kind == core.VReg || args[0].Kind == core.VParam {
						base, baseOK = resolve(args[0])
					}
					if baseOK {
						if off, err := core.GEPByteOffset(g.ti, args[0].Type, args[1:]); err == nil {
							base.offset += off
							addr = base
							ok = true
						}
					}
				}
			}
		}
		if !ok {
			failed[v] = true
			return coreRematAddr{}, false
		}
		resolved[v] = addr
		return addr, true
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Result == nil || in.Result.Type == nil ||
				!in.Result.Type.IsPtr() || in.Op == core.OpPhi {
				continue
			}
			if a, ok := resolve(in.Result); ok {
				out[in.Result] = a
			}
		}
	}
	return out
}

// rematMem renders the memory operand for a rematerialisable address.
func (g *x64Gen) rematMem(a coreRematAddr) (string, error) {
	switch a.kind {
	case coreRematFrame:
		off, ok := g.objOff[a.alloca]
		if !ok {
			return "", fmt.Errorf("rematerialised alloca has no frame object")
		}
		return g.frameOperand(int64(off) + a.offset), nil
	case coreRematGlobal:
		if a.global == nil {
			return "", fmt.Errorf("rematerialised global value without global")
		}
		label := g.glbRefLabel(a.global)
		if a.offset > 0 {
			return fmt.Sprintf("[rip+%s+%d]", label, a.offset), nil
		}
		if a.offset < 0 {
			return fmt.Sprintf("[rip+%s%d]", label, a.offset), nil
		}
		return "[rip+" + label + "]", nil
	}
	return "", fmt.Errorf("unknown rematerialised address kind")
}

func (g *x64Gen) loadRematAddr(a coreRematAddr, reg string) error {
	mem, err := g.rematMem(a)
	if err != nil {
		return err
	}
	fmt.Fprintf(&g.out, "\tlea %s, %s\n", reg, mem)
	return nil
}

func (g *x64Gen) prepareFrame(fn *core.Function) error {
	g.slots = map[*core.Value]int{}
	g.objOff = map[*core.Instr]int{}
	g.saveSlots = map[string]int{}
	g.useCount = map[*core.Value]int{}
	g.remat = g.buildRematMap(fn)
	defCount := map[*core.Value]int{}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			if in.Result != nil {
				defCount[in.Result]++
				if in.Op == core.OpPhi && len(in.Incoming) > 1 {
					// Each incoming edge spills/copies into the phi destination.
					defCount[in.Result] += len(in.Incoming) - 1
				}
			}
			for _, a := range in.Args {
				if a != nil {
					g.useCount[a]++
				}
			}
			if in.Indirect != nil {
				g.useCount[in.Indirect]++
			}
			for _, inc := range in.Incoming {
				if inc.Value != nil {
					g.useCount[inc.Value]++
				}
			}
		}
	}
	// Calls whose result is immediately returned and used nowhere else can
	// leave their result in rax/xmm0 directly, avoiding result-register moves.
	g.directRet = map[*core.Value]bool{}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for i, in := range b.Instrs {
			if in == nil || in.Op != core.OpRet || len(in.Args) != 1 || in.Args[0] == nil || i == 0 {
				continue
			}
			v := in.Args[0]
			if v.Def == nil || v.Def.Op != core.OpCall || b.Instrs[i-1] != v.Def ||
				g.useCount[v] != 1 || v.Type == nil {
				continue
			}
			if v.Type.IsFloat() || v.Type.IsPtr() || (v.Type.IsInt() && v.Type.Bits >= 32) {
				g.directRet[v] = true
			}
		}
	}
	g.sel = buildX64Selection(fn, g.useCount)
	g.regAlloc = allocateCoreRegisters(fn, g.remat, g.sel.fusedCmp, !g.vectorize)
	used := 0
	g.tempSlot = 0
	// Only values that were not assigned a physical register need frame slots.
	// Pack these spill slots and alloca objects by access density so the
	// hottest frame accesses encode with an 8-bit rbp displacement.
	type frameItem struct {
		v     *core.Value
		in    *core.Instr
		size  int
		align int
		uses  int
	}
	// CFG liveness for spill-slot coalescing. Two scalar spill slots whose
	// live-block sets are disjoint may share storage. Local array allocas
	// remain separate objects.
	liveBlocks := spillValueLiveBlocks(fn)
	var frameItems []frameItem
	for _, v := range fn.Values {
		if v.Kind == core.VReg || v.Kind == core.VParam {
			if g.regAlloc.colorOf(v) != "" {
				continue
			}
			if _, ok := g.remat[v]; ok {
				continue
			}
			frameItems = append(frameItems, frameItem{v: v, size: 8, align: 8, uses: g.useCount[v] + defCount[v]})
		}
	}
	// Caller-saved values that live across calls need a dedicated save slot
	// for the per-call save/restore pairs emitted around each crossing call.
	for _, v := range fn.Values {
		if v == nil || !g.regAlloc.callSpill[v] {
			continue
		}
		frameItems = append(frameItems, frameItem{v: v, size: 8, align: 8, uses: g.useCount[v] + defCount[v]})
	}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in.Op != core.OpAlloca {
				continue
			}
			size, err := g.ti.SizeOf(in.AllocType)
			if err != nil {
				return err
			}
			align, err := g.ti.AlignOf(in.AllocType)
			if err != nil {
				return err
			}
			if in.Align > 0 {
				align = in.Align
			}
			if align < 1 {
				align = 1
			}
			if size < 1 {
				size = 1
			}
			// Scalar locals live in full 8-byte stack slots, matching the
			// historical goc frame layout that inline assembly and pointer
			// swaps rely on (an int slot must not overlap its neighbour).
			if size < 8 && in.AllocType != nil && !in.AllocType.IsArray() && !in.AllocType.IsAggregate() {
				size = 8
			}
			uses := 0
			if in.Result != nil {
				uses = g.useCount[in.Result] + defCount[in.Result]
			}
			frameItems = append(frameItems, frameItem{in: in, size: int(size), align: align, uses: uses})
		}
	}
	slotsOf8 := func(n int) int {
		if n <= 8 {
			return 1
		}
		return (n + 7) / 8
	}
	sort.SliceStable(frameItems, func(i, j int) bool {
		ui := frameItems[i].uses * 8 / slotsOf8(frameItems[i].size)
		uj := frameItems[j].uses * 8 / slotsOf8(frameItems[j].size)
		return ui > uj
	})
	type scalarSlot struct {
		off  int
		live []uint64
	}
	words := (len(fn.Blocks) + 63) / 64
	if words < 1 {
		words = 1
	}
	var scalarSlots []*scalarSlot
	for _, it := range frameItems {
		if it.v != nil && it.size == 8 && it.align <= 8 {
			if live, ok := liveBlocks[it.v]; ok && len(live) == words {
				placed := false
				for _, ss := range scalarSlots {
					conflict := false
					for w := 0; w < words; w++ {
						if live[w]&ss.live[w] != 0 {
							conflict = true
							break
						}
					}
					if !conflict {
						for w := 0; w < words; w++ {
							ss.live[w] |= live[w]
						}
						g.slots[it.v] = ss.off
						placed = true
						break
					}
				}
				if placed {
					continue
				}
				used = roundUpInt(used, 8)
				used += 8
				slot := &scalarSlot{off: -used, live: make([]uint64, words)}
				copy(slot.live, live)
				scalarSlots = append(scalarSlots, slot)
				g.slots[it.v] = slot.off
				continue
			}
		}
		used = roundUpInt(used, it.align)
		used += it.size
		if it.v != nil {
			g.slots[it.v] = -used
		} else {
			g.objOff[it.in] = -used
		}
	}
	// XMM registers are saved in frame slots; callee-saved GPRs are saved
	// with push/pop in the prologue/epilogue (see savedCalleeGPRs).
	for _, x := range g.regAlloc.usedXMM {
		if !coreIsCalleeXMM(x) {
			continue // caller-saved XMM needs no prologue/epilogue spill
		}
		used = roundUpInt(used, 16)
		used += 16
		g.saveSlots[x] = -used
	}
	g.frame = roundUpInt(used, 16)
	if g.frame > 1<<20 {
		return fmt.Errorf("function frame too large: %d", g.frame)
	}
	return nil
}

// spillValueLiveBlocks computes, for every SSA value, the set of basic blocks
// in which it is live (including its definition and use blocks). It is used
// only for conservative stack-slot sharing in prepareFrame.
func spillValueLiveBlocks(fn *core.Function) map[*core.Value][]uint64 {
	if fn == nil || len(fn.Blocks) == 0 {
		return nil
	}
	vals := make([]*core.Value, 0, len(fn.Values)+len(fn.Params))
	id := map[*core.Value]int{}
	add := func(v *core.Value) {
		if v == nil || (v.Kind != core.VReg && v.Kind != core.VParam) {
			return
		}
		if _, ok := id[v]; !ok {
			id[v] = len(vals)
			vals = append(vals, v)
		}
	}
	for _, v := range fn.Values {
		add(v)
	}
	for _, p := range fn.Params {
		add(p)
	}
	n := len(vals)
	nb := len(fn.Blocks)
	if n == 0 || nb == 0 {
		return nil
	}
	wordsV := (n + 63) / 64
	use := make([][]uint64, nb)
	def := make([][]uint64, nb)
	for i := range use {
		use[i] = make([]uint64, wordsV)
		def[i] = make([]uint64, wordsV)
	}
	setBit := func(bits []uint64, i int) {
		if i >= 0 && i>>6 < len(bits) {
			bits[i>>6] |= uint64(1) << uint(i&63)
		}
	}
	bpos := map[*core.Block]int{}
	for i, b := range fn.Blocks {
		if b != nil {
			bpos[b] = i
		}
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			if in.Result != nil {
				if vi, ok := id[in.Result]; ok {
					setBit(def[bi], vi)
				}
			}
			if in.Op == core.OpPhi {
				continue
			}
			for _, a := range in.Args {
				if vi, ok := id[a]; ok {
					setBit(use[bi], vi)
				}
			}
			if vi, ok := id[in.Indirect]; ok {
				setBit(use[bi], vi)
			}
		}
	}
	cfg := core.BuildCFG(fn)
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, s := range cfg.Succs[b] {
			if s == nil {
				continue
			}
			for _, in := range s.Instrs {
				if in == nil || in.Op != core.OpPhi {
					break
				}
				for _, inc := range in.Incoming {
					if inc.Block != b || inc.Value == nil {
						continue
					}
					if vi, ok := id[inc.Value]; ok {
						setBit(use[bi], vi)
					}
				}
			}
		}
	}
	liveIn := make([][]uint64, nb)
	liveOut := make([][]uint64, nb)
	for i := range liveIn {
		liveIn[i] = make([]uint64, wordsV)
		liveOut[i] = make([]uint64, wordsV)
	}
	for iter := 0; iter < n+2; iter++ {
		changed := false
		for bi := nb - 1; bi >= 0; bi-- {
			out := liveOut[bi]
			for w := range out {
				out[w] = 0
			}
			b := fn.Blocks[bi]
			if b == nil {
				continue
			}
			for _, s := range cfg.Succs[b] {
				si, ok := bpos[s]
				if !ok {
					continue
				}
				for w := range out {
					out[w] |= liveIn[si][w]
				}
			}
			in := liveIn[bi]
			for w := 0; w < wordsV; w++ {
				nv := use[bi][w] | (out[w] &^ def[bi][w])
				if nv != in[w] {
					in[w] = nv
					changed = true
				}
			}
		}
		if !changed {
			break
		}
	}
	wordsB := (nb + 63) / 64
	res := make(map[*core.Value][]uint64, n)
	for _, v := range vals {
		res[v] = make([]uint64, wordsB)
	}
	mark := func(v *core.Value, bi int) {
		if v == nil || bi < 0 || bi >= nb {
			return
		}
		if bits, ok := res[v]; ok {
			bits[bi>>6] |= uint64(1) << uint(bi&63)
		}
	}
	markBits := func(bits []uint64, bi int) {
		for vi, v := range vals {
			if bits[vi>>6]&(uint64(1)<<uint(vi&63)) != 0 {
				mark(v, bi)
			}
		}
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		markBits(use[bi], bi)
		markBits(def[bi], bi)
		markBits(liveIn[bi], bi)
		markBits(liveOut[bi], bi)
		for _, in := range b.Instrs {
			if in == nil || in.Op != core.OpPhi {
				continue
			}
			for _, inc := range in.Incoming {
				mark(inc.Value, bi)
			}
		}
	}
	return res
}

func isCalleeSavedGPR(r string) bool {
	switch r {
	case "rbx", "rsi", "rdi", "r12", "r13", "r14", "r15":
		return true
	}
	return false
}

// frameOperand renders a frame-local byte offset as an rbp-relative operand.
func (g *x64Gen) frameOperand(off int64) string {
	return fmt.Sprintf("[rbp%d]", off)
}

// incomingOperand renders the ABI home/stack-argument area.
func (g *x64Gen) incomingOperand(k int) string {
	return fmt.Sprintf("[rbp+%d]", k)
}

// callSlotOperand renders an outgoing-call area slot relative to rsp.
func (g *x64Gen) callSlotOperand(slot int) string {
	return fmt.Sprintf("[rsp+%d]", slot)
}

// savedCalleeGPRs returns the callee-saved GPRs used by the allocator in a
// stable order suitable for push/pop save sequences.
func (g *x64Gen) savedCalleeGPRs() []string {
	var out []string
	if g == nil || g.regAlloc == nil {
		return out
	}
	for _, r := range g.regAlloc.usedGPR {
		if isCalleeSavedGPR(r) {
			out = append(out, r)
		}
	}
	return out
}

func (g *x64Gen) slotOf(v *core.Value) (int, error) {
	off, ok := g.slots[v]
	if !ok {
		return 0, fmt.Errorf("value %s has no stack slot", v)
	}
	return off, nil
}

// emitLoadImm materialises a 64-bit integer constant in reg using the
// shortest x86-64 encoding available: xor r32,r32 for zero (when flags are not
// live), mov r32,imm32 for values whose upper 32 bits are zero, and movabs
// otherwise. Writing a 32-bit register zero-extends into the full 64-bit
// register, so the result is identical for all non-negative <= 0xffffffff
// values (including the low-word-only representation of 32-bit integers).
func (g *x64Gen) emitLoadImm(reg string, val uint64) {
	if strings.HasPrefix(reg, "xmm") {
		fmt.Fprintf(&g.out, "\tmov %s, %d\n", reg, int64(val))
		return
	}
	r32 := gpr32Name(reg)
	if val == 0 {
		if g.flagsLive {
			fmt.Fprintf(&g.out, "\tmov %s, 0\n", r32)
		} else {
			fmt.Fprintf(&g.out, "\txor %s, %s\n", r32, r32)
		}
		return
	}
	if val <= math.MaxUint32 {
		fmt.Fprintf(&g.out, "\tmov %s, %d\n", r32, val)
		return
	}
	fmt.Fprintf(&g.out, "\tmov %s, %d\n", reg, int64(val))
}

// coreIntConstBits returns the canonical 64-bit register value for an integer
// constant: 32-bit integers keep only their low 32 bits (the backend's
// low-word-only representation, zero-extended here), narrower signed values
// are sign-extended and narrower unsigned values zero-extended, matching
// canon().
func coreIntConstBits(v *core.Value) uint64 {
	bits := 64
	signed := true
	if v.Type != nil && v.Type.IsInt() {
		bits = v.Type.Bits
		signed = v.Type.Signed
	}
	raw := uint64(v.Int)
	switch bits {
	case 1:
		return raw & 1
	case 8:
		if signed {
			return uint64(int64(int8(raw)))
		}
		return raw & 0xff
	case 16:
		if signed {
			return uint64(int64(int16(raw)))
		}
		return raw & 0xffff
	case 32:
		return uint64(uint32(raw))
	}
	return raw
}

func (g *x64Gen) loadVal(v *core.Value, reg string) error {
	if v == nil {
		return fmt.Errorf("nil operand")
	}
	switch v.Kind {
	case core.VReg, core.VParam:
		if c := g.regAlloc.colorOf(v); c != "" {
			if v.Type != nil && v.Type.IsFloat() {
				// Raw-bit transfer from the allocated XMM register (used by
				// variadic ABI duplication and int/float bitcasts).
				if c != reg {
					fmt.Fprintf(&g.out, "\tmovq %s, %s\n", reg, c)
				}
				return nil
			}
			if c != reg {
				fmt.Fprintf(&g.out, "\tmov %s, %s\n", reg, c)
			}
			return nil
		}
		if a, ok := g.remat[v]; ok {
			return g.loadRematAddr(a, reg)
		}
		off, err := g.slotOf(v)
		if err != nil {
			return err
		}
		fmt.Fprintf(&g.out, "\tmov %s, %s\n", reg, g.frameOperand(int64(off)))
	case core.VConstInt:
		g.emitLoadImm(reg, coreIntConstBits(v))
	case core.VConstFloat:
		if v.Type != nil && v.Type.Bits == 32 {
			g.emitLoadImm(reg, uint64(math.Float32bits(float32(v.Float))))
		} else {
			g.emitLoadImm(reg, math.Float64bits(v.Float))
		}
	case core.VConstNull:
		g.emitLoadImm(reg, 0)
	case core.VGlobal:
		if v.Global == nil {
			return fmt.Errorf("global value without global")
		}
		label := g.glbRefLabel(v.Global)
		if v.Offset > 0 {
			label = fmt.Sprintf("%s+%d", label, v.Offset)
		} else if v.Offset < 0 {
			label = fmt.Sprintf("%s%d", label, v.Offset)
		}
		fmt.Fprintf(&g.out, "\tlea %s, [rip+%s]\n", reg, label)
	case core.VFunc:
		if v.Func != nil && v.Func.External && v.Func.ImportLibrary != "" {
			// Imported DLL function address: read the pointer from its IAT slot.
			// goa resolves the IAT:name fixup to the import address table entry
			// in both a PE executable and an object carrying the import hint.
			fmt.Fprintf(&g.out, "\tmov %s, [rip+IAT:%s]\n", reg, g.fnLabel(v.Func.Name))
			return nil
		}
		label, err := g.funcAddrLabel(v.Func)
		if err != nil {
			return err
		}
		fmt.Fprintf(&g.out, "\tlea %s, [rip+%s]\n", reg, label)
	default:
		return fmt.Errorf("unsupported value kind %d", v.Kind)
	}
	return nil
}

func (g *x64Gen) funcAddrLabel(fn *core.Function) (string, error) {
	if fn == nil {
		return "", fmt.Errorf("function address without function")
	}
	if fn.External && (!g.relocatable || fn.ImportLibrary != "") {
		return "", fmt.Errorf("address of external function @%s is not implemented in core x64 backend", fn.Name)
	}
	return g.fnLabel(fn.Name), nil
}

// funcValueLabel resolves the label a data pointer initialized to fn should
// reference. Imported DLL functions use their emitted IAT thunk; bare externs
// in a relocatable object are resolved by the linker.
func (g *x64Gen) funcValueLabel(fn *core.Function) (string, error) {
	if fn == nil {
		return "", fmt.Errorf("function address without function")
	}
	if fn.External {
		if fn.ImportLibrary != "" {
			label, ok := g.iatThunks[fn]
			if !ok {
				return "", fmt.Errorf("internal: missing IAT thunk for @%s", fn.Name)
			}
			return label, nil
		}
		if !g.relocatable {
			return "", fmt.Errorf("address of external function @%s is not implemented in core x64 backend", fn.Name)
		}
		return g.fnLabel(fn.Name), nil
	}
	return g.fnLabel(fn.Name), nil
}

// dataPointerLabel resolves a pointer-valued constant stored in global data:
// either a function address (including an imported DLL thunk) or the address
// of another global object. goa's dq symbol operand emits the matching PE/COFF
// 64-bit pointer relocation.
func (g *x64Gen) dataPointerLabel(v *core.Value) (string, error) {
	if v == nil {
		return "", fmt.Errorf("nil data pointer initializer")
	}
	switch v.Kind {
	case core.VFunc:
		return g.funcValueLabel(v.Func)
	case core.VGlobal:
		if v.Global == nil {
			return "", fmt.Errorf("global address initializer without global")
		}
		label := g.glbRefLabel(v.Global)
		if v.Offset != 0 {
			if v.Offset < 0 {
				return "", fmt.Errorf("negative global address offset %d", v.Offset)
			}
			return fmt.Sprintf("%s+%d", label, v.Offset), nil
		}
		return label, nil
	default:
		return "", fmt.Errorf("data pointer initializer kind %d is not relocatable", v.Kind)
	}
}

func (g *x64Gen) storeResult(in *core.Instr, reg string) error {
	if in.Result == nil {
		return nil
	}
	if _, ok := g.remat[in.Result]; ok {
		return nil
	}
	if c := g.regAlloc.colorOf(in.Result); c != "" {
		if in.Result.Type != nil && in.Result.Type.IsFloat() {
			// Raw bits from GPR (bitcast int->float path) into allocated XMM.
			fmt.Fprintf(&g.out, "\tmovq %s, %s\n", c, reg)
			return nil
		}
		if c != reg {
			fmt.Fprintf(&g.out, "\tmov %s, %s\n", c, reg)
		}
		return nil
	}
	off, err := g.slotOf(in.Result)
	if err != nil {
		return err
	}
	fmt.Fprintf(&g.out, "\tmov %s, %s\n", g.frameOperand(int64(off)), reg)
	return nil
}

func (g *x64Gen) loadFloat(v *core.Value, xmm string) error {
	if v == nil || v.Type == nil || !v.Type.IsFloat() {
		return fmt.Errorf("float operand has non-float type")
	}
	switch v.Kind {
	case core.VReg, core.VParam:
		if c := g.regAlloc.colorOf(v); c != "" {
			if c != xmm {
				if v.Type.Bits == 32 {
					fmt.Fprintf(&g.out, "\tmovss %s, %s\n", xmm, c)
				} else {
					fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", xmm, c)
				}
			}
			return nil
		}
		off, err := g.slotOf(v)
		if err != nil {
			return err
		}
		if v.Type.Bits == 32 {
			fmt.Fprintf(&g.out, "\tmovss %s, %s\n", xmm, g.frameOperand(int64(off)))
		} else {
			fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", xmm, g.frameOperand(int64(off)))
		}
	case core.VConstFloat:
		if v.Type.Bits == 32 {
			bits := math.Float32bits(float32(v.Float))
			if bits == 0 {
				fmt.Fprintf(&g.out, "\txorpd %s, %s\n", xmm, xmm)
				return nil
			}
			label := g.internF32Const(bits)
			fmt.Fprintf(&g.out, "\tmovss %s, [rip+%s]\n", xmm, label)
		} else {
			bits := math.Float64bits(v.Float)
			if bits == 0 {
				fmt.Fprintf(&g.out, "\txorpd %s, %s\n", xmm, xmm)
				return nil
			}
			label := g.internF64Const(bits)
			fmt.Fprintf(&g.out, "\tmovsd %s, [rip+%s]\n", xmm, label)
		}
	default:
		return fmt.Errorf("value %s is not a float value", v)
	}
	return nil
}

func (g *x64Gen) storeResultFloat(in *core.Instr, xmm string) error {
	if in.Result == nil {
		return nil
	}
	if c := g.regAlloc.colorOf(in.Result); c != "" {
		if c != xmm {
			if in.Result.Type.Bits == 32 {
				fmt.Fprintf(&g.out, "\tmovss %s, %s\n", c, xmm)
			} else {
				fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", c, xmm)
			}
		}
		return nil
	}
	off, err := g.slotOf(in.Result)
	if err != nil {
		return err
	}
	if in.Result.Type.Bits == 32 {
		fmt.Fprintf(&g.out, "\tmovss %s, %s\n", g.frameOperand(int64(off)), xmm)
	} else {
		fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", g.frameOperand(int64(off)), xmm)
	}
	return nil
}

func (g *x64Gen) storeFloatValueTo(in *core.Instr, mem, xmm string) error {
	if len(in.Args) != 2 {
		return fmt.Errorf("store malformed")
	}
	t := in.Args[1].Type
	if t.Bits == 32 {
		fmt.Fprintf(&g.out, "\tmovss %s, %s\n", mem, xmm)
	} else {
		fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", mem, xmm)
	}
	return nil
}

func (g *x64Gen) immOperand(v *core.Value) (int64, bool) {
	if v == nil {
		return 0, false
	}
	if v.Kind == core.VConstNull {
		return 0, true
	}
	if v.Kind == core.VConstInt && v.Int >= math.MinInt32 && v.Int <= math.MaxInt32 {
		return v.Int, true
	}
	return 0, false
}

// memAddress renders a memory operand for a pointer value directly when it is
// a global symbol or an allocated GPR, avoiding a scratch copy into rcx.
func (g *x64Gen) memAddress(v *core.Value, scratch string) (string, error) {
	if v == nil {
		return "", fmt.Errorf("nil memory address")
	}
	if v.Kind == core.VGlobal && v.Global != nil {
		label := g.glbRefLabel(v.Global)
		if v.Offset != 0 {
			if v.Offset > 0 {
				label = fmt.Sprintf("%s+%d", label, v.Offset)
			} else {
				label = fmt.Sprintf("%s%d", label, v.Offset)
			}
		}
		return "[rip+" + label + "]", nil
	}
	if a, ok := g.remat[v]; ok {
		return g.rematMem(a)
	}
	if loc, ok, err := g.valueLoc(v); err != nil {
		return "", err
	} else if ok && loc.kind == coreLocGPR {
		return "[" + loc.name + "]", nil
	}
	if err := g.loadVal(v, scratch); err != nil {
		return "", err
	}
	return "[" + scratch + "]", nil
}

// canon extends/truncates the low bits of rax to the canonical 64-bit
// representation of narrow (<32-bit) integers: signed values sign-extended,
// unsigned values zero-extended. 32-bit integers use a low-word-only
// representation (high 32 bits ignored) and 64-bit values are already full
// width, so this is only needed for narrower integer types.
func (g *x64Gen) canon(t *core.Type) {
	if t == nil || !t.IsInt() {
		return
	}
	switch t.Bits {
	case 1:
		g.out.WriteString("\tand eax, 1\n")
	case 8:
		if t.Signed {
			g.out.WriteString("\tmovsx rax, al\n")
		} else {
			g.out.WriteString("\tmovzx eax, al\n")
		}
	case 16:
		if t.Signed {
			g.out.WriteString("\tmovsx rax, ax\n")
		} else {
			g.out.WriteString("\tmovzx eax, ax\n")
		}
	case 32:
		if t.Signed {
			g.out.WriteString("\tmovsxd rax, eax\n")
		} else {
			g.out.WriteString("\tmov eax, eax\n")
		}
	}
}

func (g *x64Gen) emitFunction(fn *core.Function) error {
	if err := g.prepareFrame(fn); err != nil {
		return fmt.Errorf("func @%s: %w", fn.Name, err)
	}
	if fn.Type != nil && fn.Type.Ret != nil && fn.Type.Ret.IsAggregate() {
		return fmt.Errorf("func @%s: aggregate return values are not implemented in M2", fn.Name)
	}
	for _, p := range fn.Params {
		if p.Type != nil && p.Type.IsAggregate() {
			return fmt.Errorf("func @%s: aggregate parameters are not implemented in M2", fn.Name)
		}
	}
	g.curFn = fn
	g.vecPlans = map[vecEdge]*vecLoopPlan{}
	if g.vectorize {
		for _, pre := range fn.Blocks {
			if pre == nil || len(pre.Instrs) == 0 {
				continue
			}
			preTerm := pre.Instrs[len(pre.Instrs)-1]
			if preTerm == nil {
				continue
			}
			var targets []*core.Block
			switch preTerm.Op {
			case core.OpBr:
				targets = append(targets, preTerm.Target)
			case core.OpCondBr:
				targets = append(targets, preTerm.True, preTerm.False)
			}
			for _, h := range targets {
				if h == nil || len(h.Instrs) == 0 {
					continue
				}
				hTerm := h.Instrs[len(h.Instrs)-1]
				if hTerm == nil || hTerm.Op != core.OpCondBr || hTerm.True == nil {
					continue
				}
				key := vecEdge{pre: pre, header: h}
				if _, exists := g.vecPlans[key]; exists {
					continue
				}
				if plan := g.matchVecLoop(fn, h, hTerm.True, pre, g.useCount); plan != nil {
					g.vecPlans[key] = plan
				}
			}
		}
	}
	g.fnPrefix = asmIdent(fn.Name)
	fmt.Fprintf(&g.out, "%s:\n", g.fnLabel(fn.Name))
	hasCall, hasAsmOrVa := false, false
	g.callArea = 0
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			switch in.Op {
			case core.OpCall:
				hasCall = true
				stackArgs := len(in.Args) - 4
				if stackArgs < 0 {
					stackArgs = 0
				}
				if ca := roundUpInt(32+8*stackArgs, 16); ca > g.callArea {
					g.callArea = ca
				}
			case core.OpInlineAsm, core.OpVaStart:
				hasAsmOrVa = true
			}
		}
	}
	frameless := g.frame == 0 && !(fn.Type != nil && fn.Type.Variadic) &&
		len(fn.Params) <= 4 && !hasAsmOrVa
	g.frameless = frameless
	g.fnHasCall = hasCall
	g.savedGPRs = g.savedCalleeGPRs()
	g.pushRBPAlign = false
	// Callee-saved GPRs are saved with push/pop (1 byte each) instead of
	// frame stores. For frameless functions there is no rbp frame, so stack
	// alignment before calls is maintained by the push parity; when a call is
	// present and the GPR push count is even, push rbp as an alignment pad.
	if frameless {
		for _, r := range g.savedGPRs {
			fmt.Fprintf(&g.out, "\tpush %s\n", r)
		}
		if hasCall && len(g.savedGPRs)%2 == 0 {
			g.out.WriteString("\tpush rbp\n")
			g.pushRBPAlign = true
		}
		if g.callArea > 0 {
			g.emitStackAlloc(g.callArea)
		}
	} else {
		g.out.WriteString("\tpush rbp\n\tmov rbp, rsp\n")
		frameAlloc := g.frame
		if len(g.savedGPRs)%2 == 1 {
			frameAlloc += 8
		}
		g.emitStackAlloc(frameAlloc)
		for _, r := range g.savedGPRs {
			fmt.Fprintf(&g.out, "\tpush %s\n", r)
		}
		if g.callArea > 0 {
			g.emitStackAlloc(g.callArea)
		}
	}
	// Save nonvolatile XMM registers in frame slots before loading parameters.
	for _, x := range g.regAlloc.usedXMM {
		if !coreIsCalleeXMM(x) {
			continue
		}
		fmt.Fprintf(&g.out, "\tmovdqa %s, %s\n", g.frameOperand(int64(g.saveSlots[x])), x)
	}
	argRegs := []string{"rcx", "rdx", "r8", "r9"}
	xmmArgRegs := []string{"xmm0", "xmm1", "xmm2", "xmm3"}
	variadic := fn.Type != nil && fn.Type.Variadic
	if variadic {
		// Variadic ABI: spill all incoming register args into the contiguous
		// home space [rbp+16+8*i] (stack args continue at [rbp+48]). va_start
		// points into this array and fixed parameters reload from it.
		for i, reg := range argRegs {
			fmt.Fprintf(&g.out, "\tmov [rbp+%d], %s\n", 16+8*i, reg)
		}
		for i, p := range fn.Params {
			src := 16 + 8*i
			c := g.regAlloc.colorOf(p)
			if c != "" {
				if p.Type != nil && p.Type.IsFloat() {
					if p.Type.Bits == 32 {
						fmt.Fprintf(&g.out, "\tmovss %s, [rbp+%d]\n", c, src)
					} else {
						fmt.Fprintf(&g.out, "\tmovsd %s, [rbp+%d]\n", c, src)
					}
				} else {
					fmt.Fprintf(&g.out, "\tmov %s, [rbp+%d]\n", c, src)
				}
				continue
			}
			off := g.slots[p]
			fmt.Fprintf(&g.out, "\tmov rax, [rbp+%d]\n\tmov [rbp%d], rax\n", src, off)
		}
	} else {
		for i, p := range fn.Params {
			c := g.regAlloc.colorOf(p)
			isFloat := p.Type != nil && p.Type.IsFloat()
			if i < len(argRegs) {
				if isFloat {
					if c != "" {
						if p.Type.Bits == 32 {
							fmt.Fprintf(&g.out, "\tmovss %s, %s\n", c, xmmArgRegs[i])
						} else {
							fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", c, xmmArgRegs[i])
						}
					} else {
						off := g.slots[p]
						if p.Type.Bits == 32 {
							fmt.Fprintf(&g.out, "\tmovss %s, %s\n", g.frameOperand(int64(off)), xmmArgRegs[i])
						} else {
							fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", g.frameOperand(int64(off)), xmmArgRegs[i])
						}
					}
				} else if c != "" {
					fmt.Fprintf(&g.out, "\tmov %s, %s\n", c, argRegs[i])
				} else {
					off := g.slots[p]
					fmt.Fprintf(&g.out, "\tmov %s, %s\n", g.frameOperand(int64(off)), argRegs[i])
				}
				continue
			}
			src := 48 + 8*(i-4)
			if isFloat && c != "" {
				if p.Type.Bits == 32 {
					fmt.Fprintf(&g.out, "\tmovss %s, %s\n", c, g.incomingOperand(src))
				} else {
					fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", c, g.incomingOperand(src))
				}
			} else if c != "" {
				fmt.Fprintf(&g.out, "\tmov %s, %s\n", c, g.incomingOperand(src))
			} else {
				off := g.slots[p]
				fmt.Fprintf(&g.out, "\tmov rax, %s\n\tmov %s, rax\n", g.incomingOperand(src), g.frameOperand(int64(off)))
			}
		}
	}
	for i, b := range fn.Blocks {
		g.nextBlock = nil
		if i+1 < len(fn.Blocks) {
			g.nextBlock = fn.Blocks[i+1]
		}
		if err := g.emitBlock(fn, b); err != nil {
			return fmt.Errorf("func @%s block %s: %w", fn.Name, b.Name, err)
		}
	}
	g.nextBlock = nil
	g.out.WriteString("\n")
	return nil
}

func (g *x64Gen) isNextBlock(b *core.Block) bool {
	return b != nil && g.nextBlock == b
}

// emitStackAlloc reserves frame bytes below rsp. Frames of at least one page
// are probed one page at a time (reading each new page without modifying it)
// so Windows moves the stack guard page instead of the first slot write
// faulting past an uncommitted page.
func (g *x64Gen) emitStackAlloc(frame int) {
	if frame <= 0 {
		return
	}
	if frame < 4096 {
		fmt.Fprintf(&g.out, "\tsub rsp, %d\n", frame)
		return
	}
	loop := g.nextLabel("probe")
	done := g.nextLabel("probed")
	fmt.Fprintf(&g.out, "\tmov rax, %d\n", frame)
	fmt.Fprintf(&g.out, "%s:\n", loop)
	g.out.WriteString("\tsub rsp, 4096\n")
	g.out.WriteString("\tmov r11, [rsp]\n")
	g.out.WriteString("\tsub rax, 4096\n")
	g.out.WriteString("\tcmp rax, 4096\n")
	fmt.Fprintf(&g.out, "\tja %s\n", loop)
	g.out.WriteString("\ttest rax, rax\n")
	fmt.Fprintf(&g.out, "\tjz %s\n", done)
	g.out.WriteString("\tsub rsp, rax\n")
	g.out.WriteString("\tmov r11, [rsp]\n")
	fmt.Fprintf(&g.out, "%s:\n", done)
}

func (g *x64Gen) blockLabel(fn *core.Function, b *core.Block) string {
	return fmt.Sprintf(".L%s_b%d", g.fnPrefix, b.Index)
}

// gpr32Name maps a 64-bit GPR name to its 32-bit low-word name, including the
// fixed scratch registers rax/rcx/rdx that are not in gpr32Names.
func gpr32Name(r64 string) string {
	switch r64 {
	case "rax":
		return "eax"
	case "rcx":
		return "ecx"
	case "rdx":
		return "edx"
	case "rsp":
		return "esp"
	case "rbp":
		return "ebp"
	}
	if r, ok := gpr32Names[r64]; ok {
		return r
	}
	return r64
}

// emitCmpRegImm compares reg against imm; zero is encoded as test reg,reg,
// which sets the same ZF/SF/CF/OF flags in one byte less.
func (g *x64Gen) emitCmpRegImm(reg string, imm int64) {
	if imm == 0 {
		fmt.Fprintf(&g.out, "\ttest %s, %s\n", reg, reg)
		return
	}
	fmt.Fprintf(&g.out, "\tcmp %s, %d\n", reg, imm)
}

func (g *x64Gen) emitCmpRegImmW(reg string, imm int64, width32 bool) {
	if width32 {
		reg = gpr32Name(reg)
	}
	g.emitCmpRegImm(reg, imm)
}

func (g *x64Gen) fusedICmpForTerm(b *core.Block, in *core.Instr) *core.Instr {
	if b == nil || in == nil || in.Op != core.OpCondBr {
		return nil
	}
	cmp := g.selectedCmp(in)
	if cmp == nil || cmp.Op != core.OpICmp {
		return nil
	}
	return cmp
}

func (g *x64Gen) fusedFCmpForTerm(b *core.Block, in *core.Instr) *core.Instr {
	if b == nil || in == nil || in.Op != core.OpCondBr {
		return nil
	}
	cmp := g.selectedCmp(in)
	if cmp == nil || cmp.Op != core.OpFCmp {
		return nil
	}
	return cmp
}

func (g *x64Gen) emitBlock(fn *core.Function, b *core.Block) error {
	fmt.Fprintf(&g.out, "%s:\n", g.blockLabel(fn, b))
	var fused *core.Instr
	if len(b.Instrs) > 0 {
		last := b.Instrs[len(b.Instrs)-1]
		fused = g.fusedICmpForTerm(b, last)
		if fused == nil {
			fused = g.fusedFCmpForTerm(b, last)
		}
	}
	skipSelectCmp := map[*core.Instr]bool{}
	for _, in := range b.Instrs {
		if in != nil && in.Op == core.OpSelect {
			if cmp := g.icmpForSelect(b, in); cmp != nil {
				skipSelectCmp[cmp] = true
			}
		}
	}
	for _, in := range b.Instrs {
		if in.Op == core.OpPhi {
			continue // phis are materialized on incoming edges
		}
		if in == fused {
			continue // emitted as part of the fused conditional branch
		}
		if skipSelectCmp[in] {
			continue // emitted as part of the fused select
		}
		if err := g.emitInstr(fn, b, in); err != nil {
			return err
		}
	}
	return nil
}

func (g *x64Gen) blockStartsWithPhi(b *core.Block) bool {
	if b == nil || len(b.Instrs) == 0 {
		return false
	}
	return b.Instrs[0].Op == core.OpPhi
}

func (g *x64Gen) emitFusedICmpCondBr(fn *core.Function, b *core.Block, term, cmp *core.Instr) error {
	if err := g.emitCmpFlags(cmp.Args[0], cmp.Args[1]); err != nil {
		return err
	}
	var jcc string
	switch cmp.Pred {
	case core.CmpEq:
		jcc = "je"
	case core.CmpNe:
		jcc = "jne"
	case core.CmpSlt:
		jcc = "jl"
	case core.CmpSle:
		jcc = "jle"
	case core.CmpSgt:
		jcc = "jg"
	case core.CmpSge:
		jcc = "jge"
	case core.CmpUlt:
		jcc = "jb"
	case core.CmpUle:
		jcc = "jbe"
	case core.CmpUgt:
		jcc = "ja"
	case core.CmpUge:
		jcc = "jae"
	default:
		return fmt.Errorf("unsupported integer predicate %s", cmp.Pred)
	}
	return g.emitFusedJccBranch(fn, b, term, jcc)
}

// emitFusedJccBranch emits the conditional branch for a compare already
// materialised in flags, jumping to term.True on jcc and term.False otherwise,
// including phi-edge copies on the selected edge.
func (g *x64Gen) emitFusedJccBranch(fn *core.Function, b *core.Block, term *core.Instr, jcc string) error {
	truePhi := g.blockStartsWithPhi(term.True)
	falsePhi := g.blockStartsWithPhi(term.False)
	trueNext := g.isNextBlock(term.True)
	falseNext := g.isNextBlock(term.False)
	trueLbl := g.blockLabel(fn, term.True)
	falseLbl := g.blockLabel(fn, term.False)
	if !truePhi && !falsePhi {
		switch {
		case trueNext && falseNext:
			return nil
		case trueNext:
			fmt.Fprintf(&g.out, "\t%s %s\n", invertJcc(jcc), falseLbl)
		case falseNext:
			fmt.Fprintf(&g.out, "\t%s %s\n", jcc, trueLbl)
		default:
			fmt.Fprintf(&g.out, "\t%s %s\n", jcc, trueLbl)
			fmt.Fprintf(&g.out, "\tjmp %s\n", falseLbl)
		}
		return nil
	}
	if !truePhi {
		// True edge needs no copies: branch straight there; false edge should
		// run its phi copies on the fall-through path.
		fmt.Fprintf(&g.out, "\t%s %s\n", jcc, trueLbl)
		if err := g.emitEdgeCopiesAndVec(b, term.False); err != nil {
			return err
		}
		if !falseNext {
			fmt.Fprintf(&g.out, "\tjmp %s\n", falseLbl)
		}
		return nil
	}
	if !falsePhi {
		fmt.Fprintf(&g.out, "\t%s %s\n", invertJcc(jcc), falseLbl)
		if err := g.emitEdgeCopiesAndVec(b, term.True); err != nil {
			return err
		}
		if !trueNext {
			fmt.Fprintf(&g.out, "\tjmp %s\n", trueLbl)
		}
		return nil
	}
	edgeLbl := g.nextLabel("ct")
	fmt.Fprintf(&g.out, "\t%s %s\n", jcc, edgeLbl)
	if err := g.emitEdgeCopiesAndVec(b, term.False); err != nil {
		return err
	}
	fmt.Fprintf(&g.out, "\tjmp %s\n", falseLbl)
	fmt.Fprintf(&g.out, "%s:\n", edgeLbl)
	if err := g.emitEdgeCopiesAndVec(b, term.True); err != nil {
		return err
	}
	if !trueNext {
		fmt.Fprintf(&g.out, "\tjmp %s\n", trueLbl)
	}
	return nil
}

// emitFusedFCmpCondBr emits ucomiss/ucomisd plus a direct branch instead of
// materialising the comparison into a 0/1 register and testing it again.
func (g *x64Gen) emitFusedFCmpCondBr(fn *core.Function, b *core.Block, term, cmp *core.Instr) error {
	t := cmp.Args[0].Type
	if t == nil || !t.IsFloat() || !t.Equal(cmp.Args[1].Type) {
		return fmt.Errorf("fcmp needs two matching float operands")
	}
	aR := g.xmmColorOf(cmp.Args[0])
	bR := g.xmmColorOf(cmp.Args[1])
	switch {
	case aR != "" && bR != "":
	case aR != "":
		scratch := "xmm0"
		if aR == "xmm0" {
			scratch = "xmm5"
		}
		if err := g.loadFloat(cmp.Args[1], scratch); err != nil {
			return err
		}
		bR = scratch
	case bR != "":
		scratch := "xmm0"
		if bR == "xmm0" {
			scratch = "xmm5"
		}
		if err := g.loadFloat(cmp.Args[0], scratch); err != nil {
			return err
		}
		aR = scratch
	default:
		if err := g.loadFloat(cmp.Args[0], "xmm0"); err != nil {
			return err
		}
		if err := g.loadFloat(cmp.Args[1], "xmm5"); err != nil {
			return err
		}
		aR, bR = "xmm0", "xmm5"
	}
	op := "ucomisd"
	if t.Bits == 32 {
		op = "ucomiss"
	}
	fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, aR, bR)
	var jcc string
	needPF := false
	switch cmp.Pred {
	case core.CmpOeq, core.CmpEq:
		jcc, needPF = "je", true
	case core.CmpOne, core.CmpNe:
		jcc, needPF = "jne", true
	case core.CmpOlt:
		jcc, needPF = "jb", true
	case core.CmpOle:
		jcc, needPF = "jbe", true
	case core.CmpOgt:
		jcc = "ja"
	case core.CmpOge:
		jcc = "jae"
	default:
		return fmt.Errorf("unsupported float predicate %s", cmp.Pred)
	}
	if !needPF {
		return g.emitFusedJccBranch(fn, b, term, jcc)
	}
	// NaN compare semantics: for != (One/Ne) unordered is true, so PF=1 must
	// branch to the true target; ordered predicates (Oeq/Olt/Ole) reject
	// unordered and send PF=1 to false.
	unorderedTrue := cmp.Pred == core.CmpOne || cmp.Pred == core.CmpNe
	truePhi := g.blockStartsWithPhi(term.True)
	falsePhi := g.blockStartsWithPhi(term.False)
	trueNext := g.isNextBlock(term.True)
	falseNext := g.isNextBlock(term.False)
	trueLbl := g.blockLabel(fn, term.True)
	falseLbl := g.blockLabel(fn, term.False)
	if !truePhi && !falsePhi {
		switch {
		case trueNext && falseNext:
			return nil
		case trueNext && unorderedTrue:
			fmt.Fprintf(&g.out, "\tjp %s\n", trueLbl)
			fmt.Fprintf(&g.out, "\tje %s\n", falseLbl)
		case falseNext && unorderedTrue:
			fmt.Fprintf(&g.out, "\tjp %s\n", trueLbl)
			fmt.Fprintf(&g.out, "\tjne %s\n", trueLbl)
		case unorderedTrue:
			fmt.Fprintf(&g.out, "\tjp %s\n", trueLbl)
			fmt.Fprintf(&g.out, "\tjne %s\n", trueLbl)
			fmt.Fprintf(&g.out, "\tjmp %s\n", falseLbl)
		case trueNext:
			fmt.Fprintf(&g.out, "\tjp %s\n", falseLbl)
			fmt.Fprintf(&g.out, "\t%s %s\n", invertJcc(jcc), falseLbl)
		case falseNext:
			fmt.Fprintf(&g.out, "\tjp %s\n", falseLbl)
			fmt.Fprintf(&g.out, "\t%s %s\n", jcc, trueLbl)
		default:
			fmt.Fprintf(&g.out, "\tjp %s\n", falseLbl)
			fmt.Fprintf(&g.out, "\t%s %s\n", jcc, trueLbl)
			fmt.Fprintf(&g.out, "\tjmp %s\n", falseLbl)
		}
		return nil
	}
	falseEdge := g.nextLabel("fc")
	trueEdge := g.nextLabel("ft")
	if unorderedTrue {
		fmt.Fprintf(&g.out, "\tjp %s\n", trueEdge)
		fmt.Fprintf(&g.out, "\tjne %s\n", trueEdge)
	} else {
		fmt.Fprintf(&g.out, "\tjp %s\n", falseEdge)
		fmt.Fprintf(&g.out, "\t%s %s\n", jcc, trueEdge)
	}
	fmt.Fprintf(&g.out, "%s:\n", falseEdge)
	if err := g.emitEdgeCopiesAndVec(b, term.False); err != nil {
		return err
	}
	fmt.Fprintf(&g.out, "\tjmp %s\n", falseLbl)
	fmt.Fprintf(&g.out, "%s:\n", trueEdge)
	if err := g.emitEdgeCopiesAndVec(b, term.True); err != nil {
		return err
	}
	if !trueNext {
		fmt.Fprintf(&g.out, "\tjmp %s\n", trueLbl)
	}
	return nil
}

func invertJcc(cc string) string {
	switch cc {
	case "je":
		return "jne"
	case "jne":
		return "je"
	case "jl":
		return "jge"
	case "jle":
		return "jg"
	case "jg":
		return "jle"
	case "jge":
		return "jl"
	case "jb":
		return "jae"
	case "jbe":
		return "ja"
	case "ja":
		return "jbe"
	case "jae":
		return "jb"
	}
	return cc
}

func (g *x64Gen) emitInstr(fn *core.Function, b *core.Block, in *core.Instr) error {
	switch in.Op {
	case core.OpAdd, core.OpSub, core.OpMul, core.OpUDiv, core.OpSDiv, core.OpURem, core.OpSRem,
		core.OpShl, core.OpLShr, core.OpAShr, core.OpAnd, core.OpOr, core.OpXor:
		return g.emitBinary(in)
	case core.OpFAdd, core.OpFSub, core.OpFMul, core.OpFDiv:
		return g.emitFloatBinary(in)
	case core.OpICmp:
		return g.emitICmp(in)
	case core.OpFCmp:
		return g.emitFCmp(in)
	case core.OpTrunc, core.OpZExt, core.OpSExt, core.OpPtrToInt, core.OpIntToPtr, core.OpBitCast,
		core.OpSIToFP, core.OpUIToFP, core.OpFPToSI, core.OpFPToUI, core.OpFPExt, core.OpFPTrunc:
		return g.emitCast(in)
	case core.OpAlloca:
		if in.Result != nil {
			if _, ok := g.remat[in.Result]; ok {
				return nil
			}
		}
		off, ok := g.objOff[in]
		if !ok {
			return fmt.Errorf("alloca has no frame object")
		}
		fmt.Fprintf(&g.out, "\tlea rax, %s\n", g.frameOperand(int64(off)))
		return g.storeResult(in, "rax")
	case core.OpVaStart:
		if g.curFn == nil || g.curFn.Type == nil || !g.curFn.Type.Variadic {
			return fmt.Errorf("va_start is only valid in a variadic function")
		}
		// First variadic slot follows all fixed core parameters (including a
		// hidden sret pointer if present) in the contiguous home/stack area.
		fmt.Fprintf(&g.out, "\tlea rax, [rbp+%d]\n", 16+8*len(g.curFn.Params))
		return g.storeResult(in, "rax")
	case core.OpInlineAsm:
		return g.emitInlineAsm(in)
	case core.OpLoad:
		return g.emitLoad(in)
	case core.OpStore:
		return g.emitStore(in)
	case core.OpGEP:
		return g.emitGEP(in)
	case core.OpSelect:
		return g.emitSelect(b, in)
	case core.OpCall:
		return g.emitCall(in)
	case core.OpBr:
		if err := g.emitEdgeCopiesAndVec(b, in.Target); err != nil {
			return err
		}
		if !g.isNextBlock(in.Target) {
			fmt.Fprintf(&g.out, "\tjmp %s\n", g.blockLabel(fn, in.Target))
		}
		return nil
	case core.OpCondBr:
		if cmp := g.fusedICmpForTerm(b, in); cmp != nil {
			return g.emitFusedICmpCondBr(fn, b, in, cmp)
		}
		if cmp := g.fusedFCmpForTerm(b, in); cmp != nil {
			return g.emitFusedFCmpCondBr(fn, b, in, cmp)
		}
		if c := g.regAlloc.colorOf(in.Args[0]); c != "" && gpr32Names[c] != "" {
			fmt.Fprintf(&g.out, "\ttest %s, %s\n", c, c)
		} else {
			if err := g.loadVal(in.Args[0], "rax"); err != nil {
				return err
			}
			g.out.WriteString("\ttest rax, rax\n")
		}
		truePhi := g.blockStartsWithPhi(in.True)
		falsePhi := g.blockStartsWithPhi(in.False)
		trueNext := g.isNextBlock(in.True)
		falseNext := g.isNextBlock(in.False)
		trueLbl := g.blockLabel(fn, in.True)
		falseLbl := g.blockLabel(fn, in.False)
		if !truePhi && !falsePhi {
			switch {
			case trueNext && falseNext:
				return nil
			case trueNext:
				fmt.Fprintf(&g.out, "\tjz %s\n", falseLbl)
			case falseNext:
				fmt.Fprintf(&g.out, "\tjnz %s\n", trueLbl)
			default:
				fmt.Fprintf(&g.out, "\tjz %s\n",
					falseLbl)
				fmt.Fprintf(&g.out, "\tjmp %s\n", trueLbl)
			}
			return nil
		}
		if !truePhi {
			// True edge needs no copies: branch straight there; the false edge
			// runs its phi copies on the fall-through path.
			fmt.Fprintf(&g.out, "\tjnz %s\n", trueLbl)
			if err := g.emitEdgeCopiesAndVec(b, in.False); err != nil {
				return err
			}
			if !falseNext {
				fmt.Fprintf(&g.out, "\tjmp %s\n", falseLbl)
			}
			return nil
		}
		if !falsePhi {
			fmt.Fprintf(&g.out, "\tjz %s\n", falseLbl)
			if err := g.emitEdgeCopiesAndVec(b, in.True); err != nil {
				return err
			}
			if !trueNext {
				fmt.Fprintf(&g.out, "\tjmp %s\n", trueLbl)
			}
			return nil
		}
		falseEdge := g.nextLabel("cf")
		fmt.Fprintf(&g.out, "\tjz %s\n", falseEdge)
		if err := g.emitEdgeCopiesAndVec(b, in.True); err != nil {
			return err
		}
		fmt.Fprintf(&g.out, "\tjmp %s\n", trueLbl)
		fmt.Fprintf(&g.out, "%s:\n", falseEdge)
		if err := g.emitEdgeCopiesAndVec(b, in.False); err != nil {
			return err
		}
		if !falseNext {
			fmt.Fprintf(&g.out, "\tjmp %s\n", falseLbl)
		}
		return nil
	case core.OpSwitch:
		return g.emitSwitch(fn, b, in)
	case core.OpRet:
		return g.emitRet(fn, in)
	case core.OpUnreachable:
		g.out.WriteString("\tud2\n")
		return nil
	}
	return fmt.Errorf("unsupported opcode %s", in.Op)
}

var gpr32Names = map[string]string{
	"rbx": "ebx", "rsi": "esi", "rdi": "edi",
	"r8": "r8d", "r9": "r9d", "r10": "r10d", "r11": "r11d",
	"r12": "r12d", "r13": "r13d", "r14": "r14d", "r15": "r15d",
}
var gpr16Names = map[string]string{
	"rbx": "bx", "rsi": "si", "rdi": "di",
	"r8": "r8w", "r9": "r9w", "r10": "r10w", "r11": "r11w",
	"r12": "r12w", "r13": "r13w", "r14": "r14w", "r15": "r15w",
}
var gpr8Names = map[string]string{
	"rbx": "bl", "rsi": "sil", "rdi": "dil",
	"r8": "r8b", "r9": "r9b", "r10": "r10b", "r11": "r11b",
	"r12": "r12b", "r13": "r13b", "r14": "r14b", "r15": "r15b",
}

// canonReg canonicalizes the low bits of an allocated GPR in place to the
// canonical 64-bit representation of integer type t.
func (g *x64Gen) canonReg(t *core.Type, r64 string) {
	if t == nil || !t.IsInt() {
		return
	}
	if r64 == "rax" {
		g.canon(t)
		return
	}
	r32, ok32 := gpr32Names[r64]
	r16, ok16 := gpr16Names[r64]
	r8, ok8 := gpr8Names[r64]
	if !ok32 || !ok16 || !ok8 {
		return
	}
	switch t.Bits {
	case 1:
		fmt.Fprintf(&g.out, "\tand %s, 1\n", r32)
	case 8:
		if t.Signed {
			fmt.Fprintf(&g.out, "\tmovsx %s, %s\n", r64, r8)
		} else {
			fmt.Fprintf(&g.out, "\tmovzx %s, %s\n", r32, r8)
		}
	case 16:
		if t.Signed {
			fmt.Fprintf(&g.out, "\tmovsx %s, %s\n", r64, r16)
		} else {
			fmt.Fprintf(&g.out, "\tmovzx %s, %s\n", r32, r16)
		}
	case 32:
		if t.Signed {
			fmt.Fprintf(&g.out, "\tmovsxd %s, %s\n", r64, r32)
		} else {
			fmt.Fprintf(&g.out, "\tmov %s, %s\n", r32, r32)
		}
	}
}

func gprNameForWidth(r64 string, bits int) string {
	if bits == 64 {
		return r64
	}
	if r64 == "rax" {
		switch bits {
		case 32:
			return "eax"
		case 16:
			return "ax"
		case 8, 1:
			return "al"
		}
	}
	switch bits {
	case 32:
		if r, ok := gpr32Names[r64]; ok {
			return r
		}
	case 16:
		if r, ok := gpr16Names[r64]; ok {
			return r
		}
	case 8, 1:
		if r, ok := gpr8Names[r64]; ok {
			return r
		}
	}
	return r64
}

func (g *x64Gen) emitBinary(in *core.Instr) error {
	if len(in.Args) != 2 || in.Result == nil {
		return fmt.Errorf("binary %s malformed", in.Op)
	}
	// Direct-destination integer ALU: compute in the result's allocated GPR
	// instead of materializing in rax and copying the result out. Common loop
	// increments become `add rN, 1; movsxd rN, rNd`.
	if in.Result.Type != nil && in.Result.Type.IsInt() {
		if dst := g.regAlloc.colorOf(in.Result); dst != "" && gpr32Names[dst] != "" {
			if in.Op == core.OpShl || in.Op == core.OpLShr || in.Op == core.OpAShr {
				op := "shl"
				if in.Op == core.OpLShr {
					op = "shr"
				} else if in.Op == core.OpAShr {
					op = "sar"
				}
				shiftDst := gprNameForWidth(dst, in.Result.Type.Bits)
				if imm, ok := g.immOperand(in.Args[1]); ok && imm >= 0 && imm <= 63 {
					if err := g.loadVal(in.Args[0], dst); err != nil {
						return err
					}
					fmt.Fprintf(&g.out, "\t%s %s, %d\n", op, shiftDst, imm)
				} else {
					// Capture a variable shift count before the destination
					// register is overwritten by the value operand.
					if err := g.loadVal(in.Args[1], "rcx"); err != nil {
						return err
					}
					if err := g.loadVal(in.Args[0], dst); err != nil {
						return err
					}
					fmt.Fprintf(&g.out, "\t%s %s, cl\n", op, shiftDst)
				}
				if in.Result.Type.Bits != 32 {
					g.canonReg(in.Result.Type, dst)
				}
				return nil
			}
			var alu string
			switch in.Op {
			case core.OpAdd:
				alu = "add"
			case core.OpSub:
				alu = "sub"
			case core.OpMul:
				alu = "imul"
			case core.OpAnd:
				alu = "and"
			case core.OpOr:
				alu = "or"
			case core.OpXor:
				alu = "xor"
			}
			if alu != "" {
				// Use a 32-bit operation for i32/u32 results: it computes
				// the same low 32 bits, is one byte shorter without REX.W,
				// and zero-extends the destination so unsigned results need
				// no extra canonicalization.
				alu32 := in.Result.Type.Bits == 32
				dstOp := dst
				raxOp := "rax"
				if alu32 {
					if r32, ok := gpr32Names[dst]; ok {
						dstOp = r32
					}
					raxOp = "eax"
				}
				opReg := func(r string) string {
					if alu32 {
						if r32, ok := gpr32Names[r]; ok {
							return r32
						}
					}
					return r
				}
				imm0, hasImm0 := g.immOperand(in.Args[0])
				imm1, hasImm1 := g.immOperand(in.Args[1])
				r0 := g.gprOf(in.Args[0])
				r1 := g.gprOf(in.Args[1])
				commutative := in.Op != core.OpSub
				if r1 == dst && commutative {
					// dst already holds the second operand. For commutative
					// ops keep it as the accumulator and combine the first
					// operand directly, avoiding capture/restore moves.
					if r0 == dst {
						fmt.Fprintf(&g.out, "\t%s %s, %s\n", alu, dstOp, dstOp)
					} else if hasImm0 {
						fmt.Fprintf(&g.out, "\t%s %s, %d\n", alu, dstOp, imm0)
					} else if r0 != "" {
						fmt.Fprintf(&g.out, "\t%s %s, %s\n", alu, dstOp, opReg(r0))
					} else {
						if err := g.loadVal(in.Args[0], "rax"); err != nil {
							return err
						}
						fmt.Fprintf(&g.out, "\t%s %s, %s\n", alu, dstOp, raxOp)
					}
				} else if in.Op == core.OpSub && r1 == dst {
					if r0 == dst {
						// Both operands are the same value (dst holds it):
						// x - x == 0.
						fmt.Fprintf(&g.out, "\txor %s, %s\n", dstOp, dstOp)
					} else {
						// dst holds the subtrahend: x - dst == -dst + x.
						fmt.Fprintf(&g.out, "\tneg %s\n", dstOp)
						switch {
						case hasImm0 && imm0 == 0:
							// The negation is already the result.
						case hasImm0:
							fmt.Fprintf(&g.out, "\tadd %s, %d\n", dstOp, imm0)
						case r0 != "":
							fmt.Fprintf(&g.out, "\tadd %s, %s\n", dstOp, opReg(r0))
						default:
							if err := g.loadVal(in.Args[0], "rax"); err != nil {
								return err
							}
							fmt.Fprintf(&g.out, "\tadd %s, %s\n", dstOp, raxOp)
						}
					}
				} else {
					// Start the accumulator with the first operand.
					if r0 != dst {
						if err := g.loadVal(in.Args[0], dst); err != nil {
							return err
						}
					}
					switch {
					case hasImm1:
						fmt.Fprintf(&g.out, "\t%s %s, %d\n", alu, dstOp, imm1)
					case r1 != "":
						fmt.Fprintf(&g.out, "\t%s %s, %s\n", alu, dstOp, opReg(r1))
					default:
						if err := g.loadVal(in.Args[1], "rax"); err != nil {
							return err
						}
						fmt.Fprintf(&g.out, "\t%s %s, %s\n", alu, dstOp, raxOp)
					}
				}
				if in.Result.Type.Bits != 32 {
					g.canonReg(in.Result.Type, dst)
				}
				return nil
			}
		}
	}
	imm, hasImm := g.immOperand(in.Args[1])
	var immOp string
	if hasImm {
		switch in.Op {
		case core.OpAdd:
			immOp = "add"
		case core.OpSub:
			immOp = "sub"
		case core.OpMul:
			immOp = "imul"
		case core.OpAnd:
			immOp = "and"
		case core.OpOr:
			immOp = "or"
		case core.OpXor:
			immOp = "xor"
		case core.OpShl:
			immOp = "shl"
		case core.OpLShr:
			immOp = "shr"
		case core.OpAShr:
			immOp = "sar"
		}
		if immOp == "shl" || immOp == "shr" || immOp == "sar" {
			if imm < 0 || imm > 63 {
				immOp = ""
			}
		}
	}
	shiftReg := gprNameForWidth("rax", in.Result.Type.Bits)
	if immOp != "" {
		if err := g.loadVal(in.Args[0], "rax"); err != nil {
			return err
		}
		reg := "rax"
		if immOp == "shl" || immOp == "shr" || immOp == "sar" {
			reg = shiftReg
		}
		fmt.Fprintf(&g.out, "\t%s %s, %d\n", immOp, reg, imm)
		if !(in.Result.Type.IsInt() && in.Result.Type.Bits == 32) {
			g.canon(in.Result.Type)
		}
		return g.storeResult(in, "rax")
	}
	if err := g.loadVal(in.Args[0], "rax"); err != nil {
		return err
	}
	if err := g.loadVal(in.Args[1], "rcx"); err != nil {
		return err
	}
	width32 := in.Result.Type.IsInt() && in.Result.Type.Bits == 32
	switch in.Op {
	case core.OpAdd:
		g.out.WriteString("\tadd rax, rcx\n")
	case core.OpSub:
		g.out.WriteString("\tsub rax, rcx\n")
	case core.OpMul:
		g.out.WriteString("\timul rax, rcx\n")
	case core.OpUDiv, core.OpURem:
		if width32 {
			g.out.WriteString("\txor edx, edx\n\tdiv ecx\n")
			if in.Op == core.OpURem {
				g.out.WriteString("\tmov eax, edx\n")
			}
		} else {
			g.out.WriteString("\txor edx, edx\n\tdiv rcx\n")
			if in.Op == core.OpURem {
				g.out.WriteString("\tmov rax, rdx\n")
			}
		}
	case core.OpSDiv, core.OpSRem:
		if width32 {
			g.out.WriteString("\tcdq\n\tidiv ecx\n")
			if in.Op == core.OpSRem {
				g.out.WriteString("\tmov eax, edx\n")
			}
		} else {
			g.out.WriteString("\tcqo\n\tidiv rcx\n")
			if in.Op == core.OpSRem {
				g.out.WriteString("\tmov rax, rdx\n")
			}
		}
	case core.OpShl:
		fmt.Fprintf(&g.out, "\tshl %s, cl\n", shiftReg)
	case core.OpLShr:
		fmt.Fprintf(&g.out, "\tshr %s, cl\n", shiftReg)
	case core.OpAShr:
		fmt.Fprintf(&g.out, "\tsar %s, cl\n", shiftReg)
	case core.OpAnd:
		g.out.WriteString("\tand rax, rcx\n")
	case core.OpOr:
		g.out.WriteString("\tor rax, rcx\n")
	case core.OpXor:
		g.out.WriteString("\txor rax, rcx\n")
	}
	if !width32 {
		g.canon(in.Result.Type)
	}
	return g.storeResult(in, "rax")
}

// xmmColorOf returns the allocator-assigned XMM register for v, or "".
func (g *x64Gen) xmmColorOf(v *core.Value) string {
	if v == nil || v.Type == nil || !v.Type.IsFloat() {
		return ""
	}
	if c := g.regAlloc.colorOf(v); c != "" && (strings.HasPrefix(c, "xmm") || c == "xmm0") {
		return c
	}
	return ""
}

func (g *x64Gen) emitFloatBinary(in *core.Instr) error {
	if len(in.Args) != 2 || in.Result == nil || !in.Result.Type.IsFloat() {
		return fmt.Errorf("float binary %s malformed", in.Op)
	}
	dst := g.xmmColorOf(in.Result)
	if dst == "" {
		dst = "xmm0"
	}
	scratch := "xmm0"
	if dst == "xmm0" {
		scratch = "xmm5"
	}
	suf := "sd"
	if in.Result.Type.Bits == 32 {
		suf = "ss"
	}
	var op string
	commutative := false
	switch in.Op {
	case core.OpFAdd:
		op = "add" + suf
		commutative = true
	case core.OpFSub:
		op = "sub" + suf
	case core.OpFMul:
		op = "mul" + suf
		commutative = true
	case core.OpFDiv:
		op = "div" + suf
	default:
		return fmt.Errorf("unsupported float op %s", in.Op)
	}
	aR := g.xmmColorOf(in.Args[0])
	bR := g.xmmColorOf(in.Args[1])
	move := func(d, s string) {
		if d != s {
			fmt.Fprintf(&g.out, "\tmov%s %s, %s\n", suf, d, s)
		}
	}
	switch {
	case aR == dst && bR == dst:
		fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, dst, dst)
		return g.storeResultFloat(in, dst)
	case aR != "" && bR != "":
		if dst == aR {
			fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, dst, bR)
		} else if dst == bR {
			if commutative {
				fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, dst, aR)
			} else {
				move(scratch, bR)
				move(dst, aR)
				fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, dst, scratch)
			}
		} else {
			move(dst, aR)
			fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, dst, bR)
		}
	case aR != "":
		// lhs already in an XMM register, rhs needs a load.
		if bR == "" {
			if aR == dst {
				if err := g.loadFloat(in.Args[1], scratch); err != nil {
					return err
				}
				fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, dst, scratch)
			} else {
				if err := g.loadFloat(in.Args[1], scratch); err != nil {
					return err
				}
				move(dst, aR)
				fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, dst, scratch)
			}
		}
	case bR != "":
		// rhs already in an XMM register, lhs needs a load.
		if commutative {
			if err := g.loadFloat(in.Args[0], scratch); err != nil {
				return err
			}
			if dst == bR {
				fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, dst, scratch)
			} else {
				move(dst, bR)
				fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, dst, scratch)
			}
		} else if dst == bR {
			move(scratch, bR)
			if err := g.loadFloat(in.Args[0], dst); err != nil {
				return err
			}
			fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, dst, scratch)
		} else {
			if err := g.loadFloat(in.Args[0], dst); err != nil {
				return err
			}
			fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, dst, bR)
		}
	default:
		if err := g.loadFloat(in.Args[0], dst); err != nil {
			return err
		}
		if err := g.loadFloat(in.Args[1], scratch); err != nil {
			return err
		}
		fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, dst, scratch)
	}
	return g.storeResultFloat(in, dst)
}

func (g *x64Gen) emitFCmp(in *core.Instr) error {
	if len(in.Args) != 2 || in.Result == nil {
		return fmt.Errorf("fcmp malformed")
	}
	t := in.Args[0].Type
	if t == nil || !t.IsFloat() || !t.Equal(in.Args[1].Type) {
		return fmt.Errorf("fcmp needs two matching float operands")
	}
	aR := g.xmmColorOf(in.Args[0])
	bR := g.xmmColorOf(in.Args[1])
	switch {
	case aR != "" && bR != "":
	case aR != "":
		scratch := "xmm0"
		if aR == "xmm0" {
			scratch = "xmm5"
		}
		if err := g.loadFloat(in.Args[1], scratch); err != nil {
			return err
		}
		bR = scratch
	case bR != "":
		scratch := "xmm0"
		if bR == "xmm0" {
			scratch = "xmm5"
		}
		if err := g.loadFloat(in.Args[0], scratch); err != nil {
			return err
		}
		aR = scratch
	default:
		if err := g.loadFloat(in.Args[0], "xmm0"); err != nil {
			return err
		}
		if err := g.loadFloat(in.Args[1], "xmm5"); err != nil {
			return err
		}
		aR, bR = "xmm0", "xmm5"
	}
	cmp := "ucomisd"
	if t.Bits == 32 {
		cmp = "ucomiss"
	}
	fmt.Fprintf(&g.out, "\t%s %s, %s\n", cmp, aR, bR)
	switch in.Pred {
	case core.CmpOeq, core.CmpEq:
		// Ordered equal: ZF=1 and PF=0.
		g.out.WriteString("\tsete al\n\tsetnp cl\n\tand al, cl\n")
	case core.CmpOne, core.CmpNe:
		// C != is true when unordered or not equal.
		g.out.WriteString("\tsetne al\n\tsetp cl\n\tor al, cl\n")
	case core.CmpOlt:
		g.out.WriteString("\tsetb al\n\tsetnp cl\n\tand al, cl\n")
	case core.CmpOle:
		g.out.WriteString("\tsetbe al\n\tsetnp cl\n\tand al, cl\n")
	case core.CmpOgt:
		g.out.WriteString("\tseta al\n")
	case core.CmpOge:
		g.out.WriteString("\tsetae al\n")
	default:
		return fmt.Errorf("unsupported float predicate %s", in.Pred)
	}
	g.out.WriteString("\tmovzx eax, al\n")
	return g.storeResult(in, "rax")
}

func (g *x64Gen) gprOf(v *core.Value) string {
	if loc, ok, err := g.valueLoc(v); err == nil && ok && loc.kind == coreLocGPR {
		return loc.name
	}
	return ""
}

func (g *x64Gen) emitICmp(in *core.Instr) error {
	if len(in.Args) != 2 || in.Result == nil {
		return fmt.Errorf("icmp malformed")
	}
	if err := g.emitCmpFlags(in.Args[0], in.Args[1]); err != nil {
		return err
	}
	var setcc string
	switch in.Pred {
	case core.CmpEq:
		setcc = "sete"
	case core.CmpNe:
		setcc = "setne"
	case core.CmpSlt:
		setcc = "setl"
	case core.CmpSle:
		setcc = "setle"
	case core.CmpSgt:
		setcc = "setg"
	case core.CmpSge:
		setcc = "setge"
	case core.CmpUlt:
		setcc = "setb"
	case core.CmpUle:
		setcc = "setbe"
	case core.CmpUgt:
		setcc = "seta"
	case core.CmpUge:
		setcc = "setae"
	default:
		return fmt.Errorf("unsupported integer predicate %s", in.Pred)
	}
	fmt.Fprintf(&g.out, "\t%s al\n\tmovzx eax, al\n", setcc)
	return g.storeResult(in, "rax")
}

// zeroExtendLow zero-extends the low srcBits of reg into a full 64-bit value
// (32-bit destination writes also clear the upper 32 bits).
func (g *x64Gen) zeroExtendLow(reg string, srcBits int) bool {
	r32 := gpr32Name(reg)
	switch srcBits {
	case 1:
		fmt.Fprintf(&g.out, "\tand %s, 1\n", r32)
		return true
	case 8:
		fmt.Fprintf(&g.out, "\tmovzx %s, %s\n", r32, gprNameForWidth(reg, 8))
		return true
	case 16:
		fmt.Fprintf(&g.out, "\tmovzx %s, %s\n", r32, gprNameForWidth(reg, 16))
		return true
	case 32:
		fmt.Fprintf(&g.out, "\tmov %s, %s\n", r32, r32)
		return true
	}
	return false
}

// signExtendLow sign-extends the low srcBits of reg to dstBits (32 or 64).
func (g *x64Gen) signExtendLow(reg string, srcBits, dstBits int) bool {
	r32 := gpr32Name(reg)
	switch dstBits {
	case 32:
		switch srcBits {
		case 1:
			fmt.Fprintf(&g.out, "\tshl %s, 31\n\tsar %s, 31\n", r32, r32)
			return true
		case 8:
			fmt.Fprintf(&g.out, "\tmovsx %s, %s\n", r32, gprNameForWidth(reg, 8))
			return true
		case 16:
			fmt.Fprintf(&g.out, "\tmovsx %s, %s\n", r32, gprNameForWidth(reg, 16))
			return true
		case 32:
			return true
		}
	case 64:
		switch srcBits {
		case 1:
			fmt.Fprintf(&g.out, "\tshl %s, 63\n\tsar %s, 63\n", reg, reg)
			return true
		case 8:
			fmt.Fprintf(&g.out, "\tmovsx %s, %s\n", reg, gprNameForWidth(reg, 8))
			return true
		case 16:
			fmt.Fprintf(&g.out, "\tmovsx %s, %s\n", reg, gprNameForWidth(reg, 16))
			return true
		case 32:
			fmt.Fprintf(&g.out, "\tmovsxd %s, %s\n", reg, r32)
			return true
		}
	}
	return false
}

// applyIntCast performs an integer/pointer cast in reg under the backend's
// representation rule: 32-bit integer values carry only meaningful low 32
// bits (high bits are ignored/unspecified), while narrower integers and
// 64-bit/pointer values remain fully extended in 64 bits.
func (g *x64Gen) applyIntCast(in *core.Instr, reg string) error {
	if in == nil || len(in.Args) != 1 || in.Args[0] == nil || in.Result == nil || in.Result.Type == nil {
		return fmt.Errorf("cast malformed")
	}
	srcT := in.Args[0].Type
	dst := in.Result.Type
	switch in.Op {
	case core.OpTrunc:
		if dst.IsInt() && dst.Bits >= 32 {
			return nil
		}
		if dst.IsInt() {
			g.canonReg(dst, reg)
		}
		return nil
	case core.OpZExt:
		if srcT == nil || !srcT.IsInt() {
			return fmt.Errorf("zext source is not an integer")
		}
		// Narrow unsigned values are already zero-extended in their canonical
		// 64-bit form; widening them is the identity.
		if !srcT.Signed && srcT.Bits < 32 {
			return nil
		}
		if !g.zeroExtendLow(reg, srcT.Bits) {
			return fmt.Errorf("zext from width %d is not supported", srcT.Bits)
		}
		return nil
	case core.OpSExt:
		if srcT == nil || !srcT.IsInt() {
			return fmt.Errorf("sext source is not an integer")
		}
		// A signed narrow value is already sign-extended to 64 bits in its
		// canonical form; a wider signed destination has the same value.
		if srcT.Signed && srcT.Bits < 32 && dst.IsInt() && dst.Signed {
			return nil
		}
		switch {
		case dst.IsInt() && dst.Bits == 64:
			if !g.signExtendLow(reg, srcT.Bits, 64) {
				return fmt.Errorf("sext from width %d to 64 is not supported", srcT.Bits)
			}
		case dst.IsInt() && dst.Bits == 32:
			if !g.signExtendLow(reg, srcT.Bits, 32) {
				return fmt.Errorf("sext from width %d to 32 is not supported", srcT.Bits)
			}
		case dst.IsInt() && dst.Bits < 32:
			if !g.signExtendLow(reg, srcT.Bits, 32) {
				return fmt.Errorf("sext from width %d is not supported", srcT.Bits)
			}
			g.canonReg(dst, reg)
		default:
			return fmt.Errorf("sext destination %s is not supported", dst)
		}
		return nil
	case core.OpPtrToInt:
		if dst.IsInt() && dst.Bits < 32 {
			g.canonReg(dst, reg)
		}
		return nil
	case core.OpIntToPtr:
		if srcT != nil && srcT.IsInt() && srcT.Bits == 32 {
			// Legacy goc programs store pointers in `int` variables
			// (int p = malloc(...); int s = "literal";). When the i32 value
			// is directly a pointer-to-int conversion, preserve the full
			// pointer bits instead of truncating them to 32 bits.
			fromPtr := false
			if in.Args != nil && len(in.Args) > 0 && in.Args[0] != nil && in.Args[0].Def != nil &&
				in.Args[0].Def.Op == core.OpPtrToInt {
				fromPtr = true
			}
			if !fromPtr {
				if srcT.Signed {
					fmt.Fprintf(&g.out, "\tmovsxd %s, %s\n", reg, gpr32Name(reg))
				} else {
					fmt.Fprintf(&g.out, "\tmov %s, %s\n", gpr32Name(reg), gpr32Name(reg))
				}
			}
		}
		return nil
	case core.OpBitCast:
		if dst.IsInt() && dst.Bits < 32 {
			g.canonReg(dst, reg)
		}
		return nil
	}
	return fmt.Errorf("unsupported integer cast %s", in.Op)
}

func coreScalarBits(t *core.Type) int {
	if t == nil {
		return 0
	}
	if t.IsPtr() {
		return 64
	}
	if t.IsInt() || t.IsFloat() {
		return t.Bits
	}
	return 0
}

// loadRawBits moves the raw bit pattern of v into a GPR without going through
// a stack slot. XMM values transfer with movq/movd, integer/pointer values use
// the allocator's register or spill slot, and constants materialise directly.
func (g *x64Gen) loadRawBits(v *core.Value, reg string, bits int) error {
	if v == nil {
		return fmt.Errorf("nil raw-bit operand")
	}
	if bits != 32 && bits != 64 {
		return fmt.Errorf("unsupported raw-bit width %d", bits)
	}
	switch v.Kind {
	case core.VReg, core.VParam:
		if c := g.regAlloc.colorOf(v); c != "" {
			if strings.HasPrefix(c, "xmm") {
				if bits == 32 {
					fmt.Fprintf(&g.out, "\tmovd %s, %s\n", gpr32Name(reg), c)
				} else {
					fmt.Fprintf(&g.out, "\tmovq %s, %s\n", reg, c)
				}
			} else if bits == 32 {
				if dst, src := gpr32Name(reg), gpr32Name(c); dst != src {
					fmt.Fprintf(&g.out, "\tmov %s, %s\n", dst, src)
				}
			} else if c != reg {
				fmt.Fprintf(&g.out, "\tmov %s, %s\n", reg, c)
			}
			return nil
		}
		if a, ok := g.remat[v]; ok {
			return g.loadRematAddr(a, reg)
		}
		off, err := g.slotOf(v)
		if err != nil {
			return err
		}
		if bits == 32 {
			fmt.Fprintf(&g.out, "\tmov %s, dword %s\n", gpr32Name(reg), g.frameOperand(int64(off)))
		} else {
			fmt.Fprintf(&g.out, "\tmov %s, %s\n", reg, g.frameOperand(int64(off)))
		}
		return nil
	case core.VConstFloat:
		if bits == 32 {
			g.emitLoadImm(reg, uint64(math.Float32bits(float32(v.Float))))
		} else {
			g.emitLoadImm(reg, math.Float64bits(v.Float))
		}
		return nil
	case core.VConstInt:
		g.emitLoadImm(reg, coreIntConstBits(v))
		return nil
	case core.VConstNull:
		g.emitLoadImm(reg, 0)
		return nil
	case core.VGlobal, core.VFunc:
		return g.loadVal(v, reg)
	}
	return fmt.Errorf("unsupported raw-bit value kind %d", v.Kind)
}

// emitBitCast lowers same-width bit reinterpretation. Float<->GPR transfers
// stay between registers (movq/movd) instead of round-tripping through a stack
// slot or an alloca.
func (g *x64Gen) emitBitCast(in *core.Instr) error {
	if len(in.Args) != 1 || in.Args[0] == nil || in.Result == nil || in.Result.Type == nil {
		return fmt.Errorf("bitcast malformed")
	}
	src := in.Args[0]
	srcT := src.Type
	dstT := in.Result.Type
	if srcT == nil {
		return fmt.Errorf("bitcast source has no type")
	}
	srcFloat := srcT.IsFloat()
	dstFloat := dstT.IsFloat()
	if !srcFloat && !dstFloat {
		// Integer/pointer bitcasts of any width keep the general integer
		// cast path (narrow types are canonicalised by applyIntCast).
		dstReg := "rax"
		if c := g.regAlloc.colorOf(in.Result); c != "" && gpr32Names[c] != "" {
			dstReg = c
		}
		if err := g.loadVal(src, dstReg); err != nil {
			return err
		}
		if err := g.applyIntCast(in, dstReg); err != nil {
			return err
		}
		return g.storeResult(in, dstReg)
	}
	srcBits := coreScalarBits(srcT)
	dstBits := coreScalarBits(dstT)
	if srcBits == 0 || srcBits != dstBits || (srcBits != 32 && srcBits != 64) {
		return fmt.Errorf("unsupported bitcast %s -> %s", srcT, dstT)
	}
	switch {
	case srcFloat && dstFloat:
		sc := g.regAlloc.colorOf(src)
		dc := g.regAlloc.colorOf(in.Result)
		if sc != "" && dc != "" {
			if sc != dc {
				if srcBits == 32 {
					fmt.Fprintf(&g.out, "\tmovss %s, %s\n", dc, sc)
				} else {
					fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", dc, sc)
				}
			}
			return nil
		}
		if err := g.loadFloat(src, "xmm0"); err != nil {
			return err
		}
		return g.storeResultFloat(in, "xmm0")
	case srcFloat && !dstFloat:
		dstReg := "rax"
		if c := g.regAlloc.colorOf(in.Result); c != "" && gpr32Names[c] != "" {
			dstReg = c
		}
		if err := g.loadRawBits(src, dstReg, srcBits); err != nil {
			return err
		}
		if dstT.IsInt() && dstT.Bits < 32 {
			g.canonReg(dstT, dstReg)
		}
		return g.storeResult(in, dstReg)
	default: // integer/pointer -> float
		srcReg := "rax"
		if c := g.regAlloc.colorOf(src); c != "" && gpr32Names[c] != "" {
			srcReg = c
		} else if err := g.loadVal(src, "rax"); err != nil {
			return err
		}
		xmmDst := "xmm0"
		if c := g.regAlloc.colorOf(in.Result); c != "" {
			xmmDst = c
		}
		if dstBits == 32 {
			fmt.Fprintf(&g.out, "\tmovd %s, %s\n", xmmDst, gpr32Name(srcReg))
		} else {
			fmt.Fprintf(&g.out, "\tmovq %s, %s\n", xmmDst, srcReg)
		}
		return g.storeResultFloat(in, xmmDst)
	}
}

func (g *x64Gen) emitCast(in *core.Instr) error {
	if len(in.Args) != 1 || in.Result == nil {
		return fmt.Errorf("cast %s malformed", in.Op)
	}
	src := in.Args[0]
	dst := in.Result.Type
	if in.Op == core.OpBitCast {
		return g.emitBitCast(in)
	}
	switch in.Op {
	case core.OpSIToFP, core.OpUIToFP:
		if err := g.loadVal(src, "rax"); err != nil {
			return err
		}
		xmmDst := g.xmmColorOf(in.Result)
		if xmmDst == "" {
			xmmDst = "xmm0"
		}
		suf := "sd"
		if dst.Bits == 32 {
			suf = "ss"
		}
		if in.Op == core.OpSIToFP {
			if src.Type != nil && src.Type.IsInt() && src.Type.Bits == 32 {
				g.out.WriteString("\tmovsxd rax, eax\n")
			} else {
				g.canon(src.Type)
			}
			fmt.Fprintf(&g.out, "\tcvtsi2%s %s, rax\n", suf, xmmDst)
		} else if src.Type.IsInt() && src.Type.Bits == 64 && !src.Type.Signed {
			// Unsigned 64-bit: convert with the sign-bit halving trick.
			pos := g.nextLabel("uitofp_pos")
			done := g.nextLabel("uitofp_done")
			g.out.WriteString("\ttest rax, rax\n")
			fmt.Fprintf(&g.out, "\tjns %s\n", pos)
			g.out.WriteString("\tmov rcx, rax\n\tand rcx, 1\n\tshr rax, 1\n\tor rax, rcx\n")
			fmt.Fprintf(&g.out, "\tcvtsi2sd %s, rax\n\taddsd %s, %s\n", xmmDst, xmmDst, xmmDst)
			fmt.Fprintf(&g.out, "\tjmp %s\n%s:\n", done, pos)
			fmt.Fprintf(&g.out, "\tcvtsi2sd %s, rax\n", xmmDst)
			fmt.Fprintf(&g.out, "%s:\n", done)
			if dst.Bits == 32 {
				fmt.Fprintf(&g.out, "\tcvtsd2ss %s, %s\n", xmmDst, xmmDst)
			}
		} else {
			// Unsigned widths <= 32 zero-extend into a non-negative int64.
			if src.Type != nil && src.Type.IsInt() && src.Type.Bits == 32 {
				g.out.WriteString("\tmov eax, eax\n")
			} else {
				g.canon(src.Type)
			}
			fmt.Fprintf(&g.out, "\tcvtsi2%s %s, rax\n", suf, xmmDst)
		}
		return g.storeResultFloat(in, xmmDst)
	case core.OpFPToSI, core.OpFPToUI:
		xmmSrc := g.xmmColorOf(src)
		if xmmSrc == "" {
			if err := g.loadFloat(src, "xmm0"); err != nil {
				return err
			}
			xmmSrc = "xmm0"
		}
		dstReg := "rax"
		if c := g.regAlloc.colorOf(in.Result); c != "" && gpr32Names[c] != "" {
			dstReg = c
		}
		if src.Type.Bits == 32 {
			fmt.Fprintf(&g.out, "\tcvttss2si %s, %s\n", dstReg, xmmSrc)
		} else {
			fmt.Fprintf(&g.out, "\tcvttsd2si %s, %s\n", dstReg, xmmSrc)
		}
		g.canonReg(dst, dstReg)
		return g.storeResult(in, dstReg)
	case core.OpFPExt, core.OpFPTrunc:
		xmmSrc := g.xmmColorOf(src)
		if xmmSrc == "" {
			if err := g.loadFloat(src, "xmm0"); err != nil {
				return err
			}
			xmmSrc = "xmm0"
		}
		xmmDst := g.xmmColorOf(in.Result)
		if xmmDst == "" {
			xmmDst = xmmSrc
			if xmmDst != "xmm0" {
				xmmDst = "xmm0"
			}
		}
		if in.Op == core.OpFPExt {
			fmt.Fprintf(&g.out, "\tcvtss2sd %s, %s\n", xmmDst, xmmSrc)
		} else {
			fmt.Fprintf(&g.out, "\tcvtsd2ss %s, %s\n", xmmDst, xmmSrc)
		}
		return g.storeResultFloat(in, xmmDst)
	}
	if dst != nil && (dst.IsInt() || dst.IsPtr()) {
		if reg := g.regAlloc.colorOf(in.Result); reg != "" && gpr32Names[reg] != "" {
			if err := g.loadVal(src, reg); err != nil {
				return err
			}
			if err := g.applyIntCast(in, reg); err != nil {
				return err
			}
			return nil
		}
	}
	if err := g.loadVal(src, "rax"); err != nil {
		return err
	}
	if err := g.applyIntCast(in, "rax"); err != nil {
		return err
	}
	return g.storeResult(in, "rax")
}

func (g *x64Gen) emitLoad(in *core.Instr) error {
	if len(in.Args) != 1 || in.Result == nil {
		return fmt.Errorf("load malformed")
	}
	mem, err := g.memAddress(in.Args[0], "rcx")
	if err != nil {
		return err
	}
	t := in.Result.Type
	// Load directly into an allocated destination register when possible,
	// avoiding a scratch load into rax/xmm0 followed by a register move.
	directLoad := !strings.HasPrefix(mem, "[rip+")
	if t != nil && t.IsFloat() {
		dst := ""
		if c := g.regAlloc.colorOf(in.Result); c != "" && directLoad {
			dst = c
			if t.Bits == 32 {
				fmt.Fprintf(&g.out, "\tmovss %s, %s\n", dst, mem)
			} else {
				fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", dst, mem)
			}
			return nil
		}
	} else if dst := g.regAlloc.colorOf(in.Result); dst != "" && gpr32Names[dst] != "" && directLoad {
		d32 := gpr32Names[dst]
		switch {
		case t.IsPtr() || (t.IsInt() && t.Bits == 64):
			fmt.Fprintf(&g.out, "\tmov %s, %s\n", dst, mem)
		case t.IsInt() && t.Bits == 32:
			fmt.Fprintf(&g.out, "\tmov %s, dword %s\n", d32, mem)
		case t.IsInt() && t.Bits == 16:
			if t.Signed {
				fmt.Fprintf(&g.out, "\tmovsx %s, word %s\n", dst, mem)
			} else {
				fmt.Fprintf(&g.out, "\tmovzx %s, word %s\n", d32, mem)
			}
		case t.IsInt() && t.Bits == 8:
			if t.Signed {
				fmt.Fprintf(&g.out, "\tmovsx %s, byte %s\n", dst, mem)
			} else {
				fmt.Fprintf(&g.out, "\tmovzx %s, byte %s\n", d32, mem)
			}
		case t.IsInt() && t.Bits == 1:
			fmt.Fprintf(&g.out, "\tmovzx %s, byte %s\n\tand %s, 1\n", d32, mem, d32)
		default:
			goto generic
		}
		return nil
	}
generic:
	switch {
	case t.IsPtr() || (t.IsInt() && t.Bits == 64):
		fmt.Fprintf(&g.out, "\tmov rax, %s\n", mem)
	case t.IsInt() && t.Bits == 32:
		fmt.Fprintf(&g.out, "\tmov eax, dword %s\n", mem)
	case t.IsInt() && t.Bits == 16:
		if t.Signed {
			fmt.Fprintf(&g.out, "\tmovsx rax, word %s\n", mem)
		} else {
			fmt.Fprintf(&g.out, "\tmovzx eax, word %s\n", mem)
		}
	case t.IsInt() && t.Bits == 8:
		if t.Signed {
			fmt.Fprintf(&g.out, "\tmovsx rax, byte %s\n", mem)
		} else {
			fmt.Fprintf(&g.out, "\tmovzx eax, byte %s\n", mem)
		}
	case t.IsInt() && t.Bits == 1:
		fmt.Fprintf(&g.out, "\tmovzx eax, byte %s\n\tand eax, 1\n", mem)
	case t.IsFloat() && t.Bits == 32:
		fmt.Fprintf(&g.out, "\tmovss xmm0, %s\n", mem)
		return g.storeResultFloat(in, "xmm0")
	case t.IsFloat() && t.Bits == 64:
		fmt.Fprintf(&g.out, "\tmovsd xmm0, %s\n", mem)
		return g.storeResultFloat(in, "xmm0")
	default:
		return fmt.Errorf("load of type %s is not supported in M2 initial backend", t)
	}
	return g.storeResult(in, "rax")
}

func (g *x64Gen) emitStore(in *core.Instr) error {
	if len(in.Args) != 2 {
		return fmt.Errorf("store malformed")
	}
	t := in.Args[1].Type
	mem, err := g.memAddress(in.Args[0], "rcx")
	if err != nil {
		return err
	}
	if t != nil && t.IsFloat() {
		xmm := "xmm0"
		if c := g.regAlloc.colorOf(in.Args[1]); c != "" {
			xmm = c
		} else if err := g.loadFloat(in.Args[1], xmm); err != nil {
			return err
		}
		return g.storeFloatValueTo(in, mem, xmm)
	}
	// Select a direct memory-immediate store when the constant fits the
	// encoding; this avoids materializing it in a scratch register first.
	if t != nil {
		if imm, width, ok := storeImmediateValue(in.Args[1], t); ok &&
			!(imm == 0 && width >= 4) {
			switch width {
			case 1:
				fmt.Fprintf(&g.out, "\tmov byte %s, %d\n", mem, imm)
			case 2:
				fmt.Fprintf(&g.out, "\tmov word %s, %d\n", mem, imm)
			case 4:
				fmt.Fprintf(&g.out, "\tmov dword %s, %d\n", mem, imm)
			default:
				fmt.Fprintf(&g.out, "\tmov %s, %d\n", mem, imm)
			}
			return nil
		}
	}
	src := ""
	if !strings.HasPrefix(mem, "[rip+") {
		src = g.gprOf(in.Args[1])
	}
	if src == "" {
		if err := g.loadVal(in.Args[1], "rax"); err != nil {
			return err
		}
		src = "rax"
	}
	s64 := src
	s32 := "eax"
	if s64 != "rax" {
		s32 = gpr32Names[s64]
	}
	s16, s8 := "ax", "al"
	if s64 != "rax" {
		s16 = gpr16Names[s64]
		s8 = gpr8Names[s64]
	}
	switch {
	case t.IsPtr() || (t.IsInt() && t.Bits == 64):
		fmt.Fprintf(&g.out, "\tmov %s, %s\n", mem, s64)
	case t.IsInt() && t.Bits == 32:
		fmt.Fprintf(&g.out, "\tmov dword %s, %s\n", mem, s32)
	case t.IsInt() && t.Bits == 16:
		fmt.Fprintf(&g.out, "\tmov word %s, %s\n", mem, s16)
	case t.IsInt() && (t.Bits == 8 || t.Bits == 1):
		fmt.Fprintf(&g.out, "\tmov byte %s, %s\n", mem, s8)
	default:
		return fmt.Errorf("store of type %s is not supported in M2 initial backend", t)
	}
	return nil
}

// storeImmediateValue reports whether v can be written directly to memory as
// an immediate of the stored type, returning the encoded immediate and width.
func storeImmediateValue(v *core.Value, t *core.Type) (int64, int, bool) {
	if v == nil || t == nil {
		return 0, 0, false
	}
	if v.Kind == core.VConstNull {
		if t.IsPtr() {
			return 0, 8, true
		}
		if t.IsInt() && t.Bits >= 32 {
			return 0, t.Bits / 8, true
		}
		return 0, 0, false
	}
	if v.Kind != core.VConstInt || !t.IsInt() {
		return 0, 0, false
	}
	raw := coreIntConstBits(v)
	switch t.Bits {
	case 1, 8:
		return int64(raw & 0xff), 1, true
	case 16:
		return int64(raw & 0xffff), 2, true
	case 32:
		return int64(int32(raw)), 4, true
	case 64:
		// x86-64 mov r/m64, imm32 sign-extends the 32-bit immediate.
		sv := int64(raw)
		if sv != int64(int32(sv)) {
			return 0, 0, false
		}
		return sv, 8, true
	}
	return 0, 0, false
}

func (g *x64Gen) emitGEP(in *core.Instr) error {
	if len(in.Args) < 1 || in.Result == nil {
		return fmt.Errorf("gep malformed")
	}
	if _, ok := g.remat[in.Result]; ok {
		return nil
	}
	base := in.Args[0].Type
	if base == nil || !base.IsPtr() || base.Elem == nil {
		return fmt.Errorf("gep base is not a pointer")
	}
	dst := ""
	if in.Result.Type != nil && in.Result.Type.IsPtr() {
		if c := g.regAlloc.colorOf(in.Result); c != "" && gpr32Names[c] != "" {
			dst = c
		}
	}
	if dst == "" {
		return g.emitGEPGeneric(in, base)
	}
	// Fast path for a single indexed GEP whose result shares the index's
	// register: LEA can read the old index and write the result in place.
	// 32-bit index values need explicit sign/zero extension to 64 bits and
	// therefore go through the generic indexed path below.
	idxIs32 := len(in.Args) > 1 && in.Args[1] != nil && in.Args[1].Type != nil &&
		in.Args[1].Type.IsInt() && in.Args[1].Type.Bits == 32
	if len(in.Args) == 2 && !idxIs32 && in.Args[1].Kind != core.VConstInt && g.gprOf(in.Args[1]) == dst {
		sz, err := g.ti.SizeOf(base.Elem)
		if err != nil {
			return err
		}
		if br := g.gprOf(in.Args[0]); br != "" && br != dst && (sz == 1 || sz == 2 || sz == 4 || sz == 8) {
			if sz == 1 {
				fmt.Fprintf(&g.out, "\tlea %s, [%s+%s]\n", dst, br, dst)
			} else {
				fmt.Fprintf(&g.out, "\tlea %s, [%s+%s*%d]\n", dst, br, dst, sz)
			}
			return nil
		}
		return g.emitGEPGeneric(in, base)
	}
	// Any other live index allocated to dst would be clobbered when the base
	// is loaded; use the rax/rcx generic path in that case.
	for i := 1; i < len(in.Args); i++ {
		if in.Args[i].Kind != core.VConstInt && g.gprOf(in.Args[i]) == dst {
			return g.emitGEPGeneric(in, base)
		}
	}
	if err := g.loadVal(in.Args[0], dst); err != nil {
		return err
	}
	cur := base.Elem
	if len(in.Args) > 1 {
		sz, err := g.ti.SizeOf(cur)
		if err != nil {
			return err
		}
		if err := g.addIndexTo(dst, in.Args[1], sz); err != nil {
			return err
		}
		for i := 2; i < len(in.Args); i++ {
			idx := in.Args[i]
			switch cur.Kind {
			case core.ArrayKind:
				es, err := g.ti.SizeOf(cur.Elem)
				if err != nil {
					return err
				}
				if err := g.addIndexTo(dst, idx, es); err != nil {
					return err
				}
				cur = cur.Elem
			case core.StructKind:
				if idx.Kind != core.VConstInt {
					return fmt.Errorf("gep struct index must be constant")
				}
				if idx.Int < 0 || idx.Int >= int64(len(cur.Fields)) {
					return fmt.Errorf("gep struct index out of range")
				}
				fo, ft, err := g.ti.FieldOffset(cur, int(idx.Int))
				if err != nil {
					return err
				}
				if err := g.addImmTo(dst, fo); err != nil {
					return err
				}
				cur = ft
			default:
				return fmt.Errorf("gep cannot index into %s", cur)
			}
		}
	}
	return nil
}

func (g *x64Gen) emitGEPGeneric(in *core.Instr, base *core.Type) error {
	if err := g.loadVal(in.Args[0], "rax"); err != nil {
		return err
	}
	cur := base.Elem
	if len(in.Args) > 1 {
		sz, err := g.ti.SizeOf(cur)
		if err != nil {
			return err
		}
		if err := g.addIndex("rax", in.Args[1], sz); err != nil {
			return err
		}
		for i := 2; i < len(in.Args); i++ {
			idx := in.Args[i]
			switch cur.Kind {
			case core.ArrayKind:
				es, err := g.ti.SizeOf(cur.Elem)
				if err != nil {
					return err
				}
				if err := g.addIndex("rax", idx, es); err != nil {
					return err
				}
				cur = cur.Elem
			case core.StructKind:
				if idx.Kind != core.VConstInt {
					return fmt.Errorf("gep struct index must be constant")
				}
				if idx.Int < 0 || idx.Int >= int64(len(cur.Fields)) {
					return fmt.Errorf("gep struct index out of range")
				}
				fo, ft, err := g.ti.FieldOffset(cur, int(idx.Int))
				if err != nil {
					return err
				}
				if fo != 0 {
					fmt.Fprintf(&g.out, "\tadd rax, %d\n", fo)
				}
				cur = ft
			default:
				return fmt.Errorf("gep cannot index into %s", cur)
			}
		}
	}
	return g.storeResult(in, "rax")
}

func (g *x64Gen) addImmTo(dst string, off int64) error {
	if off == 0 {
		return nil
	}
	if off >= math.MinInt32 && off <= math.MaxInt32 {
		fmt.Fprintf(&g.out, "\tadd %s, %d\n", dst, off)
		return nil
	}
	fmt.Fprintf(&g.out, "\tmov rcx, %d\n\tadd %s, rcx\n", off, dst)
	return nil
}

// index64 returns a 64-bit register holding a GEP index extended according to
// its signedness. 32-bit integers have only their low half defined, so they
// are explicitly sign/zero-extended before 64-bit address arithmetic.
func (g *x64Gen) index64(idx *core.Value, scratch string) (string, error) {
	if idx == nil {
		return "", fmt.Errorf("nil gep index")
	}
	idxReg := g.gprOf(idx)
	is32 := idx.Type != nil && idx.Type.IsInt() && idx.Type.Bits == 32
	if is32 {
		if idxReg != "" {
			src := gpr32Name(idxReg)
			if idx.Type.Signed {
				fmt.Fprintf(&g.out, "\tmovsxd %s, %s\n", scratch, src)
			} else {
				fmt.Fprintf(&g.out, "\tmov %s, %s\n", gpr32Name(scratch), src)
			}
		} else {
			if err := g.loadVal(idx, scratch); err != nil {
				return "", err
			}
			if idx.Type.Signed {
				fmt.Fprintf(&g.out, "\tmovsxd %s, %s\n", scratch, gpr32Name(scratch))
			} else {
				fmt.Fprintf(&g.out, "\tmov %s, %s\n", gpr32Name(scratch), gpr32Name(scratch))
			}
		}
		return scratch, nil
	}
	if idxReg != "" {
		return idxReg, nil
	}
	if err := g.loadVal(idx, scratch); err != nil {
		return "", err
	}
	return scratch, nil
}

func (g *x64Gen) addIndexTo(dst string, idx *core.Value, size int64) error {
	if idx == nil {
		return fmt.Errorf("nil gep index")
	}
	if idx.Kind == core.VConstInt {
		return g.addImmTo(dst, idx.Int*size)
	}
	idxReg, err := g.index64(idx, "rcx")
	if err != nil {
		return err
	}
	if idxReg == dst {
		return fmt.Errorf("internal: gep index aliases destination %s", dst)
	}
	switch size {
	case 1:
		fmt.Fprintf(&g.out, "\tadd %s, %s\n", dst, idxReg)
	case 2, 4, 8:
		fmt.Fprintf(&g.out, "\tlea %s, [%s+%s*%d]\n", dst, dst, idxReg, size)
	default:
		fmt.Fprintf(&g.out, "\tmov rcx, %s\n\timul rcx, %d\n\tadd %s, rcx\n", idxReg, size, dst)
	}
	return nil
}

func (g *x64Gen) addIndex(baseReg string, idx *core.Value, size int64) error {
	if idx == nil {
		return fmt.Errorf("nil gep index")
	}
	if idx.Kind == core.VConstInt {
		off := idx.Int * size
		if off == 0 {
			return nil
		}
		if off >= math.MinInt32 && off <= math.MaxInt32 {
			fmt.Fprintf(&g.out, "\tadd %s, %d\n", baseReg, off)
			return nil
		}
		fmt.Fprintf(&g.out, "\tmov rcx, %d\n\tadd %s, rcx\n", off, baseReg)
		return nil
	}
	idxReg, err := g.index64(idx, "rcx")
	if err != nil {
		return err
	}
	switch size {
	case 1:
		fmt.Fprintf(&g.out, "\tadd %s, %s\n", baseReg, idxReg)
	case 2, 4, 8:
		fmt.Fprintf(&g.out, "\tlea %s, [%s+%s*%d]\n", baseReg, baseReg, idxReg, size)
	default:
		fmt.Fprintf(&g.out, "\tmov rcx, %s\n\timul rcx, %d\n\tadd %s, rcx\n", idxReg, size, baseReg)
	}
	return nil
}

func (g *x64Gen) icmpForSelect(b *core.Block, in *core.Instr) *core.Instr {
	if b == nil || in == nil || in.Op != core.OpSelect {
		return nil
	}
	cmp := g.selectedCmp(in)
	if cmp == nil || cmp.Op != core.OpICmp {
		return nil
	}
	return cmp
}

func cmpCondSuffix(pred core.CmpPred) (string, bool) {
	switch pred {
	case core.CmpEq:
		return "e", true
	case core.CmpNe:
		return "ne", true
	case core.CmpSlt:
		return "l", true
	case core.CmpSle:
		return "le", true
	case core.CmpSgt:
		return "g", true
	case core.CmpSge:
		return "ge", true
	case core.CmpUlt:
		return "b", true
	case core.CmpUle:
		return "be", true
	case core.CmpUgt:
		return "a", true
	case core.CmpUge:
		return "ae", true
	}
	return "", false
}

// emitCmpFlags writes a cmp for a fused integer comparison. Subsequent mov/lea
// operand loads do not disturb the flags, so a following cmovcc can use them.
func (g *x64Gen) emitCmpFlags(a, b *core.Value) error {
	if a == nil || b == nil {
		return fmt.Errorf("icmp has nil operand")
	}
	width32 := a.Type != nil && a.Type.IsInt() && a.Type.Bits == 32 &&
		b.Type != nil && b.Type.IsInt() && b.Type.Bits == 32
	r0 := g.gprOf(a)
	r1 := g.gprOf(b)
	imm, hasImm := g.immOperand(b)
	if width32 {
		if r0 != "" {
			r0 = gpr32Name(r0)
		}
		if r1 != "" {
			r1 = gpr32Name(r1)
		}
	}
	cmpPair := func(x, y string) {
		if width32 {
			x, y = gpr32Name(x), gpr32Name(y)
		}
		fmt.Fprintf(&g.out, "\tcmp %s, %s\n", x, y)
	}
	switch {
	case r0 != "" && hasImm:
		g.emitCmpRegImmW(r0, imm, width32)
	case r0 != "" && r1 != "":
		cmpPair(r0, r1)
	case r0 != "":
		if err := g.loadVal(b, "rcx"); err != nil {
			return err
		}
		cmpPair(r0, "rcx")
	case hasImm:
		if err := g.loadVal(a, "rax"); err != nil {
			return err
		}
		g.emitCmpRegImmW("rax", imm, width32)
	default:
		if err := g.loadVal(a, "rax"); err != nil {
			return err
		}
		if err := g.loadVal(b, "rcx"); err != nil {
			return err
		}
		cmpPair("rax", "rcx")
	}
	return nil
}

func (g *x64Gen) emitSelect(b *core.Block, in *core.Instr) error {
	if len(in.Args) != 3 || in.Result == nil {
		return fmt.Errorf("select malformed")
	}
	if in.Result.Type.IsFloat() {
		if err := g.loadVal(in.Args[0], "rax"); err != nil {
			return err
		}
		lFalse := g.nextLabel("self")
		lEnd := g.nextLabel("sele")
		g.out.WriteString("\ttest rax, rax\n")
		fmt.Fprintf(&g.out, "\tjz %s\n", lFalse)
		if err := g.loadFloat(in.Args[1], "xmm0"); err != nil {
			return err
		}
		fmt.Fprintf(&g.out, "\tjmp %s\n", lEnd)
		fmt.Fprintf(&g.out, "%s:\n", lFalse)
		if err := g.loadFloat(in.Args[2], "xmm0"); err != nil {
			return err
		}
		fmt.Fprintf(&g.out, "%s:\n", lEnd)
		return g.storeResultFloat(in, "xmm0")
	}
	cc := "ne"
	if cmp := g.icmpForSelect(b, in); cmp != nil {
		suffix, ok := cmpCondSuffix(cmp.Pred)
		if !ok {
			return fmt.Errorf("unsupported integer predicate %s", cmp.Pred)
		}
		if g.sel == nil || g.sel.emitCmp[in] {
			if err := g.emitCmpFlags(cmp.Args[0], cmp.Args[1]); err != nil {
				return err
			}
		}
		cc = suffix
	} else {
		if err := g.loadVal(in.Args[0], "rdx"); err != nil {
			return err
		}
		g.out.WriteString("\ttest rdx, rdx\n")
	}
	dst := "rax"
	if c := g.regAlloc.colorOf(in.Result); c != "" && gpr32Names[c] != "" {
		dst = c
	}
	// mov/lea operand loads preserve the flags; load true first in case it
	// shares the destination register with the final false value.
	prevFlagsLive := g.flagsLive
	g.flagsLive = true
	err := g.loadVal(in.Args[1], "rcx")
	if err == nil {
		err = g.loadVal(in.Args[2], dst)
	}
	g.flagsLive = prevFlagsLive
	if err != nil {
		return err
	}
	fmt.Fprintf(&g.out, "\tcmov%s %s, rcx\n", cc, dst)
	return g.storeResult(in, dst)
}

// storeFloatArgSlot writes a float call argument's raw bits to the outgoing
// stack slot via rax/xmm-free transfer, avoiding an extra XMM round trip.
func (g *x64Gen) storeFloatArgSlot(a *core.Value, slot int) error {
	bits := coreScalarBits(a.Type)
	if bits != 32 && bits != 64 {
		return fmt.Errorf("float argument has unsupported width")
	}
	if err := g.loadRawBits(a, "rax", bits); err != nil {
		return err
	}
	if bits == 32 {
		fmt.Fprintf(&g.out, "\tmov dword %s, eax\n", g.callSlotOperand(slot))
	} else {
		fmt.Fprintf(&g.out, "\tmov %s, rax\n", g.callSlotOperand(slot))
	}
	return nil
}

// loadVariadicFloatArg prepares a variadic float argument in both its XMM
// argument register and the matching GPR slot copy required by the Win64
// home-space va_list convention. Constants materialise once and are copied
// register-to-register instead of emitting the 64-bit immediate twice.
func (g *x64Gen) loadVariadicFloatArg(a *core.Value, xmm, gpr string) error {
	bits := coreScalarBits(a.Type)
	if bits != 32 && bits != 64 {
		return fmt.Errorf("float argument has unsupported width")
	}
	if c := g.regAlloc.colorOf(a); c != "" && strings.HasPrefix(c, "xmm") {
		if bits == 32 {
			fmt.Fprintf(&g.out, "\tmovss %s, %s\n", xmm, c)
			fmt.Fprintf(&g.out, "\tmovd %s, %s\n", gpr32Name(gpr), c)
		} else {
			fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", xmm, c)
			fmt.Fprintf(&g.out, "\tmovq %s, %s\n", gpr, c)
		}
		return nil
	}
	if err := g.loadRawBits(a, gpr, bits); err != nil {
		return err
	}
	if bits == 32 {
		fmt.Fprintf(&g.out, "\tmovd %s, %s\n", xmm, gpr32Name(gpr))
	} else {
		fmt.Fprintf(&g.out, "\tmovq %s, %s\n", xmm, gpr)
	}
	return nil
}

func (g *x64Gen) emitCall(in *core.Instr) error {
	if in.Callee == nil && in.Indirect == nil {
		return fmt.Errorf("call has neither direct nor indirect callee")
	}
	if in.Callee != nil && in.Indirect != nil {
		return fmt.Errorf("call has both direct and indirect callee")
	}
	if in.Callee != nil && in.Callee.External && in.Callee.ImportLibrary == "" && !g.relocatable {
		return fmt.Errorf("external call @%s has no import library; declare it as 'extern ret %s(args), dll;'", in.Callee.Name, in.Callee.Name)
	}
	for _, a := range in.Args {
		if a.Type != nil && a.Type.IsAggregate() {
			return fmt.Errorf("aggregate call arguments are not implemented in M2")
		}
	}
	if in.Result != nil && in.Result.Type.IsAggregate() {
		return fmt.Errorf("aggregate call results are not implemented in M2")
	}
	saves := g.regAlloc.callSaves[in]
	for _, v := range saves {
		c := g.regAlloc.colorOf(v)
		off, ok := g.slots[v]
		if c == "" || !ok {
			return fmt.Errorf("call-saved value has no register/slot")
		}
		mem := g.frameOperand(int64(off))
		if v.Type != nil && v.Type.IsFloat() {
			op := "movsd"
			if v.Type.Bits == 32 {
				op = "movss"
			}
			fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, mem, c)
		} else {
			fmt.Fprintf(&g.out, "\tmov %s, %s\n", mem, c)
		}
	}
	// Evaluate the indirect target into r10 before loading arguments: r10 is
	// not an argument register on Win64 and loadVal never clobbers it.
	if in.Indirect != nil {
		if err := g.loadVal(in.Indirect, "r10"); err != nil {
			return err
		}
	}
	var calleeType *core.Type
	if in.Callee != nil {
		calleeType = in.Callee.Type
	} else if in.Indirect != nil && in.Indirect.Type != nil {
		calleeType = in.Indirect.Type.Elem
	}
	variadic := calleeType != nil && calleeType.Variadic
	// Win64 ABI: argument positions 0..3 use rcx/rdx/r8/r9 for integer or
	// pointer arguments, or xmm0..xmm3 for float/double arguments; arguments
	// from position 4 onward live above the 32-byte home space at
	// [rsp+32+8*(i-4)]. The prologue reserves the maximum outgoing call area
	// once, so individual calls do not adjust rsp.
	argRegs := []string{"rcx", "rdx", "r8", "r9"}
	xmmArgRegs := []string{"xmm0", "xmm1", "xmm2", "xmm3"}
	if variadic {
		// Win64 variadic call (shared by internal variadic functions and
		// imported DLLs): stack args use the normal 8-byte slots (float
		// varargs are promoted to double), register float args go in XMMn and
		// are duplicated bit-for-bit into the matching GP register so the
		// callee can walk the contiguous home-space slot array with its char*
		// va_list cursor.
		for i := 4; i < len(in.Args); i++ {
			a := in.Args[i]
			slot := 32 + 8*(i-4)
			if a.Type != nil && a.Type.IsFloat() {
				if err := g.storeFloatArgSlot(a, slot); err != nil {
					return err
				}
				continue
			}
			if err := g.loadVal(a, "rax"); err != nil {
				return err
			}
			fmt.Fprintf(&g.out, "\tmov %s, rax\n", g.callSlotOperand(slot))
		}
		for i, a := range in.Args {
			if i >= len(argRegs) {
				break
			}
			if a.Type != nil && a.Type.IsFloat() {
				if err := g.loadVariadicFloatArg(a, xmmArgRegs[i], argRegs[i]); err != nil {
					return err
				}
				continue
			}
			if err := g.loadVal(a, argRegs[i]); err != nil {
				return err
			}
		}
	} else {
		// Stack arguments first, using scratch registers rax/xmm4 so they cannot
		// clobber the incoming register-argument slots.
		for i := 4; i < len(in.Args); i++ {
			a := in.Args[i]
			slot := 32 + 8*(i-4)
			if a.Type != nil && a.Type.IsFloat() {
				if err := g.storeFloatArgSlot(a, slot); err != nil {
					return err
				}
				continue
			}
			if err := g.loadVal(a, "rax"); err != nil {
				return err
			}
			fmt.Fprintf(&g.out, "\tmov %s, rax\n", g.callSlotOperand(slot))
		}
		for i, a := range in.Args {
			if i >= len(argRegs) {
				break
			}
			if a.Type != nil && a.Type.IsFloat() {
				if err := g.loadFloat(a, xmmArgRegs[i]); err != nil {
					return err
				}
				continue
			}
			if err := g.loadVal(a, argRegs[i]); err != nil {
				return err
			}
		}
	}
	if in.Indirect != nil {
		g.out.WriteString("\tcall r10\n")
	} else {
		fmt.Fprintf(&g.out, "\tcall %s\n", g.fnLabel(in.Callee.Name))
	}
	if in.Result != nil {
		if !g.directRet[in.Result] {
			if in.Result.Type.IsFloat() {
				if err := g.storeResultFloat(in, "xmm0"); err != nil {
					return err
				}
			} else {
				if !(in.Result.Type.IsInt() && in.Result.Type.Bits == 32) {
					g.canon(in.Result.Type)
				}
				if err := g.storeResult(in, "rax"); err != nil {
					return err
				}
			}
		}
	}
	for i := len(saves) - 1; i >= 0; i-- {
		v := saves[i]
		c := g.regAlloc.colorOf(v)
		off := g.slots[v]
		mem := g.frameOperand(int64(off))
		if v.Type != nil && v.Type.IsFloat() {
			op := "movsd"
			if v.Type.Bits == 32 {
				op = "movss"
			}
			fmt.Fprintf(&g.out, "\t%s %s, %s\n", op, c, mem)
		} else {
			fmt.Fprintf(&g.out, "\tmov %s, %s\n", c, mem)
		}
	}
	return nil
}

// emitPhiCopies materializes the incoming values of every phi in toBlock on
// the edge fromBlock. Parallel-copy cycles are broken with tempSlot.
// coreAsmBinding renders the full memory operand and inside-bracket base for
// one inline-asm variable binding: locals/parameters are frame objects from
// OpAlloca, while globals/static locals are rip-relative data symbols.
func (g *x64Gen) coreAsmBinding(v *core.Value) (full, bare string, err error) {
	if v == nil {
		return "", "", fmt.Errorf("nil inline asm binding")
	}
	if v.Kind == core.VGlobal {
		if v.Global == nil {
			return "", "", fmt.Errorf("inline asm global binding without global")
		}
		label := g.glbRefLabel(v.Global)
		if v.Offset != 0 {
			if v.Offset > 0 {
				label = fmt.Sprintf("%s+%d", label, v.Offset)
			} else {
				label = fmt.Sprintf("%s%d", label, v.Offset)
			}
		}
		return "[rip+" + label + "]", label, nil
	}
	if v.Def != nil && v.Def.Op == core.OpAlloca {
		off, ok := g.objOff[v.Def]
		if !ok {
			return "", "", fmt.Errorf("inline asm binding alloca has no frame object")
		}
		bare = fmt.Sprintf("rbp%+d", off)
		return "[" + bare + "]", bare, nil
	}
	return "", "", fmt.Errorf("inline asm binding %s is not a stack object or global", v)
}

func (g *x64Gen) emitInlineAsm(in *core.Instr) error {
	type binding struct{ full, bare string }
	binds := map[string]binding{}
	for i, name := range in.AsmNames {
		if i >= len(in.Args) {
			return fmt.Errorf("inline asm binding %q has no pointer", name)
		}
		full, bare, err := g.coreAsmBinding(in.Args[i])
		if err != nil {
			return err
		}
		binds[name] = binding{full: full, bare: bare}
	}
	resolve := func(word string, inBracket bool) (string, bool) {
		if asmReserved[word] {
			return "", false
		}
		b, ok := binds[word]
		if !ok {
			return "", false
		}
		if inBracket {
			return b.bare, true
		}
		return b.full, true
	}
	for _, ln := range strings.Split(in.Asm, "\n") {
		g.out.WriteString(bindCoreAsmLine(ln, resolve))
		g.out.WriteByte('\n')
	}
	return nil
}

// bindCoreAsmLine rewrites C variable identifiers in one raw inline-assembly
// line using resolve, skipping strings, comments, label definitions and
// array-style references.
func bindCoreAsmLine(ln string, resolve func(string, bool) (string, bool)) string {
	t := strings.TrimLeft(ln, " \t")
	if strings.HasPrefix(t, "#") {
		return ln
	}
	var out strings.Builder
	inBracket := false
	for i := 0; i < len(ln); {
		ch := ln[i]
		if ch == '"' || ch == '\'' {
			j := i + 1
			for j < len(ln) {
				if ln[j] == '\\' && j+1 < len(ln) {
					j += 2
					continue
				}
				if ln[j] == ch {
					j++
					break
				}
				j++
			}
			out.WriteString(ln[i:j])
			i = j
			continue
		}
		if ch == ';' || (ch == '/' && i+1 < len(ln) && ln[i+1] == '/') {
			out.WriteString(ln[i:])
			break
		}
		if ch == '[' {
			inBracket = true
			out.WriteByte(ch)
			i++
			continue
		}
		if ch == ']' {
			inBracket = false
			out.WriteByte(ch)
			i++
			continue
		}
		if isAsmIdentStart(ch) || (ch >= '0' && ch <= '9') {
			j := i + 1
			for j < len(ln) && isAsmIdentByte(ln[j]) {
				j++
			}
			word := ln[i:j]
			if ch >= '0' && ch <= '9' {
				out.WriteString(word)
				i = j
				continue
			}
			if j < len(ln) && (ln[j] == ':' || ln[j] == '[') {
				out.WriteString(word)
				i = j
				continue
			}
			if i > 0 && (ln[i-1] == '.' || ln[i-1] == '$' || ln[i-1] == '@') {
				out.WriteString(word)
				i = j
				continue
			}
			if rep, ok := resolve(word, inBracket); ok {
				out.WriteString(rep)
			} else {
				out.WriteString(word)
			}
			i = j
			continue
		}
		out.WriteByte(ch)
		i++
	}
	return out.String()
}

type coreLocKind int

const (
	coreLocGPR coreLocKind = iota
	coreLocXMM
	coreLocSlot
)

type coreLoc struct {
	kind coreLocKind
	name string // GPR or XMM register name
	off  int    // frame slot offset for coreLocSlot
}

func (g *x64Gen) valueLoc(v *core.Value) (coreLoc, bool, error) {
	if v == nil {
		return coreLoc{}, false, nil
	}
	if v.Kind != core.VReg && v.Kind != core.VParam {
		return coreLoc{}, false, nil
	}
	if c := g.regAlloc.colorOf(v); c != "" {
		if v.Type != nil && v.Type.IsFloat() {
			return coreLoc{kind: coreLocXMM, name: c}, true, nil
		}
		return coreLoc{kind: coreLocGPR, name: c}, true, nil
	}
	if _, ok := g.remat[v]; ok {
		// Constant addresses are rematerialised by loadVal/memAddress rather
		// than stored in a location.
		return coreLoc{}, false, nil
	}
	off, err := g.slotOf(v)
	if err != nil {
		return coreLoc{}, false, err
	}
	return coreLoc{kind: coreLocSlot, off: off}, true, nil
}

func (g *x64Gen) moveLoc(src, dst coreLoc, typ *core.Type) error {
	if src == dst {
		return nil
	}
	isF32 := typ != nil && typ.IsFloat() && typ.Bits == 32
	switch src.kind {
	case coreLocSlot:
		srcMem := g.frameOperand(int64(src.off))
		switch dst.kind {
		case coreLocSlot:
			fmt.Fprintf(&g.out, "\tmov rax, %s\n\tmov %s, rax\n", srcMem, g.frameOperand(int64(dst.off)))
		case coreLocGPR:
			fmt.Fprintf(&g.out, "\tmov %s, %s\n", dst.name, srcMem)
		case coreLocXMM:
			if isF32 {
				fmt.Fprintf(&g.out, "\tmovss %s, %s\n", dst.name, srcMem)
			} else {
				fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", dst.name, srcMem)
			}
		}
	case coreLocGPR:
		switch dst.kind {
		case coreLocSlot:
			fmt.Fprintf(&g.out, "\tmov %s, %s\n", g.frameOperand(int64(dst.off)), src.name)
		case coreLocGPR:
			if src.name != dst.name {
				fmt.Fprintf(&g.out, "\tmov %s, %s\n", dst.name, src.name)
			}
		default:
			return fmt.Errorf("cannot move GPR %s into %v", src.name, dst.kind)
		}
	case coreLocXMM:
		switch dst.kind {
		case coreLocSlot:
			dstMem := g.frameOperand(int64(dst.off))
			if isF32 {
				fmt.Fprintf(&g.out, "\tmovss %s, %s\n", dstMem, src.name)
			} else {
				fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", dstMem, src.name)
			}
		case coreLocXMM:
			if src.name != dst.name {
				if isF32 {
					fmt.Fprintf(&g.out, "\tmovss %s, %s\n", dst.name, src.name)
				} else {
					fmt.Fprintf(&g.out, "\tmovsd %s, %s\n", dst.name, src.name)
				}
			}
		default:
			return fmt.Errorf("cannot move XMM %s into %v", src.name, dst.kind)
		}
	}
	return nil
}

// moveToLoc materialises an arbitrary SSA operand (possibly a constant/global)
// into a destination location.
func (g *x64Gen) moveToLoc(src *core.Value, dst coreLoc) error {
	if src == nil {
		return fmt.Errorf("nil move source")
	}
	if loc, ok, err := g.valueLoc(src); err != nil {
		return err
	} else if ok {
		return g.moveLoc(loc, dst, src.Type)
	}
	if src.Type != nil && src.Type.IsFloat() {
		switch dst.kind {
		case coreLocXMM:
			return g.loadFloat(src, dst.name)
		case coreLocSlot:
			if err := g.loadFloat(src, "xmm5"); err != nil {
				return err
			}
			if src.Type.Bits == 32 {
				fmt.Fprintf(&g.out, "\tmovss %s, xmm5\n", g.frameOperand(int64(dst.off)))
			} else {
				fmt.Fprintf(&g.out, "\tmovsd %s, xmm5\n", g.frameOperand(int64(dst.off)))
			}
			return nil
		default:
			return fmt.Errorf("cannot move float constant into %v", dst.kind)
		}
	}
	switch dst.kind {
	case coreLocGPR:
		return g.loadVal(src, dst.name)
	case coreLocSlot:
		if err := g.loadVal(src, "rax"); err != nil {
			return err
		}
		fmt.Fprintf(&g.out, "\tmov %s, rax\n", g.frameOperand(int64(dst.off)))
		return nil
	default:
		return fmt.Errorf("cannot move non-float value into %v", dst.kind)
	}
}

// emitPhiCopies materializes the incoming values of every phi in toBlock on
// the edge fromBlock as a parallel copy. Destinations may be physical
// registers (allocated virtual registers) or stack spill slots; cycles are
// broken with the 8-byte scratch slot.
func (g *x64Gen) emitEdgeCopiesAndVec(fromBlock, toBlock *core.Block) error {
	if err := g.emitPhiCopies(fromBlock, toBlock); err != nil {
		return err
	}
	if g.vecPlans != nil {
		if plan := g.vecPlans[vecEdge{pre: fromBlock, header: toBlock}]; plan != nil {
			return g.emitVectorPreloop(plan)
		}
	}
	return nil
}

func (g *x64Gen) emitPhiCopies(fromBlock, toBlock *core.Block) error {
	if toBlock == nil {
		return fmt.Errorf("nil branch target")
	}
	type move struct {
		dst    coreLoc
		typ    *core.Type
		src    *core.Value
		hasSrc bool
		srcLoc coreLoc
	}
	var moves []move
	for _, in := range toBlock.Instrs {
		if in.Op != core.OpPhi {
			break
		}
		var val *core.Value
		for _, inc := range in.Incoming {
			if inc.Block == fromBlock {
				val = inc.Value
				break
			}
		}
		if val == nil {
			return fmt.Errorf("phi in %s has no incoming edge from %s", toBlock.Name, fromBlock.Name)
		}
		dstLoc, ok, err := g.valueLoc(in.Result)
		if err != nil || !ok {
			return fmt.Errorf("phi result %s has no destination location", in.Result)
		}
		m := move{dst: dstLoc, typ: in.Result.Type, src: val}
		if sl, ok, err := g.valueLoc(val); err != nil {
			return err
		} else if ok {
			if sl == dstLoc {
				continue // value already in place
			}
			m.hasSrc = true
			m.srcLoc = sl
		}
		moves = append(moves, m)
	}
	for len(moves) > 0 {
		// A move can execute once no other remaining move still needs to read
		// its destination's old value.
		idx := -1
		for i, m := range moves {
			blocked := false
			for j, other := range moves {
				if i == j || !other.hasSrc {
					continue
				}
				if other.srcLoc == m.dst {
					blocked = true
					break
				}
			}
			if !blocked {
				idx = i
				break
			}
		}
		if idx >= 0 {
			m := moves[idx]
			if m.hasSrc {
				if err := g.moveLoc(m.srcLoc, m.dst, m.typ); err != nil {
					return err
				}
			} else if err := g.moveToLoc(m.src, m.dst); err != nil {
				return err
			} else {
				_ = m.typ
			}
			moves = append(moves[:idx], moves[idx+1:]...)
			continue
		}
		// All remaining moves form cycles. A two-register swap can be done
		// with a single xchg (3 B) instead of scratch + three movs (9 B).
		if len(moves) == 2 && moves[0].hasSrc && moves[1].hasSrc &&
			moves[0].dst.kind == coreLocGPR && moves[1].dst.kind == coreLocGPR &&
			moves[0].srcLoc.kind == coreLocGPR && moves[1].srcLoc.kind == coreLocGPR &&
			moves[0].dst.name == moves[1].srcLoc.name &&
			moves[1].dst.name == moves[0].srcLoc.name &&
			moves[0].dst.name != moves[1].dst.name &&
			(moves[0].typ == nil || !moves[0].typ.IsFloat()) &&
			(moves[1].typ == nil || !moves[1].typ.IsFloat()) {
			fmt.Fprintf(&g.out, "\txchg %s, %s\n", moves[0].dst.name, moves[1].dst.name)
			return nil
		}
		// Break one with a fixed scratch register (rax/xmm0 are outside the
		// allocator palette), avoiding a dedicated stack temp slot in every
		// function.
		victim := moves[0]
		// rcx is never a destination or constant-load scratch in phi copies.
		tempLoc := coreLoc{kind: coreLocGPR, name: "rcx"}
		if victim.typ != nil && victim.typ.IsFloat() {
			tempLoc = coreLoc{kind: coreLocXMM, name: "xmm0"}
		}
		if err := g.moveLoc(victim.dst, tempLoc, victim.typ); err != nil {
			return err
		}
		for i := range moves {
			if moves[i].hasSrc && moves[i].srcLoc == victim.dst {
				moves[i].srcLoc = tempLoc
			}
		}
	}
	return nil
}

func (g *x64Gen) emitSwitch(fn *core.Function, b *core.Block, in *core.Instr) error {
	if len(in.Args) != 1 {
		return fmt.Errorf("switch malformed")
	}
	if err := g.loadVal(in.Args[0], "rax"); err != nil {
		return err
	}
	swType := in.Args[0].Type
	sw32 := swType != nil && swType.IsInt() && swType.Bits == 32
	if !sw32 {
		g.canon(swType)
	}
	// Stable case order for deterministic assembly; each case branches to a
	// small edge-copy stub so phi moves run before entering the destination.
	cases := append([]core.SwitchCase(nil), in.Cases...)
	for i := range cases {
		cases[i].Value = normalizeCaseConst(cases[i].Value, swType)
	}
	sort.SliceStable(cases, func(i, j int) bool { return cases[i].Value < cases[j].Value })
	edgeLabels := make([]string, len(cases))
	for i := range cases {
		edgeLabels[i] = g.nextLabel("swe")
	}
	defaultLabel := g.nextLabel("swd")
	for i, c := range cases {
		if sw32 {
			fmt.Fprintf(&g.out, "\tcmp eax, %d\n\tje %s\n", int64(int32(c.Value)), edgeLabels[i])
		} else {
			fmt.Fprintf(&g.out, "\tcmp rax, %d\n\tje %s\n", c.Value, edgeLabels[i])
		}
	}
	fmt.Fprintf(&g.out, "\tjmp %s\n", defaultLabel)
	for i, c := range cases {
		fmt.Fprintf(&g.out, "%s:\n", edgeLabels[i])
		if err := g.emitPhiCopies(b, c.Dest); err != nil {
			return err
		}
		fmt.Fprintf(&g.out, "\tjmp %s\n", g.blockLabel(fn, c.Dest))
	}
	fmt.Fprintf(&g.out, "%s:\n", defaultLabel)
	if err := g.emitPhiCopies(b, in.Default); err != nil {
		return err
	}
	fmt.Fprintf(&g.out, "\tjmp %s\n", g.blockLabel(fn, in.Default))
	return nil
}

// normalizeCaseConst maps a switch case constant to the canonical 64-bit
// register representation for the switch operand type (sign-extended for
// signed types, zero-extended for unsigned types).
func normalizeCaseConst(v int64, t *core.Type) int64 {
	if t == nil || !t.IsInt() || t.Bits <= 0 || t.Bits >= 64 {
		return v
	}
	mask := uint64(1)<<uint(t.Bits) - 1
	u := uint64(v) & mask
	if t.Signed && u&(uint64(1)<<uint(t.Bits-1)) != 0 {
		u |= ^mask
	}
	return int64(u)
}

func (g *x64Gen) emitRet(fn *core.Function, in *core.Instr) error {
	if len(in.Args) == 1 {
		if g.directRet[in.Args[0]] {
			// The call result is already in rax/xmm0.
		} else if in.Args[0].Type != nil && in.Args[0].Type.IsFloat() {
			if err := g.loadFloat(in.Args[0], "xmm0"); err != nil {
				return err
			}
		} else {
			if err := g.loadVal(in.Args[0], "rax"); err != nil {
				return err
			}
			// SSA integer values are canonical already; only raw constants
			// may need canonicalising before returning. 32-bit returns only
			// consume eax, whose low 32 bits are already exact.
			if in.Args[0].Type != nil && in.Args[0].Kind == core.VConstInt &&
				!(in.Args[0].Type.IsInt() && in.Args[0].Type.Bits == 32) {
				g.canon(in.Args[0].Type)
			}
		}
	} else {
		g.out.WriteString("\txor eax, eax\n")
	}
	// Restore the nonvolatile registers this function used. Return values are
	// already in rax/xmm0, which are not part of the allocated palette.
	if g.callArea > 0 {
		fmt.Fprintf(&g.out, "\tadd rsp, %d\n", g.callArea)
	}
	for _, x := range g.regAlloc.usedXMM {
		if !coreIsCalleeXMM(x) {
			continue
		}
		fmt.Fprintf(&g.out, "\tmovdqa %s, [rbp%d]\n", x, g.saveSlots[x])
	}
	if g.frameless {
		if g.pushRBPAlign {
			g.out.WriteString("\tpop rbp\n")
		}
		for i := len(g.savedGPRs) - 1; i >= 0; i-- {
			fmt.Fprintf(&g.out, "\tpop %s\n", g.savedGPRs[i])
		}
		g.out.WriteString("\tret\n")
		return nil
	}
	for i := len(g.savedGPRs) - 1; i >= 0; i-- {
		fmt.Fprintf(&g.out, "\tpop %s\n", g.savedGPRs[i])
	}
	g.out.WriteString("\tmov rsp, rbp\n\tpop rbp\n\tret\n")
	return nil
}

func dbBytesLine(raw []byte) string {
	parts := make([]string, len(raw))
	for i, b := range raw {
		parts[i] = strconv.Itoa(int(b))
	}
	return "db " + strings.Join(parts, ", ")
}

// aggregateDataLines renders InitBytes plus pointer relocation slots as a
// sequence of db chunks and dq symbol operands (keeping the object's exact
// byte layout).
func (g *x64Gen) aggregateDataLines(raw []byte, relocs []core.GlobalReloc) ([]string, error) {
	ptrSize := int64(8)
	if g.ti.PointerBits > 0 {
		ptrSize = int64(g.ti.PointerBits / 8)
	}
	rs := append([]core.GlobalReloc(nil), relocs...)
	sort.Slice(rs, func(i, j int) bool { return rs[i].Offset < rs[j].Offset })
	var lines []string
	start := int64(0)
	for _, r := range rs {
		if r.Offset < start || r.Offset%ptrSize != 0 || r.Offset+ptrSize > int64(len(raw)) {
			return nil, fmt.Errorf("aggregate pointer relocation offset %d is out of range/overlapping", r.Offset)
		}
		if r.Offset > start {
			lines = append(lines, dbBytesLine(raw[start:r.Offset]))
		}
		label, err := g.dataPointerLabel(r.Value)
		if err != nil {
			return nil, err
		}
		lines = append(lines, "dq "+label)
		start = r.Offset + ptrSize
	}
	if start < int64(len(raw)) {
		lines = append(lines, dbBytesLine(raw[start:]))
	}
	return lines, nil
}

func writeDataLines(b *strings.Builder, label string, lines []string) {
	for i, line := range lines {
		if i == 0 {
			fmt.Fprintf(b, "%s %s\n", label, line)
		} else {
			fmt.Fprintf(b, "%s\n", line)
		}
	}
}

// writeCoreGlobalAlias exports a defined non-internal global under its C
// symbol name at the same address as the backend's G_-prefixed label, so
// clang/gcc COFF/ELF objects linked with a core-x64 object can address it.
func writeCoreGlobalAlias(b *strings.Builder, gl *core.Global, label string) {
	if gl == nil || gl.Internal || gl.External {
		return
	}
	alias := asmIdent(gl.Name)
	if alias != "" && alias != label {
		fmt.Fprintf(b, "%s:\n", alias)
	}
}

func (g *x64Gen) emitGlobals() error {
	if len(g.mod.Globals) == 0 && !g.needArgs {
		return nil
	}
	// Emit scalar/pointer globals in .data and zero/array globals in .bss.
	var data, bss strings.Builder
	if g.needArgs {
		// Entry argument parser scratch: 32K command-line bytes and 8193
		// pointer slots (argv + NULL). Kept first so the pointer table is
		// 8-byte aligned.
		bss.WriteString("__goc_core_args_buf resb 32768\n")
		bss.WriteString("__goc_core_args_ptrs resq 8193\n")
	}
	for _, gl := range g.mod.Globals {
		if gl == nil || gl.External {
			continue
		}
		label := g.glbLabel(gl.Name)
		if gl.Type == nil {
			return fmt.Errorf("global @%s has nil type", gl.Name)
		}
		if gl.Type.Kind == core.ArrayKind {
			sz, err := g.ti.SizeOf(gl.Type)
			if err != nil {
				return err
			}
			if len(gl.InitBytes) > 0 {
				if gl.Init != nil || gl.InitElems != nil {
					return fmt.Errorf("global array @%s has conflicting initializers", gl.Name)
				}
				if int64(len(gl.InitBytes)) != sz {
					return fmt.Errorf("global array @%s InitBytes has %d bytes, want %d", gl.Name, len(gl.InitBytes), sz)
				}
				lines, err := g.aggregateDataLines(gl.InitBytes, gl.InitPtrs)
				if err != nil {
					return fmt.Errorf("global array @%s initializer: %w", gl.Name, err)
				}
				writeCoreGlobalAlias(&data, gl, label)
				writeDataLines(&data, label, lines)
				continue
			}
			if len(gl.InitElems) == 0 {
				// Zero-initialized arrays live in .bss (including static arrays
				// without an initializer and all-zero brace initializers).
				writeCoreGlobalAlias(&bss, gl, label)
				fmt.Fprintf(&bss, "%s resb %d\n", label, sz)
				continue
			}
			if gl.Init != nil {
				return fmt.Errorf("global array @%s has both scalar and aggregate initializer", gl.Name)
			}
			leaves, err := core.ArrayLeafTypes(gl.Type)
			if err != nil {
				return err
			}
			if len(leaves) != len(gl.InitElems) {
				return fmt.Errorf("global array @%s initializer has %d leaves, want %d", gl.Name, len(gl.InitElems), len(leaves))
			}
			var raw []byte
			var dataLines []string
			flushRaw := func() {
				if len(raw) == 0 {
					return
				}
				parts := make([]string, len(raw))
				for i, b := range raw {
					parts[i] = strconv.Itoa(int(b))
				}
				dataLines = append(dataLines, "db "+strings.Join(parts, ", "))
				raw = nil
			}
			for i, lt := range leaves {
				v := gl.InitElems[i]
				if v != nil && (v.Kind == core.VFunc || v.Kind == core.VGlobal) {
					flushRaw()
					ptrLabel, err := g.dataPointerLabel(v)
					if err != nil {
						return fmt.Errorf("global array @%s element %d: %w", gl.Name, i, err)
					}
					dataLines = append(dataLines, "dq "+ptrLabel)
					continue
				}
				var val uint64
				if v != nil {
					switch v.Kind {
					case core.VConstInt:
						val = uint64(v.Int)
					case core.VConstNull:
						val = 0
					case core.VConstFloat:
						if lt.Bits == 32 {
							val = uint64(math.Float32bits(float32(v.Float)))
						} else {
							val = math.Float64bits(v.Float)
						}
					default:
						return fmt.Errorf("global array @%s element %d initializer kind not supported", gl.Name, i)
					}
				}
				leafSize, err := g.ti.SizeOf(lt)
				if err != nil {
					return err
				}
				if leafSize < 1 || leafSize > 8 {
					return fmt.Errorf("global array @%s element type %s size %d is not supported", gl.Name, lt, leafSize)
				}
				for b := int64(0); b < leafSize; b++ {
					raw = append(raw, byte(val>>(8*uint(b))))
				}
			}
			flushRaw()
			writeCoreGlobalAlias(&data, gl, label)
			for i, line := range dataLines {
				if i == 0 {
					fmt.Fprintf(&data, "%s %s\n", label, line)
				} else {
					fmt.Fprintf(&data, "%s\n", line)
				}
			}
			continue
		}
		if gl.Type.IsStruct() {
			if gl.Init != nil || len(gl.InitElems) != 0 {
				return fmt.Errorf("global aggregate @%s has unsupported scalar initializer", gl.Name)
			}
			sz, err := g.ti.SizeOf(gl.Type)
			if err != nil {
				return err
			}
			if len(gl.InitBytes) > 0 {
				if int64(len(gl.InitBytes)) != sz {
					return fmt.Errorf("global aggregate @%s InitBytes has %d bytes, want %d", gl.Name, len(gl.InitBytes), sz)
				}
				lines, err := g.aggregateDataLines(gl.InitBytes, gl.InitPtrs)
				if err != nil {
					return fmt.Errorf("global aggregate @%s initializer: %w", gl.Name, err)
				}
				writeCoreGlobalAlias(&data, gl, label)
				writeDataLines(&data, label, lines)
				continue
			}
			writeCoreGlobalAlias(&bss, gl, label)
			fmt.Fprintf(&bss, "%s resb %d\n", label, sz)
			continue
		}
		if gl.Init != nil && (gl.Init.Kind == core.VFunc || gl.Init.Kind == core.VGlobal) {
			ptrLabel, err := g.dataPointerLabel(gl.Init)
			if err != nil {
				return fmt.Errorf("global @%s initializer: %w", gl.Name, err)
			}
			// A symbol-valued dq emits an absolute 64-bit pointer relocation;
			// goa resolves it to a PE virtual address or a COFF ADDR64.
			writeCoreGlobalAlias(&data, gl, label)
			fmt.Fprintf(&data, "%s dq %s\n", label, ptrLabel)
			continue
		}
		var val int64
		if gl.Init != nil {
			switch gl.Init.Kind {
			case core.VConstInt:
				val = gl.Init.Int
			case core.VConstNull:
				val = 0
			case core.VConstFloat:
				if gl.Type.Bits == 32 {
					val = int64(math.Float32bits(float32(gl.Init.Float)))
				} else {
					val = int64(math.Float64bits(gl.Init.Float))
				}
			default:
				return fmt.Errorf("global @%s initializer kind not supported", gl.Name)
			}
		}
		// Store scalars as 8-byte slots; loads use the value's own width.
		writeCoreGlobalAlias(&data, gl, label)
		fmt.Fprintf(&data, "%s dq %d\n", label, val)
	}
	if data.Len() > 0 {
		g.out.WriteString("section .data\n")
		g.out.WriteString(data.String())
		g.out.WriteString("\n")
	}
	if bss.Len() > 0 {
		g.out.WriteString("section .bss\n")
		g.out.WriteString(bss.String())
		g.out.WriteString("\n")
	}
	return nil
}
