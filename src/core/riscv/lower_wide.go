package riscv

import (
	"fmt"

	"goc/core"
	"goc/core/machine"
)

func (l *lowerer) tempBin(op machine.Op, a, b int, unsigned bool) int {
	t := l.temp()
	l.emitRegBin(op, t, a, b, unsigned)
	return t
}

func (l *lowerer) tempImm(op machine.Op, a int, imm int64) int {
	t := l.temp()
	l.emitImmBin(op, t, a, imm)
	return t
}

func (l *lowerer) tempUnary(op machine.Op, a int) int {
	t := l.temp()
	in := newInstr(op)
	in.Dst = t
	in.Args = []machine.Operand{machine.Reg(a)}
	l.emit(in)
	return t
}

func (l *lowerer) tempLi(imm int64) int {
	t := l.temp()
	l.emitLi(t, imm)
	return t
}

func (l *lowerer) tempCmp(cond machine.Cond, a, b int) int {
	t := l.temp()
	ci := newInstr(machine.OpCmp)
	ci.Dst = t
	ci.Cond = cond
	ci.Width = 32
	ci.Args = []machine.Operand{machine.Reg(a), machine.Reg(b)}
	l.emit(ci)
	return t
}

func (l *lowerer) finishPair(dstLo, dstHi, tlo, thi int) {
	l.emitMv(dstLo, machine.Reg(tlo))
	l.emitMv(dstHi, machine.Reg(thi))
}

func (l *lowerer) lowerWideBinary(in *core.Instr) error {
	dstLo, ok := l.vreg[in.Result]
	dstHi, ok2 := l.hi[in.Result]
	if !ok || !ok2 {
		return fmt.Errorf("i64 binary result has no register pair")
	}
	aLo, aHi, err := l.pairRegs(in.Args[0])
	if err != nil {
		return err
	}
	switch in.Op {
	case core.OpShl, core.OpLShr, core.OpAShr:
		return l.lowerWideShift(in, in.Op, dstLo, dstHi, aLo, aHi)
	case core.OpUDiv, core.OpSDiv, core.OpURem, core.OpSRem:
		return l.lowerWideDivRem(in, dstLo, dstHi, aLo, aHi)
	}
	bLo, bHi, err := l.pairRegs(in.Args[1])
	if err != nil {
		return err
	}
	switch in.Op {
	case core.OpAdd:
		lo := l.tempBin(machine.OpAdd, aLo, bLo, false)
		carry := l.tempBin(machine.OpSltu, lo, aLo, false)
		hiBase := l.tempBin(machine.OpAdd, aHi, bHi, false)
		hi := l.tempBin(machine.OpAdd, hiBase, carry, false)
		l.finishPair(dstLo, dstHi, lo, hi)
	case core.OpSub:
		lo := l.tempBin(machine.OpSub, aLo, bLo, false)
		borrow := l.tempBin(machine.OpSltu, aLo, bLo, false)
		hiBase := l.tempBin(machine.OpSub, aHi, bHi, false)
		hi := l.tempBin(machine.OpSub, hiBase, borrow, false)
		l.finishPair(dstLo, dstHi, lo, hi)
	case core.OpAnd, core.OpOr, core.OpXor:
		op := machine.OpAnd
		if in.Op == core.OpOr {
			op = machine.OpOr
		} else if in.Op == core.OpXor {
			op = machine.OpXor
		}
		lo := l.tempBin(op, aLo, bLo, false)
		hi := l.tempBin(op, aHi, bHi, false)
		l.finishPair(dstLo, dstHi, lo, hi)
	case core.OpMul:
		lo := l.tempBin(machine.OpMul, aLo, bLo, false)
		hi0 := l.tempBin(machine.OpMulhu, aLo, bLo, false)
		t1 := l.tempBin(machine.OpMul, aLo, bHi, false)
		t2 := l.tempBin(machine.OpMul, aHi, bLo, false)
		t3 := l.tempBin(machine.OpAdd, t1, t2, false)
		hi := l.tempBin(machine.OpAdd, hi0, t3, false)
		l.finishPair(dstLo, dstHi, lo, hi)
	default:
		return fmt.Errorf("RV32 MIR: unsupported 64-bit binary op %s", in.Op)
	}
	return nil
}

func (l *lowerer) lowerWideShift(in *core.Instr, op core.Opcode, dstLo, dstHi, aLo, aHi int) error {
	arg := in.Args[1]
	if arg != nil && arg.Kind == core.VConstInt {
		k := uint32(arg.Int) & 63
		var tlo, thi int
		switch op {
		case core.OpShl:
			switch {
			case k == 0:
				tlo, thi = aLo, aHi
			case k < 32:
				tlo = l.tempImm(machine.OpShlImm, aLo, int64(k))
				t1 := l.tempImm(machine.OpShlImm, aHi, int64(k))
				t2 := l.tempImm(machine.OpShrImm, aLo, int64(32-k))
				thi = l.tempBin(machine.OpOr, t1, t2, false)
			default:
				tlo = l.tempLi(0)
				s := k - 32
				if s == 0 {
					thi = aLo
				} else {
					thi = l.tempImm(machine.OpShlImm, aLo, int64(s))
				}
			}
		case core.OpLShr:
			switch {
			case k == 0:
				tlo, thi = aLo, aHi
			case k < 32:
				t1 := l.tempImm(machine.OpShrImm, aLo, int64(k))
				t2 := l.tempImm(machine.OpShlImm, aHi, int64(32-k))
				tlo = l.tempBin(machine.OpOr, t1, t2, false)
				thi = l.tempImm(machine.OpShrImm, aHi, int64(k))
			default:
				s := k - 32
				if s == 0 {
					tlo = aHi
				} else {
					tlo = l.tempImm(machine.OpShrImm, aHi, int64(s))
				}
				thi = l.tempLi(0)
			}
		case core.OpAShr:
			switch {
			case k == 0:
				tlo, thi = aLo, aHi
			case k < 32:
				t1 := l.tempImm(machine.OpShrImm, aLo, int64(k))
				t2 := l.tempImm(machine.OpShlImm, aHi, int64(32-k))
				tlo = l.tempBin(machine.OpOr, t1, t2, false)
				thi = l.tempImm(machine.OpSarImm, aHi, int64(k))
			default:
				s := k - 32
				if s == 0 {
					tlo = aHi
				} else {
					tlo = l.tempImm(machine.OpSarImm, aHi, int64(s))
				}
				thi = l.tempImm(machine.OpSarImm, aHi, 31)
			}
		}
		l.finishPair(dstLo, dstHi, tlo, thi)
		return nil
	}
	var cr int
	var err error
	if isWide(arg.Type) {
		cr, _, err = l.pairRegs(arg)
	} else {
		cr, err = l.regOperand(arg)
	}
	if err != nil {
		return err
	}
	s := l.tempImm(machine.OpAndImm, cr, 31)
	zero := l.tempLi(0)
	c32 := l.tempLi(32)
	revRaw := l.tempBin(machine.OpSub, c32, s, false)
	rev := l.tempImm(machine.OpAndImm, revRaw, 31)
	snez := l.tempUnary(OpSnez, s)
	sMask := l.tempBin(machine.OpSub, zero, snez, false)
	flag := l.tempImm(machine.OpShrImm, cr, 5)
	flag1 := l.tempImm(machine.OpAndImm, flag, 1)
	mask32 := l.tempBin(machine.OpSub, zero, flag1, false)
	notMask := l.tempImm(machine.OpXorImm, mask32, -1)
	switch op {
	case core.OpShl:
		loNo := l.tempBin(machine.OpShl, aLo, s, false)
		hiT := l.tempBin(machine.OpShl, aHi, s, false)
		carryRaw := l.tempBin(machine.OpShr, aLo, rev, false)
		carry := l.tempBin(machine.OpAnd, carryRaw, sMask, false)
		hiNo := l.tempBin(machine.OpOr, hiT, carry, false)
		lo := l.tempBin(machine.OpAnd, loNo, notMask, false)
		hiA := l.tempBin(machine.OpAnd, hiNo, notMask, false)
		hiB := l.tempBin(machine.OpAnd, loNo, mask32, false)
		hi := l.tempBin(machine.OpOr, hiA, hiB, false)
		l.finishPair(dstLo, dstHi, lo, hi)
	case core.OpLShr:
		loT := l.tempBin(machine.OpShr, aLo, s, false)
		hiCarryRaw := l.tempBin(machine.OpShl, aHi, rev, false)
		hiCarry := l.tempBin(machine.OpAnd, hiCarryRaw, sMask, false)
		loNo := l.tempBin(machine.OpOr, loT, hiCarry, false)
		hiNo := l.tempBin(machine.OpShr, aHi, s, false)
		loA := l.tempBin(machine.OpAnd, loNo, notMask, false)
		loB := l.tempBin(machine.OpAnd, hiNo, mask32, false)
		lo := l.tempBin(machine.OpOr, loA, loB, false)
		hi := l.tempBin(machine.OpAnd, hiNo, notMask, false)
		l.finishPair(dstLo, dstHi, lo, hi)
	case core.OpAShr:
		loT := l.tempBin(machine.OpShr, aLo, s, false)
		hiCarryRaw := l.tempBin(machine.OpShl, aHi, rev, false)
		hiCarry := l.tempBin(machine.OpAnd, hiCarryRaw, sMask, false)
		loNo := l.tempBin(machine.OpOr, loT, hiCarry, false)
		hiNo := l.tempBin(machine.OpSar, aHi, s, false)
		signFill := l.tempImm(machine.OpSarImm, aHi, 31)
		loA := l.tempBin(machine.OpAnd, loNo, notMask, false)
		loB := l.tempBin(machine.OpAnd, hiNo, mask32, false)
		lo := l.tempBin(machine.OpOr, loA, loB, false)
		hiA := l.tempBin(machine.OpAnd, hiNo, notMask, false)
		hiB := l.tempBin(machine.OpAnd, signFill, mask32, false)
		hi := l.tempBin(machine.OpOr, hiA, hiB, false)
		l.finishPair(dstLo, dstHi, lo, hi)
	default:
		return fmt.Errorf("unsupported wide shift %s", op)
	}
	return nil
}

func (l *lowerer) callPairHelper(name string, dstLo, dstHi int, args ...int) {
	ci := newInstr(machine.OpCall)
	ci.Callee = name
	ci.Dst = dstLo
	ci.DstHi = dstHi
	ci.HasDstHi = true
	for _, a := range args {
		ci.Args = append(ci.Args, machine.Reg(a))
	}
	l.emit(ci)
}

// absPair computes the two's-complement absolute value of (lo,hi) under mask
// (mask is 0 for non-negative, -1 for negative): (x ^ mask) - mask (64-bit).
func (l *lowerer) absPair(lo, hi, mask int) (int, int) {
	xlo := l.tempBin(machine.OpXor, lo, mask, false)
	xhi := l.tempBin(machine.OpXor, hi, mask, false)
	alo := l.tempBin(machine.OpSub, xlo, mask, false)
	borrow := l.tempBin(machine.OpSltu, xlo, mask, false)
	ahiBase := l.tempBin(machine.OpSub, xhi, mask, false)
	ahi := l.tempBin(machine.OpSub, ahiBase, borrow, false)
	return alo, ahi
}

func (l *lowerer) lowerWideDivRem(in *core.Instr, dstLo, dstHi, aLo, aHi int) error {
	bLo, bHi, err := l.pairRegs(in.Args[1])
	if err != nil {
		return err
	}
	signed := in.Op == core.OpSDiv || in.Op == core.OpSRem
	rem := in.Op == core.OpURem || in.Op == core.OpSRem
	helper := "__goc_udivdi3"
	if rem {
		helper = "__goc_uremdi3"
	}
	if !signed {
		l.callPairHelper(helper, dstLo, dstHi, aLo, aHi, bLo, bHi)
		return nil
	}
	maskA := l.tempImm(machine.OpSarImm, aHi, 31)
	maskB := l.tempImm(machine.OpSarImm, bHi, 31)
	uaLo, uaHi := l.absPair(aLo, aHi, maskA)
	ubLo, ubHi := l.absPair(bLo, bHi, maskB)
	resLo := l.temp()
	resHi := l.temp()
	l.callPairHelper(helper, resLo, resHi, uaLo, uaHi, ubLo, ubHi)
	resMask := maskA
	if !rem {
		resMask = l.tempBin(machine.OpXor, maskA, maskB, false)
	}
	outLo, outHi := l.absPair(resLo, resHi, resMask)
	l.finishPair(dstLo, dstHi, outLo, outHi)
	return nil
}

func (l *lowerer) lowerWideSwitch(in *core.Instr) error {
	valLo, valHi, err := l.pairRegs(in.Args[0])
	if err != nil {
		return err
	}
	defIdx, ok := l.blockIdx[in.Default]
	if !ok {
		return fmt.Errorf("switch default target unknown")
	}
	if len(in.Cases) == 0 {
		br := newInstr(machine.OpBr)
		br.Target = defIdx
		l.emit(br)
		return nil
	}
	for i, c := range in.Cases {
		dest, ok := l.blockIdx[c.Dest]
		if !ok {
			return fmt.Errorf("switch case target unknown")
		}
		var nextBlock *machine.Block
		falseIdx := defIdx
		if i+1 < len(in.Cases) {
			nextBlock = l.mir.NewBlock(fmt.Sprintf("%s_swtest%d", l.cur.Name, i))
			falseIdx = nextBlock.Index
		}
		u := uint64(c.Value)
		clo := l.tempLi(int64(int32(uint32(u))))
		chi := l.tempLi(int64(int32(uint32(u >> 32))))
		eqLo := l.tempCmp(machine.CondEq, valLo, clo)
		eqHi := l.tempCmp(machine.CondEq, valHi, chi)
		cond := l.tempBin(machine.OpAnd, eqLo, eqHi, false)
		cb := newInstr(machine.OpCondBr)
		cb.Cond = machine.CondNe
		cb.Width = 32
		cb.Args = []machine.Operand{machine.Reg(cond)}
		cb.True = dest
		cb.False = falseIdx
		l.emit(cb)
		if nextBlock == nil {
			return nil
		}
		l.cur = nextBlock
	}
	return nil
}

func (l *lowerer) lowerWideICmp(in *core.Instr) error {
	dst, ok := l.vreg[in.Result]
	if !ok {
		return fmt.Errorf("i64 icmp result has no vreg")
	}
	aLo, aHi, err := l.pairRegs(in.Args[0])
	if err != nil {
		return err
	}
	bLo, bHi, err := l.pairRegs(in.Args[1])
	if err != nil {
		return err
	}
	andBool := func(a, b int) int { return l.tempBin(machine.OpAnd, a, b, false) }
	orBool := func(a, b int) int { return l.tempBin(machine.OpOr, a, b, false) }
	res := -1
	switch in.Pred {
	case core.CmpEq:
		res = andBool(l.tempCmp(machine.CondEq, aLo, bLo), l.tempCmp(machine.CondEq, aHi, bHi))
	case core.CmpNe:
		res = orBool(l.tempCmp(machine.CondNe, aLo, bLo), l.tempCmp(machine.CondNe, aHi, bHi))
	case core.CmpSlt, core.CmpSle, core.CmpUlt, core.CmpUle:
		hiCond, loCond := machine.CondLt, machine.CondLtu
		if in.Pred == core.CmpSle {
			hiCond, loCond = machine.CondLt, machine.CondLeu
		} else if in.Pred == core.CmpUlt {
			hiCond, loCond = machine.CondLtu, machine.CondLtu
		} else if in.Pred == core.CmpUle {
			hiCond, loCond = machine.CondLtu, machine.CondLeu
		}
		hiCmp := l.tempCmp(hiCond, aHi, bHi)
		hiEq := l.tempCmp(machine.CondEq, aHi, bHi)
		loCmp := l.tempCmp(loCond, aLo, bLo)
		res = orBool(hiCmp, andBool(hiEq, loCmp))
	case core.CmpSgt, core.CmpSge, core.CmpUgt, core.CmpUge:
		// a > b  <=>  b < a; a >= b <=> b <= a
		hiCond, loCond := machine.CondLt, machine.CondLtu
		if in.Pred == core.CmpSge {
			hiCond, loCond = machine.CondLt, machine.CondLeu
		} else if in.Pred == core.CmpUgt {
			hiCond, loCond = machine.CondLtu, machine.CondLtu
		} else if in.Pred == core.CmpUge {
			hiCond, loCond = machine.CondLtu, machine.CondLeu
		}
		hiCmp := l.tempCmp(hiCond, bHi, aHi)
		hiEq := l.tempCmp(machine.CondEq, bHi, aHi)
		loCmp := l.tempCmp(loCond, bLo, aLo)
		res = orBool(hiCmp, andBool(hiEq, loCmp))
	default:
		return fmt.Errorf("unsupported i64 icmp predicate %s", in.Pred)
	}
	l.emitMv(dst, machine.Reg(res))
	return nil
}
