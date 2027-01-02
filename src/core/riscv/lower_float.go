package riscv

import (
	"fmt"

	"goc/core"
	"goc/core/machine"
)

func (l *lowerer) callScalarHelper(name string, dst int, args ...int) {
	ci := newInstr(machine.OpCall)
	ci.Callee = name
	ci.Dst = dst
	for _, a := range args {
		ci.Args = append(ci.Args, machine.Reg(a))
	}
	l.emit(ci)
}

// i32Reg materializes a scalar integer value into a 32-bit register with full
// sign/zero extension when its source type is narrower than 32 bits.
func (l *lowerer) i32Reg(v *core.Value) (int, error) {
	r, err := l.regOperand(v)
	if err != nil {
		return 0, err
	}
	if v != nil && v.Type != nil && v.Type.IsInt() && v.Type.Bits < 32 {
		t := l.temp()
		if err := l.emitNarrowExtend(t, machine.Reg(r), v.Type.Bits, v.Type.Signed); err != nil {
			return 0, err
		}
		return t, nil
	}
	return r, nil
}

func floatBinaryHelper(op core.Opcode, f64 bool) (string, bool) {
	var name string
	switch op {
	case core.OpFAdd:
		name = "__add"
	case core.OpFSub:
		name = "__sub"
	case core.OpFMul:
		name = "__mul"
	case core.OpFDiv:
		name = "__div"
	default:
		return "", false
	}
	if f64 {
		return name + "df3", true
	}
	return name + "sf3", true
}

func (l *lowerer) lowerFloatInstr(in *core.Instr) error {
	switch in.Op {
	case core.OpFAdd, core.OpFSub, core.OpFMul, core.OpFDiv:
		return l.lowerFloatBinary(in)
	case core.OpFCmp:
		return l.lowerFloatCmp(in)
	case core.OpSIToFP, core.OpUIToFP:
		return l.lowerIntToFloat(in)
	case core.OpFPToSI, core.OpFPToUI:
		return l.lowerFloatToInt(in)
	case core.OpFPExt:
		dstLo, ok := l.vreg[in.Result]
		dstHi, ok2 := l.hi[in.Result]
		if !ok || !ok2 {
			return fmt.Errorf("fpext result has no register pair")
		}
		src, err := l.regOperand(in.Args[0])
		if err != nil {
			return err
		}
		l.callPairHelper("__extendsfdf2", dstLo, dstHi, src)
		return nil
	case core.OpFPTrunc:
		dst, ok := l.vreg[in.Result]
		if !ok {
			return fmt.Errorf("fptrunc result has no vreg")
		}
		srcLo, srcHi, err := l.pairRegs(in.Args[0])
		if err != nil {
			return err
		}
		l.callScalarHelper("__truncdfsf2", dst, srcLo, srcHi)
		return nil
	}
	return fmt.Errorf("RV32 MIR: unsupported floating-point op %s", in.Op)
}

func (l *lowerer) lowerFloatBinary(in *core.Instr) error {
	dstWide := isWide(in.Result.Type)
	f64 := dstWide
	name, ok := floatBinaryHelper(in.Op, f64)
	if !ok {
		return fmt.Errorf("unsupported float binary op %s", in.Op)
	}
	if dstWide {
		dstLo, ok := l.vreg[in.Result]
		dstHi, ok2 := l.hi[in.Result]
		if !ok || !ok2 {
			return fmt.Errorf("f64 operation result has no register pair")
		}
		aLo, aHi, err := l.pairRegs(in.Args[0])
		if err != nil {
			return err
		}
		bLo, bHi, err := l.pairRegs(in.Args[1])
		if err != nil {
			return err
		}
		l.callPairHelper(name, dstLo, dstHi, aLo, aHi, bLo, bHi)
		return nil
	}
	dst, ok := l.vreg[in.Result]
	if !ok {
		return fmt.Errorf("f32 operation result has no vreg")
	}
	a, err := l.regOperand(in.Args[0])
	if err != nil {
		return err
	}
	b, err := l.regOperand(in.Args[1])
	if err != nil {
		return err
	}
	l.callScalarHelper(name, dst, a, b)
	return nil
}

func (l *lowerer) lowerFloatCmp(in *core.Instr) error {
	dst, ok := l.vreg[in.Result]
	if !ok {
		return fmt.Errorf("fcmp result has no vreg")
	}
	f64 := len(in.Args) > 0 && isWide(in.Args[0].Type)
	suffix := "df2"
	if !f64 {
		suffix = "sf2"
	}
	var base string
	var cond machine.Cond
	switch in.Pred {
	case core.CmpOeq, core.CmpEq:
		base, cond = "__eq", machine.CondEq
	case core.CmpOne, core.CmpNe:
		// C != is true when either operand is NaN; __eq?2 returns nonzero on
		// unordered or unequal, so test its result against zero.
		base, cond = "__eq", machine.CondNe
	case core.CmpOlt, core.CmpSlt:
		base, cond = "__lt", machine.CondLt
	case core.CmpOle, core.CmpSle:
		base, cond = "__le", machine.CondLe
	case core.CmpOgt, core.CmpSgt:
		base, cond = "__gt", machine.CondGt
	case core.CmpOge, core.CmpSge:
		base, cond = "__ge", machine.CondGe
	default:
		return fmt.Errorf("unsupported fcmp predicate %s", in.Pred)
	}
	ret := l.temp()
	if f64 {
		aLo, aHi, err := l.pairRegs(in.Args[0])
		if err != nil {
			return err
		}
		bLo, bHi, err := l.pairRegs(in.Args[1])
		if err != nil {
			return err
		}
		l.callScalarHelper(base+suffix, ret, aLo, aHi, bLo, bHi)
	} else {
		a, err := l.regOperand(in.Args[0])
		if err != nil {
			return err
		}
		b, err := l.regOperand(in.Args[1])
		if err != nil {
			return err
		}
		l.callScalarHelper(base+suffix, ret, a, b)
	}
	zero := l.tempLi(0)
	ci := newInstr(machine.OpCmp)
	ci.Dst = dst
	ci.Cond = cond
	ci.Width = 32
	ci.Args = []machine.Operand{machine.Reg(ret), machine.Reg(zero)}
	l.emit(ci)
	return nil
}

func (l *lowerer) lowerIntToFloat(in *core.Instr) error {
	signed := in.Op == core.OpSIToFP
	srcWide := len(in.Args) > 0 && isWide(in.Args[0].Type)
	dstWide := isWide(in.Result.Type)
	if dstWide {
		dstLo, ok := l.vreg[in.Result]
		dstHi, ok2 := l.hi[in.Result]
		if !ok || !ok2 {
			return fmt.Errorf("int->f64 result has no register pair")
		}
		if signed {
			if srcWide {
				sLo, sHi, err := l.pairRegs(in.Args[0])
				if err != nil {
					return err
				}
				l.callPairHelper("__floatdidf", dstLo, dstHi, sLo, sHi)
				return nil
			}
			lo, err := l.i32Reg(in.Args[0])
			if err != nil {
				return err
			}
			hi := l.tempImm(machine.OpSarImm, lo, 31)
			l.callPairHelper("__floatdidf", dstLo, dstHi, lo, hi)
			return nil
		}
		if srcWide {
			sLo, sHi, err := l.pairRegs(in.Args[0])
			if err != nil {
				return err
			}
			l.callPairHelper("__floatunsdfdi", dstLo, dstHi, sLo, sHi)
			return nil
		}
		r, err := l.i32Reg(in.Args[0])
		if err != nil {
			return err
		}
		l.callPairHelper("__floatunsidf", dstLo, dstHi, r)
		return nil
	}
	dst, ok := l.vreg[in.Result]
	if !ok {
		return fmt.Errorf("int->f32 result has no vreg")
	}
	if signed {
		if srcWide {
			sLo, sHi, err := l.pairRegs(in.Args[0])
			if err != nil {
				return err
			}
			l.callScalarHelper("__floatdisf", dst, sLo, sHi)
			return nil
		}
		r, err := l.i32Reg(in.Args[0])
		if err != nil {
			return err
		}
		l.callScalarHelper("__floatsisf", dst, r)
		return nil
	}
	if srcWide {
		sLo, sHi, err := l.pairRegs(in.Args[0])
		if err != nil {
			return err
		}
		l.callScalarHelper("__floatundisf", dst, sLo, sHi)
		return nil
	}
	r, err := l.i32Reg(in.Args[0])
	if err != nil {
		return err
	}
	l.callScalarHelper("__floatunsisf", dst, r)
	return nil
}

func (l *lowerer) lowerFloatToInt(in *core.Instr) error {
	signed := in.Op == core.OpFPToSI
	src := in.Args[0]
	srcWide := src != nil && src.Type != nil && isWide(src.Type)
	var fLo, fHi int
	var err error
	if srcWide {
		fLo, fHi, err = l.pairRegs(src)
		if err != nil {
			return err
		}
	} else {
		srcReg, err := l.regOperand(src)
		if err != nil {
			return err
		}
		fLo = l.temp()
		fHi = l.temp()
		l.callPairHelper("__extendsfdf2", fLo, fHi, srcReg)
	}
	helper := "__fixdfdi"
	if !signed {
		helper = "__fixunsdfdi"
	}
	rLo := l.temp()
	rHi := l.temp()
	l.callPairHelper(helper, rLo, rHi, fLo, fHi)
	if isWide(in.Result.Type) {
		dstLo, ok := l.vreg[in.Result]
		dstHi, ok2 := l.hi[in.Result]
		if !ok || !ok2 {
			return fmt.Errorf("float->i64 result has no register pair")
		}
		l.finishPair(dstLo, dstHi, rLo, rHi)
		return nil
	}
	dst, ok := l.vreg[in.Result]
	if !ok {
		return fmt.Errorf("float->int result has no vreg")
	}
	if in.Result.Type != nil && in.Result.Type.IsInt() && in.Result.Type.Bits < 32 {
		return l.emitNarrowExtend(dst, machine.Reg(rLo), in.Result.Type.Bits, in.Result.Type.Signed)
	}
	l.emitMv(dst, machine.Reg(rLo))
	return nil
}
