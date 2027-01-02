// Package machine defines a small, target-aware MachineIR used between the
// typed core SSA IR and target register allocation/emission. It keeps virtual
// registers and SSA phis in explicit form so that shared selection and
// optimization passes can be tested on multiple targets (x64, rv32) before
// any textual assembly peephole runs.
package machine

import (
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
)

type RegClass uint8

const (
	GPR32 RegClass = iota
	GPR64
	FPR32
	FPR64
)

func (c RegClass) String() string {
	switch c {
	case GPR32:
		return "gpr32"
	case GPR64:
		return "gpr64"
	case FPR32:
		return "fpr32"
	case FPR64:
		return "fpr64"
	}
	return fmt.Sprintf("rc%d", c)
}

type OpndKind uint8

const (
	OpndReg OpndKind = iota
	OpndImm
	OpndSym
	// OpndSlot refers to a symbolic stack slot (plus byte offset), used for
	// spill code before frame layout assigns concrete stack offsets.
	OpndSlot
	// OpndPhys is a physical register operand produced by phi elimination
	// after register allocation.
	OpndPhys
)

// Operand is a virtual register, immediate, symbol reference, stack slot or
// physical register. Offset is meaningful for register operands used as
// memory addresses (base+offset), symbol operands (symbol+offset) and slot
// operands (slot+offset).
type Operand struct {
	Kind   OpndKind
	Reg    int
	Phys   int
	Slot   int
	Imm    int64
	Sym    string
	Offset int64
}

func Reg(r int) Operand               { return Operand{Kind: OpndReg, Reg: r} }
func RegOff(r int, off int64) Operand { return Operand{Kind: OpndReg, Reg: r, Offset: off} }
func Imm(v int64) Operand             { return Operand{Kind: OpndImm, Imm: v} }
func Sym(name string, off int64) Operand {
	return Operand{Kind: OpndSym, Sym: name, Offset: off}
}
func StackOperand(slot int) Operand { return Operand{Kind: OpndSlot, Slot: slot} }
func StackOff(slot int, off int64) Operand {
	return Operand{Kind: OpndSlot, Slot: slot, Offset: off}
}
func Phys(r int) Operand { return Operand{Kind: OpndPhys, Phys: r} }

func (o Operand) String() string {
	switch o.Kind {
	case OpndReg:
		if o.Offset != 0 {
			return fmt.Sprintf("v%d%+d", o.Reg, o.Offset)
		}
		return fmt.Sprintf("v%d", o.Reg)
	case OpndImm:
		return fmt.Sprintf("%d", o.Imm)
	case OpndSym:
		if o.Offset != 0 {
			return fmt.Sprintf("%s%+d", o.Sym, o.Offset)
		}
		return o.Sym
	case OpndSlot:
		if o.Offset != 0 {
			return fmt.Sprintf("slot%d%+d", o.Slot, o.Offset)
		}
		return fmt.Sprintf("slot%d", o.Slot)
	case OpndPhys:
		return fmt.Sprintf("r%d", o.Phys)
	}
	return "?"
}

type Cond uint8

const (
	CondEq Cond = iota
	CondNe
	CondLt
	CondLe
	CondGt
	CondGe
	CondLtu
	CondLeu
	CondGtu
	CondGeu
)

func (c Cond) String() string {
	switch c {
	case CondEq:
		return "eq"
	case CondNe:
		return "ne"
	case CondLt:
		return "lt"
	case CondLe:
		return "le"
	case CondGt:
		return "gt"
	case CondGe:
		return "ge"
	case CondLtu:
		return "ltu"
	case CondLeu:
		return "leu"
	case CondGtu:
		return "gtu"
	case CondGeu:
		return "geu"
	}
	return fmt.Sprintf("cond%d", c)
}

type Op uint16

const (
	OpNop Op = iota
	OpMv
	OpLi
	OpLa
	OpAlloca
	OpVaStart
	OpTrunc
	OpZExt
	OpSExt
	OpBitCast

	OpAdd
	OpSub
	OpMul
	OpMulhu
	OpDiv
	OpRem
	OpAnd
	OpOr
	OpXor
	OpShl
	OpShr
	OpSar
	OpSlt
	OpSltu

	OpAddImm
	OpAndImm
	OpOrImm
	OpXorImm
	OpShlImm
	OpShrImm
	OpSarImm
	OpSltImm
	OpSltuImm
	OpCmp

	// OpLoad and OpStore are the target-independent memory operations. The
	// access width (8/16/32/64) is carried in Instr.Width; OpLoad sign-extends
	// the loaded value to the register width iff Instr.Signed is set.
	OpLoad
	OpStore

	OpSelect
	OpPhi

	OpBr
	OpCondBr
	OpSwitch
	OpCall
	OpRet
	OpUnreachable
)

var opNames = [...]string{
	OpNop: "nop", OpMv: "mv", OpLi: "li", OpLa: "la", OpAlloca: "alloca", OpVaStart: "va_start",
	OpTrunc: "trunc", OpZExt: "zext", OpSExt: "sext", OpBitCast: "bitcast",
	OpAdd: "add", OpSub: "sub", OpMul: "mul", OpMulhu: "mulhu", OpDiv: "div", OpRem: "rem",
	OpAnd: "and", OpOr: "or", OpXor: "xor", OpShl: "shl", OpShr: "shr",
	OpSar: "sar", OpSlt: "slt", OpSltu: "sltu",
	OpAddImm: "addimm", OpAndImm: "andimm", OpOrImm: "orimm", OpXorImm: "xorimm",
	OpShlImm: "shlimm", OpShrImm: "shrimm", OpSarImm: "sarimm", OpSltImm: "sltimm",
	OpSltuImm: "sltuimm", OpCmp: "cmp",
	OpLoad: "load", OpStore: "store",
	OpSelect: "select", OpPhi: "phi", OpBr: "br", OpCondBr: "condbr",
	OpSwitch: "switch", OpCall: "call", OpRet: "ret", OpUnreachable: "unreachable",
}

func (o Op) String() string {
	if int(o) < len(opNames) && opNames[o] != "" {
		return opNames[o]
	}
	return fmt.Sprintf("op%d", o)
}

// IsTerminator reports whether the opcode ends a basic block.
func (o Op) IsTerminator() bool {
	info, ok := o.Info()
	return ok && info.Terminator
}

// IsPure reports whether the opcode has no side effects and can be removed
// when its result is unused.
func (o Op) IsPure() bool {
	info, ok := o.Info()
	return ok && info.Pure
}

type VReg struct {
	ID     int
	Name   string
	Class  RegClass
	Bits   int
	Signed bool
	Ptr    bool
}

type PhiIncoming struct {
	Block int
	Value Operand
}

type SwitchCase struct {
	Value int64
	Dest  int
}

// SourceLoc is an optional source provenance hint attached to a machine
// instruction. File/Col may stay empty during early lowering; Line is copied
// from core.Instr.Line. It is deliberately metadata-only: optimizations may
// copy it, drop it or leave it zero without changing code semantics. Future
// DWARF/CodeView emission can consume it without changing the IR shape.
type SourceLoc struct {
	File string
	Line int
	Col  int
}

// IsValid reports whether the location carries any source position.
func (l SourceLoc) IsValid() bool { return l.File != "" || l.Line > 0 || l.Col > 0 }

// String renders "file:line:col" with absent fields omitted.
func (l SourceLoc) String() string {
	s := l.File
	if l.Line > 0 {
		if s != "" {
			s += ":"
		}
		s += fmt.Sprintf("%d", l.Line)
		if l.Col > 0 {
			s += fmt.Sprintf(":%d", l.Col)
		}
	}
	return s
}

type Instr struct {
	Op         Op
	Dst        int // virtual register id, or -1
	HasDstHi   bool
	DstHi      int // second result vreg for legalized pair-returning OpCall
	HasPhysDst bool
	DstPhys    int // physical destination when HasPhysDst
	Slot       int // OpAlloca symbolic stack slot (-1 = unassigned)
	Args       []Operand
	Cond       Cond
	Width      int  // comparison/branch operand width, or OpLoad/OpStore access width in bits
	Signed     bool // OpLoad: sign-extend to register width (false = zero-extend)
	Target     int  // OpBr
	True       int  // OpCondBr
	False      int  // OpCondBr
	Default    int  // OpSwitch
	Cases      []SwitchCase
	Phi        []PhiIncoming
	Callee     string    // OpCall direct callee
	Indirect   bool      // OpCall: Args[0] is the target
	Size       int64     // OpAlloca
	Align      int64     // OpAlloca
	Unsigned   bool      // OpDiv/OpRem signedness selector
	Text       string    // optional annotation / raw inline asm text
	AsmNames   []string  // inline asm binding names corresponding to Args
	Loc        SourceLoc // optional source location hint (metadata only)
}

type Block struct {
	Name   string
	Index  int
	Instrs []*Instr
}

// StackSlot is a symbolic stack object in a machine function. Offset is
// assigned by target frame layout.
type StackSlot struct {
	ID     int
	Size   int64
	Align  int64
	Offset int64
	VReg   int // optional owner vreg (spill slots)
}

type Function struct {
	Name     string
	Params   []int
	VRegs    []*VReg
	Blocks   []*Block
	Slots    []*StackSlot
	Entry    int
	External bool
	Internal bool
	Variadic bool
	// Loc is the optional function-level source location (declaration line).
	// Instruction-level provenance lives on Instr.Loc; both are metadata-only.
	Loc SourceLoc
	// Unwind optionally describes how to unwind this function's frame for
	// future DWARF/CodeView/.eh_frame/.pdata emission. Nil means unavailable.
	Unwind  *UnwindInfo
	RetBits int
	RetPtr  bool
	// RetWords, when > 0, explicitly gives the number of machine words
	// returned by OpRet (used by 32-bit targets for legalized 64-bit pairs).
	// Zero means the legacy single-register return determined by RetBits.
	RetWords int
	// ParamBits/ParamPtr describe the ABI-level parameter signature. They are
	// filled for both defined and external functions so direct calls can be
	// checked by the verifier and later lowered by a target ABI.
	ParamBits []int
	ParamPtr  []bool
	// ParamSlots, when non-empty and entry >= 0, says that parameter i was
	// spilled directly to stack slot ParamSlots[i] at function entry (the
	// incoming ABI register no longer needs an allocated color).
	ParamSlots []int
	// ImportLibrary is an optional link hint for an External declaration.
	ImportLibrary string
}

// Reloc is one pointer-sized relocated symbol reference inside Global.Init.
type Reloc struct {
	Offset int64
	Symbol string
	Addend int64
}

// Global is a module-level data symbol.
type Global struct {
	Name     string
	Size     int64
	Align    int64
	Init     []byte // exact initialized bytes; nil means zeroinitializer / no storage
	Relocs   []Reloc
	Internal bool
	External bool
}

type Module struct {
	Name      string
	Target    string
	Functions []*Function
	Globals   []*Global
	// Info is the explicit target descriptor (opcode table and data layout).
	// It is owned by the module and never registered in a global init().
	Info *TargetInfo
}

func NewModule(name, target string) *Module {
	return &Module{Name: name, Target: target}
}

func (f *Function) NewVReg(class RegClass, bits int, signed, ptr bool, name string) *VReg {
	v := &VReg{ID: len(f.VRegs), Name: name, Class: class, Bits: bits, Signed: signed, Ptr: ptr}
	f.VRegs = append(f.VRegs, v)
	return v
}

func (f *Function) NewBlock(name string) *Block {
	b := &Block{Name: name, Index: len(f.Blocks)}
	f.Blocks = append(f.Blocks, b)
	return b
}

// NewStackSlot adds a symbolic stack slot to the function.
func (f *Function) NewStackSlot(size, align int64) *StackSlot {
	if size < 1 {
		size = 1
	}
	if align < 1 {
		align = 1
	}
	s := &StackSlot{ID: len(f.Slots), Size: size, Align: align, VReg: -1}
	f.Slots = append(f.Slots, s)
	return s
}

func (in *Instr) IsTerminator() bool {
	if in == nil {
		return false
	}
	if in.Op.IsTerminator() {
		return true
	}
	if in.Op.IsTargetSpecific() {
		sw, cond, uncond := targetTerminatorShape(in)
		return sw || cond || uncond
	}
	return false
}

func (in *Instr) String() string { return in.stringWithOps(nil) }

func (in *Instr) memToken(ops *OpTable) string {
	switch in.Op {
	case OpLoad:
		kind := "u"
		if in.Signed {
			kind = "s"
		}
		return fmt.Sprintf("load.%s%d", kind, in.Width)
	case OpStore:
		return fmt.Sprintf("store.%d", in.Width)
	}
	if ops != nil {
		return ops.NameOf(in.Op)
	}
	return in.Op.String()
}

func (in *Instr) stringWithOps(ops *OpTable) string {
	if in == nil {
		return "<nil>"
	}
	var b strings.Builder
	if in.HasPhysDst {
		fmt.Fprintf(&b, "r%d = ", in.DstPhys)
	} else if in.HasDstHi {
		fmt.Fprintf(&b, "v%d,v%d = ", in.Dst, in.DstHi)
	} else if in.Dst >= 0 {
		if in.Op != OpPhi {
			fmt.Fprintf(&b, "v%d = ", in.Dst)
		}
	}
	b.WriteString(in.memToken(ops))
	switch in.Op {
	case OpPhi:
		for i, inc := range in.Phi {
			if i > 0 {
				b.WriteString(",")
			}
			fmt.Fprintf(&b, " b%d:%s", inc.Block, inc.Value.String())
		}
	case OpCondBr:
		if len(in.Args) > 0 {
			fmt.Fprintf(&b, " %s, b%d, b%d", in.Args[0], in.True, in.False)
		} else {
			fmt.Fprintf(&b, " b%d, b%d", in.True, in.False)
		}
	case OpBr:
		fmt.Fprintf(&b, " b%d", in.Target)
	case OpSwitch:
		if len(in.Args) > 0 {
			fmt.Fprintf(&b, " %s", in.Args[0])
		}
		if in.Default >= 0 {
			fmt.Fprintf(&b, " default=b%d", in.Default)
		}
		for _, c := range in.Cases {
			fmt.Fprintf(&b, " case %d:b%d", c.Value, c.Dest)
		}
	case OpCall:
		if in.Indirect {
			b.WriteString(" *")
		} else {
			b.WriteString(" " + in.Callee)
		}
		if len(in.Args) > 0 {
			b.WriteString("(")
			for i, a := range in.Args {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(a.String())
			}
			b.WriteString(")")
		}
	case OpAlloca:
		fmt.Fprintf(&b, " size=%d align=%d", in.Size, in.Align)
	case OpVaStart:
		fmt.Fprintf(&b, " words=%d", in.Size)
	case OpCmp:
		fmt.Fprintf(&b, ".%s", in.Cond)
		if len(in.Args) > 0 {
			b.WriteString(" ")
			for i, a := range in.Args {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(a.String())
			}
		}
	default:
		if len(in.Args) > 0 {
			b.WriteString(" ")
			for i, a := range in.Args {
				if i > 0 {
					b.WriteString(", ")
				}
				b.WriteString(a.String())
			}
		}
	}
	if in.Unsigned && (in.Op == OpDiv || in.Op == OpRem) {
		b.WriteString(" [unsigned]")
	}
	return b.String()
}

func (f *Function) String() string { return f.stringWithOps(nil) }

func (f *Function) stringWithOps(ops *OpTable) string {
	if f == nil {
		return "<nil>"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "func @%s(", f.Name)
	for i, p := range f.Params {
		if i > 0 {
			b.WriteString(", ")
		}
		r := f.VRegs[p]
		fmt.Fprintf(&b, "v%d:%s/%d", p, r.Class, r.Bits)
		if r.Ptr {
			b.WriteString(" ptr")
		}
	}
	b.WriteString(")")
	if f.RetBits > 0 {
		fmt.Fprintf(&b, " -> %d", f.RetBits)
		if f.RetPtr {
			b.WriteString(" ptr")
		}
		if f.RetWords > 0 {
			fmt.Fprintf(&b, " words=%d", f.RetWords)
		}
	}
	if f.Variadic {
		b.WriteString(" variadic")
	}
	if f.External {
		b.WriteString(" external")
		if f.ImportLibrary != "" {
			fmt.Fprintf(&b, " import %q", f.ImportLibrary)
		}
		b.WriteString("\n")
		return b.String()
	}
	b.WriteString(" {\n")
	isParam := make(map[int]bool, len(f.Params))
	for _, p := range f.Params {
		isParam[p] = true
	}
	for i, r := range f.VRegs {
		if r == nil || isParam[i] {
			continue
		}
		fmt.Fprintf(&b, "; vreg v%d:%s/%d", i, r.Class, r.Bits)
		if r.Ptr {
			b.WriteString(" ptr")
		}
		b.WriteString("\n")
	}
	for _, blk := range f.Blocks {
		fmt.Fprintf(&b, "b%d %s:\n", blk.Index, blk.Name)
		for _, in := range blk.Instrs {
			if in == nil {
				continue
			}
			if in.Op == OpPhi {
				fmt.Fprintf(&b, "  v%d = phi", in.Dst)
				for i, inc := range in.Phi {
					if i > 0 {
						b.WriteString(",")
					}
					fmt.Fprintf(&b, " b%d:%s", inc.Block, inc.Value.String())
				}
				b.WriteString("\n")
			} else {
				fmt.Fprintf(&b, "  %s\n", in.stringWithOps(ops))
			}
		}
	}
	b.WriteString("}\n")
	return b.String()
}

func (m *Module) String() string {
	if m == nil {
		return "<nil>\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "machine %q target=%q\n", m.Name, m.Target)
	for _, g := range m.Globals {
		if g == nil {
			continue
		}
		fmt.Fprintf(&b, "global @%s size=%d align=%d", g.Name, g.Size, g.Align)
		if g.Internal {
			b.WriteString(" internal")
		}
		if g.External {
			b.WriteString(" external")
		}
		if len(g.Init) > 0 {
			fmt.Fprintf(&b, " init=%s", hex.EncodeToString(g.Init))
		}
		for _, r := range g.Relocs {
			addend := ""
			if r.Addend != 0 {
				addend = fmt.Sprintf("%+d", r.Addend)
			}
			fmt.Fprintf(&b, " reloc=%d:%s%s", r.Offset, r.Symbol, addend)
		}
		b.WriteString("\n")
	}
	for _, f := range m.Functions {
		if f == nil {
			continue
		}
		b.WriteString(f.stringWithOps(m.OpTable()))
	}
	return b.String()
}

// VerifyLevel selects how much verification a caller wants.
//
// VerifyOff skips verification entirely (production compilers can use this
// once output is known-good or to avoid any verifier cost).
// VerifyLight keeps cheap structural checks (block/terminator shape, vreg
// indices, branch target bounds) and is the default for production CLI MIR
// paths.
// VerifyFull adds SSA single-definition, dominance, phi edge consistency,
// OpInfo operand/result checks and symbol/call signature validation. It is
// used by unit tests, negative tests, mirtool -verify and an explicit debug/CI
// switch.
type VerifyLevel uint8

const (
	VerifyOff VerifyLevel = iota
	VerifyLight
	VerifyFull
)

// Verify performs full verification (light + strong SSA/symbol checks).
func (m *Module) Verify() error {
	return m.VerifyLevel(VerifyFull)
}

// VerifyLevel performs verification at the requested level.
func (m *Module) VerifyLevel(level VerifyLevel) error {
	switch level {
	case VerifyOff:
		return nil
	case VerifyLight:
		return m.verifyLight()
	case VerifyFull:
		if err := m.verifyLight(); err != nil {
			return err
		}
		return m.verifyStrong()
	default:
		return fmt.Errorf("unknown machine verify level %d", level)
	}
}

// verifyLight performs basic structural checks on a machine module.
func (m *Module) verifyLight() error {
	if m == nil {
		return fmt.Errorf("nil machine module")
	}
	seen := map[string]bool{}
	for _, f := range m.Functions {
		if f == nil {
			continue
		}
		if seen[f.Name] {
			return fmt.Errorf("duplicate function %q", f.Name)
		}
		seen[f.Name] = true
		if err := f.Unwind.Validate(); err != nil {
			return fmt.Errorf("func @%s: %w", f.Name, err)
		}
		if f.External {
			continue
		}
		if len(f.Blocks) == 0 {
			return fmt.Errorf("func @%s: no blocks", f.Name)
		}
		if f.Entry < 0 || f.Entry >= len(f.Blocks) {
			return fmt.Errorf("func @%s: bad entry block %d", f.Name, f.Entry)
		}
		checkReg := func(op Operand) error {
			if op.Kind == OpndReg && (op.Reg < 0 || op.Reg >= len(f.VRegs)) {
				return fmt.Errorf("bad vreg v%d", op.Reg)
			}
			return nil
		}
		for bi, b := range f.Blocks {
			if b == nil || len(b.Instrs) == 0 {
				return fmt.Errorf("func @%s: empty block b%d", f.Name, bi)
			}
			if !b.Instrs[len(b.Instrs)-1].IsTerminator() {
				return fmt.Errorf("func @%s: block b%d lacks terminator", f.Name, bi)
			}
			seenNonPhi := false
			for ii, in := range b.Instrs {
				where := func() string {
					s := fmt.Sprintf("func @%s: b%d:%d", f.Name, bi, ii)
					if in != nil && in.Loc.IsValid() {
						s += " (" + in.Loc.String() + ")"
					}
					return s
				}
				if in == nil {
					return fmt.Errorf("func @%s: b%d:%d nil instruction", f.Name, bi, ii)
				}
				if in.Op == OpPhi {
					if seenNonPhi {
						return fmt.Errorf("%s: phi after non-phi", where())
					}
					for _, inc := range in.Phi {
						if inc.Block < 0 || inc.Block >= len(f.Blocks) {
							return fmt.Errorf("%s: phi bad block %d", where(), inc.Block)
						}
						if err := checkReg(inc.Value); err != nil {
							return fmt.Errorf("%s: %w", where(), err)
						}
					}
				} else {
					seenNonPhi = true
				}
				if in.Dst >= 0 && in.Dst >= len(f.VRegs) {
					return fmt.Errorf("%s: bad dst v%d", where(), in.Dst)
				}
				for _, a := range in.Args {
					if err := checkReg(a); err != nil {
						return fmt.Errorf("%s: %w", where(), err)
					}
				}
				switch in.Op {
				case OpBr:
					if in.Target < 0 || in.Target >= len(f.Blocks) {
						return fmt.Errorf("%s: bad br target %d", where(), in.Target)
					}
				case OpCondBr:
					if in.True < 0 || in.True >= len(f.Blocks) || in.False < 0 || in.False >= len(f.Blocks) {
						return fmt.Errorf("%s: bad condbr target", where())
					}
				case OpSwitch:
					if in.Default < 0 || in.Default >= len(f.Blocks) {
						return fmt.Errorf("%s: bad switch default target %d", where(), in.Default)
					}
					for _, c := range in.Cases {
						if c.Dest < 0 || c.Dest >= len(f.Blocks) {
							return fmt.Errorf("%s: bad switch case target %d", where(), c.Dest)
						}
					}
				default:
					if in.Op.IsTargetSpecific() {
						sw, cond, uncond := targetTerminatorShape(in)
						badTarget := func(t int) bool { return t < 0 || t >= len(f.Blocks) }
						switch {
						case sw:
							if badTarget(in.Default) {
								return fmt.Errorf("%s: bad target-private default target %d", where(), in.Default)
							}
							for _, c := range in.Cases {
								if badTarget(c.Dest) {
									return fmt.Errorf("%s: bad target-private case target %d", where(), c.Dest)
								}
							}
						case cond:
							if badTarget(in.True) || badTarget(in.False) {
								return fmt.Errorf("%s: bad target-private cond targets", where())
							}
						case uncond:
							if badTarget(in.Target) {
								return fmt.Errorf("%s: bad target-private branch target %d", where(), in.Target)
							}
						}
					}
				}
			}
		}
	}
	return nil
}

// SortedOps is a deterministic helper for debug/stat printing.
func SortedOps(f *Function) []string {
	counts := map[Op]int{}
	if f != nil {
		for _, b := range f.Blocks {
			for _, in := range b.Instrs {
				if in != nil {
					counts[in.Op]++
				}
			}
		}
	}
	keys := make([]int, 0, len(counts))
	for op := range counts {
		keys = append(keys, int(op))
	}
	sort.Ints(keys)
	out := make([]string, 0, len(keys))
	for _, k := range keys {
		op := Op(k)
		out = append(out, fmt.Sprintf("%s=%d", op, counts[op]))
	}
	return out
}
