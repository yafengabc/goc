package amd64

import (
	"fmt"

	"goc/core"
	"goc/core/machine"
)

const scratchXMM = RegXMM15

func x64FPRPalette() []int {
	// XMM15 is reserved as the parallel-copy cycle scratch; XMM0-14 are
	// allocatable. Win64 callers save XMM6-15, so prefer caller-saved first.
	return []int{
		RegXMM0, RegXMM1, RegXMM2, RegXMM3, RegXMM4, RegXMM5,
		RegXMM6, RegXMM7, RegXMM8, RegXMM9, RegXMM10, RegXMM11,
		RegXMM12, RegXMM13, RegXMM14,
	}
}

func x64AllocSpecs(layout *core.TargetInfo) []machine.RegAllocSpec {
	abi := newX64ABI(layout)
	gprClobber := map[int]bool{}
	fprClobber := map[int]bool{}
	for _, r := range abi.CallClobber() {
		if r >= RegXMM0 {
			fprClobber[r] = true
		} else {
			gprClobber[r] = true
		}
	}
	return []machine.RegAllocSpec{
		{
			Class:       machine.GPR64,
			Palette:     x64Palette(),
			CallClobber: gprClobber,
			SpillSlot:   x64SpillSlot,
		},
		{
			Class:       machine.FPR64,
			Classes:     []machine.RegClass{machine.FPR32},
			Palette:     x64FPRPalette(),
			CallClobber: fprClobber,
			SpillSlot:   x64SpillSlot,
		},
	}
}

type x64ArgInfo struct {
	class machine.RegClass
	bits  int
}

type x64ArgLoc struct {
	reg     int
	stack   int64
	onStack bool
	class   machine.RegClass
	bits    int
}

func (l x64ArgLoc) isFloat() bool {
	return l.class == machine.FPR32 || l.class == machine.FPR64
}

// x64LayoutArgs mirrors core.Lowering's scalar argument location assignment so
// the emitter uses exactly the register/stack positions the lowering assumed.
func x64LayoutArgs(abi core.TargetABI, args []x64ArgInfo) ([]x64ArgLoc, int64) {
	argRegs := abi.IntArgRegs()
	floatRegs := abi.FloatArgRegs()
	indep := abi.FloatArgRegsIndependent()
	wordBytes := int64(abi.WordBytes())
	if wordBytes <= 0 {
		wordBytes = 8
	}
	stackOff := abi.ShadowBytes()
	regIdx, floatIdx, slotIdx := 0, 0, 0
	out := make([]x64ArgLoc, len(args))
	for i, a := range args {
		loc := x64ArgLoc{reg: -1, class: a.class, bits: a.bits}
		isFloat := a.class == machine.FPR32 || a.class == machine.FPR64
		if len(floatRegs) > 0 {
			useFloatRegs := isFloat
			if indep {
				if useFloatRegs {
					if floatIdx < len(floatRegs) {
						loc.reg = floatRegs[floatIdx]
						floatIdx++
					} else {
						stackOff = roundUpStack(stackOff, wordBytes)
						loc.stack, loc.onStack = stackOff, true
						stackOff += wordBytes
					}
				} else {
					if regIdx < len(argRegs) {
						loc.reg = argRegs[regIdx]
						regIdx++
					} else {
						stackOff = roundUpStack(stackOff, wordBytes)
						loc.stack, loc.onStack = stackOff, true
						stackOff += wordBytes
					}
				}
			} else {
				slot := slotIdx
				if isFloat {
					if slot < len(floatRegs) {
						loc.reg = floatRegs[slot]
					} else {
						stackOff = roundUpStack(stackOff, wordBytes)
						loc.stack, loc.onStack = stackOff, true
						stackOff += wordBytes
					}
				} else {
					if slot < len(argRegs) {
						loc.reg = argRegs[slot]
					} else {
						stackOff = roundUpStack(stackOff, wordBytes)
						loc.stack, loc.onStack = stackOff, true
						stackOff += wordBytes
					}
				}
				slotIdx++
			}
		} else {
			if regIdx < len(argRegs) {
				loc.reg = argRegs[regIdx]
				regIdx++
			} else {
				stackOff = roundUpStack(stackOff, wordBytes)
				loc.stack, loc.onStack = stackOff, true
				stackOff += wordBytes
			}
		}
		out[i] = loc
	}
	return out, stackOff
}

func roundUpStack(v, align int64) int64 {
	if align <= 1 {
		return v
	}
	return (v + align - 1) / align * align
}

func x64OperandClassBits(fn *machine.Function, op machine.Operand) (machine.RegClass, int) {
	switch op.Kind {
	case machine.OpndReg:
		if fn != nil && op.Reg >= 0 && op.Reg < len(fn.VRegs) && fn.VRegs[op.Reg] != nil {
			v := fn.VRegs[op.Reg]
			return v.Class, v.Bits
		}
	case machine.OpndPhys:
		if op.Phys >= RegXMM0 {
			return machine.FPR64, 64
		}
		return machine.GPR64, 64
	}
	return machine.GPR64, 64
}

func (e *asmEmitter) vregClass(v int) (machine.RegClass, int) {
	if v >= 0 && v < len(e.fn.VRegs) && e.fn.VRegs[v] != nil {
		return e.fn.VRegs[v].Class, e.fn.VRegs[v].Bits
	}
	return machine.GPR64, 64
}

func (e *asmEmitter) operandClassBits(op machine.Operand) (machine.RegClass, int) {
	return x64OperandClassBits(e.fn, op)
}

func (e *asmEmitter) dstClassBits(in *machine.Instr) (machine.RegClass, int) {
	if in == nil {
		return machine.GPR64, 64
	}
	if in.HasPhysDst {
		if in.DstPhys >= RegXMM0 {
			return machine.FPR64, 64
		}
		return machine.GPR64, 64
	}
	return e.vregClass(in.Dst)
}

func xmmName(r int) string {
	if r < RegXMM0 || r > RegXMM15 {
		return "?"
	}
	return fmt.Sprintf("xmm%d", r-RegXMM0)
}

func isXMM(r int) bool { return r >= RegXMM0 && r <= RegXMM15 }

func xmmSuffix(bits int) (string, error) {
	switch bits {
	case 32:
		return "ss", nil
	case 64:
		return "sd", nil
	}
	return "", fmt.Errorf("unsupported scalar float width %d", bits)
}

func (e *asmEmitter) emitXMMMove(dst, src int) {
	if dst != src {
		e.emitf("movaps %s, %s", xmmName(dst), xmmName(src))
	}
}

func (e *asmEmitter) emitStorePhys(mem string, r int, bits int) error {
	if isXMM(r) {
		suf, err := xmmSuffix(bits)
		if err != nil {
			return err
		}
		e.emitf("mov%s %s, %s", suf, mem, xmmName(r))
		return nil
	}
	switch bits {
	case 64:
		e.emitf("mov %s, %s", mem, regName(r))
	case 32:
		e.emitf("mov %s, %s", mem, reg32Name(r))
	case 16:
		e.emitf("mov %s, %s", mem, reg16Name(r))
	case 8:
		e.emitf("mov %s, %s", mem, reg8Name(r))
	default:
		return fmt.Errorf("unsupported store width %d", bits)
	}
	return nil
}

func (e *asmEmitter) emitLoadPhys(r int, mem string, bits int, signed bool) error {
	if isXMM(r) {
		suf, err := xmmSuffix(bits)
		if err != nil {
			return err
		}
		e.emitf("mov%s %s, %s", suf, xmmName(r), mem)
		return nil
	}
	switch bits {
	case 64:
		e.emitf("mov %s, %s", regName(r), mem)
	case 32:
		if signed {
			e.emitf("movsxd %s, %s", regName(r), memWithWidth(mem, 32))
		} else {
			e.emitf("mov %s, %s", reg32Name(r), mem)
		}
	case 16:
		if signed {
			e.emitf("movsx %s, %s", regName(r), memWithWidth(mem, 16))
		} else {
			e.emitf("movzx %s, %s", regName(r), memWithWidth(mem, 16))
		}
	case 8:
		if signed {
			e.emitf("movsx %s, %s", regName(r), memWithWidth(mem, 8))
		} else {
			e.emitf("movzx %s, %s", regName(r), memWithWidth(mem, 8))
		}
	default:
		return fmt.Errorf("unsupported load width %d", bits)
	}
	return nil
}

func (e *asmEmitter) emitLoadOperandClass(dst int, op machine.Operand) error {
	cls, bits := e.operandClassBits(op)
	if isXMM(dst) || cls == machine.FPR32 || cls == machine.FPR64 {
		switch op.Kind {
		case machine.OpndPhys, machine.OpndReg:
			r, err := e.regOf(op)
			if err != nil {
				return err
			}
			if isXMM(dst) != isXMM(r) {
				return fmt.Errorf("move between %s and %s register files is not a plain move", regPhysName(r), regPhysName(dst))
			}
			if isXMM(dst) {
				e.emitXMMMove(dst, r)
				return nil
			}
			if r != dst {
				e.emitf("mov %s, %s", regName(dst), regName(r))
			}
			return nil
		default:
			return fmt.Errorf("unsupported XMM source operand %s", op)
		}
	}
	_ = bits
	return e.emitLoadOperand(dst, op)
}

func regPhysName(r int) string {
	if isXMM(r) {
		return xmmName(r)
	}
	return regName(r)
}

func (e *asmEmitter) emitFConst(in *machine.Instr) error {
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	if len(in.Args) != 1 || in.Args[0].Kind != machine.OpndImm {
		return fmt.Errorf("x64fconst needs an immediate bit pattern")
	}
	raw := in.Args[0].Imm
	switch in.Width {
	case 32:
		e.emitf("mov %s, %d", reg32Name(scratch0), raw)
		e.emitf("movd %s, %s", xmmName(d), reg32Name(scratch0))
	case 64:
		e.emitf("mov %s, %d", regName(scratch0), raw)
		e.emitf("movq %s, %s", xmmName(d), regName(scratch0))
	default:
		return fmt.Errorf("x64fconst unsupported width %d", in.Width)
	}
	return nil
}

func (e *asmEmitter) emitFloatBinary(in *machine.Instr) error {
	if len(in.Args) != 2 {
		return fmt.Errorf("%s needs 2 operands", in.Op)
	}
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	ar, err := e.regOf(in.Args[0])
	if err != nil {
		return err
	}
	br, err := e.regOf(in.Args[1])
	if err != nil {
		return err
	}
	suf, err := xmmSuffix(in.Width)
	if err != nil {
		return fmt.Errorf("%s: %w", in.Op, err)
	}
	var mnem string
	switch in.Op {
	case OpX64FAdd:
		mnem = "add"
	case OpX64FSub:
		mnem = "sub"
	case OpX64FMul:
		mnem = "mul"
	case OpX64FDiv:
		mnem = "div"
	default:
		return fmt.Errorf("unsupported float binary op %s", in.Op)
	}
	if ar != d && br == d {
		e.emitXMMMove(scratchXMM, br)
		br = scratchXMM
	}
	if ar != d {
		e.emitXMMMove(d, ar)
	}
	e.emitf("%s%s %s, %s", mnem, suf, xmmName(d), xmmName(br))
	return nil
}

func (e *asmEmitter) emitFCmp(in *machine.Instr) error {
	if len(in.Args) != 2 {
		return fmt.Errorf("x64fcmp needs 2 operands")
	}
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	a, err := e.regOf(in.Args[0])
	if err != nil {
		return err
	}
	b, err := e.regOf(in.Args[1])
	if err != nil {
		return err
	}
	cmpMnem := "ucomisd"
	switch in.Width {
	case 32:
		cmpMnem = "ucomiss"
	case 64:
	default:
		return fmt.Errorf("unsupported float compare width %d", in.Width)
	}
	e.emitf("%s %s, %s", cmpMnem, xmmName(a), xmmName(b))
	switch in.Cond {
	case X64CondOeq:
		e.emitf("sete al")
		e.emitf("setnp cl")
		e.emitf("and al, cl")
	case X64CondOne:
		e.emitf("setne al")
		e.emitf("setp cl")
		e.emitf("or al, cl")
	case X64CondOlt:
		e.emitf("setb al")
		e.emitf("setnp cl")
		e.emitf("and al, cl")
	case X64CondOle:
		e.emitf("setbe al")
		e.emitf("setnp cl")
		e.emitf("and al, cl")
	case X64CondOgt:
		e.emitf("seta al")
	case X64CondOge:
		e.emitf("setae al")
	default:
		return fmt.Errorf("unsupported float predicate %s", in.Cond)
	}
	e.emitf("movzx %s, al", regName(d))
	return nil
}

func (e *asmEmitter) emitFloatConvert(in *machine.Instr, mnem string) error {
	if len(in.Args) != 1 {
		return fmt.Errorf("%s needs one operand", in.Op)
	}
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	s, err := e.regOf(in.Args[0])
	if err != nil {
		return err
	}
	e.emitf("%s %s, %s", mnem, xmmName(d), xmmName(s))
	return nil
}

func (e *asmEmitter) emitIntToFP(in *machine.Instr) error {
	if len(in.Args) != 1 {
		return fmt.Errorf("x64inttofp needs one operand")
	}
	if in.Unsigned {
		return fmt.Errorf("unsigned int-to-float conversion is not supported by the x64 MIR emitter yet")
	}
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	s, err := e.regOf(in.Args[0])
	if err != nil {
		return err
	}
	_, srcBits := e.operandClassBits(in.Args[0])
	suf, err := xmmSuffix(in.Width)
	if err != nil {
		return err
	}
	srcReg := regName(s)
	if srcBits == 32 {
		srcReg = reg32Name(s)
	}
	e.emitf("cvtsi2%s %s, %s", suf, xmmName(d), srcReg)
	return nil
}

func (e *asmEmitter) emitFPToInt(in *machine.Instr) error {
	if len(in.Args) != 1 {
		return fmt.Errorf("x64fptoint needs one operand")
	}
	if in.Unsigned {
		return fmt.Errorf("unsigned float-to-int conversion is not supported by the x64 MIR emitter yet")
	}
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	s, err := e.regOf(in.Args[0])
	if err != nil {
		return err
	}
	srcCls, _ := e.operandClassBits(in.Args[0])
	suf := "sd"
	if srcCls == machine.FPR32 {
		suf = "ss"
	}
	_, dstBits := e.dstClassBits(in)
	dstReg := regName(d)
	if dstBits == 32 {
		dstReg = reg32Name(d)
	}
	e.emitf("cvtt%s2si %s, %s", suf, dstReg, xmmName(s))
	return nil
}

func (e *asmEmitter) emitBitCast(in *machine.Instr) error {
	if len(in.Args) != 1 {
		return fmt.Errorf("bitcast needs one operand")
	}
	d, err := e.dstOf(in)
	if err != nil {
		return err
	}
	src, err := e.regOf(in.Args[0])
	if err != nil {
		return fmt.Errorf("bitcast source: %w", err)
	}
	dstCls, dstBits := e.dstClassBits(in)
	srcCls, srcBits := e.operandClassBits(in.Args[0])
	dstF, srcF := dstCls == machine.FPR32 || dstCls == machine.FPR64, srcCls == machine.FPR32 || srcCls == machine.FPR64
	switch {
	case dstF && srcF:
		e.emitXMMMove(d, src)
		return nil
	case !dstF && !srcF:
		if d != src {
			e.emitf("mov %s, %s", regName(d), regName(src))
		}
		return nil
	case dstF && !srcF:
		bits := dstBits
		if bits == 0 {
			bits = srcBits
		}
		if bits == 32 {
			e.emitf("movd %s, %s", xmmName(d), reg32Name(src))
		} else {
			e.emitf("movq %s, %s", xmmName(d), regName(src))
		}
		return nil
	default: // GPR dst, XMM src
		bits := dstBits
		if bits == 0 {
			bits = srcBits
		}
		if bits == 32 {
			e.emitf("movd %s, %s", reg32Name(d), xmmName(src))
		} else {
			e.emitf("movq %s, %s", regName(d), xmmName(src))
		}
		return nil
	}
}
