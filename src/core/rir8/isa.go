package rir8

import "fmt"

// Op is an RIR8/V2 8-bit bytecode opcode.
type Op uint8

const (
	OpNop Op = iota
	OpMov
	OpLdc
	OpLda
	OpLda16
	OpAdd
	OpSub
	OpMul
	OpUDiv
	OpSDiv
	OpURem
	OpSRem
	OpAnd
	OpOr
	OpXor
	OpShl
	OpShr
	OpSar
	OpNorm
	OpCmp
	OpSelect
	OpJmp
	OpJnz
	OpJz
	OpJmp16
	OpJnz16
	OpJz16
	OpCall
	OpRet
	OpRetv
	OpTrap
	OpLd8U
	OpLd8S
	OpLd16U
	OpLd16S
	OpLd32U
	OpLd32S
	OpLd64
	OpSt8
	OpSt16
	OpSt32
	OpSt64
	opCount
)

// Cond is the 8-bit compare condition used by OpCmp.
type Cond uint8

const (
	CondEq Cond = iota
	CondNe
	CondSlt
	CondSle
	CondSgt
	CondSge
	CondUlt
	CondUle
	CondUgt
	CondUge
)

func (c Cond) String() string {
	switch c {
	case CondEq:
		return "eq"
	case CondNe:
		return "ne"
	case CondSlt:
		return "slt"
	case CondSle:
		return "sle"
	case CondSgt:
		return "sgt"
	case CondSge:
		return "sge"
	case CondUlt:
		return "ult"
	case CondUle:
		return "ule"
	case CondUgt:
		return "ugt"
	case CondUge:
		return "uge"
	}
	return fmt.Sprintf("cond%d", uint8(c))
}

// OpInfo describes the fixed 8-bit operand layout of one opcode.
type OpInfo struct {
	Op         Op
	Name       string
	Operands   int
	Terminator bool
	Branch     bool
	Pure       bool
}

// OpTable maps opcodes to metadata for encoding/verification.
type OpTable map[Op]OpInfo

// TargetInfo describes the RIR8/V2 bytecode VM target.
type TargetInfo struct {
	Name      string
	Version   int
	SlotBits  int
	MaxSlots  int
	MaxArgs   int
	StagingHi int
	Scratch   int
	TempSlots []int
	Ops       OpTable
}

const (
	Version2       = 2
	SlotCount      = 256
	MaxCallArgs    = 13
	StagingBase    = 240 // 240..252 staging, 253..255 temps/scratch
	ScratchSlot    = 255
	NoDstSlot      = 255
	MaxConsts      = 256
	MaxFunctionIdx = 255
)

var rir8Ops = OpTable{
	OpNop:    {OpNop, "nop", 0, false, false, true},
	OpMov:    {OpMov, "mov", 2, false, false, true},
	OpLdc:    {OpLdc, "ldc", 2, false, false, true},
	OpLda:    {OpLda, "lda", 2, false, false, true},
	OpLda16:  {OpLda16, "lda16", 3, false, false, true},
	OpAdd:    {OpAdd, "add", 3, false, false, true},
	OpSub:    {OpSub, "sub", 3, false, false, true},
	OpMul:    {OpMul, "mul", 3, false, false, true},
	OpUDiv:   {OpUDiv, "udiv", 3, false, false, false},
	OpSDiv:   {OpSDiv, "sdiv", 3, false, false, false},
	OpURem:   {OpURem, "urem", 3, false, false, false},
	OpSRem:   {OpSRem, "srem", 3, false, false, false},
	OpAnd:    {OpAnd, "and", 3, false, false, true},
	OpOr:     {OpOr, "or", 3, false, false, true},
	OpXor:    {OpXor, "xor", 3, false, false, true},
	OpShl:    {OpShl, "shl", 3, false, false, true},
	OpShr:    {OpShr, "shr", 3, false, false, true},
	OpSar:    {OpSar, "sar", 3, false, false, true},
	OpNorm:   {OpNorm, "norm", 4, false, false, true},
	OpCmp:    {OpCmp, "cmp", 3, false, false, true},
	OpSelect: {OpSelect, "select", 4, false, false, true},
	OpJmp:    {OpJmp, "jmp", 0, true, true, false},
	OpJnz:    {OpJnz, "jnz", 1, false, true, false},
	OpJz:     {OpJz, "jz", 1, false, true, false},
	OpJmp16:  {OpJmp16, "jmp16", 0, true, true, false},
	OpJnz16:  {OpJnz16, "jnz16", 1, false, true, false},
	OpJz16:   {OpJz16, "jz16", 1, false, true, false},
	OpCall:   {OpCall, "call", 3, false, false, false},
	OpRet:    {OpRet, "ret", 1, true, false, false},
	OpRetv:   {OpRetv, "retv", 0, true, false, false},
	OpTrap:   {OpTrap, "trap", 0, true, false, false},
	OpLd8U:   {OpLd8U, "ld8u", 2, false, false, false},
	OpLd8S:   {OpLd8S, "ld8s", 2, false, false, false},
	OpLd16U:  {OpLd16U, "ld16u", 2, false, false, false},
	OpLd16S:  {OpLd16S, "ld16s", 2, false, false, false},
	OpLd32U:  {OpLd32U, "ld32u", 2, false, false, false},
	OpLd32S:  {OpLd32S, "ld32s", 2, false, false, false},
	OpLd64:   {OpLd64, "ld64", 2, false, false, false},
	OpSt8:    {OpSt8, "st8", 2, false, false, false},
	OpSt16:   {OpSt16, "st16", 2, false, false, false},
	OpSt32:   {OpSt32, "st32", 2, false, false, false},
	OpSt64:   {OpSt64, "st64", 2, false, false, false},
}

// DefaultTargetInfo returns the RIR8/V2 bytecode target description.
func DefaultTargetInfo() *TargetInfo {
	return &TargetInfo{
		Name:      "rir8",
		Version:   Version2,
		SlotBits:  64,
		MaxSlots:  SlotCount,
		MaxArgs:   MaxCallArgs,
		StagingHi: StagingBase + MaxCallArgs - 1,
		Scratch:   ScratchSlot,
		TempSlots: []int{255, 254, 253},
		Ops:       rir8Ops,
	}
}

func (t *TargetInfo) opInfo(op Op) (OpInfo, bool) {
	if t == nil || t.Ops == nil {
		t = DefaultTargetInfo()
	}
	info, ok := t.Ops[op]
	return info, ok
}

// normBits truncates v to width bits and sign- or zero-extends it to 64 bits.
func normBits(v uint64, bits int, signed bool) uint64 {
	if bits <= 0 || bits >= 64 {
		return v
	}
	mask := (uint64(1) << uint(bits)) - 1
	v &= mask
	if signed && v&(uint64(1)<<uint(bits-1)) != 0 {
		v |= ^mask
	}
	return v
}
