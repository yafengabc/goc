package amd64

import (
	"fmt"
	"sort"
	"strings"

	"goc/core"
	"goc/core/machine"
)

// OutputSyntax selects the textual assembly dialect emitted by x64 MIR.
type OutputSyntax uint8

const (
	// SyntaxIntel emits goa's Intel/NASM-flavoured syntax (default).
	SyntaxIntel OutputSyntax = iota
	// SyntaxATT emits GAS/GNU as AT&T syntax compatible with gcc/clang -S.
	SyntaxATT
)

// EmitOptions controls x64 assembly emission behavior.
type EmitOptions struct {
	// Verify selects pre-emission verification. EmitModule defaults to full.
	Verify machine.VerifyLevel
	// Syntax selects Intel (default) or AT&T/GAS assembly text.
	Syntax OutputSyntax
}

// EmitModule emits Intel-syntax x86-64 assembly (goa dialect) for the GPR64
// scalar subset of an x64 MachineIR module, running register allocation, phi
// elimination and frame layout as side effects. The module is mutated exactly
// like the RV32 emitter: colors are not written back into operands, but phis
// are removed and stack offsets assigned.
func EmitModule(m *machine.Module) (string, error) {
	return EmitModuleWithOptions(m, EmitOptions{Verify: machine.VerifyFull})
}

// EmitModuleWithOptions emits with an explicit verify level.
func EmitModuleWithOptions(m *machine.Module, opts EmitOptions) (string, error) {
	return emitModule(m, opts)
}

// x64Condition maps a machine condition to its setcc and jcc spellings.
type x64Condition struct {
	set string
	jcc string
}

var condCC = map[machine.Cond]x64Condition{
	machine.CondEq:  {"sete", "je"},
	machine.CondNe:  {"setne", "jne"},
	machine.CondLt:  {"setl", "jl"},
	machine.CondLe:  {"setle", "jle"},
	machine.CondGt:  {"setg", "jg"},
	machine.CondGe:  {"setge", "jge"},
	machine.CondLtu: {"setb", "jb"},
	machine.CondLeu: {"setbe", "jbe"},
	machine.CondGtu: {"seta", "ja"},
	machine.CondGeu: {"setae", "jae"},
}

// binMnemonic maps register/register ALU ops to their x64 two-address mnemonic.
var binMnemonic = map[machine.Op]string{
	machine.OpAdd: "add", machine.OpSub: "sub", machine.OpMul: "imul",
	machine.OpAnd: "and", machine.OpOr: "or", machine.OpXor: "xor",
}

var immMnemonic = map[machine.Op]string{
	machine.OpAddImm: "add", machine.OpAndImm: "and", machine.OpOrImm: "or", machine.OpXorImm: "xor",
	machine.OpShlImm: "shl", machine.OpShrImm: "shr", machine.OpSarImm: "sar",
}

var shiftMnemonic = map[machine.Op]string{
	machine.OpShl: "shl", machine.OpShr: "shr", machine.OpSar: "sar",
}

func emitLayout(m *machine.Module) *core.TargetInfo {
	if m != nil && m.Info != nil && m.Info.DataLayout() != nil {
		return m.Info.DataLayout()
	}
	return core.X86_64Windows()
}

func x64Sym(s string) string {
	var b strings.Builder
	for i, r := range s {
		ok := r == '_' || r == '.' || r == '@' || r == '$' ||
			(r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') ||
			(i > 0 && r >= '0' && r <= '9')
		if ok {
			b.WriteRune(r)
			continue
		}
		if i == 0 && r >= '0' && r <= '9' {
			b.WriteByte('_')
			b.WriteRune(r)
			continue
		}
		b.WriteByte('_')
	}
	if b.Len() == 0 {
		return "x"
	}
	return b.String()
}

// checkEmitFunctionSupported rejects functions outside the scalar GPR/XMM
// subset. Variadic functions are handled via Win64's caller shadow-space home
// area or SysV64's register save area + standard va_list structure.
func checkEmitFunctionSupported(fn *machine.Function) error {
	if fn == nil {
		return nil
	}
	for _, v := range fn.VRegs {
		if v == nil {
			continue
		}
		switch v.Class {
		case machine.GPR64, machine.FPR32, machine.FPR64:
		default:
			return fmt.Errorf("register class %s is not supported by the x64 emitter", v.Class)
		}
	}
	return nil
}

// x64ShouldFoldReturnBlocks reports whether merging multiple return blocks is
// likely to shrink the function. A frameless function whose epilogue is a bare
// ret would grow by one jump per extra return, so folding is limited to cases
// with a frame/outgoing area, stack objects, varargs/inline-asm save areas, or
// Win64 callee-saved XMM slots. The exact post-RA frame is not needed: these
// conditions are conservative (they never fold a bare-ret-only function).
func x64ShouldFoldReturnBlocks(fn *machine.Function, abi core.TargetABI) bool {
	if fn == nil {
		return false
	}
	rets := 0
	worth := fn.Variadic || len(fn.Slots) > 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			switch in.Op {
			case machine.OpRet:
				rets++
			case machine.OpCall, machine.OpAlloca, machine.OpVaStart, OpX64InlineAsm:
				worth = true
			}
		}
	}
	if rets < 2 {
		return false
	}
	if worth {
		return true
	}
	// Any XMM value forces the two Win64 callee-saved scratch slots to be
	// saved/restored around the body.
	if !abi.FloatArgRegsIndependent() {
		for _, v := range fn.VRegs {
			if v != nil && (v.Class == machine.FPR32 || v.Class == machine.FPR64) {
				return true
			}
		}
	}
	return false
}

func emitModule(m *machine.Module, opts EmitOptions) (string, error) {
	if m == nil {
		return "", fmt.Errorf("nil machine module")
	}
	layout := emitLayout(m)
	if layout.PointerBits != 64 {
		return "", fmt.Errorf("x64 emission requires a 64-bit target (got %s/%d)", layout.Name, layout.PointerBits)
	}
	abi := newX64ABI(layout)
	if err := m.VerifyLevel(opts.Verify); err != nil {
		return "", fmt.Errorf("x64 emission pre-verify: %w", err)
	}

	// x64 emission pipeline: run the shared pre-RA MIR cleanup by default
	// (copy propagation, local CSE, trivial-phi folding, branch simplification,
	// jump threading and DCE), then x64 target selection fuses a single-use
	// compare with its immediately following conditional branch into
	// OpX64CmpJcc (target-private EFLAGS form), then shares one epilogue for
	// multiple return blocks when the target's epilogue is costlier than a jump
	// (frame setup/restore, callee-saved restores, or Win64 XMM save slots).
	// The shared return block receives a phi for differing return values, so
	// the function stays in valid SSA form.
	transformed := false
	internal := map[string]bool{}
	for _, f := range m.Functions {
		if f != nil && !f.External && !f.Variadic {
			internal[f.Name] = true
		}
	}
	for _, fn := range m.Functions {
		if fn == nil || fn.External {
			continue
		}
		if machine.Optimize(fn) > 0 {
			transformed = true
		}
		if x64TargetOpt(fn) > 0 {
			transformed = true
		}
		if x64FoldTailCalls(fn, internal) > 0 {
			transformed = true
		}
		if FuseCompareBranches(fn) > 0 {
			transformed = true
		}
		if x64ShouldFoldReturnBlocks(fn, abi) {
			if machine.FoldReturnBlocks(fn) > 0 {
				transformed = true
			}
		}
	}
	if transformed && opts.Verify == machine.VerifyFull {
		if err := m.Verify(); err != nil {
			return "", fmt.Errorf("x64 emission post-selection verify: %w", err)
		}
	}

	var out strings.Builder

	// Extern declarations (imports / cross-module references) go first.
	// Functions with an import library carry it as `extern Name, dll` so goa
	// routes calls through the IAT and records the DLL hint for gocld.
	var extFns, extGlobs []string
	libs := map[string]string{}
	for _, fn := range m.Functions {
		if fn != nil && fn.External {
			name := x64Sym(fn.Name)
			if fn.ImportLibrary != "" {
				if old, ok := libs[name]; ok && old != fn.ImportLibrary {
					return "", fmt.Errorf("x64 emit: extern @%s imported from both %s and %s", fn.Name, old, fn.ImportLibrary)
				}
				libs[name] = fn.ImportLibrary
			}
			extFns = append(extFns, name)
		}
	}
	for _, g := range m.Globals {
		if g != nil && g.External {
			extGlobs = append(extGlobs, x64Sym(g.Name))
		}
	}
	for _, name := range extFns {
		if dll := libs[name]; dll != "" {
			fmt.Fprintf(&out, "extern %s, %s\n", name, dll)
		} else {
			fmt.Fprintf(&out, "extern %s\n", name)
		}
	}
	for _, name := range extGlobs {
		fmt.Fprintf(&out, "extern %s\n", name)
	}

	// Global data (.data for initialized / reloc, .bss for zero-init).
	if err := emitGlobals(&out, m); err != nil {
		return "", fmt.Errorf("x64 globals: %w", err)
	}

	// Pure tail-call wrappers can be emitted as extra labels on the final
	// internal callee instead of a function body containing a single jmp.
	rawAlias := map[string]string{}
	byName := map[string]*machine.Function{}
	for _, fn := range m.Functions {
		if fn != nil {
			byName[fn.Name] = fn
		}
	}
	for _, fn := range m.Functions {
		if fn == nil {
			continue
		}
		target := x64TailCallAliasTarget(fn)
		if target == "" {
			continue
		}
		tf := byName[target]
		if tf == nil || tf.External || len(tf.Params) != 0 || tf.RetBits != fn.RetBits {
			continue
		}
		rawAlias[fn.Name] = target
	}
	aliasSkip := map[string]bool{}
	aliasLabels := map[string][]string{}
	for _, fn := range m.Functions {
		if fn == nil {
			continue
		}
		if _, ok := rawAlias[fn.Name]; !ok {
			continue
		}
		cur := rawAlias[fn.Name]
		seen := map[string]bool{fn.Name: true}
		cycle := false
		for {
			if seen[cur] {
				cycle = true
				break
			}
			seen[cur] = true
			next, ok := rawAlias[cur]
			if !ok {
				break
			}
			cur = next
		}
		if cycle {
			continue
		}
		if tf := byName[cur]; tf == nil || tf.External || len(tf.Params) != 0 || tf.RetBits != fn.RetBits {
			continue
		}
		aliasSkip[fn.Name] = true
		aliasLabels[cur] = append(aliasLabels[cur], fn.Name)
	}

	out.WriteString("section .text\n")
	for _, fn := range m.Functions {
		if fn == nil || fn.External || aliasSkip[fn.Name] {
			continue
		}
		if err := checkEmitFunctionSupported(fn); err != nil {
			return "", fmt.Errorf("x64 emit @%s: %w", fn.Name, err)
		}
		specs := x64AllocSpecsFor(fn, layout)
		res, err := machine.AllocateRegistersForClasses(fn, specs)
		if err != nil {
			return "", fmt.Errorf("x64 regalloc @%s: %w", fn.Name, err)
		}
		machine.CleanupSpillSlots(fn)
		if opts.Verify == machine.VerifyFull {
			if err := machine.VerifyRAForClasses(fn, res, specs); err != nil {
				return "", fmt.Errorf("x64 post-RA verify @%s: %w", fn.Name, err)
			}
		}
		if err := eliminatePhis(fn, res.Color); err != nil {
			return "", fmt.Errorf("x64 phi elimination @%s: %w", fn.Name, err)
		}
		x64FoldCallResults(fn, res.Color)
		x64CoalescePhiCopies(fn, res.Color)
		x64CoalesceCallArgs(fn, res.Color, abi)
		fr, err := layoutFrame(fn, res.Color, abi)
		if err != nil {
			return "", err
		}
		if opts.Verify == machine.VerifyFull {
			if err := VerifyPostRA(fn, res, fr); err != nil {
				return "", fmt.Errorf("x64 post-frame verify @%s: %w", fn.Name, err)
			}
		}
		fn.Unwind = x64UnwindInfo(fr)
		if err := fn.Unwind.Validate(); err != nil {
			return "", fmt.Errorf("x64 unwind metadata @%s: %w", fn.Name, err)
		}
		e := &asmEmitter{m: m, fn: fn, color: res.Color, frame: fr, abi: abi, preserveFlags: x64UsesStandaloneFlags(fn)}
		for _, alias := range aliasLabels[fn.Name] {
			fmt.Fprintf(&e.b, "%s:\n", x64Sym(alias))
		}
		fmt.Fprintf(&e.b, "%s:\n", x64Sym(fn.Name))
		if err := e.emitPrologue(fn, res.ParamColors); err != nil {
			return "", fmt.Errorf("x64 emit @%s: %w", fn.Name, err)
		}
		nextNonNil := func(idx int) int {
			for j := idx + 1; j < len(fn.Blocks); j++ {
				if fn.Blocks[j] != nil {
					return j
				}
			}
			return -1
		}
		// Only blocks actually referenced by an emitted branch need a local
		// label. Fallthrough-only and entry blocks can omit the label line,
		// shrinking text output without changing control flow.
		usedBlockLabel := make([]bool, len(fn.Blocks))
		markLabel := func(t int) {
			if t >= 0 && t < len(usedBlockLabel) {
				usedBlockLabel[t] = true
			}
		}
		for bi, b := range fn.Blocks {
			if b == nil || len(b.Instrs) == 0 {
				continue
			}
			term := b.Instrs[len(b.Instrs)-1]
			if term == nil {
				continue
			}
			nb := nextNonNil(bi)
			switch term.Op {
			case machine.OpBr:
				if term.Target != nb {
					markLabel(term.Target)
				}
			case machine.OpCondBr:
				if term.True == term.False {
					if term.True != nb {
						markLabel(term.True)
					}
				} else {
					if term.True == nb {
						markLabel(term.False)
					} else if term.False == nb {
						markLabel(term.True)
					} else {
						markLabel(term.True)
						markLabel(term.False)
					}
				}
			case machine.OpSwitch:
				for _, c := range term.Cases {
					markLabel(c.Dest)
				}
				if term.Default != nb {
					markLabel(term.Default)
				}
			case OpX64CmpJcc, OpX64Jcc, OpX64CmpLoadJcc, OpX64BitTestBranch:
				if term.True == nb {
					markLabel(term.False)
				} else if term.False == nb {
					markLabel(term.True)
				} else {
					markLabel(term.True)
					markLabel(term.False)
				}
			case OpX64TailCall:
				// Tail calls jump to an external symbol, not a local block.
			default:
				if term.Op.IsTargetSpecific() {
					if term.Target != nb {
						markLabel(term.Target)
					}
					markLabel(term.True)
					markLabel(term.False)
					if term.Default != nb {
						markLabel(term.Default)
					}
					for _, c := range term.Cases {
						markLabel(c.Dest)
					}
				}
			}
		}
		for bi, b := range fn.Blocks {
			if b == nil {
				continue
			}
			e.nextBlock = nextNonNil(bi)
			if usedBlockLabel[bi] {
				fmt.Fprintf(&e.b, "%s:\n", blockLabel(fn.Name, bi))
			}
			for _, in := range b.Instrs {
				if err := e.emitInstr(in); err != nil {
					return "", fmt.Errorf("x64 emit @%s b%d: %w", fn.Name, bi, err)
				}
			}
		}
		out.WriteString(e.b.String())
	}
	text := out.String()
	switch opts.Syntax {
	case SyntaxIntel:
		return text, nil
	case SyntaxATT:
		return intelToATT(text, m)
	default:
		return "", fmt.Errorf("x64 emission: unsupported output syntax %d", opts.Syntax)
	}
}

type asmEmitter struct {
	b             strings.Builder
	m             *machine.Module
	fn            *machine.Function
	color         map[int]int
	frame         *x64Frame
	abi           core.TargetABI
	labelSeq      int
	nextBlock     int
	preserveFlags bool // function uses standalone OpX64Cmp/OpX64Jcc
}

func x64UsesStandaloneFlags(fn *machine.Function) bool {
	if fn == nil {
		return false
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && (in.Op == OpX64Cmp || in.Op == OpX64Jcc) {
				return true
			}
		}
	}
	return false
}

func blockLabel(fnName string, idx int) string {
	return fmt.Sprintf(".L%s_b%d", x64Sym(fnName), idx)
}

func (e *asmEmitter) emitf(format string, args ...any) {
	fmt.Fprintf(&e.b, "\t"+format+"\n", args...)
}

func (e *asmEmitter) newLabel(prefix string) string {
	e.labelSeq++
	return fmt.Sprintf(".L%s_%s%d", x64Sym(e.fn.Name), prefix, e.labelSeq)
}

func (e *asmEmitter) regOf(op machine.Operand) (int, error) {
	switch op.Kind {
	case machine.OpndPhys:
		return op.Phys, nil
	case machine.OpndReg:
		c, ok := e.color[op.Reg]
		if !ok {
			return 0, fmt.Errorf("v%d has no allocated register", op.Reg)
		}
		return c, nil
	}
	return 0, fmt.Errorf("operand %s is not a register", op)
}

func (e *asmEmitter) dstOf(in *machine.Instr) (int, error) {
	if in.HasPhysDst {
		return in.DstPhys, nil
	}
	if in.Dst < 0 {
		return 0, fmt.Errorf("instruction %s has no destination", in.Op)
	}
	c, ok := e.color[in.Dst]
	if !ok {
		return 0, fmt.Errorf("v%d has no allocated register", in.Dst)
	}
	return c, nil
}

// operandReg returns a register holding op, materializing immediates/symbols
// into tmp when needed.
func (e *asmEmitter) operandReg(op machine.Operand, tmp int) (int, error) {
	switch op.Kind {
	case machine.OpndPhys, machine.OpndReg:
		return e.regOf(op)
	case machine.OpndImm:
		e.emitf("mov %s, %d", regName(tmp), op.Imm)
		return tmp, nil
	case machine.OpndSym:
		e.emitLa(tmp, op)
		return tmp, nil
	}
	return 0, fmt.Errorf("cannot use operand %s as a register", op)
}

// emitLoadOperand materializes op into physical register dst.
func (e *asmEmitter) emitLoadOperand(dst int, op machine.Operand) error {
	switch op.Kind {
	case machine.OpndImm:
		if dst >= 0 && dst < RegR8 && op.Imm >= 0 && op.Imm <= 0x7fffffff {
			e.emitf("mov %s, %d", reg32Name(dst), op.Imm)
		} else {
			e.emitf("mov %s, %d", regName(dst), op.Imm)
		}
	case machine.OpndSym:
		e.emitLa(dst, op)
	case machine.OpndPhys, machine.OpndReg:
		r, err := e.regOf(op)
		if err != nil {
			return err
		}
		if r != dst {
			e.emitf("mov %s, %s", regName(dst), regName(r))
		}
	default:
		return fmt.Errorf("unsupported move source %s", op)
	}
	return nil
}

func (e *asmEmitter) emitLa(dst int, op machine.Operand) {
	if op.Sym == "" {
		e.emitf("mov %s, 0", regName(dst))
		return
	}
	e.emitf("lea %s, %s", regName(dst), ripMem(op.Sym, op.Offset))
}

func ripMem(sym string, off int64) string {
	if off == 0 {
		return "[" + "rip+" + sym + "]"
	}
	return fmt.Sprintf("[rip+%s%+d]", sym, off)
}

// memOperand renders a memory operand: register base+offset, stack slot or
// RIP-relative symbol+offset.
func (e *asmEmitter) memOperand(op machine.Operand) (string, error) {
	switch op.Kind {
	case machine.OpndPhys:
		return regMem(op.Phys, op.Offset), nil
	case machine.OpndReg:
		r, err := e.regOf(op)
		if err != nil {
			return "", err
		}
		return regMem(r, op.Offset), nil
	case machine.OpndSlot:
		if op.Slot < 0 || op.Slot >= len(e.fn.Slots) || e.fn.Slots[op.Slot] == nil {
			return "", fmt.Errorf("invalid stack slot %d", op.Slot)
		}
		return regMem(RegRSP, e.fn.Slots[op.Slot].Offset+op.Offset), nil
	case machine.OpndSym:
		if op.Sym == "" {
			return "", fmt.Errorf("empty symbol memory operand")
		}
		return ripMem(op.Sym, op.Offset), nil
	}
	return "", fmt.Errorf("unsupported memory base operand %s", op)
}

func regMem(r int, off int64) string {
	if off == 0 {
		return "[" + regName(r) + "]"
	}
	return fmt.Sprintf("[%s%+d]", regName(r), off)
}

// memWithWidth prefixes a memory operand with its size keyword for narrow
// accesses (needed when the other operand's register name cannot encode width).
func memWithWidth(mem string, bits int) string {
	switch bits {
	case 8:
		return "byte " + mem
	case 16:
		return "word " + mem
	case 32:
		return "dword " + mem
	case 64:
		return "qword " + mem
	}
	return mem
}

func x64CommutativeALU(mnem string) bool {
	switch mnem {
	case "add", "imul", "and", "or", "xor":
		return true
	}
	return false
}

// emitBinary handles the x64 two-address ALU ops dst = a OP b. The second
// source is preserved through scratch when it aliases dst. For commutative
// ops, when only the second source aliases dst, the instruction already has
// the needed value in dst and can operate on the first source directly,
// avoiding a scratch save and source move.
func (e *asmEmitter) emitBinary(in *machine.Instr, a, b machine.Operand, mnem string) error {
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	ar, err := e.regOf(a)
	if err != nil {
		return err
	}
	br, err := e.regOf(b)
	if err != nil {
		return err
	}
	bits, signed := e.dstWidthSigned(in)
	commute := x64CommutativeALU(mnem)
	if bits <= 32 {
		if br == d && ar != d && commute {
			e.emitf("%s %s, %s", mnem, reg32Name(d), reg32Name(ar))
			if signed {
				e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
			}
			return nil
		}
		if br == d {
			e.emitf("mov %s, %s", reg32Name(scratch1), reg32Name(br))
			br = scratch1
		}
		if ar != d {
			e.emitf("mov %s, %s", reg32Name(d), reg32Name(ar))
		}
		e.emitf("%s %s, %s", mnem, reg32Name(d), reg32Name(br))
		if signed {
			e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
		}
		return nil
	}
	if br == d && ar != d && commute {
		e.emitf("%s %s, %s", mnem, regName(d), regName(ar))
		return nil
	}
	if br == d {
		e.emitf("mov %s, %s", regName(scratch1), regName(br))
		br = scratch1
	}
	if ar != d {
		e.emitf("mov %s, %s", regName(d), regName(ar))
	}
	e.emitf("%s %s, %s", mnem, regName(d), regName(br))
	return nil
}

// emitMulMem emits `imul dst, dword/qword [addr]` for OpX64MulMem. The source
// register is moved into dst when needed because x86 two-address imul keeps
// one multiplicand in the destination register.
func (e *asmEmitter) emitMulMem(in *machine.Instr) error {
	if len(in.Args) != 2 {
		return fmt.Errorf("x64mulmem needs 2 operands")
	}
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	ar, err := e.regOf(in.Args[0])
	if err != nil {
		return err
	}
	mem, err := e.memOperand(in.Args[1])
	if err != nil {
		return err
	}
	bits, signed := e.dstWidthSigned(in)
	if bits > 32 {
		if ar != d {
			e.emitf("mov %s, %s", regName(d), regName(ar))
		}
		e.emitf("imul %s, %s", regName(d), memWithWidth(mem, 64))
		return nil
	}
	if ar != d {
		e.emitf("mov %s, %s", reg32Name(d), reg32Name(ar))
	}
	e.emitf("imul %s, %s", reg32Name(d), memWithWidth(mem, 32))
	if signed {
		e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
	}
	return nil
}

// emitLeaIdx emits the scaled-index LEA selected by target lowering:
// dst = base + index*scale + disp (scale 1/2/4/8, disp imm32).
func (e *asmEmitter) emitLeaIdx(in *machine.Instr) error {
	if len(in.Args) != 4 {
		return fmt.Errorf("x64leaidx needs 4 operands")
	}
	base, err := e.regOf(in.Args[0])
	if err != nil {
		return err
	}
	index, err := e.regOf(in.Args[1])
	if err != nil {
		return err
	}
	if in.Args[2].Kind != machine.OpndImm || in.Args[3].Kind != machine.OpndImm {
		return fmt.Errorf("x64leaidx scale/disp must be immediates")
	}
	scale := in.Args[2].Imm
	if scale != 1 && scale != 2 && scale != 4 && scale != 8 {
		return fmt.Errorf("x64leaidx bad scale %d", scale)
	}
	disp := in.Args[3].Imm
	if !fitsImm32(disp) {
		return fmt.Errorf("x64leaidx displacement %d does not fit imm32", disp)
	}
	if index == RegRSP {
		return fmt.Errorf("x64leaidx cannot use rsp as an index register")
	}
	mem := fmt.Sprintf("[%s+%s", regName(base), regName(index))
	if scale != 1 {
		mem += fmt.Sprintf("*%d", scale)
	}
	if disp != 0 {
		mem += fmt.Sprintf("%+d", disp)
	}
	mem += "]"
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	bits, signed := e.dstWidthSigned(in)
	if bits <= 32 {
		e.emitf("lea %s, %s", reg32Name(d), mem)
		if signed {
			e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
		}
		return nil
	}
	e.emitf("lea %s, %s", regName(d), mem)
	return nil
}

// emitMulImm selects x86 three-operand imul dst, src, imm32 for an OpMul with
// one immediate operand. The destination does not need to alias the source.
func (e *asmEmitter) emitMulImm(in *machine.Instr) (bool, error) {
	if len(in.Args) != 2 {
		return false, nil
	}
	var src machine.Operand
	var imm int64
	found := false
	for i := 0; i < 2; i++ {
		a, b := in.Args[i], in.Args[1-i]
		if a.Kind == machine.OpndImm && (b.Kind == machine.OpndReg || b.Kind == machine.OpndPhys) {
			src, imm, found = b, a.Imm, true
			break
		}
	}
	if !found {
		return false, nil
	}
	d, err := e.dstOf(in)
	if err != nil {
		return false, err
	}
	ar, err := e.regOf(src)
	if err != nil {
		return false, err
	}
	bits, signed := e.dstWidthSigned(in)
	if bits <= 32 {
		e.emitf("imul %s, %s, %d", reg32Name(d), reg32Name(ar), int32(imm))
		if signed {
			e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
		}
		return true, nil
	}
	if !fitsImm32(imm) {
		// Materialize an out-of-range constant and fall back to two-address imul.
		e.emitf("mov %s, %d", regName(scratch0), imm)
		tmp := &machine.Instr{
			Op: machine.OpMul, Dst: in.Dst, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []machine.Operand{src, machine.Reg(scratch0)},
		}
		return true, e.emitBinary(tmp, src, machine.Reg(scratch0), "imul")
	}
	e.emitf("imul %s, %s, %d", regName(d), regName(ar), imm)
	return true, nil
}

// emitAddLea selects x64 LEA for a three-address integer/pointer add. LEA
// computes dst = a + b without requiring a two-address copy and without
// touching EFLAGS (the MIR does not read flags from OpAdd). Returns false when
// the operands cannot be encoded as a LEA address, falling back to add.
func (e *asmEmitter) emitAddLea(in *machine.Instr) (bool, error) {
	if len(in.Args) != 2 {
		return false, nil
	}
	ka, kb := in.Args[0].Kind, in.Args[1].Kind
	if (ka != machine.OpndReg && ka != machine.OpndPhys) ||
		(kb != machine.OpndReg && kb != machine.OpndPhys) {
		return false, nil
	}
	d, err := e.dstOf(in)
	if err != nil {
		return false, err
	}
	ar, err := e.regOf(in.Args[0])
	if err != nil {
		return false, err
	}
	br, err := e.regOf(in.Args[1])
	if err != nil {
		return false, err
	}
	base, index := ar, br
	if index == RegRSP && base != RegRSP {
		base, index = index, base
	}
	if index == RegRSP {
		return false, nil
	}
	bits, signed := e.dstWidthSigned(in)
	// When one source already lives in dst, a two-address add is shorter than
	// LEA. This is safe unless a standalone flag producer/consumer sequence
	// needs EFLAGS preserved across the instruction.
	if !e.preserveFlags && (ar == d || br == d) {
		src := ar
		if ar == d {
			src = br
		}
		if bits <= 32 {
			e.emitf("add %s, %s", reg32Name(d), reg32Name(src))
			if signed {
				e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
			}
			return true, nil
		}
		e.emitf("add %s, %s", regName(d), regName(src))
		return true, nil
	}
	if bits <= 32 {
		e.emitf("lea %s, [%s+%s]", reg32Name(d), regName(base), regName(index))
		if signed {
			e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
		}
		return true, nil
	}
	e.emitf("lea %s, [%s+%s]", regName(d), regName(base), regName(index))
	return true, nil
}

// emitAddImmLea selects LEA for dst = a + imm32, avoiding a two-address copy
// and flags write.
func (e *asmEmitter) emitAddImmLea(in *machine.Instr) (bool, error) {
	if len(in.Args) != 2 || in.Args[1].Kind != machine.OpndImm {
		return false, nil
	}
	ka := in.Args[0].Kind
	if ka != machine.OpndReg && ka != machine.OpndPhys {
		return false, nil
	}
	imm := in.Args[1].Imm
	if !fitsImm32(imm) {
		return false, nil
	}
	d, err := e.dstOf(in)
	if err != nil {
		return false, err
	}
	ar, err := e.regOf(in.Args[0])
	if err != nil {
		return false, err
	}
	bits, signed := e.dstWidthSigned(in)
	if imm == 0 && ar == d && bits > 32 {
		return true, nil
	}
	if !e.preserveFlags && ar == d && imm != 0 {
		if bits <= 32 {
			switch imm {
			case 1:
				e.emitf("inc %s", reg32Name(d))
			case -1:
				e.emitf("dec %s", reg32Name(d))
			default:
				e.emitf("add %s, %d", reg32Name(d), imm)
			}
			if signed {
				e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
			}
			return true, nil
		}
		switch imm {
		case 1:
			e.emitf("inc %s", regName(d))
		case -1:
			e.emitf("dec %s", regName(d))
		default:
			e.emitf("add %s, %d", regName(d), imm)
		}
		return true, nil
	}
	mem := "[" + regName(ar) + "]"
	if imm != 0 {
		mem = fmt.Sprintf("[%s%+d]", regName(ar), imm)
	}
	if bits <= 32 {
		e.emitf("lea %s, %s", reg32Name(d), mem)
		if signed {
			e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
		}
		return true, nil
	}
	e.emitf("lea %s, %s", regName(d), mem)
	return true, nil
}

func (e *asmEmitter) emitImmBin(in *machine.Instr, a machine.Operand, imm int64, mnem string) error {
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	ar, err := e.regOf(a)
	if err != nil {
		return err
	}
	bits, signed := e.dstWidthSigned(in)
	if bits <= 32 {
		if ar != d {
			e.emitf("mov %s, %s", reg32Name(d), reg32Name(ar))
		}
		e.emitf("%s %s, %d", mnem, reg32Name(d), imm)
		// An AND with a mask whose bit 31 is clear always produces a
		// non-negative i32, so the 32-bit write's zero-extension is already
		// the canonical signed representation; movsxd is redundant.
		nonNegative := in.Op == machine.OpAndImm && int32(imm) >= 0
		if signed && !nonNegative {
			e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
		}
		return nil
	}
	if ar != d {
		e.emitf("mov %s, %s", regName(d), regName(ar))
	}
	e.emitf("%s %s, %d", mnem, regName(d), imm)
	return nil
}

func (e *asmEmitter) dstWidthSigned(in *machine.Instr) (int, bool) {
	if in != nil && in.Dst >= 0 && in.Dst < len(e.fn.VRegs) && e.fn.VRegs[in.Dst] != nil {
		v := e.fn.VRegs[in.Dst]
		bits := v.Bits
		if bits <= 0 {
			bits = 64
		}
		return bits, v.Signed
	}
	return 64, false
}

// emitImmShift keeps 32-bit shifts inside the 32-bit register width and
// restores the sign-extended 64-bit value representation for signed results.
// Shifting the sign-extended 64-bit register directly sign-extends from bit 63
// instead of bit 31, turning negative i32 bit-field extractions positive.
// emitAndMask uses movzx for AND with a low-byte/word mask (255/65535) on a
// 32-bit result: the zero-extended destination already satisfies the 32-bit
// value representation, avoiding a copy + and (+ movsxd).
func (e *asmEmitter) emitAndMask(in *machine.Instr) (bool, error) {
	if len(in.Args) != 2 || in.Args[1].Kind != machine.OpndImm {
		return false, nil
	}
	ka := in.Args[0].Kind
	if ka != machine.OpndReg && ka != machine.OpndPhys {
		return false, nil
	}
	imm := in.Args[1].Imm
	if imm != 255 && imm != 65535 {
		return false, nil
	}
	bits, _ := e.dstWidthSigned(in)
	if bits > 32 {
		return false, nil
	}
	d, err := e.dstOf(in)
	if err != nil {
		return false, err
	}
	ar, err := e.regOf(in.Args[0])
	if err != nil {
		return false, err
	}
	if imm == 255 {
		e.emitf("movzx %s, %s", reg32Name(d), reg8Name(ar))
	} else {
		e.emitf("movzx %s, %s", reg32Name(d), reg16Name(ar))
	}
	return true, nil
}

// emitAddImmMask8 emits (src + imm8) & 0xff with zero extension. When the
// destination aliases the source, an in-place byte add is smaller than a
// 32-bit lea; otherwise the lea form is used to remain three-address.
func (e *asmEmitter) emitAddImmMask8(in *machine.Instr) error {
	if len(in.Args) != 2 || in.Args[1].Kind != machine.OpndImm {
		return fmt.Errorf("x64addimmmask8 malformed")
	}
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	ar, err := e.regOf(in.Args[0])
	if err != nil {
		return err
	}
	imm := int8(in.Args[1].Imm)
	if d == ar && !e.preserveFlags {
		e.emitf("add %s, %d", reg8Name(d), imm)
	} else {
		e.emitf("lea %s, %s", reg32Name(d), regMem(ar, int64(imm)))
	}
	e.emitf("movzx %s, %s", reg32Name(d), reg8Name(d))
	return nil
}

func (e *asmEmitter) emitImmShift(in *machine.Instr, a machine.Operand, imm int64, mnem string) error {
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	ar, err := e.regOf(a)
	if err != nil {
		return err
	}
	bits, signed := e.dstWidthSigned(in)
	if in.Op == machine.OpShlImm && imm >= 1 && imm <= 3 && ar != RegRSP {
		scale := int64(1) << uint(imm)
		mem := fmt.Sprintf("[%s*%d]", regName(ar), scale)
		if bits <= 32 {
			e.emitf("lea %s, %s", reg32Name(d), mem)
			if signed {
				e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
			}
			return nil
		}
		e.emitf("lea %s, %s", regName(d), mem)
		return nil
	}
	if bits <= 32 {
		if ar != d {
			e.emitf("mov %s, %s", reg32Name(d), reg32Name(ar))
		}
		e.emitf("%s %s, %d", mnem, reg32Name(d), imm)
		if signed {
			e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
		}
		return nil
	}
	if ar != d {
		e.emitf("mov %s, %s", regName(d), regName(ar))
	}
	e.emitf("%s %s, %d", mnem, regName(d), imm)
	return nil
}

func (e *asmEmitter) emitPrologue(fn *machine.Function, paramColors []int) error {
	// SysV64 variadic functions receive the number of vector registers used in
	// AL. Preserve it in the reserved scratch register before the stack probe
	// (which uses RAX) or parameter moves can clobber it.
	if e.frame.hasVaSave {
		e.emitf("movzx %s, %s", reg32Name(scratch1), reg8Name(RegRAX))
	}
	// Large frames must touch each new stack page in order so the OS moves
	// the guard page; a single `sub rsp, N` followed by a write near rsp can
	// fault past an uncommitted page on Windows. Frames below one page need no
	// probe.
	if e.frame.size >= 4096 {
		e.emitLargeStackAlloc(e.frame.size)
	} else if e.frame.size > 0 {
		e.emitf("sub %s, %d", regName(RegRSP), e.frame.size)
	}
	for _, r := range e.frame.savedRegs {
		if isXMM(r) {
			e.emitf("movdqu [%s+%d], %s", regName(RegRSP), e.frame.saveOffsets[r], xmmName(r))
		} else {
			e.emitf("mov [%s+%d], %s", regName(RegRSP), e.frame.saveOffsets[r], regName(r))
		}
	}
	if e.frame.hasVaSave {
		e.emitVaSavePrologue()
	}
	return e.emitParams(fn, paramColors)
}

// emitVaSavePrologue fills the SysV64 variadic register save area with the
// incoming GP argument registers and (when AL != 0) the eight SSE argument
// registers. It runs before parameter moves so the ABI registers still hold
// their incoming values.
func (e *asmEmitter) emitVaSavePrologue() {
	base := e.frame.vaSaveOffset
	for i, r := range e.abi.IntArgRegs() {
		e.emitf("mov [%s+%d], %s", regName(RegRSP), base+int64(i)*8, regName(r))
	}
	skip := e.newLabel("vaskip")
	e.emitf("test %s, %s", reg32Name(scratch1), reg32Name(scratch1))
	e.emitf("jz %s", skip)
	for i, r := range e.abi.FloatArgRegs() {
		e.emitf("movdqu [%s+%d], %s", regName(RegRSP), base+48+int64(i)*16, xmmName(r))
	}
	fmt.Fprintf(&e.b, "%s:\n", skip)
}

// emitSysVVaStart initializes the private 24-byte SysV64 va_list structure
// (gp_offset, fp_offset, overflow_arg_area, reg_save_area) and returns its
// address in dst. The named argument positions determine the initial register
// offsets and where the overflow (stack) area begins.
func (e *asmEmitter) emitSysVVaStart(in *machine.Instr, dst int) error {
	structOff, ok := e.frame.vaStructOffsets[in]
	if !ok || !e.frame.hasVaSave {
		return fmt.Errorf("SysV64 va_start has no frame storage")
	}
	n := int(in.Size)
	if n < 0 || n > len(e.fn.Params) {
		return fmt.Errorf("SysV64 va_start fixed parameter count %d out of range (%d)", n, len(e.fn.Params))
	}
	infos := make([]x64ArgInfo, n)
	for i := 0; i < n; i++ {
		cls, bits := e.vregClass(e.fn.Params[i])
		infos[i] = x64ArgInfo{class: cls, bits: bits}
	}
	locs, stackOff := x64LayoutArgs(e.abi, infos)
	gpRegs, fpRegs := 0, 0
	for _, loc := range locs {
		if loc.onStack {
			continue
		}
		if loc.isFloat() {
			if loc.reg >= RegXMM0 {
				fpRegs++
			}
		} else {
			gpRegs++
		}
	}
	gpOffset := int64(gpRegs) * 8
	fpOffset := int64(48 + fpRegs*16)
	overflow := e.frame.size + 8 + stackOff
	e.emitf("lea %s, [%s+%d]", regName(dst), regName(RegRSP), structOff)
	e.emitf("mov %s, %d", memWithWidth(regMem(dst, 0), 32), gpOffset)
	e.emitf("mov %s, %d", memWithWidth(regMem(dst, 4), 32), fpOffset)
	e.emitf("lea %s, [%s+%d]", regName(scratch0), regName(RegRSP), overflow)
	e.emitf("mov %s, %s", regMem(dst, 8), regName(scratch0))
	e.emitf("lea %s, [%s+%d]", regName(scratch0), regName(RegRSP), e.frame.vaSaveOffset)
	e.emitf("mov %s, %s", regMem(dst, 16), regName(scratch0))
	return nil
}

func (e *asmEmitter) emitLargeStackAlloc(size int64) {
	loop := e.newLabel("probe")
	done := e.newLabel("probed")
	e.emitf("mov %s, %d", regName(RegRAX), size)
	fmt.Fprintf(&e.b, "%s:\n", loop)
	e.emitf("sub %s, 4096", regName(RegRSP))
	e.emitf("mov %s, [%s]", regName(scratch0), regName(RegRSP))
	e.emitf("sub %s, 4096", regName(RegRAX))
	e.emitf("cmp %s, 4096", regName(RegRAX))
	e.emitf("ja %s", loop)
	e.emitf("test %s, %s", regName(RegRAX), regName(RegRAX))
	e.emitf("jz %s", done)
	e.emitf("sub %s, %s", regName(RegRSP), regName(RegRAX))
	e.emitf("mov %s, [%s]", regName(scratch0), regName(RegRSP))
	fmt.Fprintf(&e.b, "%s:\n", done)
}

func (e *asmEmitter) emitParams(fn *machine.Function, paramColors []int) error {
	if len(fn.ParamBits) != len(fn.Params) {
		return fmt.Errorf("parameter signature mismatch (%d vs %d)", len(fn.ParamBits), len(fn.Params))
	}
	infos := make([]x64ArgInfo, len(fn.Params))
	for i, p := range fn.Params {
		cls, bits := e.vregClass(p)
		infos[i] = x64ArgInfo{class: cls, bits: bits}
	}
	locs, _ := x64LayoutArgs(e.abi, infos)
	spilled := func(i int) bool { return i < len(fn.ParamSlots) && fn.ParamSlots[i] >= 0 }

	// Variadic Win64 functions read variadic arguments from the contiguous
	// home-space/stack argument area. Save the four integer argument registers
	// into the caller-provided shadow home slots before parameter moves can
	// overwrite them; floating variadic arguments are duplicated into their
	// matching GP registers by the caller.
	if fn.Variadic && !e.abi.FloatArgRegsIndependent() {
		for i, r := range e.abi.IntArgRegs() {
			off := e.frame.size + 8 + int64(i)*int64(e.abi.WordBytes())
			e.emitf("mov [%s+%d], %s", regName(RegRSP), off, regName(r))
		}
	}

	// 1. Spilled parameters: save the incoming register (or copy an incoming
	// stack slot) before any parallel parameter move can overwrite it.
	for i := range fn.Params {
		if !spilled(i) {
			continue
		}
		loc := locs[i]
		slot := fn.Slots[fn.ParamSlots[i]]
		if slot == nil {
			return fmt.Errorf("parameter %d has invalid spill slot", i)
		}
		if loc.onStack {
			inOff := e.frame.size + 8 + loc.stack
			if loc.isFloat() {
				suf, _ := xmmSuffix(loc.bits)
				e.emitf("mov%s %s, [%s+%d]", suf, xmmName(scratchXMM), regName(RegRSP), inOff)
				e.emitf("mov%s [%s+%d], %s", suf, regName(RegRSP), slot.Offset, xmmName(scratchXMM))
			} else {
				e.emitf("mov %s, [%s+%d]", regName(scratch0), regName(RegRSP), inOff)
				e.emitf("mov [%s+%d], %s", regName(RegRSP), slot.Offset, regName(scratch0))
			}
			continue
		}
		if loc.reg < 0 {
			return fmt.Errorf("parameter %d has neither ABI register nor stack location", i)
		}
		if err := e.emitStorePhys(regMem(RegRSP, slot.Offset), loc.reg, loc.bits); err != nil {
			return fmt.Errorf("spill parameter %d: %w", i, err)
		}
	}
	// 2. Register parameters: a true parallel copy handles cycles.
	var moves []parallelMove
	for i := range fn.Params {
		loc := locs[i]
		if loc.onStack || loc.reg < 0 || spilled(i) {
			continue
		}
		if i >= len(paramColors) || paramColors[i] < 0 {
			return fmt.Errorf("parameter %d has no color", i)
		}
		moves = append(moves, parallelMove{dst: paramColors[i], src: machine.Phys(loc.reg)})
	}
	for _, in := range resolveParallel(moves, scratch0) {
		if err := e.emitInstr(in); err != nil {
			return err
		}
	}
	// 3. Stack parameters, after register moves so their colors may reuse the
	// (now dead) incoming ABI registers.
	for i := range fn.Params {
		loc := locs[i]
		if !loc.onStack || spilled(i) {
			continue
		}
		if i >= len(paramColors) || paramColors[i] < 0 {
			return fmt.Errorf("parameter %d has no color", i)
		}
		inOff := e.frame.size + 8 + loc.stack
		bits := loc.bits
		if !loc.isFloat() {
			bits = 64
		}
		if err := e.emitLoadPhys(paramColors[i], regMem(RegRSP, inOff), bits, false); err != nil {
			return fmt.Errorf("load stack parameter %d: %w", i, err)
		}
	}
	// 4. Normalize sub-64-bit integer parameters into the extended 64-bit
	// representation used by the body (signed values sign-extended, unsigned
	// values zero-extended). ABI callers may leave undefined upper bits in
	// 32-bit registers or stack slots.
	for i := range fn.Params {
		if spilled(i) || i >= len(paramColors) || paramColors[i] < 0 {
			continue
		}
		cls, bits := e.vregClass(fn.Params[i])
		if cls == machine.FPR32 || cls == machine.FPR64 || bits <= 0 || bits >= 64 {
			continue
		}
		signed := false
		if fn.Params[i] >= 0 && fn.Params[i] < len(fn.VRegs) && fn.VRegs[fn.Params[i]] != nil {
			signed = fn.VRegs[fn.Params[i]].Signed
		}
		r := paramColors[i]
		switch {
		case bits > 16:
			if signed {
				e.emitf("movsxd %s, %s", regName(r), reg32Name(r))
			} else {
				e.emitf("mov %s, %s", reg32Name(r), reg32Name(r))
			}
		case bits > 8:
			if signed {
				e.emitf("movsx %s, %s", regName(r), reg16Name(r))
			} else {
				e.emitf("movzx %s, %s", regName(r), reg16Name(r))
			}
		default:
			if signed {
				e.emitf("movsx %s, %s", regName(r), reg8Name(r))
			} else {
				e.emitf("movzx %s, %s", regName(r), reg8Name(r))
			}
		}
	}
	return nil
}

func (e *asmEmitter) emitEpilogue(in *machine.Instr) error {
	if len(in.Args) == 1 {
		r, err := e.regOf(in.Args[0])
		if err != nil {
			return err
		}
		cls, _ := e.operandClassBits(in.Args[0])
		if cls == machine.FPR32 || cls == machine.FPR64 {
			fret := e.abi.FloatReturnRegs()
			ret := RegXMM0
			if len(fret) > 0 {
				ret = fret[0]
			}
			if r != ret {
				e.emitXMMMove(ret, r)
			}
		} else {
			ret := RegRAX
			if rr := e.abi.ReturnRegs(); len(rr) > 0 {
				ret = rr[0]
			}
			if r != ret {
				e.emitf("mov %s, %s", regName(ret), regName(r))
			}
		}
	}
	for i := len(e.frame.savedRegs) - 1; i >= 0; i-- {
		r := e.frame.savedRegs[i]
		if isXMM(r) {
			e.emitf("movdqu %s, [%s+%d]", xmmName(r), regName(RegRSP), e.frame.saveOffsets[r])
		} else {
			e.emitf("mov %s, [%s+%d]", regName(r), regName(RegRSP), e.frame.saveOffsets[r])
		}
	}
	if e.frame.size > 0 {
		e.emitf("add %s, %d", regName(RegRSP), e.frame.size)
	}
	e.emitf("ret")
	return nil
}

// slotArgInfo resolves a private spill-slot call operand to its memory operand
// and the owner vreg's width/signedness so the emitter can load it with the
// same extension convention as a register value.
func (e *asmEmitter) slotArgInfo(op machine.Operand) (mem string, bits int, signed bool, err error) {
	if op.Kind != machine.OpndSlot {
		return "", 0, false, fmt.Errorf("not a stack slot operand: %s", op)
	}
	mem, err = e.memOperand(op)
	if err != nil {
		return "", 0, false, err
	}
	bits = 64
	if e.fn != nil && op.Slot >= 0 && op.Slot < len(e.fn.Slots) && e.fn.Slots[op.Slot] != nil {
		owner := e.fn.Slots[op.Slot].VReg
		if owner >= 0 && owner < len(e.fn.VRegs) && e.fn.VRegs[owner] != nil {
			v := e.fn.VRegs[owner]
			if v.Bits > 0 {
				bits = v.Bits
			}
			signed = v.Signed
		}
	}
	if bits < 8 {
		bits = 8
	}
	return mem, bits, signed, nil
}

// emitTailCall moves up to four register arguments into their ABI locations
// and jumps directly to the callee. The caller's shadow space and stack
// alignment are inherited by the callee, so no frame or return sequence is
// emitted. Slot/stack arguments and variadic targets are excluded by the
// tail-call folding pass.
func (e *asmEmitter) emitTailCall(in *machine.Instr) error {
	if in.Callee == "" {
		return fmt.Errorf("x64tailcall missing callee")
	}
	if len(in.Args) == 0 {
		e.emitf("jmp %s", x64Sym(in.Callee))
		return nil
	}
	if len(in.Args) > 4 {
		return fmt.Errorf("x64tailcall too many arguments (%d)", len(in.Args))
	}
	infos := make([]x64ArgInfo, len(in.Args))
	for i, a := range in.Args {
		cls, bits := e.operandClassBits(a)
		infos[i] = x64ArgInfo{class: cls, bits: bits}
	}
	locs, _ := x64LayoutArgs(e.abi, infos)
	var moves []parallelMove
	for i, a := range in.Args {
		loc := locs[i]
		if loc.onStack || loc.reg < 0 {
			return fmt.Errorf("x64tailcall arg %d requires a stack slot", i)
		}
		var src machine.Operand
		switch a.Kind {
		case machine.OpndReg, machine.OpndPhys:
			r, err := e.regOf(a)
			if err != nil {
				return err
			}
			src = machine.Phys(r)
		case machine.OpndImm, machine.OpndSym:
			if loc.isFloat() {
				return fmt.Errorf("x64tailcall arg %d: float operand %s must be in a register", i, a)
			}
			src = a
		default:
			return fmt.Errorf("x64tailcall arg %d: unsupported operand %s", i, a)
		}
		moves = append(moves, parallelMove{dst: loc.reg, src: src})
	}
	for _, cp := range resolveParallel(moves, scratch0) {
		if err := e.emitInstr(cp); err != nil {
			return err
		}
	}
	e.emitf("jmp %s", x64Sym(in.Callee))
	return nil
}

func (e *asmEmitter) emitCall(in *machine.Instr) error {
	args := in.Args
	var targetOp machine.Operand
	if in.Indirect {
		if len(args) == 0 {
			return fmt.Errorf("indirect call without target")
		}
		targetOp = args[0]
		args = args[1:]
	} else if in.Callee == "" {
		return fmt.Errorf("direct call without callee")
	}
	infos := make([]x64ArgInfo, len(args))
	for i, a := range args {
		cls, bits := e.operandClassBits(a)
		infos[i] = x64ArgInfo{class: cls, bits: bits}
	}
	locs, _ := x64LayoutArgs(e.abi, infos)
	// Stack arguments first, before register moves clobber sources.
	for i, a := range args {
		loc := locs[i]
		if !loc.onStack {
			continue
		}
		mem := regMem(RegRSP, loc.stack)
		if loc.isFloat() {
			if a.Kind == machine.OpndSlot {
				inMem, bits, _, err := e.slotArgInfo(a)
				if err != nil {
					return fmt.Errorf("call stack arg %d: %w", i, err)
				}
				if err := e.emitLoadPhys(scratchXMM, inMem, bits, false); err != nil {
					return fmt.Errorf("call stack arg %d: %w", i, err)
				}
				if err := e.emitStorePhys(mem, scratchXMM, loc.bits); err != nil {
					return fmt.Errorf("call stack arg %d: %w", i, err)
				}
				continue
			}
			if a.Kind != machine.OpndReg && a.Kind != machine.OpndPhys {
				return fmt.Errorf("call stack arg %d: float operand %s must be in a register", i, a)
			}
			r, err := e.regOf(a)
			if err != nil {
				return fmt.Errorf("call stack arg %d: %w", i, err)
			}
			if err := e.emitStorePhys(mem, r, loc.bits); err != nil {
				return fmt.Errorf("call stack arg %d: %w", i, err)
			}
		} else if a.Kind == machine.OpndSlot {
			inMem, bits, signed, err := e.slotArgInfo(a)
			if err != nil {
				return fmt.Errorf("call stack arg %d: %w", i, err)
			}
			if err := e.emitLoadPhys(scratch1, inMem, bits, signed); err != nil {
				return fmt.Errorf("call stack arg %d: %w", i, err)
			}
			e.emitf("mov %s, %s", mem, regName(scratch1))
		} else {
			r, err := e.operandReg(a, scratch1)
			if err != nil {
				return fmt.Errorf("call stack arg %d: %w", i, err)
			}
			e.emitf("mov %s, %s", mem, regName(r))
		}
	}
	// Indirect target is captured before register moves clobber GPR inputs.
	targetReg := -1
	if in.Indirect {
		r, err := e.regOf(targetOp)
		if err != nil {
			return fmt.Errorf("indirect call target: %w", err)
		}
		if r != RegRAX {
			e.emitf("mov %s, %s", regName(RegRAX), regName(r))
		}
		targetReg = RegRAX
	}
	var moves []parallelMove
	for i, a := range args {
		loc := locs[i]
		if loc.onStack || loc.reg < 0 {
			continue
		}
		var src machine.Operand
		switch a.Kind {
		case machine.OpndReg, machine.OpndPhys:
			r, err := e.regOf(a)
			if err != nil {
				return err
			}
			src = machine.Phys(r)
		case machine.OpndImm, machine.OpndSym:
			if loc.isFloat() {
				return fmt.Errorf("call arg %d: float operand %s must be in a register", i, a)
			}
			src = a
		case machine.OpndSlot:
			// Materialized after register parallel moves so loading a slot
			// never overwrites a register still needed as a move source.
			continue
		default:
			return fmt.Errorf("call arg %d: unsupported operand %s", i, a)
		}
		moves = append(moves, parallelMove{dst: loc.reg, src: src})
	}
	for _, cp := range resolveParallel(moves, scratch0) {
		if err := e.emitInstr(cp); err != nil {
			return err
		}
	}
	for i, a := range args {
		loc := locs[i]
		if loc.onStack || loc.reg < 0 || a.Kind != machine.OpndSlot {
			continue
		}
		inMem, bits, signed, err := e.slotArgInfo(a)
		if err != nil {
			return fmt.Errorf("call arg %d: %w", i, err)
		}
		if err := e.emitLoadPhys(loc.reg, inMem, bits, signed); err != nil {
			return fmt.Errorf("call arg %d: %w", i, err)
		}
	}
	// Win64 variadic ABI: floating-point register arguments also occupy the
	// matching GP home slot so a variadic callee's flat va_list sees them.
	if !e.abi.FloatArgRegsIndependent() {
		argRegs := e.abi.IntArgRegs()
		for i := range args {
			loc := locs[i]
			if loc.onStack || !loc.isFloat() || loc.reg < RegXMM0 {
				continue
			}
			slot := loc.reg - RegXMM0
			if slot < 0 || slot >= len(argRegs) {
				continue
			}
			gp := argRegs[slot]
			if loc.bits == 32 {
				e.emitf("movd %s, %s", reg32Name(gp), xmmName(loc.reg))
			} else {
				e.emitf("movq %s, %s", regName(gp), xmmName(loc.reg))
			}
		}
	}
	// SysV64 variadic calls pass the number of vector argument registers in
	// AL. Indirect calls are treated conservatively because machine IR does not
	// carry the callee's variadic bit through a function pointer; saving the
	// target in R11 frees RAX for AL.
	if e.abi.FloatArgRegsIndependent() {
		variadic := in.Indirect
		if !variadic {
			for _, f := range e.m.Functions {
				if f != nil && f.Name == in.Callee && f.Variadic {
					variadic = true
					break
				}
			}
		}
		if variadic {
			count := 0
			for i := range args {
				loc := locs[i]
				if !loc.onStack && loc.isFloat() && loc.reg >= RegXMM0 {
					count++
				}
			}
			if count > 8 {
				count = 8
			}
			if in.Indirect {
				e.emitf("mov %s, %s", regName(scratch0), regName(RegRAX))
				e.emitf("mov %s, %d", reg32Name(RegRAX), count)
				e.emitf("call %s", regName(scratch0))
			} else {
				e.emitf("mov %s, %d", reg32Name(RegRAX), count)
				e.emitf("call %s", x64Sym(in.Callee))
			}
		} else if in.Indirect {
			e.emitf("call %s", regName(targetReg))
		} else {
			e.emitf("call %s", x64Sym(in.Callee))
		}
	} else if in.Indirect {
		e.emitf("call %s", regName(targetReg))
	} else {
		e.emitf("call %s", x64Sym(in.Callee))
	}
	if in.Dst >= 0 {
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		cls, _ := e.dstClassBits(in)
		if cls == machine.FPR32 || cls == machine.FPR64 {
			ret := RegXMM0
			if fr := e.abi.FloatReturnRegs(); len(fr) > 0 {
				ret = fr[0]
			}
			if d != ret {
				e.emitXMMMove(d, ret)
			}
		} else {
			ret := RegRAX
			if rr := e.abi.ReturnRegs(); len(rr) > 0 {
				ret = rr[0]
			}
			if d != ret {
				e.emitf("mov %s, %s", regName(d), regName(ret))
			}
		}
	}
	return nil
}

// x64CmpDirectImm reports whether an immediate can be encoded directly in the
// compare instruction at the given MIR width. 32-bit-ish compares normalize
// through int32 (matching the low 32-bit register operand); 64-bit compares
// need a sign-extendable imm32.
func x64CmpDirectImm(imm int64, width int) (int64, bool) {
	if width > 0 && width <= 32 {
		return int64(int32(imm)), true
	}
	if fitsImm32(imm) {
		return imm, true
	}
	return 0, false
}

// emitCompareOperands emits one x64 cmp for an MIR compare / fused cmp+jcc.
func (e *asmEmitter) emitCompareOperands(in *machine.Instr) error {
	if len(in.Args) != 2 {
		return fmt.Errorf("%s needs 2 operands", in.Op)
	}
	a, err := e.operandReg(in.Args[0], scratch1)
	if err != nil {
		return fmt.Errorf("cmp lhs: %w", err)
	}
	use32 := in.Width > 0 && in.Width <= 32
	reg := regName
	if use32 {
		reg = reg32Name
	}
	if in.Args[1].Kind == machine.OpndImm {
		if imm, ok := x64CmpDirectImm(in.Args[1].Imm, in.Width); ok {
			if imm == 0 && (in.Args[0].Kind == machine.OpndReg || in.Args[0].Kind == machine.OpndPhys) {
				// For a zero comparison, test r,r sets SF/ZF/PF identically to
				// cmp r,0 (CF=OF=0) and encodes shorter.
				e.emitf("test %s, %s", reg(a), reg(a))
				return nil
			}
			e.emitf("cmp %s, %d", reg(a), imm)
			return nil
		}
	}
	b, err := e.operandReg(in.Args[1], scratch0)
	if err != nil {
		return fmt.Errorf("cmp rhs: %w", err)
	}
	e.emitf("cmp %s, %s", reg(a), reg(b))
	return nil
}

func (e *asmEmitter) emitCmp(dst int, in *machine.Instr) error {
	if err := e.emitCompareOperands(in); err != nil {
		return err
	}
	cc, ok := condCC[in.Cond]
	if !ok {
		return fmt.Errorf("unsupported cmp condition %s", in.Cond)
	}
	// Write the byte result directly to the destination register instead of
	// the fixed AL register: this avoids clobbering an allocated RAX value
	// (and also removes a fixed-register dependency).
	d8 := reg8Name(dst)
	e.emitf("%s %s", cc.set, d8)
	e.emitf("movzx %s, %s", regName(dst), d8)
	return nil
}

// emitCondBr emits a branch on a materialized 0/1 condition vreg.
func (e *asmEmitter) emitCondBr(in *machine.Instr) error {
	if len(in.Args) != 1 {
		return fmt.Errorf("condbr needs condition operand")
	}
	if in.True == in.False {
		if in.True != e.nextBlock {
			e.emitf("jmp %s", blockLabel(e.fn.Name, in.True))
		}
		return nil
	}
	cond, err := e.regOf(in.Args[0])
	if err != nil {
		return fmt.Errorf("condbr condition: %w", err)
	}
	trueL := blockLabel(e.fn.Name, in.True)
	falseL := blockLabel(e.fn.Name, in.False)
	e.emitf("test %s, %s", regName(cond), regName(cond))
	switch {
	case in.True == e.nextBlock:
		e.emitf("jz %s", falseL)
	case in.False == e.nextBlock:
		e.emitf("jnz %s", trueL)
	default:
		e.emitf("jnz %s", trueL)
		e.emitf("jmp %s", falseL)
	}
	return nil
}

// emitCmpJcc emits the fused compare-and-branch terminator (OpX64CmpJcc).
// emitBitTestBranch emits `bt mask, index` (64-bit) and branches on CF:
// True when the membership bit is set, False otherwise.
func (e *asmEmitter) emitBitTestBranch(in *machine.Instr) error {
	if len(in.Args) != 2 {
		return fmt.Errorf("x64btjcc needs 2 operands")
	}
	mask, err := e.regOf(in.Args[0])
	if err != nil {
		return err
	}
	index, err := e.regOf(in.Args[1])
	if err != nil {
		return err
	}
	e.emitf("bt %s, %s", regName(mask), regName(index))
	e.emitJcc(in.True, in.False, "jc")
	return nil
}

// emitCmpLoadJcc emits `cmp reg, [mem]` followed by the conditional branch.
// The load width equals the compare width (32 or 64), so no extension is
// needed and the memory read stays in the flag-setting instruction.
// emitCmpSelect emits cmp + mov/mov/cmovcc for a fused compare-select. The
// compare sets flags, the two operand loads do not touch flags, and the cmov
// chooses the true value when the original comparison condition holds.
// x64InvertCond returns the negation of an integer condition.
func x64InvertCond(c machine.Cond) (machine.Cond, bool) {
	switch c {
	case machine.CondEq:
		return machine.CondNe, true
	case machine.CondNe:
		return machine.CondEq, true
	case machine.CondLt:
		return machine.CondGe, true
	case machine.CondLe:
		return machine.CondGt, true
	case machine.CondGt:
		return machine.CondLe, true
	case machine.CondGe:
		return machine.CondLt, true
	case machine.CondLtu:
		return machine.CondGeu, true
	case machine.CondLeu:
		return machine.CondGtu, true
	case machine.CondGtu:
		return machine.CondLeu, true
	case machine.CondGeu:
		return machine.CondLtu, true
	}
	return 0, false
}

func (e *asmEmitter) emitCmpSelect(in *machine.Instr) error {
	if len(in.Args) != 4 {
		return fmt.Errorf("x64cmpsel needs 4 operands")
	}
	ci := &machine.Instr{Op: machine.OpCmp, Cond: in.Cond, Width: in.Width, Args: in.Args[:2]}
	cc, ok := condCC[in.Cond]
	if !ok {
		return fmt.Errorf("unsupported condition %s", in.Cond)
	}
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	if d == scratch0 || d == scratch1 {
		return fmt.Errorf("x64cmpsel destination cannot be a scratch register")
	}
	emitCmp := func() error { return e.emitCompareOperands(ci) }
	trueOp, falseOp := in.Args[2], in.Args[3]
	// If one arm is already a register distinct from dst, use it directly as
	// the cmov source and materialize only the other arm into dst. If the
	// direct source is the false arm, invert the condition because dst starts
	// with the true arm.
	if trueOp.Kind == machine.OpndReg || trueOp.Kind == machine.OpndPhys {
		if tr, err := e.regOf(trueOp); err == nil && tr != d && tr != scratch0 && tr != scratch1 {
			if err := emitCmp(); err != nil {
				return err
			}
			if err := e.emitLoadOperandClass(d, falseOp); err != nil {
				return err
			}
			cmov := "cmov" + strings.TrimPrefix(cc.jcc, "j")
			e.emitf("%s %s, %s", cmov, regName(d), regName(tr))
			return nil
		}
	}
	if falseOp.Kind == machine.OpndReg || falseOp.Kind == machine.OpndPhys {
		if fr, err := e.regOf(falseOp); err == nil && fr != d && fr != scratch0 && fr != scratch1 {
			// When the true arm materialized into dst is the same immediate
			// as the compare RHS, load it first and use dst as the compare
			// register: cmp reg,reg is shorter than cmp reg,imm32. Loading
			// d before the compare is safe only when d does not alias lhs.
			reuseImm := false
			if trueOp.Kind == machine.OpndImm && ci.Args[1].Kind == machine.OpndImm &&
				ci.Args[1].Imm == trueOp.Imm && trueOp.Imm != 0 && fitsImm32(trueOp.Imm) {
				reuseImm = true
				if lhs := ci.Args[0]; lhs.Kind == machine.OpndReg || lhs.Kind == machine.OpndPhys {
					if lr, err := e.regOf(lhs); err != nil || lr == d {
						reuseImm = false
					}
				}
			}
			if reuseImm {
				if err := e.emitLoadOperandClass(d, trueOp); err != nil {
					return err
				}
				ci2 := *ci
				ci2.Args = []machine.Operand{ci.Args[0], machine.Phys(d)}
				if err := e.emitCompareOperands(&ci2); err != nil {
					return err
				}
			} else {
				if err := emitCmp(); err != nil {
					return err
				}
				if err := e.emitLoadOperandClass(d, trueOp); err != nil {
					return err
				}
			}
			inv, ok := x64InvertCond(in.Cond)
			if !ok {
				return fmt.Errorf("unsupported condition %s", in.Cond)
			}
			icc := condCC[inv]
			cmov := "cmov" + strings.TrimPrefix(icc.jcc, "j")
			e.emitf("%s %s, %s", cmov, regName(d), regName(fr))
			return nil
		}
	}
	if err := emitCmp(); err != nil {
		return err
	}
	if err := e.emitLoadOperandClass(scratch0, trueOp); err != nil {
		return err
	}
	if err := e.emitLoadOperandClass(d, falseOp); err != nil {
		return err
	}
	cmov := "cmov" + strings.TrimPrefix(cc.jcc, "j")
	e.emitf("%s %s, %s", cmov, regName(d), regName(scratch0))
	return nil
}

func (e *asmEmitter) emitCmpLoadJcc(in *machine.Instr) error {
	if len(in.Args) != 2 {
		return fmt.Errorf("x64cmploadjcc needs 2 operands")
	}
	cc, ok := condCC[in.Cond]
	if !ok {
		return fmt.Errorf("unsupported condition %s", in.Cond)
	}
	lhs, err := e.regOf(in.Args[0])
	if err != nil {
		return err
	}
	mem, err := e.memOperand(in.Args[1])
	if err != nil {
		return err
	}
	width := in.Width
	if width != 32 && width != 64 {
		return fmt.Errorf("x64cmploadjcc bad width %d", width)
	}
	reg := regName
	if width == 32 {
		reg = reg32Name
	}
	e.emitf("cmp %s, %s", reg(lhs), memWithWidth(mem, width))
	e.emitJcc(in.True, in.False, cc.jcc)
	return nil
}

func (e *asmEmitter) emitCmpJcc(in *machine.Instr) error {
	cc, ok := condCC[in.Cond]
	if !ok {
		return fmt.Errorf("unsupported condition %s", in.Cond)
	}
	if err := e.emitCompareOperands(in); err != nil {
		return err
	}
	e.emitJcc(in.True, in.False, cc.jcc)
	return nil
}

// emitJcc emits the conditional branch sequence jcc true; (jmp false).
func (e *asmEmitter) emitJcc(t, f int, jcc string) {
	trueL := blockLabel(e.fn.Name, t)
	falseL := blockLabel(e.fn.Name, f)
	switch {
	case t == e.nextBlock:
		e.emitf("%s %s", invertJcc(jcc), falseL)
	case f == e.nextBlock:
		e.emitf("%s %s", jcc, trueL)
	default:
		e.emitf("%s %s", jcc, trueL)
		e.emitf("jmp %s", falseL)
	}
}

func invertJcc(jcc string) string {
	switch jcc {
	case "je":
		return "jne"
	case "jne":
		return "je"
	case "jl":
		return "jge"
	case "jge":
		return "jl"
	case "jle":
		return "jg"
	case "jg":
		return "jle"
	case "jb":
		return "jae"
	case "jae":
		return "jb"
	case "jbe":
		return "ja"
	case "ja":
		return "jbe"
	case "jc":
		return "jnc"
	case "jnc":
		return "jc"
	}
	return jcc
}

func x64SelectGPROperand(op machine.Operand) bool {
	switch op.Kind {
	case machine.OpndReg, machine.OpndPhys, machine.OpndImm, machine.OpndSym:
		return true
	}
	return false
}

func (e *asmEmitter) emitSelect(dst int, in *machine.Instr) error {
	if len(in.Args) != 3 {
		return fmt.Errorf("select needs 3 operands")
	}
	cond, err := e.regOf(in.Args[0])
	if err != nil {
		return fmt.Errorf("select condition: %w", err)
	}
	dcls, _ := e.dstClassBits(in)
	tcls, _ := e.operandClassBits(in.Args[1])
	fcls, _ := e.operandClassBits(in.Args[2])
	isFloat := func(c machine.RegClass) bool { return c == machine.FPR32 || c == machine.FPR64 }
	// Branchless GPR form: test cond; load true into scratch; load false into
	// dst; cmovnz dst, scratch. Reserved scratch regs are outside the palette,
	// and mov/lea do not disturb the flags set by test.
	if !isFloat(dcls) && !isFloat(tcls) && !isFloat(fcls) &&
		x64SelectGPROperand(in.Args[1]) && x64SelectGPROperand(in.Args[2]) &&
		cond != scratch0 && cond != scratch1 && dst != scratch0 && dst != scratch1 {
		e.emitf("test %s, %s", reg32Name(cond), reg32Name(cond))
		if err := e.emitLoadOperandClass(scratch0, in.Args[1]); err != nil {
			return err
		}
		if err := e.emitLoadOperandClass(dst, in.Args[2]); err != nil {
			return err
		}
		e.emitf("cmovne %s, %s", regName(dst), regName(scratch0))
		return nil
	}
	lElse := e.newLabel("sel_else")
	lEnd := e.newLabel("sel_end")
	e.emitf("test %s, %s", regName(cond), regName(cond))
	e.emitf("jz %s", lElse)
	if err := e.emitLoadOperandClass(dst, in.Args[1]); err != nil {
		return err
	}
	e.emitf("jmp %s", lEnd)
	fmt.Fprintf(&e.b, "%s:\n", lElse)
	if err := e.emitLoadOperandClass(dst, in.Args[2]); err != nil {
		return err
	}
	fmt.Fprintf(&e.b, "%s:\n", lEnd)
	return nil
}

func (e *asmEmitter) emitLoad(dst int, in *machine.Instr) error {
	if len(in.Args) != 1 {
		return fmt.Errorf("load needs address operand")
	}
	mem, err := e.memOperand(in.Args[0])
	if err != nil {
		return err
	}
	cls, _ := e.dstClassBits(in)
	if cls == machine.FPR32 || cls == machine.FPR64 {
		return e.emitLoadPhys(dst, mem, in.Width, false)
	}
	switch in.Width {
	case 64:
		e.emitf("mov %s, %s", regName(dst), mem)
	case 32:
		if in.Signed {
			e.emitf("movsxd %s, %s", regName(dst), memWithWidth(mem, 32))
		} else {
			e.emitf("mov %s, %s", reg32Name(dst), mem)
		}
	case 16:
		if in.Signed {
			e.emitf("movsx %s, %s", regName(dst), memWithWidth(mem, 16))
		} else {
			e.emitf("movzx %s, %s", regName(dst), memWithWidth(mem, 16))
		}
	case 8:
		if in.Signed {
			e.emitf("movsx %s, %s", regName(dst), memWithWidth(mem, 8))
		} else {
			e.emitf("movzx %s, %s", regName(dst), memWithWidth(mem, 8))
		}
	default:
		return fmt.Errorf("x64 emission: unsupported load width %d", in.Width)
	}
	return nil
}

func (e *asmEmitter) emitStore(in *machine.Instr) error {
	if len(in.Args) != 2 {
		return fmt.Errorf("store needs address and value")
	}
	mem, err := e.memOperand(in.Args[0])
	if err != nil {
		return err
	}
	vcls, vbits := e.operandClassBits(in.Args[1])
	if vcls == machine.FPR32 || vcls == machine.FPR64 {
		r, err := e.regOf(in.Args[1])
		if err != nil {
			return err
		}
		bits := in.Width
		if bits == 0 {
			bits = vbits
		}
		return e.emitStorePhys(mem, r, bits)
	}
	if in.Args[1].Kind == machine.OpndImm {
		imm := in.Args[1].Imm
		switch in.Width {
		case 8:
			e.emitf("mov %s, %d", memWithWidth(mem, 8), int8(imm))
			return nil
		case 16:
			e.emitf("mov %s, %d", memWithWidth(mem, 16), int16(imm))
			return nil
		case 32:
			e.emitf("mov %s, %d", memWithWidth(mem, 32), int32(imm))
			return nil
		case 64:
			if !fitsImm32(imm) {
				return fmt.Errorf("x64 emission: 64-bit immediate store %d needs imm32", imm)
			}
			e.emitf("mov %s, %d", memWithWidth(mem, 64), imm)
			return nil
		default:
			return fmt.Errorf("x64 emission: unsupported store width %d", in.Width)
		}
	}
	v, err := e.operandReg(in.Args[1], scratch1)
	if err != nil {
		return err
	}
	switch in.Width {
	case 64:
		e.emitf("mov %s, %s", mem, regName(v))
	case 32:
		e.emitf("mov %s, %s", mem, reg32Name(v))
	case 16:
		e.emitf("mov %s, %s", mem, reg16Name(v))
	case 8:
		e.emitf("mov %s, %s", mem, reg8Name(v))
	default:
		return fmt.Errorf("x64 emission: unsupported store width %d", in.Width)
	}
	return nil
}

// emitTrunc narrows a GPR value to the destination's width and keeps the
// 64-bit register representation consistent with its signedness (signed i32
// values are sign-extended, unsigned values zero-extended).
func (e *asmEmitter) emitTrunc(d int, in *machine.Instr) error {
	src, err := e.regOf(in.Args[0])
	if err != nil {
		return err
	}
	bits, signed := e.dstWidthSigned(in)
	switch {
	case bits >= 64:
		if src != d {
			e.emitf("mov %s, %s", regName(d), regName(src))
		}
	case bits > 32:
		if signed {
			e.emitf("movsxd %s, %s", regName(d), reg32Name(src))
		} else {
			e.emitf("mov %s, %s", reg32Name(d), reg32Name(src))
		}
	case bits > 16:
		if signed {
			e.emitf("movsxd %s, %s", regName(d), reg32Name(src))
		} else {
			e.emitf("mov %s, %s", reg32Name(d), reg32Name(src))
		}
	case bits > 8:
		if signed {
			e.emitf("movsx %s, %s", regName(d), reg16Name(src))
		} else {
			e.emitf("movzx %s, %s", regName(d), reg16Name(src))
		}
	default:
		if bits > 1 {
			if signed {
				e.emitf("movsx %s, %s", regName(d), reg8Name(src))
			} else {
				e.emitf("movzx %s, %s", regName(d), reg8Name(src))
			}
		} else {
			if src != d {
				e.emitf("mov %s, %s", regName(d), regName(src))
			}
			e.emitf("and %s, 1", regName(d))
		}
	}
	return nil
}

func (e *asmEmitter) emitExtend(in *machine.Instr, sext bool) error {
	if len(in.Args) != 1 {
		return fmt.Errorf("extend needs one operand")
	}
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	src := in.Args[0]
	srcPhys, err := e.regOf(src)
	if err != nil {
		return err
	}
	srcBits := 64
	if src.Kind == machine.OpndReg && src.Reg < len(e.fn.VRegs) && e.fn.VRegs[src.Reg] != nil {
		srcBits = e.fn.VRegs[src.Reg].Bits
	}
	switch {
	case srcBits >= 64:
		if srcPhys != d {
			e.emitf("mov %s, %s", regName(d), regName(srcPhys))
		}
	case srcBits == 32:
		if sext {
			e.emitf("movsxd %s, %s", regName(d), reg32Name(srcPhys))
		} else {
			// A 32-bit register write zero-extends into the 64-bit register,
			// so this is the zero-extension even when src and dst share a color.
			e.emitf("mov %s, %s", reg32Name(d), reg32Name(srcPhys))
		}
	case srcBits == 16:
		if sext {
			e.emitf("movsx %s, %s", regName(d), reg16Name(srcPhys))
		} else {
			e.emitf("movzx %s, %s", regName(d), reg16Name(srcPhys))
		}
	case srcBits == 8:
		if sext {
			e.emitf("movsx %s, %s", regName(d), reg8Name(srcPhys))
		} else {
			e.emitf("movzx %s, %s", regName(d), reg8Name(srcPhys))
		}
	default:
		if srcPhys != d {
			e.emitf("mov %s, %s", regName(d), regName(srcPhys))
		}
	}
	return nil
}

func (e *asmEmitter) emitInstr(in *machine.Instr) error {
	if in == nil {
		return nil
	}
	if in.Op == machine.OpPhi {
		return fmt.Errorf("phi survived phi elimination")
	}
	switch in.Op {
	case machine.OpNop:
		return nil
	case machine.OpLi:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if len(in.Args) != 1 || in.Args[0].Kind != machine.OpndImm {
			return fmt.Errorf("li malformed")
		}
		if cls, _ := e.dstClassBits(in); cls == machine.FPR32 || cls == machine.FPR64 {
			return fmt.Errorf("li on XMM destination is not supported; use x64fconst")
		}
		imm := in.Args[0].Imm
		// A non-negative int32 constant has the same 64-bit value after
		// zero-extension, so a 32-bit register move encodes shorter. Keep
		// r8-r15 on the 64-bit form so the Intel/AT&T textual representations
		// do not grow a byte.
		if d >= 0 && d < RegR8 && imm >= 0 && imm <= 0x7fffffff {
			e.emitf("mov %s, %d", reg32Name(d), imm)
			return nil
		}
		e.emitf("mov %s, %d", regName(d), imm)
		return nil
	case machine.OpLa:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if len(in.Args) != 1 || in.Args[0].Kind != machine.OpndSym {
			return fmt.Errorf("la malformed")
		}
		e.emitLa(d, in.Args[0])
		return nil
	case machine.OpMv:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if len(in.Args) != 1 {
			return fmt.Errorf("mv malformed")
		}
		return e.emitLoadOperandClass(d, in.Args[0])
	case machine.OpAlloca:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		off, ok := e.frame.allocaOffsets[in]
		if !ok {
			return fmt.Errorf("alloca has no frame slot")
		}
		e.emitf("lea %s, [%s+%d]", regName(d), regName(RegRSP), off)
		return nil
	case machine.OpAdd, machine.OpSub, machine.OpMul, machine.OpAnd, machine.OpOr, machine.OpXor:
		mn, ok := binMnemonic[in.Op]
		if !ok {
			return fmt.Errorf("no mnemonic for %s", in.Op)
		}
		if len(in.Args) != 2 {
			return fmt.Errorf("%s needs 2 operands", in.Op)
		}
		if in.Op == machine.OpAdd {
			if done, err := e.emitAddLea(in); err != nil {
				return err
			} else if done {
				return nil
			}
		}
		if in.Op == machine.OpMul {
			if done, err := e.emitMulImm(in); err != nil {
				return err
			} else if done {
				return nil
			}
		}
		return e.emitBinary(in, in.Args[0], in.Args[1], mn)
	case machine.OpAddImm, machine.OpAndImm, machine.OpOrImm, machine.OpXorImm:
		mn, ok := immMnemonic[in.Op]
		if !ok {
			return fmt.Errorf("no mnemonic for %s", in.Op)
		}
		if len(in.Args) != 2 || in.Args[1].Kind != machine.OpndImm {
			return fmt.Errorf("%s needs immediate second operand", in.Op)
		}
		if in.Op == machine.OpAddImm {
			if done, err := e.emitAddImmLea(in); err != nil {
				return err
			} else if done {
				return nil
			}
		}
		if in.Op == machine.OpAndImm {
			if done, err := e.emitAndMask(in); err != nil {
				return err
			} else if done {
				return nil
			}
		}
		return e.emitImmBin(in, in.Args[0], in.Args[1].Imm, mn)
	case machine.OpShl, machine.OpShr, machine.OpSar:
		if len(in.Args) != 2 {
			return fmt.Errorf("%s needs 2 operands", in.Op)
		}
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		mn := shiftMnemonic[in.Op]
		cnt, err := e.regOf(in.Args[1])
		if err != nil {
			return err
		}
		e.emitf("mov %s, %s", regName(RegRCX), regName(cnt))
		v, err := e.regOf(in.Args[0])
		if err != nil {
			return err
		}
		bits, signed := e.dstWidthSigned(in)
		if bits <= 32 {
			if v != d {
				e.emitf("mov %s, %s", reg32Name(d), reg32Name(v))
			}
			e.emitf("%s %s, cl", mn, reg32Name(d))
			if signed {
				e.emitf("movsxd %s, %s", regName(d), reg32Name(d))
			}
			return nil
		}
		if v != d {
			e.emitf("mov %s, %s", regName(d), regName(v))
		}
		e.emitf("%s %s, cl", mn, regName(d))
		return nil
	case machine.OpShlImm, machine.OpShrImm, machine.OpSarImm:
		mn, ok := immMnemonic[in.Op]
		if !ok {
			return fmt.Errorf("no mnemonic for %s", in.Op)
		}
		if len(in.Args) != 2 || in.Args[1].Kind != machine.OpndImm {
			return fmt.Errorf("%s needs immediate second operand", in.Op)
		}
		return e.emitImmShift(in, in.Args[0], in.Args[1].Imm, mn)
	case machine.OpDiv, machine.OpRem:
		return e.emitDivRem(in)
	case machine.OpCmp:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		return e.emitCmp(d, in)
	case machine.OpSelect:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		return e.emitSelect(d, in)
	case machine.OpZExt:
		return e.emitExtend(in, false)
	case machine.OpSExt:
		return e.emitExtend(in, true)
	case machine.OpBitCast:
		return e.emitBitCast(in)
	case machine.OpTrunc:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if len(in.Args) != 1 {
			return fmt.Errorf("%s needs one operand", in.Op)
		}
		return e.emitTrunc(d, in)
	case machine.OpLoad:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		return e.emitLoad(d, in)
	case machine.OpStore:
		return e.emitStore(in)
	case machine.OpBr:
		if in.Target < 0 || in.Target >= len(e.fn.Blocks) {
			return fmt.Errorf("br bad target b%d", in.Target)
		}
		if in.Target != e.nextBlock {
			e.emitf("jmp %s", blockLabel(e.fn.Name, in.Target))
		}
		return nil
	case machine.OpCondBr:
		return e.emitCondBr(in)
	case machine.OpSwitch:
		return e.emitSwitch(in)
	case machine.OpCall:
		return e.emitCall(in)
	case machine.OpRet:
		return e.emitEpilogue(in)
	case machine.OpUnreachable:
		e.emitf("ud2")
		return nil
	case OpX64InlineAsm:
		return e.emitInlineAsm(in)
	case machine.OpVaStart:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if !e.abi.FloatArgRegsIndependent() {
			off := e.frame.size + 8 + in.Size*int64(e.abi.WordBytes())
			e.emitf("lea %s, [%s+%d]", regName(d), regName(RegRSP), off)
			return nil
		}
		return e.emitSysVVaStart(in, d)
	case OpX64BitTestBranch:
		return e.emitBitTestBranch(in)
	case OpX64CmpLoadJcc:
		return e.emitCmpLoadJcc(in)
	case OpX64CmpSelect:
		return e.emitCmpSelect(in)
	case OpX64MulMem:
		return e.emitMulMem(in)
	case OpX64AddImmMask8:
		return e.emitAddImmMask8(in)
	case OpX64TailCall:
		return e.emitTailCall(in)
	case OpX64CmpJcc:
		return e.emitCmpJcc(in)
	case OpX64Cmp:
		if len(in.Args) != 2 {
			return fmt.Errorf("x64cmp needs 2 operands")
		}
		a, err := e.operandReg(in.Args[0], scratch1)
		if err != nil {
			return err
		}
		b, err := e.operandReg(in.Args[1], scratch0)
		if err != nil {
			return err
		}
		e.emitf("cmp %s, %s", regName(a), regName(b))
		return nil
	case OpX64Jcc:
		cc, ok := condCC[in.Cond]
		if !ok {
			return fmt.Errorf("unsupported condition %s", in.Cond)
		}
		e.emitJcc(in.True, in.False, cc.jcc)
		return nil
	case OpX64Lea:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if len(in.Args) != 1 {
			return fmt.Errorf("x64lea needs one operand")
		}
		op := in.Args[0]
		if op.Kind == machine.OpndSym {
			e.emitLa(d, op)
			return nil
		}
		mem, err := e.memOperand(op)
		if err != nil {
			return err
		}
		e.emitf("lea %s, %s", regName(d), mem)
		return nil
	case OpX64LeaIdx:
		return e.emitLeaIdx(in)
	case OpX64FConst:
		return e.emitFConst(in)
	case OpX64FAdd, OpX64FSub, OpX64FMul, OpX64FDiv:
		return e.emitFloatBinary(in)
	case OpX64FCmp:
		return e.emitFCmp(in)
	case OpX64FExt:
		return e.emitFloatConvert(in, "cvtss2sd")
	case OpX64FTrunc:
		return e.emitFloatConvert(in, "cvtsd2ss")
	case OpX64IntToFP:
		return e.emitIntToFP(in)
	case OpX64FPToInt:
		return e.emitFPToInt(in)
	}
	return fmt.Errorf("x64 emission: unsupported machine op %s", in.Op)
}

func (e *asmEmitter) emitDivRem(in *machine.Instr) error {
	if len(in.Args) != 2 {
		return fmt.Errorf("%s needs 2 operands", in.Op)
	}
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	a, err := e.operandReg(in.Args[0], scratch1)
	if err != nil {
		return err
	}
	b, err := e.operandReg(in.Args[1], scratch0)
	if err != nil {
		return err
	}
	if a != RegRAX {
		e.emitf("mov %s, %s", regName(RegRAX), regName(a))
	}
	if in.Unsigned {
		e.emitf("xor %s, %s", reg32Name(RegRDX), reg32Name(RegRDX))
	} else {
		e.emitf("cqo")
	}
	if in.Unsigned {
		e.emitf("div %s", regName(b))
	} else {
		e.emitf("idiv %s", regName(b))
	}
	src := RegRAX
	if in.Op == machine.OpRem {
		src = RegRDX
	}
	if d != src {
		e.emitf("mov %s, %s", regName(d), regName(src))
	}
	return nil
}

func (e *asmEmitter) emitSwitch(in *machine.Instr) error {
	if len(in.Args) != 1 {
		return fmt.Errorf("switch needs value")
	}
	val, err := e.regOf(in.Args[0])
	if err != nil {
		return err
	}
	for _, c := range in.Cases {
		if c.Dest < 0 || c.Dest >= len(e.fn.Blocks) {
			return fmt.Errorf("switch bad case target b%d", c.Dest)
		}
		if fitsImm32(c.Value) {
			e.emitf("cmp %s, %d", regName(val), c.Value)
		} else {
			e.emitf("mov %s, %d", regName(scratch1), c.Value)
			e.emitf("cmp %s, %s", regName(val), regName(scratch1))
		}
		e.emitf("je %s", blockLabel(e.fn.Name, c.Dest))
	}
	if in.Default < 0 || in.Default >= len(e.fn.Blocks) {
		return fmt.Errorf("switch bad default target b%d", in.Default)
	}
	if in.Default != e.nextBlock {
		e.emitf("jmp %s", blockLabel(e.fn.Name, in.Default))
	}
	return nil
}

func emitGlobals(out *strings.Builder, m *machine.Module) error {
	var data, bss strings.Builder
	hasData, hasBss := false, false
	for _, g := range m.Globals {
		if g == nil || g.External {
			continue
		}
		name := x64Sym(g.Name)
		if len(g.Relocs) > 0 || (len(g.Init) > 0) {
			if !hasData {
				data.WriteString("section .data\n")
				hasData = true
			}
			if g.Align > 1 {
				fmt.Fprintf(&data, "\talign %d\n", g.Align)
			}
			fmt.Fprintf(&data, "%s:\n", name)
			if err := emitGlobalData(&data, g); err != nil {
				return fmt.Errorf("global @%s: %w", g.Name, err)
			}
			continue
		}
		if !hasBss {
			bss.WriteString("section .bss\n")
			hasBss = true
		}
		if g.Align > 1 {
			fmt.Fprintf(&bss, "\talign %d\n", g.Align)
		}
		fmt.Fprintf(&bss, "%s resb %d\n", name, g.Size)
	}
	if hasData {
		out.WriteString(data.String())
	}
	if hasBss {
		out.WriteString(bss.String())
	}
	return nil
}

// emitGlobalData renders a global's exact bytes in order, replacing each
// pointer-sized relocation slot at its Offset with a dq reference. Mixed
// initializers (an ordinary field before/after a pointer field, or an array
// of pointers with NULL holes) must keep their non-reloc bytes and offsets.
func emitGlobalData(b *strings.Builder, g *machine.Global) error {
	size := g.Size
	if int64(len(g.Init)) > size {
		return fmt.Errorf("initializer length %d exceeds size %d", len(g.Init), size)
	}
	data := make([]byte, size)
	copy(data, g.Init)
	relocs := append([]machine.Reloc(nil), g.Relocs...)
	sort.SliceStable(relocs, func(i, j int) bool { return relocs[i].Offset < relocs[j].Offset })
	pos := int64(0)
	for _, r := range relocs {
		if r.Offset < pos {
			return fmt.Errorf("relocation at offset %d overlaps earlier data (next offset %d)", r.Offset, pos)
		}
		if r.Offset < 0 || r.Offset+8 > size {
			return fmt.Errorf("relocation at offset %d (+8) exceeds size %d", r.Offset, size)
		}
		if r.Offset > pos {
			emitByteRange(b, data[pos:r.Offset])
		}
		sym := x64Sym(r.Symbol)
		if r.Addend != 0 {
			fmt.Fprintf(b, "\tdq %s%+d\n", sym, r.Addend)
		} else {
			fmt.Fprintf(b, "\tdq %s\n", sym)
		}
		pos = r.Offset + 8
	}
	if pos < size {
		emitByteRange(b, data[pos:])
	}
	return nil
}

func emitByteRange(b *strings.Builder, data []byte) {
	for i := 0; i < len(data); {
		j := i + 1
		for j < len(data) && j-i < 16 {
			j++
		}
		var parts []string
		for k := i; k < j; k++ {
			parts = append(parts, fmt.Sprintf("%d", data[k]))
		}
		fmt.Fprintf(b, "\tdb %s\n", strings.Join(parts, ", "))
		i = j
	}
}
