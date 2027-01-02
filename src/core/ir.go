package core

import "fmt"

// ValueKind distinguishes SSA values, parameters, constants and global
// addresses. Every operand in the IR is a *Value.
type ValueKind uint8

const (
	VReg ValueKind = iota
	VParam
	VConstInt
	VConstFloat
	VConstNull
	VGlobal
	VFunc
)

// Value is an SSA virtual register, a function parameter, a constant or the
// address of a global. IDs are unique within a Function.
type Value struct {
	ID     int
	Name   string
	Kind   ValueKind
	Type   *Type
	Int    int64     // VConstInt
	Float  float64   // VConstFloat (f32/f64; f128 needs later lowering)
	Global *Global   // VGlobal
	Offset int64     // VGlobal byte offset from the global's base (e.g. &arr[i])
	Func   *Function // VFunc (function address)
	Def    *Instr    // nil for params/constants/global values
	Block  *Block    // defining block; entry for params, nil for constants
	Owner  *Function
}

func (v *Value) String() string {
	if v == nil {
		return "<nil>"
	}
	if v.Name != "" {
		return "%" + v.Name
	}
	if v.Kind == VParam {
		return fmt.Sprintf("%%arg%d", v.ID)
	}
	if v.Kind == VGlobal && v.Global != nil {
		if v.Offset != 0 {
			return fmt.Sprintf("@%s+%d", v.Global.Name, v.Offset)
		}
		return "@" + v.Global.Name
	}
	if v.Kind == VFunc && v.Func != nil {
		return "@" + v.Func.Name
	}
	return fmt.Sprintf("%%v%d", v.ID)
}

// Global is a module-level object. Init is nil for zero-initialized data.
// External marks a declaration only: the object has no storage in this module
// and must be resolved to a definition in another object at link time.
type Global struct {
	Name     string
	Type     *Type
	Align    int
	Internal bool   // internal linkage (C file-scope or local static)
	External bool   // declaration only: no storage, resolved by the linker
	Init     *Value // scalar initializer, or nil for zeroinitializer
	// InitElems holds a flat row-major array initializer: one entry per scalar
	// leaf (see ArrayLeafTypes), with a nil entry meaning that leaf is zero.
	// For non-array globals it is empty and Init is used instead.
	InitElems []*Value
	// InitBytes holds exact raw initializer bytes for a byte array global
	// (string literals and char-array initializers). Mutually exclusive with
	// Init and InitElems; len(InitBytes) must equal the global's byte size.
	InitBytes []byte
	// InitPtrs lists pointer-sized slots inside InitBytes that need symbol
	// relocations (VGlobal/VFunc), e.g. a global struct initialized with
	// &global, a string pointer, or a function pointer. Offset is from the
	// start of the object.
	InitPtrs []GlobalReloc
}

// GlobalReloc is one relocated pointer slot inside Global.InitBytes.
type GlobalReloc struct {
	Offset int64
	Value  *Value
}

// Module is one translation unit/IR module.
type Module struct {
	Name      string
	Target    *TargetInfo
	Globals   []*Global
	Functions []*Function
}

// Function is one function in SSA form. Every Function owns an entry block.
type Function struct {
	Name     string
	Type     *Type // FuncKind
	Module   *Module
	External bool // declaration only: no blocks/entry
	Internal bool // internal linkage (C static function)
	// Line is the source declaration line (0 when unknown), propagated to
	// MachineIR function debug locations.
	Line int
	// NoInline requests that InlineSimpleCalls leave direct calls to this
	// function alone. Unknown/ordinary functions default to false.
	NoInline bool
	// ImportLibrary is an optional link hint for an External declaration
	// (for example "kernel32" on a PE target). It is ignored for defined
	// functions and target backends decide whether/how to use it.
	ImportLibrary string
	Params        []*Value
	Blocks        []*Block
	Entry         *Block
	Values        []*Value // all values owned by this function, in ID order
	NextID        int
}

// Block is a basic block. Instrs includes exactly one terminator as its last
// instruction; phis, when present, are the leading instructions.
type Block struct {
	Name   string
	Parent *Function
	Instrs []*Instr
	Index  int
}

// CmpPred is an integer or floating comparison predicate.
type CmpPred uint8

const (
	CmpEq CmpPred = iota
	CmpNe
	CmpSlt
	CmpSle
	CmpSgt
	CmpSge
	CmpUlt
	CmpUle
	CmpUgt
	CmpUge
	// Floating-point ordered predicates (used by FCmp).
	CmpOeq
	CmpOne
	CmpOlt
	CmpOle
	CmpOgt
	CmpOge
)

var cmpHidden = map[CmpPred]string{
	CmpEq: "eq", CmpNe: "ne",
	CmpSlt: "slt", CmpSle: "sle", CmpSgt: "sgt", CmpSge: "sge",
	CmpUlt: "ult", CmpUle: "ule", CmpUgt: "ugt", CmpUge: "uge",
	CmpOeq: "oeq", CmpOne: "one", CmpOlt: "olt", CmpOle: "ole",
	CmpOgt: "ogt", CmpOge: "oge",
}

func (p CmpPred) String() string {
	if s, ok := cmpHidden[p]; ok {
		return s
	}
	return fmt.Sprintf("pred%d", p)
}

// Opcode is the typed SSA instruction opcode.
type Opcode uint8

const (
	// Integer/pointer arithmetic.
	OpAdd Opcode = iota
	OpSub
	OpMul
	OpUDiv
	OpSDiv
	OpURem
	OpSRem
	OpShl
	OpLShr
	OpAShr
	OpAnd
	OpOr
	OpXor

	// Scalar floating-point arithmetic.
	OpFAdd
	OpFSub
	OpFMul
	OpFDiv

	// Comparisons: result is i1.
	OpICmp
	OpFCmp

	// Width/type conversions.
	OpTrunc
	OpZExt
	OpSExt
	OpPtrToInt
	OpIntToPtr
	OpBitCast
	OpSIToFP
	OpUIToFP
	OpFPToSI
	OpFPToUI
	OpFPExt
	OpFPTrunc

	// Memory and address operations.
	OpAlloca
	OpLoad
	OpStore
	OpGEP

	// Variadic argument access: result is a pointer to the first variadic
	// argument slot in the current variadic function's frame argument area.
	OpVaStart

	// Opaque inline assembly block. Asm holds the raw source lines; Args are
	// pointers to the storage of C variables named in AsmNames (locals,
	// parameters, globals/static locals) that the back end must bind.
	OpInlineAsm

	// SSA/control flow.
	OpPhi
	OpSelect
	OpCall
	OpBr
	OpCondBr
	OpSwitch
	OpRet
	OpUnreachable
)

var opNames = map[Opcode]string{
	OpAdd: "add", OpSub: "sub", OpMul: "mul", OpUDiv: "udiv", OpSDiv: "sdiv",
	OpURem: "urem", OpSRem: "srem", OpShl: "shl", OpLShr: "lshr", OpAShr: "ashr",
	OpAnd: "and", OpOr: "or", OpXor: "xor",
	OpFAdd: "fadd", OpFSub: "fsub", OpFMul: "fmul", OpFDiv: "fdiv",
	OpICmp: "icmp", OpFCmp: "fcmp",
	OpTrunc: "trunc", OpZExt: "zext", OpSExt: "sext",
	OpPtrToInt: "ptrtoint", OpIntToPtr: "inttoptr", OpBitCast: "bitcast",
	OpSIToFP: "sitofp", OpUIToFP: "uitofp", OpFPToSI: "fptosi", OpFPToUI: "fptoui",
	OpFPExt: "fpext", OpFPTrunc: "fptrunc",
	OpAlloca: "alloca", OpLoad: "load", OpStore: "store", OpGEP: "gep",
	OpVaStart:   "va_start",
	OpInlineAsm: "inline_asm",
	OpPhi:       "phi", OpSelect: "select", OpCall: "call",
	OpBr: "br", OpCondBr: "condbr", OpSwitch: "switch", OpRet: "ret",
	OpUnreachable: "unreachable",
}

func (op Opcode) String() string {
	if s, ok := opNames[op]; ok {
		return s
	}
	return fmt.Sprintf("op%d", op)
}

// SwitchCase is one constant case of a switch terminator.
type SwitchCase struct {
	Value int64
	Dest  *Block
}

// PhiIncoming is one predecessor/value edge of a phi.
type PhiIncoming struct {
	Value *Value
	Block *Block
}

// Instr is one instruction. Operand and destination types are explicit via
// *Value.Type; opcode-specific payload lives in the fields below.
type Instr struct {
	Op     Opcode
	Result *Value
	Args   []*Value
	Pred   CmpPred

	// control flow
	Target  *Block // br
	True    *Block // condbr
	False   *Block // condbr
	Default *Block // switch
	Cases   []SwitchCase

	// phi
	Incoming []PhiIncoming

	// memory
	AllocType *Type // alloca
	Align     int
	Volatile  bool

	// call
	Callee   *Function
	Indirect *Value // indirect callee when Callee == nil

	// inline assembly: AsmNames[i] names the C variable whose storage pointer
	// is Args[i] for the raw assembly text in Asm.
	Asm      string
	AsmNames []string

	// optional source line / debug hint
	Line int
}

func (in *Instr) IsTerminator() bool {
	if in == nil {
		return false
	}
	switch in.Op {
	case OpBr, OpCondBr, OpSwitch, OpRet, OpUnreachable:
		return true
	}
	return false
}

// Successors returns the destination blocks of an instruction in a stable
// order (used by CFG construction).
func (in *Instr) Successors() []*Block {
	if in == nil {
		return nil
	}
	switch in.Op {
	case OpBr:
		if in.Target != nil {
			return []*Block{in.Target}
		}
	case OpCondBr:
		var out []*Block
		if in.True != nil {
			out = append(out, in.True)
		}
		if in.False != nil {
			out = append(out, in.False)
		}
		return out
	case OpSwitch:
		var out []*Block
		if in.Default != nil {
			out = append(out, in.Default)
		}
		for _, c := range in.Cases {
			if c.Dest != nil {
				out = append(out, c.Dest)
			}
		}
		return out
	}
	return nil
}

// InternalSymbols returns the names of globals/functions with internal
// linkage. Object emitters use this to mark COFF symbols static.
func (m *Module) InternalSymbols() map[string]bool {
	out := map[string]bool{}
	if m == nil {
		return out
	}
	for _, g := range m.Globals {
		if g != nil && g.Internal && g.Name != "" {
			out[g.Name] = true
		}
	}
	for _, f := range m.Functions {
		if f != nil && !f.External && f.Internal && f.Name != "" {
			out[f.Name] = true
		}
	}
	return out
}

// NewModule returns an empty module for target.
func NewModule(name string, target *TargetInfo) *Module {
	if target == nil {
		target = X86_64Windows()
	}
	return &Module{Name: name, Target: target}
}

// NewGlobal adds a zero-initialized global object.
func (m *Module) NewGlobal(name string, typ *Type, align int) *Global {
	g := &Global{Name: name, Type: typ, Align: align}
	m.Globals = append(m.Globals, g)
	return g
}

// NewFunction creates a function with its entry block. paramNames may be
// shorter than the parameter list; missing names use argN.
// NewDeclaration adds an external function declaration (prototype only).
func (m *Module) NewDeclaration(name string, typ *Type) (*Function, error) {
	if typ == nil || typ.Kind != FuncKind {
		return nil, fmt.Errorf("declaration %q needs a function type", name)
	}
	fn := &Function{Name: name, Type: typ, Module: m, External: true}
	if err := m.addFunction(fn); err != nil {
		return nil, err
	}
	return fn, nil
}

func (m *Module) NewFunction(name string, typ *Type, paramNames []string) (*Function, error) {
	if typ == nil || typ.Kind != FuncKind {
		return nil, fmt.Errorf("function %q needs a function type", name)
	}
	fn := &Function{Name: name, Type: typ, Module: m}
	if err := m.addFunction(fn); err != nil {
		return nil, err
	}
	entry := fn.NewBlock("entry")
	fn.Entry = entry
	for i, pt := range typ.Params {
		pname := ""
		if i < len(paramNames) {
			pname = paramNames[i]
		}
		v := fn.newValue(VParam, pt, pname)
		v.Block = entry
		fn.Params = append(fn.Params, v)
	}
	return fn, nil
}

func (m *Module) addFunction(fn *Function) error {
	for _, old := range m.Functions {
		if old.Name == fn.Name {
			return fmt.Errorf("duplicate function %q", fn.Name)
		}
	}
	m.Functions = append(m.Functions, fn)
	return nil
}

// NewBlock appends a new block to fn.
func (f *Function) NewBlock(name string) *Block {
	if name == "" {
		name = fmt.Sprintf("bb%d", len(f.Blocks))
	}
	b := &Block{Name: name, Parent: f, Index: len(f.Blocks)}
	f.Blocks = append(f.Blocks, b)
	return b
}

// BlockByName returns a block by its name, or nil.
func (f *Function) BlockByName(name string) *Block {
	for _, b := range f.Blocks {
		if b.Name == name {
			return b
		}
	}
	return nil
}

// newValue allocates a function-owned value.
func (f *Function) newValue(kind ValueKind, typ *Type, name string) *Value {
	v := &Value{ID: f.NextID, Name: name, Kind: kind, Type: typ, Owner: f}
	f.NextID++
	f.Values = append(f.Values, v)
	return v
}

// newResult creates a virtual-register result for an instruction.
func (f *Function) newResult(typ *Type, name string) *Value {
	v := f.newValue(VReg, typ, name)
	v.Block = nil // set when instruction is appended
	return v
}

// NewBlockName returns a unique default block name.
func (f *Function) NewBlockName() string {
	return fmt.Sprintf("bb%d", len(f.Blocks))
}

// NewTempName returns a unique readable name for a value.
func (f *Function) NewTempName() string {
	return fmt.Sprintf("t%d", f.NextID)
}

// Errorf formats an error prefixed with the instruction's optional line.
func (in *Instr) Errorf(format string, args ...interface{}) error {
	msg := fmt.Sprintf(format, args...)
	if in != nil && in.Line > 0 {
		return fmt.Errorf("line %d: %s", in.Line, msg)
	}
	return fmt.Errorf("%s", msg)
}
