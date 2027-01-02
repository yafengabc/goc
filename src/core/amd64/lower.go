// Package amd64 lowers typed core SSA IR to a small x86-64 MachineIR. It is a
// pre-register-allocation target layer kept alongside the existing x64
// backend, so shared MachineIR passes can be compared on x64 and RV32.
package amd64

import (
	"fmt"
	"math"
	"math/bits"

	"goc/core"
	"goc/core/lowering"
	"goc/core/machine"
)

const TargetName = "x64"

func newInstr(op machine.Op) *machine.Instr {
	return &machine.Instr{Op: op, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1}
}

func newLoadInstr(width int, signed bool) *machine.Instr {
	in := newInstr(machine.OpLoad)
	in.Width, in.Signed = width, signed
	return in
}

func newStoreInstr(width int) *machine.Instr {
	in := newInstr(machine.OpStore)
	in.Width = width
	return in
}

// LowerOptions controls MIR lowering behavior.
type LowerOptions struct {
	// Verify selects the verification performed on the lowered module.
	// The package-level LowerModule wrapper defaults to machine.VerifyFull.
	Verify machine.VerifyLevel
}

// LowerModule lowers with full verification (test/debug default).
func LowerModule(m *core.Module) (*machine.Module, error) {
	return LowerModuleWithOptions(m, LowerOptions{Verify: machine.VerifyFull})
}

// LowerModuleWithOptions lowers with explicit verification level.
func LowerModuleWithOptions(m *core.Module, opts LowerOptions) (*machine.Module, error) {
	if m == nil || m.Target == nil {
		return nil, fmt.Errorf("x64 MIR: nil module or target")
	}
	if m.Target.PointerBits != 64 {
		return nil, fmt.Errorf("x64 MIR requires a 64-bit target (got %s/%d)", m.Target.Name, m.Target.PointerBits)
	}
	out := machine.NewModule(m.Name, TargetName)
	out.Info = newTargetInfoFor(m.Target)
	tl := newTargetLowering(m.Target)
	for _, fn := range m.Functions {
		if fn == nil {
			continue
		}
		if fn.External {
			mf, err := lowering.LowerExternalFunction(fn, tl, machine.GPR64)
			if err != nil {
				return nil, fmt.Errorf("x64 MIR external @%s: %w", fn.Name, err)
			}
			out.Functions = append(out.Functions, mf)
			continue
		}
		mf, err := lowerFunction(fn, tl)
		if err != nil {
			return nil, fmt.Errorf("x64 MIR func @%s: %w", fn.Name, err)
		}
		out.Functions = append(out.Functions, mf)
	}
	globals, err := lowering.LowerGlobals(m, m.Target)
	if err != nil {
		return nil, fmt.Errorf("x64 MIR globals: %w", err)
	}
	out.Globals = globals
	if err := out.VerifyLevel(opts.Verify); err != nil {
		return nil, fmt.Errorf("x64 MIR verify: %w", err)
	}
	return out, nil
}

type lowerer struct {
	fn          *core.Function
	ti          *core.TargetInfo
	tl          core.TargetLowering
	mir         *machine.Function
	vreg        map[*core.Value]int
	blockIdx    map[*core.Block]int
	cur         *machine.Block
	curLine     int
	prelude     []*machine.Instr
	floatConsts map[*core.Value]int
	allocaSlots map[*core.Value]int
}

func lowerFunction(fn *core.Function, tl core.TargetLowering) (*machine.Function, error) {
	if fn.Type == nil || fn.Type.Kind != core.FuncKind {
		return nil, fmt.Errorf("function has no function type")
	}
	sig, err := tl.LowerFunctionSignature(fn)
	if err != nil {
		return nil, err
	}
	retBits, retPtr := 0, false
	if sig.Result.Kind != core.LegalVoid {
		retBits, retPtr = sig.Result.Bits, sig.Result.Ptr
	}
	l := &lowerer{
		fn: fn, ti: tl.DataLayout(), tl: tl,
		mir: &machine.Function{
			Name: fn.Name, Entry: 0, Internal: fn.Internal, Variadic: fn.Type.Variadic,
			RetBits: retBits, RetPtr: retPtr,
			Loc: machine.SourceLoc{Line: fn.Line},
		},
		vreg:        map[*core.Value]int{},
		blockIdx:    map[*core.Block]int{},
		floatConsts: map[*core.Value]int{},
		allocaSlots: map[*core.Value]int{},
	}
	for i, p := range fn.Params {
		if i >= len(sig.Params) {
			return nil, fmt.Errorf("param %d: missing legalized parameter", i)
		}
		lt := sig.Params[i].Legal
		if lt.Kind != core.LegalScalar {
			return nil, fmt.Errorf("param type: %s requires scalar lowering", p.Type)
		}
		v := l.mir.NewVReg(regClassForType(p.Type), lt.Bits, lt.Signed, lt.Ptr, p.Name)
		l.vreg[p] = v.ID
		l.mir.Params = append(l.mir.Params, v.ID)
		l.mir.ParamBits = append(l.mir.ParamBits, lt.Bits)
		l.mir.ParamPtr = append(l.mir.ParamPtr, lt.Ptr)
	}
	for _, v := range fn.Values {
		if v == nil || v.Kind != core.VReg {
			continue
		}
		if _, ok := l.vreg[v]; ok {
			continue
		}
		lt, err := tl.LegalizeType(v.Type)
		if err != nil {
			return nil, fmt.Errorf("value %s: %w", v, err)
		}
		if lt.Kind != core.LegalScalar {
			return nil, fmt.Errorf("value %s: %s requires scalar lowering", v, v.Type)
		}
		r := l.mir.NewVReg(regClassForType(v.Type), lt.Bits, lt.Signed, lt.Ptr, v.Name)
		l.vreg[v] = r.ID
	}
	for _, b := range fn.Blocks {
		mb := l.mir.NewBlock(b.Name)
		l.blockIdx[b] = mb.Index
	}
	if fn.Entry != nil {
		if idx, ok := l.blockIdx[fn.Entry]; ok {
			l.mir.Entry = idx
		}
	}
	for _, v := range fn.Values {
		if v == nil || (v.Kind != core.VGlobal && v.Kind != core.VFunc) {
			continue
		}
		dst := l.mir.NewVReg(machine.GPR64, 64, false, true, v.Name)
		l.vreg[v] = dst.ID
		in := newInstr(machine.OpLa)
		in.Dst = dst.ID
		if v.Kind == core.VGlobal && v.Global != nil {
			in.Args = []machine.Operand{machine.Sym(v.Global.Name, v.Offset)}
		} else if v.Kind == core.VFunc && v.Func != nil {
			in.Args = []machine.Operand{machine.Sym(v.Func.Name, 0)}
		} else {
			return nil, fmt.Errorf("malformed address constant %s", v)
		}
		l.prelude = append(l.prelude, in)
	}
	// Floating-point phi incoming constants need a register definition that
	// dominates all predecessor edges. Materialize them once in the entry
	// prelude instead of emitting x64fconst while lowering the phi block
	// (which would place a non-phi instruction before the phi).
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != core.OpPhi {
				continue
			}
			for _, inc := range in.Incoming {
				v := inc.Value
				if v == nil || v.Kind != core.VConstFloat {
					continue
				}
				if _, ok := l.floatConsts[v]; ok {
					continue
				}
				cls := regClassForType(v.Type)
				width := 64
				var raw uint64
				if v.Type != nil && v.Type.IsFloat() && v.Type.Bits == 32 {
					width = 32
					raw = uint64(math.Float32bits(float32(v.Float)))
				} else {
					raw = math.Float64bits(v.Float)
				}
				r := l.mir.NewVReg(cls, width, false, false, "")
				fi := newInstr(OpX64FConst)
				fi.Dst = r.ID
				fi.Width = width
				fi.Args = []machine.Operand{machine.Imm(int64(raw))}
				l.floatConsts[v] = r.ID
				l.prelude = append(l.prelude, fi)
			}
		}
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		l.cur = l.mir.Blocks[l.blockIdx[b]]
		if b == fn.Entry && len(l.prelude) > 0 {
			pos := 0
			for pos < len(l.cur.Instrs) && l.cur.Instrs[pos].Op == machine.OpPhi {
				pos++
			}
			rest := append([]*machine.Instr{}, l.cur.Instrs[pos:]...)
			l.cur.Instrs = append(l.cur.Instrs[:pos], l.prelude...)
			l.cur.Instrs = append(l.cur.Instrs, rest...)
		}
		if err := l.lowerBlock(b); err != nil {
			return nil, fmt.Errorf("block %s: %w", b.Name, err)
		}
	}
	return l.mir, nil
}

func (l *lowerer) operand(v *core.Value) (machine.Operand, error) {
	if v == nil {
		return machine.Operand{}, fmt.Errorf("nil operand")
	}
	switch v.Kind {
	case core.VReg, core.VParam, core.VGlobal, core.VFunc:
		id, ok := l.vreg[v]
		if !ok {
			return machine.Operand{}, fmt.Errorf("value %s has no machine register", v)
		}
		return machine.Reg(id), nil
	case core.VConstInt:
		return machine.Imm(v.Int), nil
	case core.VConstNull:
		return machine.Imm(0), nil
	case core.VConstFloat:
		if id, ok := l.floatConsts[v]; ok {
			return machine.Reg(id), nil
		}
		cls := regClassForType(v.Type)
		width := 64
		var raw uint64
		if v.Type != nil && v.Type.IsFloat() && v.Type.Bits == 32 {
			width = 32
			raw = uint64(math.Float32bits(float32(v.Float)))
		} else {
			raw = math.Float64bits(v.Float)
		}
		r := l.mir.NewVReg(cls, width, false, false, "")
		in := newInstr(OpX64FConst)
		in.Dst = r.ID
		in.Width = width
		in.Args = []machine.Operand{machine.Imm(int64(raw))}
		l.emit(in)
		return machine.Reg(r.ID), nil
	}
	return machine.Operand{}, fmt.Errorf("unsupported operand kind %d", v.Kind)
}

func regClassForType(t *core.Type) machine.RegClass {
	if t != nil && t.IsFloat() {
		if t.Bits == 32 {
			return machine.FPR32
		}
		return machine.FPR64
	}
	return machine.GPR64
}

func (l *lowerer) bitsOfType(t *core.Type) (int, bool, bool) {
	if t == nil {
		return 64, true, false
	}
	if t.IsPtr() {
		return 64, false, true
	}
	if t.IsFloat() {
		return t.Bits, false, false
	}
	if t.IsInt() {
		return t.Bits, t.Signed, false
	}
	return 64, true, false
}

func (l *lowerer) regOperand(v *core.Value) (int, error) {
	op, err := l.operand(v)
	if err != nil {
		return 0, err
	}
	switch op.Kind {
	case machine.OpndReg:
		if op.Offset != 0 {
			return 0, fmt.Errorf("unexpected register offset %d", op.Offset)
		}
		return op.Reg, nil
	case machine.OpndImm:
		b, signed, ptr := l.bitsOfType(v.Type)
		r := l.mir.NewVReg(machine.GPR64, b, signed, ptr, "")
		in := newInstr(machine.OpLi)
		in.Dst = r.ID
		in.Args = []machine.Operand{machine.Imm(op.Imm)}
		l.emit(in)
		return r.ID, nil
	case machine.OpndSym:
		r := l.mir.NewVReg(machine.GPR64, 64, false, true, "")
		in := newInstr(machine.OpLa)
		in.Dst = r.ID
		in.Args = []machine.Operand{op}
		l.emit(in)
		return r.ID, nil
	}
	return 0, fmt.Errorf("cannot materialize operand %s", op)
}

func (l *lowerer) temp(bits int, signed, ptr bool) int {
	r := l.mir.NewVReg(machine.GPR64, bits, signed, ptr, "")
	return r.ID
}

func (l *lowerer) emit(in *machine.Instr) {
	if in != nil && !in.Loc.IsValid() && l.curLine > 0 {
		in.Loc.Line = l.curLine
	}
	l.cur.Instrs = append(l.cur.Instrs, in)
}

func (l *lowerer) emitLi(dst int, imm int64) {
	in := newInstr(machine.OpLi)
	in.Dst = dst
	in.Args = []machine.Operand{machine.Imm(imm)}
	l.emit(in)
}

func (l *lowerer) emitMv(dst int, src machine.Operand) {
	if src.Kind == machine.OpndReg && src.Offset == 0 && src.Reg == dst {
		return
	}
	in := newInstr(machine.OpMv)
	in.Dst = dst
	in.Args = []machine.Operand{src}
	l.emit(in)
}

func (l *lowerer) emitRegBin(op machine.Op, dst, a, b int, unsigned bool) {
	in := newInstr(op)
	in.Dst = dst
	in.Args = []machine.Operand{machine.Reg(a), machine.Reg(b)}
	in.Unsigned = unsigned
	l.emit(in)
}

func (l *lowerer) emitImmBin(op machine.Op, dst, a int, imm int64) {
	in := newInstr(op)
	in.Dst = dst
	in.Args = []machine.Operand{machine.Reg(a), machine.Imm(imm)}
	l.emit(in)
}

func fitsImm32(v int64) bool { return v >= -2147483648 && v <= 2147483647 }

func isPow2(v int64) (int, bool) {
	if v <= 0 || v&(v-1) != 0 {
		return 0, false
	}
	return bits.TrailingZeros64(uint64(v)), true
}

func (l *lowerer) operandRegFrom(op machine.Operand) (int, error) {
	if op.Kind == machine.OpndReg && op.Offset == 0 {
		return op.Reg, nil
	}
	r := l.temp(64, true, false)
	if op.Kind == machine.OpndImm {
		l.emitLi(r, op.Imm)
		return r, nil
	}
	if op.Kind == machine.OpndSym {
		in := newInstr(machine.OpLa)
		in.Dst = r
		in.Args = []machine.Operand{op}
		l.emit(in)
		return r, nil
	}
	return 0, fmt.Errorf("cannot use operand %s as a register", op)
}

func (l *lowerer) lowerBinary(in *core.Instr) error {
	dst, ok := l.vreg[in.Result]
	if !ok {
		return fmt.Errorf("binary result has no vreg")
	}
	opA, err := l.operand(in.Args[0])
	if err != nil {
		return err
	}
	opB, err := l.operand(in.Args[1])
	if err != nil {
		return err
	}
	op, immOp := machine.OpNop, machine.OpNop
	unsigned := false
	switch in.Op {
	case core.OpAdd:
		op, immOp = machine.OpAdd, machine.OpAddImm
	case core.OpSub:
		op = machine.OpSub
	case core.OpMul:
		op = machine.OpMul
	case core.OpUDiv:
		op, unsigned = machine.OpDiv, true
	case core.OpSDiv:
		op = machine.OpDiv
	case core.OpURem:
		op, unsigned = machine.OpRem, true
	case core.OpSRem:
		op = machine.OpRem
	case core.OpAnd:
		op, immOp = machine.OpAnd, machine.OpAndImm
	case core.OpOr:
		op, immOp = machine.OpOr, machine.OpOrImm
	case core.OpXor:
		op, immOp = machine.OpXor, machine.OpXorImm
	case core.OpShl:
		op, immOp = machine.OpShl, machine.OpShlImm
	case core.OpLShr:
		op, immOp = machine.OpShr, machine.OpShrImm
	case core.OpAShr:
		op, immOp = machine.OpSar, machine.OpSarImm
	default:
		return fmt.Errorf("unsupported binary op %s", in.Op)
	}
	commutative := in.Op == core.OpAdd || in.Op == core.OpMul || in.Op == core.OpAnd ||
		in.Op == core.OpOr || in.Op == core.OpXor
	if commutative && opA.Kind == machine.OpndImm && opB.Kind == machine.OpndReg {
		opA, opB = opB, opA
	}
	if opB.Kind == machine.OpndImm {
		imm := opB.Imm
		if immOp != machine.OpNop {
			if immOp == machine.OpShlImm || immOp == machine.OpShrImm || immOp == machine.OpSarImm {
				rg, err := l.operandRegFrom(opA)
				if err != nil {
					return err
				}
				mask := int64(63)
				if in.Result.Type != nil && in.Result.Type.IsInt() && in.Result.Type.Bits <= 32 {
					mask = 31
				}
				l.emitImmBin(immOp, dst, rg, imm&mask)
				return nil
			}
			if fitsImm32(imm) {
				rg, err := l.operandRegFrom(opA)
				if err != nil {
					return err
				}
				l.emitImmBin(immOp, dst, rg, imm)
				return nil
			}
		}
		if in.Op == core.OpSub && fitsImm32(-imm) {
			rg, err := l.operandRegFrom(opA)
			if err != nil {
				return err
			}
			l.emitImmBin(machine.OpAddImm, dst, rg, -imm)
			return nil
		}
	}
	ra, err := l.operandRegFrom(opA)
	if err != nil {
		return err
	}
	rb, err := l.operandRegFrom(opB)
	if err != nil {
		return err
	}
	l.emitRegBin(op, dst, ra, rb, unsigned)
	return nil
}

func condForPred(p core.CmpPred) (machine.Cond, bool) {
	switch p {
	case core.CmpEq:
		return machine.CondEq, true
	case core.CmpNe:
		return machine.CondNe, true
	case core.CmpSlt:
		return machine.CondLt, true
	case core.CmpSle:
		return machine.CondLe, true
	case core.CmpSgt:
		return machine.CondGt, true
	case core.CmpSge:
		return machine.CondGe, true
	case core.CmpUlt:
		return machine.CondLtu, true
	case core.CmpUle:
		return machine.CondLeu, true
	case core.CmpUgt:
		return machine.CondGtu, true
	case core.CmpUge:
		return machine.CondGeu, true
	}
	return 0, false
}

func (l *lowerer) lowerICmp(in *core.Instr) error {
	dst := l.vreg[in.Result]
	c, ok := condForPred(in.Pred)
	if !ok {
		return fmt.Errorf("unsupported icmp predicate %s", in.Pred)
	}
	a, err := l.regOperand(in.Args[0])
	if err != nil {
		return err
	}
	b, err := l.regOperand(in.Args[1])
	if err != nil {
		return err
	}
	ci := newInstr(machine.OpCmp)
	ci.Dst = dst
	ci.Cond = c
	ci.Width = 64
	if in.Args[0] != nil && in.Args[0].Type != nil {
		if w := in.Args[0].Type.BitWidthOf(64); w > 0 {
			if w < 8 {
				// i1 values are materialized as zero/one bytes in GPRs; the
				// machine compare contract requires an 8..64-bit width.
				w = 8
			}
			ci.Width = w
		}
	}
	ci.Args = []machine.Operand{machine.Reg(a), machine.Reg(b)}
	l.emit(ci)
	return nil
}

func (l *lowerer) lowerGEP(in *core.Instr) error {
	dst := l.vreg[in.Result]
	baseT := in.Args[0].Type
	if baseT == nil || !baseT.IsPtr() || baseT.Elem == nil {
		return fmt.Errorf("gep base is not a pointer")
	}
	baseReg, err := l.regOperand(in.Args[0])
	if err != nil {
		return err
	}
	curType := baseT.Elem
	resReg := baseReg
	constOff := int64(0)
	flushConst := func() error {
		if constOff == 0 {
			return nil
		}
		t := l.temp(64, true, false)
		if fitsImm32(constOff) {
			l.emitImmBin(machine.OpAddImm, t, resReg, constOff)
		} else {
			c := l.temp(64, true, false)
			l.emitLi(c, constOff)
			l.emitRegBin(machine.OpAdd, t, resReg, c, false)
		}
		resReg = t
		constOff = 0
		return nil
	}
	for i, idx := range in.Args[1:] {
		if idx == nil || idx.Type == nil || !idx.Type.IsInt() {
			return fmt.Errorf("gep index %d is not an integer", i)
		}
		var scale int64
		if i == 0 {
			sz, err := l.ti.SizeOf(curType)
			if err != nil {
				return err
			}
			scale = sz
		} else {
			switch curType.Kind {
			case core.ArrayKind:
				sz, err := l.ti.SizeOf(curType.Elem)
				if err != nil {
					return err
				}
				scale = sz
				curType = curType.Elem
			case core.StructKind:
				if idx.Kind != core.VConstInt {
					return fmt.Errorf("gep struct index %d is not constant", i)
				}
				off, ft, err := l.ti.FieldOffset(curType, int(idx.Int))
				if err != nil {
					return err
				}
				constOff += off
				curType = ft
				continue
			default:
				return fmt.Errorf("gep cannot index into %s", curType)
			}
		}
		if idx.Kind == core.VConstInt {
			constOff += idx.Int * scale
			continue
		}
		if err := flushConst(); err != nil {
			return err
		}
		ir, err := l.regOperand(idx)
		if err != nil {
			return err
		}
		idxBits := 64
		if idx.Type != nil && idx.Type.IsInt() {
			idxBits = idx.Type.Bits
		}
		if idxBits < 64 {
			ext := l.temp(64, true, false)
			e := newInstr(machine.OpZExt)
			if idx.Type.Signed {
				e.Op = machine.OpSExt
			}
			e.Dst = ext
			e.Args = []machine.Operand{machine.Reg(ir)}
			l.emit(e)
			ir = ext
		}
		var scaled int
		if sh, ok := isPow2(scale); ok && scale > 1 {
			scaled = l.temp(64, true, false)
			l.emitImmBin(machine.OpShlImm, scaled, ir, int64(sh))
		} else if scale == 1 {
			scaled = ir
		} else {
			c := l.temp(64, true, false)
			l.emitLi(c, scale)
			scaled = l.temp(64, true, false)
			l.emitRegBin(machine.OpMul, scaled, ir, c, false)
		}
		out := l.temp(64, true, false)
		l.emitRegBin(machine.OpAdd, out, resReg, scaled, false)
		resReg = out
	}
	if constOff != 0 {
		if fitsImm32(constOff) {
			l.emitImmBin(machine.OpAddImm, dst, resReg, constOff)
			return nil
		}
		c := l.temp(64, true, false)
		l.emitLi(c, constOff)
		l.emitRegBin(machine.OpAdd, dst, resReg, c, false)
		return nil
	}
	if resReg == dst {
		return nil
	}
	srcPtr := false
	if resReg >= 0 && resReg < len(l.mir.VRegs) && l.mir.VRegs[resReg] != nil {
		srcPtr = l.mir.VRegs[resReg].Ptr
	}
	dstPtr := false
	if dst >= 0 && dst < len(l.mir.VRegs) && l.mir.VRegs[dst] != nil {
		dstPtr = l.mir.VRegs[dst].Ptr
	}
	if srcPtr == dstPtr {
		l.emitMv(dst, machine.Reg(resReg))
		return nil
	}
	// Address arithmetic intermediates are untyped 64-bit temps; the GEP
	// result is a pointer. Keep the pointer/int boundary as a BitCast so
	// shared copy propagation cannot replace typed uses with the temp.
	ci := newInstr(machine.OpBitCast)
	ci.Dst = dst
	ci.Args = []machine.Operand{machine.Reg(resReg)}
	l.emit(ci)
	return nil
}

func (l *lowerer) lowerLoad(in *core.Instr) error {
	dst := l.vreg[in.Result]
	addr, err := l.regOperand(in.Args[0])
	if err != nil {
		return err
	}
	t := in.Result.Type
	width, signed := 32, t.IsInt() && t.Signed
	switch {
	case t.IsPtr() || (t.IsInt() && t.Bits == 64):
		width, signed = 64, false
	case t.IsFloat():
		width = t.Bits
		signed = false
	case t.IsInt() && t.Bits == 32:
		width = 32
	case t.IsInt() && t.Bits == 16:
		width = 16
	case t.IsInt() && (t.Bits == 8 || t.Bits == 1):
		width = 8
		signed = false
		if t.Bits == 8 {
			signed = t.Signed
		}
	default:
		return fmt.Errorf("load of type %s is not supported in x64 MIR", t)
	}
	ld := newLoadInstr(width, signed)
	if t.IsInt() && t.Bits == 1 {
		raw := l.temp(32, false, false)
		ld.Dst = raw
		ld.Args = []machine.Operand{machine.Reg(addr)}
		l.emit(ld)
		l.emitImmBin(machine.OpAndImm, dst, raw, 1)
		return nil
	}
	ld.Dst = dst
	ld.Args = []machine.Operand{machine.Reg(addr)}
	l.emit(ld)
	return nil
}

func (l *lowerer) lowerStore(in *core.Instr) error {
	addr, err := l.regOperand(in.Args[0])
	if err != nil {
		return err
	}
	val, err := l.regOperand(in.Args[1])
	if err != nil {
		return err
	}
	t := in.Args[1].Type
	width := 32
	switch {
	case t.IsPtr() || (t.IsInt() && t.Bits == 64):
		width = 64
	case t.IsFloat():
		width = t.Bits
	case t.IsInt() && t.Bits == 32:
		width = 32
	case t.IsInt() && t.Bits == 16:
		width = 16
	case t.IsInt() && (t.Bits == 8 || t.Bits == 1):
		width = 8
	default:
		return fmt.Errorf("store of type %s is not supported in x64 MIR", t)
	}
	st := newStoreInstr(width)
	st.Args = []machine.Operand{machine.Reg(addr), machine.Reg(val)}
	l.emit(st)
	return nil
}

func (l *lowerer) lowerCast(in *core.Instr) error {
	dst := l.vreg[in.Result]
	src, err := l.operand(in.Args[0])
	if err != nil {
		return err
	}
	srcBits, _, _ := l.bitsOfType(in.Args[0].Type)
	dstBits, _, _ := l.bitsOfType(in.Result.Type)
	switch in.Op {
	case core.OpTrunc:
		if srcBits == dstBits {
			r, err := l.operandRegFrom(src)
			if err != nil {
				return err
			}
			l.emitMv(dst, machine.Reg(r))
			return nil
		}
		r, err := l.operandRegFrom(src)
		if err != nil {
			return err
		}
		ci := newInstr(machine.OpTrunc)
		ci.Dst = dst
		ci.Args = []machine.Operand{machine.Reg(r)}
		l.emit(ci)
		return nil
	case core.OpZExt, core.OpSExt:
		r, err := l.operandRegFrom(src)
		if err != nil {
			return err
		}
		op := machine.OpZExt
		if in.Op == core.OpSExt {
			op = machine.OpSExt
		}
		ci := newInstr(op)
		ci.Dst = dst
		ci.Args = []machine.Operand{machine.Reg(r)}
		l.emit(ci)
		return nil
	case core.OpBitCast, core.OpPtrToInt, core.OpIntToPtr:
		r, err := l.operandRegFrom(src)
		if err != nil {
			return err
		}
		sameClass := regClassForType(in.Args[0].Type) == regClassForType(in.Result.Type)
		srcIsPtr := false
		if r >= 0 && r < len(l.mir.VRegs) && l.mir.VRegs[r] != nil {
			srcIsPtr = l.mir.VRegs[r].Ptr
		}
		dstPtr := false
		if dst >= 0 && dst < len(l.mir.VRegs) && l.mir.VRegs[dst] != nil {
			dstPtr = l.mir.VRegs[dst].Ptr
		}
		// Plain same-representation bitcasts may become Mov so copy propagation
		// can remove them. Pointer<->integer casts stay BitCast: their vreg
		// metadata differs (Ptr flag) and propagating the source into typed
		// uses such as calls/returns would make the MIR ill-typed.
		if srcBits == dstBits && sameClass && srcIsPtr == dstPtr &&
			in.Op != core.OpPtrToInt && in.Op != core.OpIntToPtr {
			l.emitMv(dst, machine.Reg(r))
			return nil
		}
		ci := newInstr(machine.OpBitCast)
		ci.Dst = dst
		ci.Args = []machine.Operand{machine.Reg(r)}
		l.emit(ci)
		return nil
	}
	return fmt.Errorf("unsupported cast %s", in.Op)
}

func (l *lowerer) lowerFloatBinary(in *core.Instr) error {
	dst, ok := l.vreg[in.Result]
	if !ok {
		return fmt.Errorf("float binary result has no vreg")
	}
	a, err := l.regOperand(in.Args[0])
	if err != nil {
		return err
	}
	b, err := l.regOperand(in.Args[1])
	if err != nil {
		return err
	}
	var op machine.Op
	switch in.Op {
	case core.OpFAdd:
		op = OpX64FAdd
	case core.OpFSub:
		op = OpX64FSub
	case core.OpFMul:
		op = OpX64FMul
	case core.OpFDiv:
		op = OpX64FDiv
	default:
		return fmt.Errorf("unsupported float binary op %s", in.Op)
	}
	fi := newInstr(op)
	fi.Dst = dst
	fi.Args = []machine.Operand{machine.Reg(a), machine.Reg(b)}
	if in.Result != nil && in.Result.Type != nil {
		fi.Width = in.Result.Type.Bits
	}
	l.emit(fi)
	return nil
}

func x64FloatPred(p core.CmpPred) (machine.Cond, bool) {
	switch p {
	case core.CmpOeq, core.CmpEq:
		return X64CondOeq, true
	case core.CmpOne, core.CmpNe:
		return X64CondOne, true
	case core.CmpOlt, core.CmpSlt:
		return X64CondOlt, true
	case core.CmpOle, core.CmpSle:
		return X64CondOle, true
	case core.CmpOgt, core.CmpSgt:
		return X64CondOgt, true
	case core.CmpOge, core.CmpSge:
		return X64CondOge, true
	}
	return 0, false
}

func (l *lowerer) lowerFCmp(in *core.Instr) error {
	dst, ok := l.vreg[in.Result]
	if !ok {
		return fmt.Errorf("fcmp result has no vreg")
	}
	cond, ok := x64FloatPred(in.Pred)
	if !ok {
		return fmt.Errorf("unsupported fcmp predicate %s", in.Pred)
	}
	a, err := l.regOperand(in.Args[0])
	if err != nil {
		return err
	}
	b, err := l.regOperand(in.Args[1])
	if err != nil {
		return err
	}
	fi := newInstr(OpX64FCmp)
	fi.Dst = dst
	fi.Cond = cond
	fi.Args = []machine.Operand{machine.Reg(a), machine.Reg(b)}
	if len(in.Args) > 0 && in.Args[0] != nil && in.Args[0].Type != nil {
		fi.Width = in.Args[0].Type.Bits
	}
	l.emit(fi)
	return nil
}

func (l *lowerer) lowerFloatCast(in *core.Instr) error {
	dst, ok := l.vreg[in.Result]
	if !ok {
		return fmt.Errorf("float cast result has no vreg")
	}
	src, err := l.regOperand(in.Args[0])
	if err != nil {
		return err
	}
	op := OpX64FExt
	if in.Op == core.OpFPTrunc {
		op = OpX64FTrunc
	}
	fi := newInstr(op)
	fi.Dst = dst
	fi.Args = []machine.Operand{machine.Reg(src)}
	if in.Result != nil && in.Result.Type != nil {
		fi.Width = in.Result.Type.Bits
	}
	l.emit(fi)
	return nil
}

func (l *lowerer) lowerIntToFloat(in *core.Instr) error {
	dst, ok := l.vreg[in.Result]
	if !ok {
		return fmt.Errorf("int->float result has no vreg")
	}
	src, err := l.regOperand(in.Args[0])
	if err != nil {
		return err
	}
	ci := newInstr(OpX64IntToFP)
	ci.Dst = dst
	ci.Args = []machine.Operand{machine.Reg(src)}
	ci.Unsigned = in.Op == core.OpUIToFP
	if in.Result != nil && in.Result.Type != nil {
		ci.Width = in.Result.Type.Bits
	}
	l.emit(ci)
	return nil
}

func (l *lowerer) lowerFloatToInt(in *core.Instr) error {
	dst, ok := l.vreg[in.Result]
	if !ok {
		return fmt.Errorf("float->int result has no vreg")
	}
	src, err := l.regOperand(in.Args[0])
	if err != nil {
		return err
	}
	ci := newInstr(OpX64FPToInt)
	ci.Dst = dst
	ci.Args = []machine.Operand{machine.Reg(src)}
	ci.Unsigned = in.Op == core.OpFPToUI
	if in.Result != nil && in.Result.Type != nil {
		ci.Width = in.Result.Type.Bits
	}
	l.emit(ci)
	return nil
}

func (l *lowerer) lowerBlock(b *core.Block) error {
	for _, in := range b.Instrs {
		if in == nil {
			continue
		}
		l.curLine = in.Line
		switch in.Op {
		case core.OpAdd, core.OpSub, core.OpMul, core.OpUDiv, core.OpSDiv,
			core.OpURem, core.OpSRem, core.OpAnd, core.OpOr, core.OpXor,
			core.OpShl, core.OpLShr, core.OpAShr:
			if err := l.lowerBinary(in); err != nil {
				return err
			}
		case core.OpICmp:
			if err := l.lowerICmp(in); err != nil {
				return err
			}
		case core.OpAlloca:
			dst := l.vreg[in.Result]
			sz, err := l.ti.SizeOf(in.AllocType)
			if err != nil {
				return err
			}
			al, err := l.ti.AlignOf(in.AllocType)
			if err != nil {
				return err
			}
			if in.Align > 0 {
				al = in.Align
			}
			if sz < 1 {
				sz = 1
			}
			if al < 1 {
				al = 1
			}
			ai := newInstr(machine.OpAlloca)
			ai.Dst = dst
			ai.Size, ai.Align = sz, int64(al)
			slot := l.mir.NewStackSlot(sz, int64(al))
			ai.Slot = slot.ID
			l.allocaSlots[in.Result] = slot.ID
			l.emit(ai)
		case core.OpLoad:
			if err := l.lowerLoad(in); err != nil {
				return err
			}
		case core.OpStore:
			if err := l.lowerStore(in); err != nil {
				return err
			}
		case core.OpGEP:
			if err := l.lowerGEP(in); err != nil {
				return err
			}
		case core.OpTrunc, core.OpZExt, core.OpSExt, core.OpBitCast,
			core.OpPtrToInt, core.OpIntToPtr:
			if err := l.lowerCast(in); err != nil {
				return err
			}
		case core.OpSelect:
			dst := l.vreg[in.Result]
			cond, err := l.regOperand(in.Args[0])
			if err != nil {
				return err
			}
			tv, err := l.operand(in.Args[1])
			if err != nil {
				return err
			}
			fv, err := l.operand(in.Args[2])
			if err != nil {
				return err
			}
			sel := newInstr(machine.OpSelect)
			sel.Dst = dst
			sel.Args = []machine.Operand{machine.Reg(cond), tv, fv}
			l.emit(sel)
		case core.OpPhi:
			dst := l.vreg[in.Result]
			ph := newInstr(machine.OpPhi)
			ph.Dst = dst
			for _, inc := range in.Incoming {
				if inc.Block == nil {
					return fmt.Errorf("phi incoming has nil block")
				}
				bi, ok := l.blockIdx[inc.Block]
				if !ok {
					return fmt.Errorf("phi incoming from unknown block %s", inc.Block.Name)
				}
				op, err := l.operand(inc.Value)
				if err != nil {
					return err
				}
				ph.Phi = append(ph.Phi, machine.PhiIncoming{Block: bi, Value: op})
			}
			l.emit(ph)
		case core.OpCall:
			ci := newInstr(machine.OpCall)
			if in.Result != nil {
				ci.Dst = l.vreg[in.Result]
			}
			if in.Callee != nil {
				ci.Callee = in.Callee.Name
			} else if in.Indirect != nil {
				ci.Indirect = true
				t, err := l.regOperand(in.Indirect)
				if err != nil {
					return err
				}
				ci.Args = append(ci.Args, machine.Reg(t))
			} else {
				return fmt.Errorf("call without callee")
			}
			fixedArgs, variadic := 0, false
			if in.Callee != nil && in.Callee.Type != nil {
				fixedArgs = len(in.Callee.Type.Params)
				variadic = in.Callee.Type.Variadic
			} else if in.Indirect != nil && in.Indirect.Type != nil && in.Indirect.Type.Elem != nil {
				fixedArgs = len(in.Indirect.Type.Elem.Params)
				variadic = in.Indirect.Type.Elem.Variadic
			}
			for ai, a := range in.Args {
				if a == nil || a.Type == nil {
					return fmt.Errorf("call argument has no type")
				}
				if _, err := l.tl.LegalizeType(a.Type); err != nil {
					return fmt.Errorf("call argument: %w", err)
				}
				// Variadic integer/pointer constants stay as immediate call
				// operands: this avoids materializing many constants as vregs
				// that would all be live at the call and exhaust the GPR
				// palette (e.g. printf with a dozen literal arguments).
				if variadic && ai >= fixedArgs && (a.Kind == core.VConstInt || a.Kind == core.VConstNull) {
					op, err := l.operand(a)
					if err != nil {
						return err
					}
					ci.Args = append(ci.Args, op)
					continue
				}
				r, err := l.regOperand(a)
				if err != nil {
					return err
				}
				ci.Args = append(ci.Args, machine.Reg(r))
			}
			l.emit(ci)
		case core.OpCondBr:
			cb := newInstr(machine.OpCondBr)
			ti, ok1 := l.blockIdx[in.True]
			fi, ok2 := l.blockIdx[in.False]
			if !ok1 || !ok2 {
				return fmt.Errorf("condbr target unknown")
			}
			cb.True, cb.False = ti, fi
			// Unified condition value: CondBr consumes the i1 vreg produced by
			// OpCmp or any other boolean value; compare/flag fusion is a later
			// x64-specific selection step.
			r, err := l.regOperand(in.Args[0])
			if err != nil {
				return err
			}
			cb.Args = []machine.Operand{machine.Reg(r)}
			l.emit(cb)
		case core.OpBr:
			ti, ok := l.blockIdx[in.Target]
			if !ok {
				return fmt.Errorf("br target unknown")
			}
			br := newInstr(machine.OpBr)
			br.Target = ti
			l.emit(br)
		case core.OpRet:
			ret := newInstr(machine.OpRet)
			if len(in.Args) == 1 {
				r, err := l.regOperand(in.Args[0])
				if err != nil {
					return err
				}
				ret.Args = []machine.Operand{machine.Reg(r)}
			}
			l.emit(ret)
		case core.OpSwitch:
			if err := l.lowerSwitch(in); err != nil {
				return err
			}
		case core.OpUnreachable:
			l.emit(newInstr(machine.OpUnreachable))
		case core.OpFAdd, core.OpFSub, core.OpFMul, core.OpFDiv:
			if err := l.lowerFloatBinary(in); err != nil {
				return err
			}
		case core.OpFCmp:
			if err := l.lowerFCmp(in); err != nil {
				return err
			}
		case core.OpFPExt, core.OpFPTrunc:
			if err := l.lowerFloatCast(in); err != nil {
				return err
			}
		case core.OpSIToFP, core.OpUIToFP:
			if err := l.lowerIntToFloat(in); err != nil {
				return err
			}
		case core.OpFPToSI, core.OpFPToUI:
			if err := l.lowerFloatToInt(in); err != nil {
				return err
			}
		case core.OpVaStart:
			dst, ok := l.vreg[in.Result]
			if !ok {
				return fmt.Errorf("va_start result has no vreg")
			}
			if !l.fn.Type.Variadic {
				return fmt.Errorf("va_start is only valid in a variadic function")
			}
			vi := newInstr(machine.OpVaStart)
			vi.Dst = dst
			// Size carries the number of fixed core parameters (including a
			// hidden sret pointer) preceding the first variadic slot in the
			// contiguous home-space/stack argument area.
			vi.Size = int64(len(l.fn.Params))
			vi.Loc = machine.SourceLoc{Line: in.Line}
			l.emit(vi)
		case core.OpInlineAsm:
			ia := newInstr(OpX64InlineAsm)
			ia.Text = in.Asm
			ia.AsmNames = append([]string(nil), in.AsmNames...)
			ia.Loc = machine.SourceLoc{Line: in.Line}
			for i, name := range in.AsmNames {
				if i >= len(in.Args) {
					return fmt.Errorf("inline asm binding %q has no pointer", name)
				}
				v := in.Args[i]
				switch {
				case v != nil && v.Kind == core.VGlobal && v.Global != nil:
					ia.Args = append(ia.Args, machine.Sym(v.Global.Name, v.Offset))
				case v != nil && v.Kind == core.VReg && v.Def != nil && v.Def.Op == core.OpAlloca:
					slot, ok := l.allocaSlots[v]
					if !ok {
						return fmt.Errorf("inline asm binding %q has no frame slot", name)
					}
					ia.Args = append(ia.Args, machine.StackOperand(slot))
				default:
					return fmt.Errorf("inline asm binding %q is not a stack object or global", name)
				}
			}
			l.emit(ia)
		default:
			return fmt.Errorf("unsupported core op %s", in.Op)
		}
	}
	return nil
}

func (l *lowerer) lowerSwitch(in *core.Instr) error {
	val, err := l.regOperand(in.Args[0])
	if err != nil {
		return err
	}
	defIdx, ok := l.blockIdx[in.Default]
	if !ok {
		return fmt.Errorf("switch default target unknown")
	}
	sw := newInstr(machine.OpSwitch)
	sw.Args = []machine.Operand{machine.Reg(val)}
	sw.Default = defIdx
	for _, c := range in.Cases {
		dest, ok := l.blockIdx[c.Dest]
		if !ok {
			return fmt.Errorf("switch case target unknown")
		}
		sw.Cases = append(sw.Cases, machine.SwitchCase{Value: c.Value, Dest: dest})
	}
	l.emit(sw)
	return nil
}
