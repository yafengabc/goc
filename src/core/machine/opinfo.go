package machine

import "goc/core"

// OpTargetBase is the first opcode reserved for target-specific instructions.
// Opcodes below OpTargetBase are target-independent MachineIR operations whose
// semantics are described by OpInfo. Target packages may define private ops at
// OpTargetBase or above and describe them in their own OpTable; the generic
// table never needs to know about them.
const OpTargetBase Op = 0x4000

// IsTargetSpecific reports whether op belongs to the target-private range.
func (o Op) IsTargetSpecific() bool { return o >= OpTargetBase }

// OpInfo describes the target-independent semantics of a machine opcode.
// Target-specific operand constraints, flags and addressing modes are expected
// to be refined by each target's OpTable later; shared passes only rely on the
// fields here.
type OpInfo struct {
	Name       string
	NArgs      int  // required explicit operand count; -1 means variadic/special
	HasResult  bool // instruction defines Dst
	Terminator bool
	Pure       bool // no side effects; removable when unused
	Movable    bool // may be hoisted/sunk (never reads memory, never traps)
	MayLoad    bool
	MayStore   bool
	Call       bool
	Target     bool // target-specific opcode (>= OpTargetBase)
}

// OpTable is an explicit, owned table of opcode metadata. Tables are attached
// to a Module through TargetInfo rather than registered in a package-level
// init(), so multiple targets can coexist in one process without opcode
// numbering or import-order conflicts.
type OpTable struct {
	name  string
	info  map[Op]OpInfo
	names map[string]Op
}

// NewOpTable returns an empty op table with the given owner name.
func NewOpTable(name string) *OpTable {
	return &OpTable{name: name, info: map[Op]OpInfo{}, names: map[string]Op{}}
}

// Name returns the table owner name.
func (t *OpTable) Name() string {
	if t == nil {
		return ""
	}
	return t.name
}

// Register adds op metadata to the table. Target tables normally register all
// generic ops first (via CloneGeneric) and then append their private ops.
func (t *OpTable) Register(op Op, info OpInfo) {
	if t == nil {
		return
	}
	info.Target = op.IsTargetSpecific()
	t.info[op] = info
	if info.Name != "" {
		t.names[info.Name] = op
	}
}

// LookupName resolves a textual opcode name using this table only. It never
// consults another target's table, so target-private names cannot leak across
// targets in the same process.
func (t *OpTable) LookupName(name string) (Op, bool) {
	if t == nil {
		return 0, false
	}
	op, ok := t.names[name]
	return op, ok
}

// NameOf returns the table's name for op, falling back to Op.String.
func (t *OpTable) NameOf(op Op) string {
	if t != nil {
		if info, ok := t.info[op]; ok && info.Name != "" {
			return info.Name
		}
	}
	return op.String()
}

// Lookup returns metadata for op.
func (t *OpTable) Lookup(op Op) (OpInfo, bool) {
	if t == nil {
		return OpInfo{}, false
	}
	info, ok := t.info[op]
	return info, ok
}

// CloneGeneric copies the generic op table so a target can extend it without
// mutating shared state.
func (t *OpTable) CloneGeneric() *OpTable {
	name := "generic"
	if t != nil && t.name != "" {
		name = t.name
	}
	out := NewOpTable("")
	for op, info := range genericOpTable.info {
		out.info[op] = info
		out.names[info.Name] = op
	}
	out.name = name
	return out
}

// TargetInfo is the explicit target description owned by a Module. Name is
// the MachineIR target name (for example "x64" or "riscv32"); Layout points at
// the authoritative core TargetInfo data layout so word/pointer widths and
// future alignment/legal-width queries are not duplicated here.
type TargetInfo struct {
	Name   string
	Layout *core.TargetInfo
	Ops    *OpTable

	// Compatibility fallbacks used only by legacy synthetic target infos
	// created without a core.TargetInfo (for example parser-only descriptors
	// in tests). Production lowerings use NewTargetInfoFromLayout.
	ptrBits  int
	wordBits int
}

// NewTargetInfo creates a synthetic target descriptor with its own copy of the
// generic op table. Target packages should prefer NewTargetInfoFromLayout so
// the data layout has a single source of truth; this constructor is kept for
// textual parser fixtures and tests.
func NewTargetInfo(name string, ptrBits, wordBits int) *TargetInfo {
	if ptrBits <= 0 {
		ptrBits = wordBits
	}
	if ptrBits <= 0 {
		ptrBits = 32
	}
	if wordBits <= 0 {
		wordBits = ptrBits
	}
	layout := &core.TargetInfo{
		Name:         name,
		PointerBits:  ptrBits,
		PointerAlign: (ptrBits + 7) / 8,
		Endian:       core.LittleEndian,
		StackAlign:   16,
		MaxAlign:     16,
		LegalInts:    []int{wordBits},
	}
	ti := NewTargetInfoFromLayout(name, layout)
	ti.wordBits = wordBits
	return ti
}

// NewTargetInfoFromLayout creates a target descriptor whose data layout is
// projected from core.TargetInfo. The module still owns its own mutable
// OpTable copy for target-private opcodes.
func NewTargetInfoFromLayout(name string, layout *core.TargetInfo) *TargetInfo {
	if layout == nil {
		layout = &core.TargetInfo{Name: name, PointerBits: 32, PointerAlign: 4}
	}
	ops := genericOpTable.CloneGeneric()
	ops.name = name
	return &TargetInfo{Name: name, Layout: layout, Ops: ops}
}

// PointerBits returns the address width from the shared data layout.
func (ti *TargetInfo) PointerBits() int {
	if ti == nil {
		return 0
	}
	if ti.Layout != nil && ti.Layout.PointerBits > 0 {
		return ti.Layout.PointerBits
	}
	return ti.ptrBits
}

// WordBits returns the native integer register width from the shared data
// layout, falling back to the legacy synthetic field when present.
func (ti *TargetInfo) WordBits() int {
	if ti == nil {
		return 0
	}
	if ti.wordBits > 0 {
		return ti.wordBits
	}
	if ti.Layout != nil {
		return ti.Layout.WordBits()
	}
	return ti.ptrBits
}

// DataLayout returns the authoritative core data layout, if attached.
func (ti *TargetInfo) DataLayout() *core.TargetInfo {
	if ti == nil {
		return nil
	}
	return ti.Layout
}

// Target returns the target descriptor from the module, if any.
func (m *Module) TargetInfo() *TargetInfo {
	if m == nil {
		return nil
	}
	return m.Info
}

// OpTable returns the module's op table, falling back to the generic table
// when the module has no explicit target descriptor.
func (m *Module) OpTable() *OpTable {
	if m != nil && m.Info != nil && m.Info.Ops != nil {
		return m.Info.Ops
	}
	return genericOpTable
}

func mustInfo(name string, nargs int, result, term, pure, movable bool) OpInfo {
	return OpInfo{
		Name: name, NArgs: nargs, HasResult: result, Terminator: term,
		Pure: pure, Movable: movable,
	}
}

var genericOpTable = buildGenericOpTable()

func buildGenericOpTable() *OpTable {
	t := NewOpTable("generic")
	reg := func(op Op, name string) {
		t.Register(op, mustInfo(name, 2, true, false, true, true))
	}
	un := func(op Op, name string) {
		t.Register(op, mustInfo(name, 1, true, false, true, true))
	}
	imm := func(op Op, name string) {
		t.Register(op, mustInfo(name, 2, true, false, true, true))
	}
	load := func(op Op, name string) {
		info := mustInfo(name, 1, true, false, false, false)
		info.MayLoad = true
		t.Register(op, info)
	}
	store := func(op Op, name string) {
		info := mustInfo(name, 2, false, false, false, false)
		info.MayStore = true
		t.Register(op, info)
	}

	t.Register(OpNop, mustInfo("nop", 0, false, false, true, true))
	un(OpMv, "mv")
	un(OpLi, "li")
	un(OpLa, "la")
	t.Register(OpAlloca, mustInfo("alloca", 0, true, false, false, false))
	t.Register(OpVaStart, mustInfo("va_start", 0, true, false, false, false))
	un(OpTrunc, "trunc")
	un(OpZExt, "zext")
	un(OpSExt, "sext")
	un(OpBitCast, "bitcast")

	reg(OpAdd, "add")
	reg(OpSub, "sub")
	reg(OpMul, "mul")
	reg(OpMulhu, "mulhu")
	reg(OpDiv, "div")
	reg(OpRem, "rem")
	reg(OpAnd, "and")
	reg(OpOr, "or")
	reg(OpXor, "xor")
	reg(OpShl, "shl")
	reg(OpShr, "shr")
	reg(OpSar, "sar")
	reg(OpSlt, "slt")
	reg(OpSltu, "sltu")

	imm(OpAddImm, "addimm")
	imm(OpAndImm, "andimm")
	imm(OpOrImm, "orimm")
	imm(OpXorImm, "xorimm")
	imm(OpShlImm, "shlimm")
	imm(OpShrImm, "shrimm")
	imm(OpSarImm, "sarimm")
	imm(OpSltImm, "sltimm")
	imm(OpSltuImm, "sltuimm")
	reg(OpCmp, "cmp")

	load(OpLoad, "load")
	store(OpStore, "store")

	t.Register(OpSelect, mustInfo("select", 3, true, false, true, true))
	t.Register(OpPhi, mustInfo("phi", 0, true, false, true, false))

	t.Register(OpBr, mustInfo("br", 0, false, true, false, false))
	t.Register(OpCondBr, mustInfo("condbr", 1, false, true, false, false))
	t.Register(OpSwitch, mustInfo("switch", 1, false, true, false, false))
	call := mustInfo("call", -1, false, false, false, false)
	call.Call = true
	call.MayLoad = true
	call.MayStore = true
	t.Register(OpCall, call)
	ret := mustInfo("ret", -1, false, true, false, false)
	ret.Call = true
	t.Register(OpRet, ret)
	t.Register(OpUnreachable, mustInfo("unreachable", 0, false, true, false, false))
	return t
}

// GenericOpTable returns the shared immutable generic metadata table.
func GenericOpTable() *OpTable { return genericOpTable }

// Info returns this opcode's generic metadata.
func (o Op) Info() (OpInfo, bool) { return genericOpTable.Lookup(o) }
