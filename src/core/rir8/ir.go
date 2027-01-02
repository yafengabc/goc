package rir8

import (
	"fmt"
	"strings"
)

// ConstKind distinguishes integer constants from symbol addresses.
type ConstKind uint8

const (
	ConstInt ConstKind = iota
	ConstAddr
)

// Const is one function-local constant-pool entry (8-bit index).
type Const struct {
	Kind   ConstKind
	Int    uint64
	Symbol string
	Addend int64
}

// Instr is one structured bytecode instruction. Args are 8-bit operands
// whose meaning is fixed per opcode; branch instructions use Target (a block
// index in the owning Function).
type Instr struct {
	Op     Op
	Args   []uint8
	Cond   Cond
	Target int
	Line   int
}

// Block is one basic block of structured bytecode IR.
type Block struct {
	Name   string
	Instrs []*Instr
}

// Function is one RIR8/V2 bytecode function. Blocks[0] is always the entry.
type Function struct {
	Name       string
	External   bool
	Internal   bool
	ParamCount int
	FrameSize  int64
	Consts     []Const
	Blocks     []*Block
}

// Reloc is one 64-bit relocated pointer inside a global's data image.
type Reloc struct {
	Offset int64
	Symbol string
	Addend int64
}

// Global is one module data object in the bytecode image.
type Global struct {
	Name     string
	External bool
	Internal bool
	Size     int64
	Align    int
	Data     []byte
	Relocs   []Reloc
}

// Module is one RIR8/V2 bytecode module.
type Module struct {
	Name      string
	Entry     int // function index, -1 if none
	Functions []*Function
	Globals   []*Global
}

// NewModule creates an empty module.
func NewModule(name string) *Module {
	return &Module{Name: name, Entry: -1}
}

// Function returns the named function or nil.
func (m *Module) Function(name string) *Function {
	if m == nil {
		return nil
	}
	for _, f := range m.Functions {
		if f != nil && f.Name == name {
			return f
		}
	}
	return nil
}

// Global returns the named global or nil.
func (m *Module) Global(name string) *Global {
	if m == nil {
		return nil
	}
	for _, g := range m.Globals {
		if g != nil && g.Name == name {
			return g
		}
	}
	return nil
}

func constString(c Const) string {
	if c.Kind == ConstAddr {
		if c.Addend == 0 {
			return "&" + c.Symbol
		}
		if c.Addend > 0 {
			return fmt.Sprintf("&%s+%d", c.Symbol, c.Addend)
		}
		return fmt.Sprintf("&%s%d", c.Symbol, c.Addend)
	}
	return fmt.Sprintf("%d", c.Int)
}

func (in *Instr) String() string {
	info, ok := rir8Ops[in.Op]
	if !ok {
		return fmt.Sprintf("op%d", uint8(in.Op))
	}
	var parts []string
	if in.Op == OpCmp {
		parts = append(parts, in.Cond.String())
	}
	for _, a := range in.Args {
		parts = append(parts, fmt.Sprintf("%d", a))
	}
	if info.Branch && in.Target >= 0 {
		parts = append(parts, fmt.Sprintf("b%d", in.Target))
	}
	if len(parts) == 0 {
		return info.Name
	}
	return info.Name + " " + strings.Join(parts, ", ")
}

// String renders a deterministic textual listing of the module.
func (m *Module) String() string {
	if m == nil {
		return "<nil>\n"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "rir8/v%d module %q entry=%d\n", Version2, m.Name, m.Entry)
	for _, g := range m.Globals {
		if g == nil {
			continue
		}
		kind := "global"
		if g.External {
			kind = "extern_global"
		}
		fmt.Fprintf(&b, "%s @%s size=%d align=%d", kind, g.Name, g.Size, g.Align)
		if len(g.Relocs) > 0 {
			fmt.Fprintf(&b, " relocs=%d", len(g.Relocs))
		}
		data := g.Data
		if len(data) > 16 {
			data = data[:16]
		}
		if len(data) > 0 {
			fmt.Fprintf(&b, " data=%x", data)
		}
		b.WriteByte('\n')
	}
	for fi, fn := range m.Functions {
		if fn == nil {
			continue
		}
		if fn.External {
			fmt.Fprintf(&b, "extern func #%d @%s params=%d\n", fi, fn.Name, fn.ParamCount)
			continue
		}
		fmt.Fprintf(&b, "func #%d @%s params=%d frame=%d consts=%d\n",
			fi, fn.Name, fn.ParamCount, fn.FrameSize, len(fn.Consts))
		for ci, c := range fn.Consts {
			fmt.Fprintf(&b, "  const %d = %s\n", ci, constString(c))
		}
		for bi, blk := range fn.Blocks {
			fmt.Fprintf(&b, "  b%d %s:\n", bi, blk.Name)
			for _, in := range blk.Instrs {
				fmt.Fprintf(&b, "    %s\n", in.String())
			}
		}
	}
	return b.String()
}

// Verify checks the structured bytecode module for structural and operand
// consistency.
func (m *Module) Verify() error {
	if m == nil {
		return fmt.Errorf("nil rir8 module")
	}
	if len(m.Functions) > MaxFunctionIdx+1 {
		return fmt.Errorf("rir8 module has %d functions; 8-bit call indices allow at most %d", len(m.Functions), MaxFunctionIdx+1)
	}
	funcNames := map[string]bool{}
	for i, fn := range m.Functions {
		if fn == nil {
			return fmt.Errorf("function %d is nil", i)
		}
		if fn.Name == "" {
			return fmt.Errorf("function %d has empty name", i)
		}
		if funcNames[fn.Name] {
			return fmt.Errorf("duplicate function %q", fn.Name)
		}
		funcNames[fn.Name] = true
	}
	globalNames := map[string]bool{}
	for i, g := range m.Globals {
		if g == nil {
			return fmt.Errorf("global %d is nil", i)
		}
		if g.Name == "" {
			return fmt.Errorf("global %d has empty name", i)
		}
		if globalNames[g.Name] {
			return fmt.Errorf("duplicate global %q", g.Name)
		}
		globalNames[g.Name] = true
	}
	for i, g := range m.Globals {
		_ = i
		if g.Size < 0 {
			return fmt.Errorf("global @%s has negative size %d", g.Name, g.Size)
		}
		if int64(len(g.Data)) != g.Size {
			return fmt.Errorf("global @%s data length %d != size %d", g.Name, len(g.Data), g.Size)
		}
		if g.Align < 1 || g.Align&(g.Align-1) != 0 {
			return fmt.Errorf("global @%s bad align %d", g.Name, g.Align)
		}
		for ri, rel := range g.Relocs {
			if rel.Offset < 0 || rel.Offset+8 > g.Size {
				return fmt.Errorf("global @%s reloc %d offset %d out of range %d", g.Name, ri, rel.Offset, g.Size)
			}
			if rel.Symbol == "" {
				return fmt.Errorf("global @%s reloc %d has empty symbol", g.Name, ri)
			}
			if !globalNames[rel.Symbol] && !funcNames[rel.Symbol] {
				return fmt.Errorf("global @%s reloc %d references unknown symbol %q", g.Name, ri, rel.Symbol)
			}
		}
	}
	if m.Entry != -1 {
		if m.Entry < 0 || m.Entry >= len(m.Functions) {
			return fmt.Errorf("entry function index %d out of range", m.Entry)
		}
		if m.Functions[m.Entry].External {
			return fmt.Errorf("entry function @%s is external", m.Functions[m.Entry].Name)
		}
	}
	for fi, fn := range m.Functions {
		if err := verifyFunction(m, fi, fn); err != nil {
			return err
		}
	}
	return nil
}

func verifyFunction(m *Module, fi int, fn *Function) error {
	if fn.ParamCount < 0 || fn.ParamCount > MaxCallArgs {
		return fmt.Errorf("func @%s: param count %d exceeds RIR8 limit %d", fn.Name, fn.ParamCount, MaxCallArgs)
	}
	if fn.FrameSize < 0 || fn.FrameSize > 1<<24 {
		return fmt.Errorf("func @%s: bad frame size %d", fn.Name, fn.FrameSize)
	}
	if fn.External {
		if len(fn.Blocks) != 0 || len(fn.Consts) != 0 || fn.FrameSize != 0 {
			return fmt.Errorf("func @%s: external declaration must not carry code/consts/frame", fn.Name)
		}
		return nil
	}
	if len(fn.Consts) > MaxConsts {
		return fmt.Errorf("func @%s: %d constants exceed 8-bit limit %d", fn.Name, len(fn.Consts), MaxConsts)
	}
	for ci, c := range fn.Consts {
		switch c.Kind {
		case ConstInt:
		case ConstAddr:
			if c.Symbol == "" {
				return fmt.Errorf("func @%s const %d: empty symbol address", fn.Name, ci)
			}
			if m.Global(c.Symbol) == nil && m.Function(c.Symbol) == nil {
				return fmt.Errorf("func @%s const %d: unknown symbol %q", fn.Name, ci, c.Symbol)
			}
		default:
			return fmt.Errorf("func @%s const %d: bad kind %d", fn.Name, ci, c.Kind)
		}
	}
	if len(fn.Blocks) == 0 {
		return fmt.Errorf("func @%s has no blocks", fn.Name)
	}
	for bi, blk := range fn.Blocks {
		if blk == nil || len(blk.Instrs) == 0 {
			return fmt.Errorf("func @%s b%d is empty or nil", fn.Name, bi)
		}
		for ii, in := range blk.Instrs {
			if in == nil {
				return fmt.Errorf("func @%s b%d:%d nil instruction", fn.Name, bi, ii)
			}
			info, ok := rir8Ops[in.Op]
			if !ok {
				return fmt.Errorf("func @%s b%d:%d unknown opcode %d", fn.Name, bi, ii, in.Op)
			}
			if len(in.Args) != info.Operands {
				return fmt.Errorf("func @%s b%d:%d %s needs %d operands, got %d", fn.Name, bi, ii, info.Name, info.Operands, len(in.Args))
			}
			isTerm := info.Terminator
			if isTerm != (ii == len(blk.Instrs)-1) {
				return fmt.Errorf("func @%s b%d:%d %s terminator placement invalid", fn.Name, bi, ii, info.Name)
			}
			if info.Branch {
				if in.Target < 0 || in.Target >= len(fn.Blocks) {
					return fmt.Errorf("func @%s b%d:%d %s target %d out of range", fn.Name, bi, ii, info.Name, in.Target)
				}
			}
			if err := verifyInstr(m, fi, fn, bi, ii, in); err != nil {
				return err
			}
		}
	}
	return nil
}

func verifyInstr(m *Module, fi int, fn *Function, bi, ii int, in *Instr) error {
	where := fmt.Sprintf("func @%s b%d:%d op%d", fn.Name, bi, ii, uint8(in.Op))
	switch in.Op {
	case OpLdc:
		if int(in.Args[1]) >= len(fn.Consts) {
			return fmt.Errorf("%s: const index %d out of range %d", where, in.Args[1], len(fn.Consts))
		}
	case OpNorm:
		switch in.Args[2] {
		case 8, 16, 32, 64:
		default:
			return fmt.Errorf("%s: bad width %d", where, in.Args[2])
		}
		if in.Args[3] > 1 {
			return fmt.Errorf("%s: bad signed flag %d", where, in.Args[3])
		}
	case OpCmp:
		if in.Cond > CondUge {
			return fmt.Errorf("%s: bad condition %d", where, in.Cond)
		}
	case OpCall:
		callee := int(in.Args[0])
		if callee >= len(m.Functions) {
			return fmt.Errorf("%s: callee index %d out of range", where, callee)
		}
		argBase := int(in.Args[1])
		pc := m.Functions[callee].ParamCount
		if argBase+pc > SlotCount {
			return fmt.Errorf("%s: argument window %d+%d exceeds %d slots", where, argBase, pc, SlotCount)
		}
	}
	_ = fi
	return nil
}
