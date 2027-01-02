// Package riscv lowers typed core SSA IR to a small RV32 MachineIR. It is a
// pre-register-allocation target layer: values remain virtual registers and
// phis remain explicit, so target-independent MachineIR passes can be tested
// on RISC-V alongside x64.
package riscv

import (
	"fmt"
	"math"
	"math/bits"

	"goc/core"
	"goc/core/lowering"
	"goc/core/machine"
)

const TargetName = "riscv32"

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
		return nil, fmt.Errorf("riscv MIR: nil module or target")
	}
	if m.Target.PointerBits != 32 {
		return nil, fmt.Errorf("riscv MIR requires a 32-bit target (got %s/%d)", m.Target.Name, m.Target.PointerBits)
	}
	out := machine.NewModule(m.Name, TargetName)
	out.Info = newTargetInfoFor(m.Target)
	tl := newTargetLowering(m.Target)
	for _, fn := range m.Functions {
		if fn == nil {
			continue
		}
		if fn.External {
			mf, err := lowering.LowerExternalFunction(fn, tl, machine.GPR32)
			if err != nil {
				return nil, fmt.Errorf("riscv MIR external @%s: %w", fn.Name, err)
			}
			out.Functions = append(out.Functions, mf)
			continue
		}
		mf, err := lowerFunction(fn, tl)
		if err != nil {
			return nil, fmt.Errorf("riscv MIR func @%s: %w", fn.Name, err)
		}
		out.Functions = append(out.Functions, mf)
	}
	addRuntimeHelpers(out)
	globals, err := lowering.LowerGlobals(m, m.Target)
	if err != nil {
		return nil, fmt.Errorf("riscv MIR globals: %w", err)
	}
	out.Globals = globals
	if err := out.VerifyLevel(opts.Verify); err != nil {
		return nil, fmt.Errorf("riscv MIR verify: %w", err)
	}
	return out, nil
}

type lowerer struct {
	fn         *core.Function
	ti         *core.TargetInfo
	tl         core.TargetLowering
	mir        *machine.Function
	vreg       map[*core.Value]int
	hi         map[*core.Value]int // high 32-bit word for legalized i64 values
	blockIdx   map[*core.Block]int
	cur        *machine.Block
	curLine    int
	prelude    []*machine.Instr
	fixedWords int // machine words occupied by fixed parameters (RV32 va_start)
}

// callFunctionType resolves the callee function type for a call instruction
// so argument lowering can distinguish fixed from variadic arguments.
func callFunctionType(in *core.Instr) *core.Type {
	if in == nil {
		return nil
	}
	if in.Callee != nil && in.Callee.Type != nil && in.Callee.Type.Kind == core.FuncKind {
		return in.Callee.Type
	}
	if in.Indirect != nil && in.Indirect.Type != nil && in.Indirect.Type.IsPtr() &&
		in.Indirect.Type.Elem != nil && in.Indirect.Type.Elem.Kind == core.FuncKind {
		return in.Indirect.Type.Elem
	}
	return nil
}

func isWide(t *core.Type) bool {
	if t == nil || t.Bits != 64 {
		return false
	}
	return t.Kind == core.IntKind || t.Kind == core.FloatKind
}

func lowerFunction(fn *core.Function, tl core.TargetLowering) (*machine.Function, error) {
	if fn.Type == nil || fn.Type.Kind != core.FuncKind {
		return nil, fmt.Errorf("function has no function type")
	}
	sig, err := tl.LowerFunctionSignature(fn)
	if err != nil {
		return nil, err
	}
	retBits, retPtr, retWords := 0, false, 0
	if sig.Result.Kind != core.LegalVoid {
		retBits, retPtr = sig.Result.Bits, sig.Result.Ptr
		if sig.Result.Kind == core.LegalPair {
			retWords = sig.Result.WordCount()
		}
	}
	l := &lowerer{
		fn: fn, ti: tl.DataLayout(), tl: tl,
		mir: &machine.Function{
			Name: fn.Name, Entry: 0, Internal: fn.Internal, Variadic: fn.Type.Variadic,
			RetBits: retBits, RetPtr: retPtr, RetWords: retWords,
			Loc: machine.SourceLoc{Line: fn.Line},
		},
		vreg:     map[*core.Value]int{},
		hi:       map[*core.Value]int{},
		blockIdx: map[*core.Block]int{},
	}
	for i, p := range fn.Params {
		if i >= len(sig.Params) {
			return nil, fmt.Errorf("param %d: missing legalized parameter", i)
		}
		for k := 0; k < sig.Params[i].PadBefore; k++ {
			pad := l.mir.NewVReg(machine.GPR32, 32, false, false, "")
			l.mir.Params = append(l.mir.Params, pad.ID)
			l.mir.ParamBits = append(l.mir.ParamBits, 32)
			l.mir.ParamPtr = append(l.mir.ParamPtr, false)
		}
		lt := sig.Params[i].Legal
		if lt.Kind == core.LegalPair {
			words := lt.WordWidths()
			if len(words) != 2 {
				return nil, fmt.Errorf("param %d: unexpected pair width count %d", i, len(words))
			}
			lo := l.mir.NewVReg(machine.GPR32, words[0], false, false, p.Name)
			hi := l.mir.NewVReg(machine.GPR32, words[1], false, false, "")
			l.vreg[p] = lo.ID
			l.hi[p] = hi.ID
			l.mir.Params = append(l.mir.Params, lo.ID, hi.ID)
			l.mir.ParamBits = append(l.mir.ParamBits, words[0], words[1])
			l.mir.ParamPtr = append(l.mir.ParamPtr, false, false)
			continue
		}
		v := l.mir.NewVReg(machine.GPR32, lt.Bits, lt.Signed, lt.Ptr, p.Name)
		l.vreg[p] = v.ID
		l.mir.Params = append(l.mir.Params, v.ID)
		l.mir.ParamBits = append(l.mir.ParamBits, lt.Bits)
		l.mir.ParamPtr = append(l.mir.ParamPtr, lt.Ptr)
	}
	l.fixedWords = len(l.mir.Params)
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
		if lt.Kind == core.LegalPair {
			words := lt.WordWidths()
			if len(words) != 2 {
				return nil, fmt.Errorf("value %s: unexpected pair width count %d", v, len(words))
			}
			lo := l.mir.NewVReg(machine.GPR32, words[0], false, false, v.Name)
			hi := l.mir.NewVReg(machine.GPR32, words[1], false, false, "")
			l.vreg[v] = lo.ID
			l.hi[v] = hi.ID
			continue
		}
		r := l.mir.NewVReg(machine.GPR32, lt.Bits, lt.Signed, lt.Ptr, v.Name)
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
	// Materialize module-level address constants in the entry block once.
	for _, v := range fn.Values {
		if v == nil {
			continue
		}
		if v.Kind != core.VGlobal && v.Kind != core.VFunc {
			continue
		}
		dst := l.mir.NewVReg(machine.GPR32, 32, false, true, v.Name)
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
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		l.cur = l.mir.Blocks[l.blockIdx[b]]
		if b == fn.Entry && len(l.prelude) > 0 {
			// Entry has no phis in verifier-valid SSA; keep phis first if any.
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
	l.mergePreludes()
	return l.mir, nil
}

// mergePreludes is a no-op placeholder kept for symmetry with future
// selection preludes; address constants are inserted into entry above.
func (l *lowerer) mergePreludes() {}

func (l *lowerer) normImm(v *core.Value) int64 {
	if v == nil {
		return 0
	}
	return int64(int32(uint32(v.Int)))
}

func (l *lowerer) operand(v *core.Value) (machine.Operand, error) {
	if v == nil {
		return machine.Operand{}, fmt.Errorf("nil operand")
	}
	if isWide(v.Type) {
		return machine.Operand{}, fmt.Errorf("RV32 MIR: 64-bit operand %s must use pair lowering", v)
	}
	switch v.Kind {
	case core.VReg, core.VParam, core.VGlobal, core.VFunc:
		id, ok := l.vreg[v]
		if !ok {
			return machine.Operand{}, fmt.Errorf("value %s has no machine register", v)
		}
		return machine.Reg(id), nil
	case core.VConstInt:
		return machine.Imm(l.normImm(v)), nil
	case core.VConstNull:
		return machine.Imm(0), nil
	case core.VConstFloat:
		if v.Type != nil && v.Type.Kind == core.FloatKind && v.Type.Bits == 32 {
			bits := math.Float32bits(float32(v.Float))
			return machine.Imm(int64(int32(bits))), nil
		}
		return machine.Operand{}, fmt.Errorf("RV32 MIR: unsupported scalar float constant %s", v.Type)
	}
	return machine.Operand{}, fmt.Errorf("unsupported operand kind %d", v.Kind)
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
		r := l.mir.NewVReg(machine.GPR32, 32, true, false, "")
		in := newInstr(machine.OpLi)
		in.Dst = r.ID
		in.Args = []machine.Operand{machine.Imm(op.Imm)}
		l.emit(in)
		return r.ID, nil
	case machine.OpndSym:
		r := l.mir.NewVReg(machine.GPR32, 32, false, true, "")
		in := newInstr(machine.OpLa)
		in.Dst = r.ID
		in.Args = []machine.Operand{op}
		l.emit(in)
		return r.ID, nil
	}
	return 0, fmt.Errorf("cannot materialize operand %s", op)
}

func (l *lowerer) temp() int {
	r := l.mir.NewVReg(machine.GPR32, 32, true, false, "")
	return r.ID
}

// pairOperand returns the low/high machine operands for a legalized i64
// core value (register pair or immediates).
func (l *lowerer) pairOperand(v *core.Value) (machine.Operand, machine.Operand, error) {
	if v == nil {
		return machine.Operand{}, machine.Operand{}, fmt.Errorf("nil wide operand")
	}
	switch v.Kind {
	case core.VReg, core.VParam, core.VGlobal, core.VFunc:
		lo, ok := l.vreg[v]
		hi, ok2 := l.hi[v]
		if !ok || !ok2 {
			return machine.Operand{}, machine.Operand{}, fmt.Errorf("value %s has no 64-bit register pair", v)
		}
		return machine.Reg(lo), machine.Reg(hi), nil
	case core.VConstInt:
		u := uint64(v.Int)
		lo := int64(int32(uint32(u)))
		hi := int64(int32(uint32(u >> 32)))
		return machine.Imm(lo), machine.Imm(hi), nil
	case core.VConstNull:
		return machine.Imm(0), machine.Imm(0), nil
	case core.VConstFloat:
		if v.Type != nil && v.Type.Kind == core.FloatKind && v.Type.Bits == 64 {
			u := math.Float64bits(v.Float)
			lo := int64(int32(uint32(u)))
			hi := int64(int32(uint32(u >> 32)))
			return machine.Imm(lo), machine.Imm(hi), nil
		}
		return machine.Operand{}, machine.Operand{}, fmt.Errorf("RV32 MIR: unsupported wide float constant %s", v.Type)
	}
	return machine.Operand{}, machine.Operand{}, fmt.Errorf("unsupported wide operand kind %d", v.Kind)
}

// pairRegs materializes both words of a wide core value into machine vregs.
func (l *lowerer) pairRegs(v *core.Value) (int, int, error) {
	loOp, hiOp, err := l.pairOperand(v)
	if err != nil {
		return 0, 0, err
	}
	lo, err := l.operandRegFrom(loOp)
	if err != nil {
		return 0, 0, err
	}
	hi, err := l.operandRegFrom(hiOp)
	if err != nil {
		return 0, 0, err
	}
	return lo, hi, nil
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

func (l *lowerer) emitRegBin(op machine.Op, dst int, a, b int, unsigned bool) {
	in := newInstr(op)
	in.Dst = dst
	in.Args = []machine.Operand{machine.Reg(a), machine.Reg(b)}
	in.Unsigned = unsigned
	l.emit(in)
}

func (l *lowerer) emitImmBin(op machine.Op, dst int, a int, imm int64) {
	in := newInstr(op)
	in.Dst = dst
	in.Args = []machine.Operand{machine.Reg(a), machine.Imm(imm)}
	l.emit(in)
}

func fitsImm12(v int64) bool { return v >= -2048 && v <= 2047 }

func isPow2(v int64) (int, bool) {
	if v <= 0 || v&(v-1) != 0 {
		return 0, false
	}
	return bits.TrailingZeros64(uint64(v)), true
}

func (l *lowerer) emitNarrowExtend(dst int, srcOp machine.Operand, bits int, signed bool) error {
	src, err := l.operandRegFrom(srcOp)
	if err != nil {
		return err
	}
	if bits >= 32 {
		l.emitMv(dst, machine.Reg(src))
		return nil
	}
	shift := int64(32 - bits)
	// SSA single definition: the shifted intermediate gets its own vreg.
	sh := l.temp()
	in := newInstr(machine.OpShlImm)
	in.Dst = sh
	in.Args = []machine.Operand{machine.Reg(src), machine.Imm(shift)}
	l.emit(in)
	rop := machine.OpShrImm
	if signed {
		rop = machine.OpSarImm
	}
	l.emitImmBin(rop, dst, sh, shift)
	return nil
}

func (l *lowerer) operandRegFrom(op machine.Operand) (int, error) {
	if op.Kind == machine.OpndReg && op.Offset == 0 {
		return op.Reg, nil
	}
	r := l.temp()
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
	if isWide(in.Result.Type) {
		return l.lowerWideBinary(in)
	}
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
	// Commutative op with constant on the left: swap into the immediate slot.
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
				sh := int64(uint32(imm) & 31)
				l.emitImmBin(immOp, dst, rg, sh)
				return nil
			}
			if fitsImm12(imm) {
				rg, err := l.operandRegFrom(opA)
				if err != nil {
					return err
				}
				l.emitImmBin(immOp, dst, rg, imm)
				return nil
			}
		}
		if in.Op == core.OpSub && fitsImm12(-imm) {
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
	if len(in.Args) >= 1 && in.Args[0] != nil && isWide(in.Args[0].Type) {
		return l.lowerWideICmp(in)
	}
	dst, ok := l.vreg[in.Result]
	if !ok {
		return fmt.Errorf("icmp result has no vreg")
	}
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
	ci.Width = 32
	if in.Args[0] != nil && in.Args[0].Type != nil {
		if w := in.Args[0].Type.BitWidthOf(32); w > 0 {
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
		t := l.temp()
		if fitsImm12(constOff) {
			l.emitImmBin(machine.OpAddImm, t, resReg, constOff)
		} else {
			c := l.temp()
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
				constOff = int64(int32(uint32(constOff + off)))
				curType = ft
				continue
			default:
				return fmt.Errorf("gep cannot index into %s", curType)
			}
		}
		if idx.Kind == core.VConstInt {
			constOff = int64(int32(uint32(idx.Int)*uint32(scale) + uint32(constOff)))
			continue
		}
		if err := flushConst(); err != nil {
			return err
		}
		var ir int
		if isWide(idx.Type) {
			loOp, _, err := l.pairOperand(idx)
			if err != nil {
				return err
			}
			ir, err = l.operandRegFrom(loOp)
			if err != nil {
				return err
			}
		} else {
			ir, err = l.regOperand(idx)
			if err != nil {
				return err
			}
		}
		var scaled int
		if sh, ok := isPow2(scale); ok && scale > 1 {
			scaled = l.temp()
			l.emitImmBin(machine.OpShlImm, scaled, ir, int64(sh))
		} else if scale == 1 {
			scaled = ir
		} else {
			c := l.temp()
			l.emitLi(c, scale)
			scaled = l.temp()
			l.emitRegBin(machine.OpMul, scaled, ir, c, false)
		}
		out := l.temp()
		l.emitRegBin(machine.OpAdd, out, resReg, scaled, false)
		resReg = out
	}
	if constOff != 0 {
		if fitsImm12(constOff) {
			in := newInstr(machine.OpAddImm)
			in.Dst = dst
			in.Args = []machine.Operand{machine.Reg(resReg), machine.Imm(constOff)}
			l.emit(in)
			return nil
		}
		c := l.temp()
		l.emitLi(c, constOff)
		l.emitRegBin(machine.OpAdd, dst, resReg, c, false)
		return nil
	}
	l.emitMv(dst, machine.Reg(resReg))
	return nil
}

func (l *lowerer) lowerLoad(in *core.Instr) error {
	dst := l.vreg[in.Result]
	addr, err := l.regOperand(in.Args[0])
	if err != nil {
		return err
	}
	t := in.Result.Type
	if isWide(t) {
		hi, ok := l.hi[in.Result]
		if !ok {
			return fmt.Errorf("i64 load result has no high vreg")
		}
		loLd := newLoadInstr(32, true)
		loLd.Dst = dst
		loLd.Args = []machine.Operand{machine.Reg(addr)}
		l.emit(loLd)
		hiLd := newLoadInstr(32, true)
		hiLd.Dst = hi
		hiLd.Args = []machine.Operand{machine.RegOff(addr, 4)}
		l.emit(hiLd)
		return nil
	}
	width, signed := 32, true
	switch {
	case t.IsPtr() || (t.IsInt() && t.Bits == 32) || (t.Kind == core.FloatKind && t.Bits == 32):
		width, signed = 32, true
	case t.IsInt() && t.Bits == 16:
		width, signed = 16, t.Signed
	case t.IsInt() && (t.Bits == 8 || t.Bits == 1):
		width, signed = 8, t.Bits == 8 && t.Signed
	default:
		return fmt.Errorf("load of type %s is not supported in RV32 MIR", t)
	}
	ld := newLoadInstr(width, signed)
	if t.IsInt() && t.Bits == 1 {
		raw := l.temp()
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
	t := in.Args[1].Type
	if isWide(t) {
		lo, hi, err := l.pairRegs(in.Args[1])
		if err != nil {
			return err
		}
		loSt := newStoreInstr(32)
		loSt.Args = []machine.Operand{machine.Reg(addr), machine.Reg(lo)}
		l.emit(loSt)
		hiSt := newStoreInstr(32)
		hiSt.Args = []machine.Operand{machine.RegOff(addr, 4), machine.Reg(hi)}
		l.emit(hiSt)
		return nil
	}
	val, err := l.regOperand(in.Args[1])
	if err != nil {
		return err
	}
	width := 32
	switch {
	case t.IsPtr() || (t.IsInt() && t.Bits == 32) || (t.Kind == core.FloatKind && t.Bits == 32):
		width = 32
	case t.IsInt() && t.Bits == 16:
		width = 16
	case t.IsInt() && (t.Bits == 8 || t.Bits == 1):
		width = 8
	default:
		return fmt.Errorf("store of type %s is not supported in RV32 MIR", t)
	}
	st := newStoreInstr(width)
	st.Args = []machine.Operand{machine.Reg(addr), machine.Reg(val)}
	l.emit(st)
	return nil
}

func (l *lowerer) lowerCast(in *core.Instr) error {
	dst := l.vreg[in.Result]
	srcVal := in.Args[0]
	srcWide := isWide(srcVal.Type)
	dstWide := isWide(in.Result.Type)
	copyPair := func() error {
		srcLo, srcHi, err := l.pairRegs(srcVal)
		if err != nil {
			return err
		}
		dstHi, ok := l.hi[in.Result]
		if !ok {
			return fmt.Errorf("wide cast result has no high vreg")
		}
		l.emitMv(dst, machine.Reg(srcLo))
		l.emitMv(dstHi, machine.Reg(srcHi))
		return nil
	}
	switch in.Op {
	case core.OpTrunc:
		if srcWide {
			loOp, _, err := l.pairOperand(srcVal)
			if err != nil {
				return err
			}
			if in.Result.Type.IsInt() && in.Result.Type.Bits < 32 {
				return l.emitNarrowExtend(dst, loOp, in.Result.Type.Bits, in.Result.Type.Signed)
			}
			if dstWide {
				return fmt.Errorf("trunc cannot keep 64-bit destination")
			}
			r, err := l.operandRegFrom(loOp)
			if err != nil {
				return err
			}
			l.emitMv(dst, machine.Reg(r))
			return nil
		}
		if dstWide {
			return fmt.Errorf("trunc to wider destination is invalid")
		}
		src, err := l.operand(srcVal)
		if err != nil {
			return err
		}
		if in.Result.Type.IsInt() && in.Result.Type.Bits < 32 {
			return l.emitNarrowExtend(dst, src, in.Result.Type.Bits, in.Result.Type.Signed)
		}
		r, err := l.operandRegFrom(src)
		if err != nil {
			return err
		}
		l.emitMv(dst, machine.Reg(r))
		return nil
	case core.OpZExt, core.OpSExt:
		signed := in.Op == core.OpSExt
		if dstWide {
			dstHi, ok := l.hi[in.Result]
			if !ok {
				return fmt.Errorf("wide extend result has no high vreg")
			}
			if srcWide {
				return copyPair()
			}
			srcBits := 32
			if srcVal.Type != nil && srcVal.Type.IsInt() {
				srcBits = srcVal.Type.Bits
			}
			op, err := l.operand(srcVal)
			if err != nil {
				return err
			}
			if srcBits < 32 {
				if err := l.emitNarrowExtend(dst, op, srcBits, signed); err != nil {
					return err
				}
			} else {
				r, err := l.operandRegFrom(op)
				if err != nil {
					return err
				}
				l.emitMv(dst, machine.Reg(r))
			}
			if signed {
				l.emitImmBin(machine.OpSarImm, dstHi, dst, 31)
			} else {
				l.emitLi(dstHi, 0)
			}
			return nil
		}
		if srcWide {
			return fmt.Errorf("RV32 MIR: zext/sext from i64 to %s is not supported", in.Result.Type)
		}
		srcBits := 32
		if srcVal.Type != nil && srcVal.Type.IsInt() {
			srcBits = srcVal.Type.Bits
		}
		op, err := l.operand(srcVal)
		if err != nil {
			return err
		}
		return l.emitNarrowExtend(dst, op, srcBits, signed)
	case core.OpBitCast, core.OpPtrToInt, core.OpIntToPtr:
		if dstWide && srcWide {
			return copyPair()
		}
		if dstWide {
			dstHi, ok := l.hi[in.Result]
			if !ok {
				return fmt.Errorf("wide cast result has no high vreg")
			}
			src, err := l.operand(srcVal)
			if err != nil {
				return err
			}
			r, err := l.operandRegFrom(src)
			if err != nil {
				return err
			}
			l.emitMv(dst, machine.Reg(r))
			l.emitLi(dstHi, 0)
			return nil
		}
		if srcWide {
			loOp, _, err := l.pairOperand(srcVal)
			if err != nil {
				return err
			}
			r, err := l.operandRegFrom(loOp)
			if err != nil {
				return err
			}
			l.emitMv(dst, machine.Reg(r))
			return nil
		}
		src, err := l.operand(srcVal)
		if err != nil {
			return err
		}
		if src.Kind == machine.OpndReg {
			l.emitMv(dst, src)
			return nil
		}
		if src.Kind == machine.OpndImm {
			l.emitLi(dst, src.Imm)
			return nil
		}
		r, err := l.operandRegFrom(src)
		if err != nil {
			return err
		}
		l.emitMv(dst, machine.Reg(r))
		return nil
	}
	return fmt.Errorf("unsupported cast %s", in.Op)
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
			if isWide(in.Result.Type) {
				dstHi, ok := l.hi[in.Result]
				if !ok {
					return fmt.Errorf("i64 select result has no high vreg")
				}
				tvLo, tvHi, err := l.pairOperand(in.Args[1])
				if err != nil {
					return err
				}
				fvLo, fvHi, err := l.pairOperand(in.Args[2])
				if err != nil {
					return err
				}
				loSel := newInstr(machine.OpSelect)
				loSel.Dst = dst
				loSel.Args = []machine.Operand{machine.Reg(cond), tvLo, fvLo}
				l.emit(loSel)
				hiSel := newInstr(machine.OpSelect)
				hiSel.Dst = dstHi
				hiSel.Args = []machine.Operand{machine.Reg(cond), tvHi, fvHi}
				l.emit(hiSel)
				continue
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
			if isWide(in.Result.Type) {
				dstHi, ok := l.hi[in.Result]
				if !ok {
					return fmt.Errorf("i64 phi result has no high vreg")
				}
				phHi := newInstr(machine.OpPhi)
				phHi.Dst = dstHi
				for _, inc := range in.Incoming {
					if inc.Block == nil {
						return fmt.Errorf("phi incoming has nil block")
					}
					bi, ok := l.blockIdx[inc.Block]
					if !ok {
						return fmt.Errorf("phi incoming from unknown block %s", inc.Block.Name)
					}
					lo, hi, err := l.pairOperand(inc.Value)
					if err != nil {
						return err
					}
					ph.Phi = append(ph.Phi, machine.PhiIncoming{Block: bi, Value: lo})
					phHi.Phi = append(phHi.Phi, machine.PhiIncoming{Block: bi, Value: hi})
				}
				l.emit(ph)
				l.emit(phHi)
				continue
			}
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
				if isWide(in.Result.Type) {
					hi, ok := l.hi[in.Result]
					if !ok {
						return fmt.Errorf("i64 call result has no high vreg")
					}
					ci.DstHi = hi
					ci.HasDstHi = true
				}
			}
			if in.Callee != nil {
				// Calls to external variadic functions are legalized as flattened
				// scalar/pointer words in the standard argument registers/stack.
				// Variadic function *definitions* (va_start/va_arg) are still
				// rejected in lowerFunction until the va_list layout lands.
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
			// Fixed parameters follow the RISC-V ILP32 psABI: two-word
			// scalars use consecutive registers, may split low-word-in-last-
			// register/high-word-on-stack, and when fully on the stack are
			// aligned to 8 bytes (inserting a padding word after an odd stack
			// word). Variadic two-word arguments are aligned to an even slot
			// (8 bytes) in the flat a0..a7/stack stream before they are placed.
			nArgRegs := 8
			if abi := l.tl.ABI(); abi != nil {
				nArgRegs = len(abi.IntArgRegs())
			}
			fixedCount := len(in.Args)
			variadic := false
			if ft := callFunctionType(in); ft != nil {
				fixedCount = len(ft.Params)
				variadic = ft.Variadic
			}
			argWordIndex := 0
			argIndex := 0
			for _, a := range in.Args {
				if a == nil || a.Type == nil {
					return fmt.Errorf("call argument has no type")
				}
				isVariadicArg := variadic && argIndex >= fixedCount
				if isWide(a.Type) {
					needPad := false
					if isVariadicArg {
						needPad = argWordIndex%2 != 0
					} else if argWordIndex >= nArgRegs && argWordIndex%2 != 0 {
						needPad = true
					}
					if needPad {
						pad := l.tempLi(0)
						ci.Args = append(ci.Args, machine.Reg(pad))
						argWordIndex++
					}
					lo, hi, err := l.pairRegs(a)
					if err != nil {
						return err
					}
					ci.Args = append(ci.Args, machine.Reg(lo), machine.Reg(hi))
					argWordIndex += 2
					argIndex++
					continue
				}
				if _, err := l.tl.LegalizeType(a.Type); err != nil {
					return fmt.Errorf("call argument: %w", err)
				}
				r, err := l.regOperand(a)
				if err != nil {
					return err
				}
				ci.Args = append(ci.Args, machine.Reg(r))
				argWordIndex++
				argIndex++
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
			// target-specific selection step.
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
				if isWide(in.Args[0].Type) {
					lo, hi, err := l.pairRegs(in.Args[0])
					if err != nil {
						return err
					}
					ret.Args = []machine.Operand{machine.Reg(lo), machine.Reg(hi)}
				} else {
					r, err := l.regOperand(in.Args[0])
					if err != nil {
						return err
					}
					ret.Args = []machine.Operand{machine.Reg(r)}
				}
			}
			l.emit(ret)
		case core.OpSwitch:
			if err := l.lowerSwitch(in); err != nil {
				return err
			}
		case core.OpUnreachable:
			l.emit(newInstr(machine.OpUnreachable))
		case core.OpFCmp, core.OpFAdd, core.OpFSub, core.OpFMul, core.OpFDiv,
			core.OpSIToFP, core.OpUIToFP, core.OpFPToSI, core.OpFPToUI,
			core.OpFPExt, core.OpFPTrunc:
			if err := l.lowerFloatInstr(in); err != nil {
				return err
			}
		case core.OpVaStart:
			dst, ok := l.vreg[in.Result]
			if !ok {
				return fmt.Errorf("va_start result has no vreg")
			}
			vi := newInstr(machine.OpVaStart)
			vi.Dst = dst
			vi.Size = int64(l.fixedWords)
			vi.Loc = machine.SourceLoc{Line: in.Line}
			l.emit(vi)
		case core.OpInlineAsm:
			return fmt.Errorf("op %s is not implemented in RV32 MIR yet", in.Op)
		default:
			return fmt.Errorf("unsupported core op %s", in.Op)
		}
	}
	return nil
}

func (l *lowerer) lowerSwitch(in *core.Instr) error {
	if len(in.Args) == 1 && in.Args[0] != nil && isWide(in.Args[0].Type) {
		return l.lowerWideSwitch(in)
	}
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
		sw.Cases = append(sw.Cases, machine.SwitchCase{Value: int64(int32(c.Value)), Dest: dest})
	}
	l.emit(sw)
	return nil
}
