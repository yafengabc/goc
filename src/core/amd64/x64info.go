package amd64

import (
	"goc/core"
	"goc/core/machine"
)

// x64 target-private opcodes live above machine.OpTargetBase. They are
// described only by this package's OpTable and refine the shared condition
// value model inside x64 selection/peephole: EFLAGS is implicit and never
// leaks back into OpCmp/OpCondBr/OpSelect.
const (
	// OpX64CmpJcc is the fused x64 compare-and-branch terminator. Args are
	// [lhs, rhs], Cond selects the condition, Width is 8/16/32/64, and
	// True/False are the branch targets. It implicitly defines and uses EFLAGS.
	OpX64CmpJcc machine.Op = machine.OpTargetBase + iota
	// OpX64Cmp defines EFLAGS from two operands without a condition vreg.
	OpX64Cmp
	// OpX64Jcc is a target-private conditional branch consuming EFLAGS.
	OpX64Jcc
	// OpX64BitTestBranch branches on a bit test (bt mask, index -> CF).
	OpX64BitTestBranch
	// OpX64CmpLoadJcc compares a register against a memory operand and branches.
	OpX64CmpLoadJcc
	// OpX64CmpSelect fuses compare + conditional select via cmovcc.
	OpX64CmpSelect
	// OpX64MulMem multiplies a register by a memory operand: dst = reg * [addr].
	OpX64MulMem
	// OpX64TailCall jumps to a direct callee, forwarding its return value.
	OpX64TailCall
	// OpX64AddImmMask8 computes (src + imm8) & 0xff, zero-extended to 32 bits.
	OpX64AddImmMask8
	// OpX64Lea computes an effective address (base + index*scale + disp or
	// RIP-relative) into a GPR.
	OpX64Lea
	// OpX64LeaIdx is a scaled-index LEA: base + index*scale + disp.
	OpX64LeaIdx
	// SSE2 scalar floating-point arithmetic (Width/result class select f32/f64).
	OpX64FAdd
	OpX64FSub
	OpX64FMul
	OpX64FDiv
	// OpX64FCmp compares two FPR operands and writes an i1 condition vreg;
	// Cond uses the x64 floating predicates below (NaN-aware).
	OpX64FCmp
	OpX64FExt
	OpX64FTrunc
	OpX64IntToFP
	OpX64FPToInt
	OpX64FConst
	// OpX64InlineAsm is a raw bound inline-assembly statement. Text holds
	// the raw lines, Args the storage operands (stack slot or symbol) and
	// AsmNames their C identifiers. It has no result and preserves all
	// allocated registers around the block.
	OpX64InlineAsm
)

// Target-private floating compare predicates for OpX64FCmp. They are kept
// outside machine.Cond's integer set so shared integer compare folding never
// mistakes a floating predicate for an integer condition.
const (
	X64CondOeq machine.Cond = machine.CondGeu + 1 + iota
	X64CondOne
	X64CondOlt
	X64CondOle
	X64CondOgt
	X64CondOge
)

// X64RegClass identifies a target register class used by constraints.
type X64RegClass uint8

const (
	X64ClassGPR X64RegClass = iota
	X64ClassXMM
)

func (c X64RegClass) String() string {
	if c == X64ClassXMM {
		return "xmm"
	}
	return "gpr"
}

// X64AddrMode identifies an addressing form accepted by an operand.
type X64AddrMode uint8

const (
	X64AddrReg X64AddrMode = iota
	X64AddrBaseDisp
	X64AddrBaseIndexScaleDisp
	X64AddrRIPRel
	X64AddrStackSlot
)

func (m X64AddrMode) String() string {
	switch m {
	case X64AddrReg:
		return "reg"
	case X64AddrBaseDisp:
		return "base+disp"
	case X64AddrBaseIndexScaleDisp:
		return "base+index*scale+disp"
	case X64AddrRIPRel:
		return "rip-rel"
	case X64AddrStackSlot:
		return "stack-slot"
	}
	return "addr?"
}

// X64OperandConstraint describes the legal forms of one explicit operand.
// ImmBits>0 permits an immediate up to that signed/unsigned width; RegClass
// selects GPR vs XMM when a register is used.
type X64OperandConstraint struct {
	Kind     string
	RegClass X64RegClass
	ImmBits  int
	AddModes []X64AddrMode
	ReadOnly bool
}

// X64OpConstraints is the target-specific operand/flags/fixed-register contract
// layered on top of machine.OpInfo.
type X64OpConstraints struct {
	Op           machine.Op
	Name         string
	Operands     []X64OperandConstraint
	TwoAddress   bool          // destination must alias Args[0]
	FlagsDef     bool          // writes EFLAGS
	FlagsUse     bool          // reads EFLAGS
	FixedDst     int           // physical reg required for Dst, -1 if none
	FixedSrcs    map[int]int   // operand index -> fixed physical reg
	ImplicitUses []int         // implicit physical register reads (e.g. div RDX)
	ImplicitDefs []int         // implicit physical register writes
	IsCall       bool          // clobbers target call-clobber set
	AddressModes []X64AddrMode // addressing forms for memory operands
	MaxImmBits   int           // widest direct immediate accepted
	ResultClass  X64RegClass   // register class of Dst (default GPR)
}

// X64PrivateOps returns the x64-private opcodes in registration order.
func X64PrivateOps() []machine.Op {
	return []machine.Op{
		OpX64CmpJcc, OpX64Cmp, OpX64Jcc, OpX64BitTestBranch, OpX64CmpLoadJcc, OpX64CmpSelect, OpX64MulMem,
		OpX64TailCall, OpX64AddImmMask8, OpX64Lea, OpX64LeaIdx,
		OpX64FAdd, OpX64FSub, OpX64FMul, OpX64FDiv, OpX64FCmp,
		OpX64FExt, OpX64FTrunc, OpX64IntToFP, OpX64FPToInt, OpX64FConst,
		OpX64InlineAsm,
	}
}

var x64Constraints = map[machine.Op]X64OpConstraints{}

func regConstraint(name string) X64OperandConstraint {
	return X64OperandConstraint{Kind: name, RegClass: X64ClassGPR}
}

func gprOrImm(name string, immBits int) X64OperandConstraint {
	return X64OperandConstraint{Kind: name, RegClass: X64ClassGPR, ImmBits: immBits}
}

func gprMemConstraint(name string) X64OperandConstraint {
	return X64OperandConstraint{
		Kind: name, RegClass: X64ClassGPR, AddModes: x64MemModes,
	}
}

var (
	x64MemModes = []X64AddrMode{
		X64AddrReg, X64AddrBaseDisp, X64AddrBaseIndexScaleDisp,
		X64AddrRIPRel, X64AddrStackSlot,
	}
	x64LeaModes = []X64AddrMode{
		X64AddrBaseDisp, X64AddrBaseIndexScaleDisp, X64AddrRIPRel,
	}
)

func init() {
	reg := func(op machine.Op, name string, twoAddr bool, immBits int) {
		x64Constraints[op] = X64OpConstraints{
			Op: op, Name: name,
			Operands:   []X64OperandConstraint{gprOrImm("lhs", immBits), gprOrImm("rhs", immBits)},
			TwoAddress: twoAddr,
			MaxImmBits: immBits,
		}
	}
	reg(machine.OpAdd, "add", true, 32)
	reg(machine.OpSub, "sub", true, 32)
	reg(machine.OpMul, "imul", true, 32)
	reg(machine.OpAnd, "and", true, 32)
	reg(machine.OpOr, "or", true, 32)
	reg(machine.OpXor, "xor", true, 32)
	reg(machine.OpSlt, "cmp", false, 32)
	reg(machine.OpSltu, "cmp", false, 32)
	reg(machine.OpCmp, "cmp+setcc", false, 32)

	// Division/remainder are fixed to RAX/RDX and both define/read them.
	for _, op := range []machine.Op{machine.OpDiv, machine.OpRem} {
		x64Constraints[op] = X64OpConstraints{
			Op: op, Name: "div",
			Operands:     []X64OperandConstraint{regConstraint("dividend"), gprOrImm("divisor", 32)},
			FixedDst:     RegRAX,
			ImplicitUses: []int{RegRAX, RegRDX},
			ImplicitDefs: []int{RegRAX, RegRDX},
			MaxImmBits:   32,
		}
	}
	// Variable shifts use CL; immediate shifts use imm8.
	for _, op := range []machine.Op{machine.OpShl, machine.OpShr, machine.OpSar} {
		x64Constraints[op] = X64OpConstraints{
			Op: op, Name: "shift",
			Operands:   []X64OperandConstraint{regConstraint("value"), gprOrImm("count", 8)},
			TwoAddress: true,
			FixedSrcs:  map[int]int{1: RegRCX},
			MaxImmBits: 8,
		}
	}
	for _, op := range []machine.Op{machine.OpShlImm, machine.OpShrImm, machine.OpSarImm} {
		x64Constraints[op] = X64OpConstraints{
			Op: op, Name: "shift-imm",
			Operands:   []X64OperandConstraint{regConstraint("value"), gprOrImm("count", 8)},
			TwoAddress: true,
			MaxImmBits: 8,
		}
	}
	for _, op := range []machine.Op{machine.OpAddImm, machine.OpAndImm, machine.OpOrImm, machine.OpXorImm, machine.OpSltImm, machine.OpSltuImm} {
		x64Constraints[op] = X64OpConstraints{
			Op: op, Name: "alu-imm",
			Operands:   []X64OperandConstraint{regConstraint("lhs"), {Kind: "rhs", ImmBits: 32}},
			TwoAddress: true,
			MaxImmBits: 32,
		}
	}

	x64Constraints[machine.OpLoad] = X64OpConstraints{
		Op: machine.OpLoad, Name: "load",
		Operands:     []X64OperandConstraint{gprMemConstraint("addr")},
		AddressModes: x64MemModes,
	}
	x64Constraints[machine.OpStore] = X64OpConstraints{
		Op: machine.OpStore, Name: "store",
		Operands:     []X64OperandConstraint{gprMemConstraint("addr"), regConstraint("value")},
		AddressModes: x64MemModes,
	}
	x64Constraints[machine.OpCall] = X64OpConstraints{
		Op: machine.OpCall, Name: "call", IsCall: true,
	}
	x64Constraints[machine.OpVaStart] = X64OpConstraints{
		Op: machine.OpVaStart, Name: "va_start", ResultClass: X64ClassGPR,
	}
	x64Constraints[machine.OpRet] = X64OpConstraints{Op: machine.OpRet, Name: "ret"}
	x64Constraints[OpX64InlineAsm] = X64OpConstraints{Op: OpX64InlineAsm, Name: "x64inlineasm"}

	// EFLAGS implicit def/use contracts.
	x64Constraints[OpX64Cmp] = X64OpConstraints{
		Op: OpX64Cmp, Name: "x64cmp",
		Operands:   []X64OperandConstraint{gprOrImm("lhs", 32), gprOrImm("rhs", 32)},
		FlagsDef:   true,
		MaxImmBits: 32,
	}
	x64Constraints[OpX64Jcc] = X64OpConstraints{
		Op: OpX64Jcc, Name: "x64jcc", FlagsUse: true,
	}
	x64Constraints[OpX64BitTestBranch] = X64OpConstraints{
		Op: OpX64BitTestBranch, Name: "x64btjcc",
		Operands: []X64OperandConstraint{regConstraint("mask"), regConstraint("index")},
		FlagsDef: true, FlagsUse: true,
	}
	x64Constraints[OpX64CmpLoadJcc] = X64OpConstraints{
		Op: OpX64CmpLoadJcc, Name: "x64cmploadjcc",
		Operands: []X64OperandConstraint{gprOrImm("lhs", 32), gprMemConstraint("addr")},
		FlagsDef: true, FlagsUse: true,
		AddressModes: x64MemModes,
	}
	x64Constraints[OpX64CmpSelect] = X64OpConstraints{
		Op: OpX64CmpSelect, Name: "x64cmpsel",
		Operands: []X64OperandConstraint{
			gprOrImm("lhs", 32), gprOrImm("rhs", 32),
			gprOrImm("true", 32), gprOrImm("false", 32),
		},
		FlagsDef: true, FlagsUse: true, ResultClass: X64ClassGPR,
	}
	x64Constraints[OpX64MulMem] = X64OpConstraints{
		Op: OpX64MulMem, Name: "x64mulmem",
		Operands:     []X64OperandConstraint{regConstraint("src"), gprMemConstraint("addr")},
		ResultClass:  X64ClassGPR,
		AddressModes: x64MemModes,
	}
	x64Constraints[OpX64TailCall] = X64OpConstraints{
		Op: OpX64TailCall, Name: "x64tailcall",
	}
	x64Constraints[OpX64AddImmMask8] = X64OpConstraints{
		Op: OpX64AddImmMask8, Name: "x64addimmmask8",
		Operands:    []X64OperandConstraint{regConstraint("src"), {Kind: "imm", ImmBits: 8}},
		ResultClass: X64ClassGPR,
	}
	x64Constraints[OpX64CmpJcc] = X64OpConstraints{
		Op: OpX64CmpJcc, Name: "x64cmpjcc",
		Operands:   []X64OperandConstraint{gprOrImm("lhs", 32), gprOrImm("rhs", 32)},
		FlagsDef:   true,
		FlagsUse:   true,
		MaxImmBits: 32,
	}
	x64Constraints[OpX64Lea] = X64OpConstraints{
		Op: OpX64Lea, Name: "x64lea",
		Operands:     []X64OperandConstraint{{Kind: "addr", RegClass: X64ClassGPR, AddModes: x64LeaModes}},
		AddressModes: x64LeaModes,
	}
	x64Constraints[OpX64LeaIdx] = X64OpConstraints{
		Op: OpX64LeaIdx, Name: "x64leaidx",
		Operands: []X64OperandConstraint{
			regConstraint("base"), regConstraint("index"),
			{Kind: "imm", ImmBits: 8}, {Kind: "imm", ImmBits: 32},
		},
		AddressModes: []X64AddrMode{X64AddrBaseIndexScaleDisp},
	}
	xmm := func(name string) X64OperandConstraint {
		return X64OperandConstraint{Kind: name, RegClass: X64ClassXMM}
	}
	for op, name := range map[machine.Op]string{
		OpX64FAdd: "x64fadd", OpX64FSub: "x64fsub", OpX64FMul: "x64fmul", OpX64FDiv: "x64fdiv",
	} {
		x64Constraints[op] = X64OpConstraints{
			Op: op, Name: name,
			Operands:    []X64OperandConstraint{xmm("lhs"), xmm("rhs")},
			ResultClass: X64ClassXMM,
		}
	}
	x64Constraints[OpX64FCmp] = X64OpConstraints{
		Op: OpX64FCmp, Name: "x64fcmp",
		Operands:    []X64OperandConstraint{xmm("lhs"), xmm("rhs")},
		ResultClass: X64ClassGPR,
	}
	x64Constraints[OpX64FExt] = X64OpConstraints{
		Op: OpX64FExt, Name: "x64fext",
		Operands:    []X64OperandConstraint{xmm("src")},
		ResultClass: X64ClassXMM,
	}
	x64Constraints[OpX64FTrunc] = X64OpConstraints{
		Op: OpX64FTrunc, Name: "x64ftrunc",
		Operands:    []X64OperandConstraint{xmm("src")},
		ResultClass: X64ClassXMM,
	}
	x64Constraints[OpX64IntToFP] = X64OpConstraints{
		Op: OpX64IntToFP, Name: "x64inttofp",
		Operands:    []X64OperandConstraint{regConstraint("src")},
		ResultClass: X64ClassXMM,
	}
	x64Constraints[OpX64FPToInt] = X64OpConstraints{
		Op: OpX64FPToInt, Name: "x64fptoint",
		Operands:    []X64OperandConstraint{xmm("src")},
		ResultClass: X64ClassGPR,
	}
	x64Constraints[OpX64FConst] = X64OpConstraints{
		Op: OpX64FConst, Name: "x64fconst",
		Operands:    []X64OperandConstraint{{Kind: "bits", ImmBits: 64}},
		ResultClass: X64ClassXMM,
		MaxImmBits:  64,
	}
}

// X64ConstraintsFor returns the x64 operand/flags/fixed-register contract for
// op, if it participates in the x64 selection model.
func X64ConstraintsFor(op machine.Op) (X64OpConstraints, bool) {
	c, ok := x64Constraints[op]
	return c, ok
}

// X64CallClobberRegs returns the target call-clobber physical register set for
// layout (Win64 or SysV64), using the shared TargetABI descriptor.
func X64CallClobberRegs(layout *core.TargetInfo) []int {
	abi := newX64ABI(layout)
	return abi.CallClobber()
}

// X64StackFrameContract reports the target stack alignment and Win64 shadow
// space bytes required at call sites.
func X64StackFrameContract(layout *core.TargetInfo) (stackAlign int, shadowBytes int64) {
	abi := newX64ABI(layout)
	return abi.StackAlign(), abi.ShadowBytes()
}

func registerX64PrivateOps(ti *machine.TargetInfo) {
	if ti == nil || ti.Ops == nil {
		return
	}
	ti.Ops.Register(OpX64CmpJcc, machine.OpInfo{Name: "x64cmpjcc", NArgs: 2, Terminator: true})
	ti.Ops.Register(OpX64Cmp, machine.OpInfo{Name: "x64cmp", NArgs: 2})
	ti.Ops.Register(OpX64Jcc, machine.OpInfo{Name: "x64jcc", NArgs: 0, Terminator: true})
	ti.Ops.Register(OpX64BitTestBranch, machine.OpInfo{Name: "x64btjcc", NArgs: 2, Terminator: true})
	ti.Ops.Register(OpX64CmpLoadJcc, machine.OpInfo{Name: "x64cmploadjcc", NArgs: 2, Terminator: true})
	ti.Ops.Register(OpX64CmpSelect, machine.OpInfo{Name: "x64cmpsel", NArgs: 4, HasResult: true, Pure: true})
	ti.Ops.Register(OpX64MulMem, machine.OpInfo{Name: "x64mulmem", NArgs: 2, HasResult: true})
	ti.Ops.Register(OpX64TailCall, machine.OpInfo{Name: "x64tailcall", NArgs: -1, Terminator: true})
	ti.Ops.Register(OpX64AddImmMask8, machine.OpInfo{Name: "x64addimmmask8", NArgs: 2, HasResult: true, Pure: true})
	ti.Ops.Register(OpX64Lea, machine.OpInfo{Name: "x64lea", NArgs: 1, HasResult: true, Pure: true, Movable: true})
	ti.Ops.Register(OpX64LeaIdx, machine.OpInfo{Name: "x64leaidx", NArgs: 4, HasResult: true, Pure: true, Movable: true})
	for op, name := range map[machine.Op]string{
		OpX64FAdd: "x64fadd", OpX64FSub: "x64fsub", OpX64FMul: "x64fmul", OpX64FDiv: "x64fdiv",
	} {
		ti.Ops.Register(op, machine.OpInfo{Name: name, NArgs: 2, HasResult: true, Pure: true, Movable: true})
	}
	ti.Ops.Register(OpX64FCmp, machine.OpInfo{Name: "x64fcmp", NArgs: 2, HasResult: true, Pure: true, Movable: true})
	for op, name := range map[machine.Op]string{
		OpX64FExt: "x64fext", OpX64FTrunc: "x64ftrunc",
		OpX64IntToFP: "x64inttofp", OpX64FPToInt: "x64fptoint", OpX64FConst: "x64fconst",
	} {
		ti.Ops.Register(op, machine.OpInfo{Name: name, NArgs: 1, HasResult: true, Pure: true, Movable: true})
	}
	ti.Ops.Register(OpX64InlineAsm, machine.OpInfo{Name: "x64inlineasm", NArgs: -1})
}
