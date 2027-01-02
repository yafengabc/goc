package riscv

import (
	"fmt"
	"sort"
	"strings"

	"goc/core/machine"
)

func spOff(off int64) machine.Operand {
	return machine.Operand{Kind: machine.OpndPhys, Phys: RegSP, Offset: off}
}

func alignUp(v, a int64) int64 {
	if a <= 1 {
		return v
	}
	return (v + a - 1) / a * a
}

type rvFrame struct {
	size          int64
	outgoing      int64
	savedRegs     []int
	saveOffsets   map[int]int64
	allocaOffsets map[*machine.Instr]int64
	hasVaArea     bool
	vaOffset      int64 // 32-byte a0..a7 save area for variadic functions
}

func layoutFrame(fn *machine.Function, color map[int]int) (*rvFrame, error) {
	fr := &rvFrame{saveOffsets: map[int]int64{}, allocaOffsets: map[*machine.Instr]int64{}}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			switch in.Op {
			case machine.OpAlloca:
				if in.Slot < 0 || in.Slot >= len(fn.Slots) {
					s := fn.NewStackSlot(in.Size, in.Align)
					in.Slot = s.ID
				} else {
					s := fn.Slots[in.Slot]
					if s.Size < in.Size {
						s.Size = in.Size
					}
					if s.Align < in.Align {
						s.Align = in.Align
					}
				}
			case machine.OpCall:
				nargs := len(in.Args)
				if in.Indirect {
					nargs--
				}
				if nargs > 8 {
					need := int64(nargs-8) * 4
					if need > fr.outgoing {
						fr.outgoing = need
					}
				}
			}
		}
	}
	// Callee-saved registers actually assigned to any value.
	used := map[int]bool{}
	for _, c := range color {
		if isCalleeSaved(c) {
			used[c] = true
		}
	}
	fr.savedRegs = append(fr.savedRegs, RegRA)
	var sregs []int
	for r := range used {
		sregs = append(sregs, r)
	}
	sort.Ints(sregs)
	fr.savedRegs = append(fr.savedRegs, sregs...)

	cursor := fr.outgoing
	for _, s := range fn.Slots {
		if s == nil {
			continue
		}
		if s.Align > 16 {
			return nil, fmt.Errorf("func @%s: stack slot alignment %d > 16 is not supported", fn.Name, s.Align)
		}
		cursor = alignUp(cursor, s.Align)
		s.Offset = cursor
		cursor += s.Size
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && in.Op == machine.OpAlloca {
				if in.Slot < 0 || in.Slot >= len(fn.Slots) {
					return nil, fmt.Errorf("func @%s: alloca has invalid slot %d", fn.Name, in.Slot)
				}
				fr.allocaOffsets[in] = fn.Slots[in.Slot].Offset
			}
		}
	}
	cursor = alignUp(cursor, 4)
	for _, r := range fr.savedRegs {
		fr.saveOffsets[r] = cursor
		cursor += 4
	}
	if fn.Variadic {
		// Place the register save area at the top of the frame, directly
		// below the incoming stack argument area (which starts at frame.size).
		// This makes the 8 saved registers and incoming stack arguments
		// contiguous for the va_list cursor.
		cursor = alignUp(cursor, 16)
		fr.vaOffset = cursor
		fr.hasVaArea = true
		cursor += 32
	}
	fr.size = alignUp(cursor, 16)
	return fr, nil
}

type asmEmitter struct {
	b              strings.Builder
	m              *machine.Module
	fn             *machine.Function
	color          map[int]int
	frame          *rvFrame
	labelSeq       int
	needTrap       bool
	nextBlock      int // emitted next block index for fallthrough, or -1
	instrs         int // number of instruction lines emitted by emitf
	epilogueInstrs int // instruction lines emitted for all return epilogues
}

func blockLabel(fnName string, idx int) string {
	return fmt.Sprintf(".L%s_b%d", fnName, idx)
}

func (e *asmEmitter) emitf(format string, args ...any) {
	e.instrs++
	fmt.Fprintf(&e.b, "  "+format+"\n", args...)
}

func (e *asmEmitter) newLabel(prefix string) string {
	e.labelSeq++
	return fmt.Sprintf(".L%s_%s%d", e.fn.Name, prefix, e.labelSeq)
}

func (e *asmEmitter) regOf(op machine.Operand) (int, error) {
	switch op.Kind {
	case machine.OpndPhys:
		return op.Phys, nil
	case machine.OpndReg:
		c, ok := e.color[op.Reg]
		if !ok {
			return 0, fmt.Errorf("v%d has no allocated register", op.Reg)
		}
		return c, nil
	}
	return 0, fmt.Errorf("operand %s is not a register", op)
}

func (e *asmEmitter) dstOf(in *machine.Instr) (int, error) {
	if in.HasPhysDst {
		return in.DstPhys, nil
	}
	if in.Dst < 0 {
		return 0, fmt.Errorf("instruction %s has no destination", in.Op)
	}
	c, ok := e.color[in.Dst]
	if !ok {
		return 0, fmt.Errorf("v%d has no allocated register", in.Dst)
	}
	return c, nil
}

// operandReg returns a register holding op, materializing constants into the
// given temporary register if needed.
func (e *asmEmitter) operandReg(op machine.Operand, tmp int) (int, error) {
	switch op.Kind {
	case machine.OpndPhys, machine.OpndReg:
		return e.regOf(op)
	case machine.OpndImm:
		e.emitf("li %s, %d", regName(tmp), op.Imm)
		return tmp, nil
	case machine.OpndSym:
		e.emitLa(tmp, op)
		return tmp, nil
	}
	return 0, fmt.Errorf("cannot use operand %s as a register", op)
}

func (e *asmEmitter) emitLa(dst int, op machine.Operand) {
	if op.Sym == "" {
		e.emitf("li %s, 0", regName(dst))
		return
	}
	e.emitf("la %s, %s", regName(dst), op.Sym)
	if op.Offset != 0 {
		e.emitAddImm(dst, dst, op.Offset)
	}
}

func (e *asmEmitter) emitLoadOperand(dst int, op machine.Operand) error {
	switch op.Kind {
	case machine.OpndImm:
		e.emitf("li %s, %d", regName(dst), op.Imm)
	case machine.OpndSym:
		e.emitLa(dst, op)
	case machine.OpndPhys, machine.OpndReg:
		r, err := e.regOf(op)
		if err != nil {
			return err
		}
		if r != dst {
			e.emitf("addi %s, %s, 0", regName(dst), regName(r))
		}
	default:
		return fmt.Errorf("unsupported move source %s", op)
	}
	return nil
}

func (e *asmEmitter) emitAddImm(dst, src int, imm int64) {
	if imm == 0 {
		if dst != src {
			e.emitf("addi %s, %s, 0", regName(dst), regName(src))
		}
		return
	}
	if fitsImm12(imm) {
		e.emitf("addi %s, %s, %d", regName(dst), regName(src), imm)
		return
	}
	e.emitf("li %s, %d", regName(scratch1), imm)
	e.emitf("add %s, %s, %s", regName(dst), regName(src), regName(scratch1))
}

func (e *asmEmitter) resolveBase(op machine.Operand) (int, int64, error) {
	switch op.Kind {
	case machine.OpndReg, machine.OpndPhys:
		r, err := e.regOf(op)
		return r, op.Offset, err
	case machine.OpndSlot:
		if op.Slot < 0 || op.Slot >= len(e.fn.Slots) {
			return 0, 0, fmt.Errorf("invalid stack slot %d", op.Slot)
		}
		return RegSP, e.fn.Slots[op.Slot].Offset + op.Offset, nil
	}
	return 0, 0, fmt.Errorf("unsupported memory base operand %s", op)
}

func (e *asmEmitter) emitMemLoad(mnemonic string, rd int, addr machine.Operand) error {
	base, off, err := e.resolveBase(addr)
	if err != nil {
		return err
	}
	if fitsImm12(off) {
		e.emitf("%s %s, %d(%s)", mnemonic, regName(rd), off, regName(base))
		return nil
	}
	e.emitf("li %s, %d", regName(scratch0), off)
	e.emitf("add %s, %s, %s", regName(scratch0), regName(base), regName(scratch0))
	e.emitf("%s %s, 0(%s)", mnemonic, regName(rd), regName(scratch0))
	return nil
}

func (e *asmEmitter) emitMemStore(mnemonic string, addr machine.Operand, value machine.Operand) error {
	base, off, err := e.resolveBase(addr)
	if err != nil {
		return err
	}
	var vr int
	switch value.Kind {
	case machine.OpndReg, machine.OpndPhys:
		vr, err = e.regOf(value)
		if err != nil {
			return err
		}
	case machine.OpndImm:
		e.emitf("li %s, %d", regName(scratch1), value.Imm)
		vr = scratch1
	case machine.OpndSym:
		e.emitLa(scratch1, value)
		vr = scratch1
	default:
		return fmt.Errorf("unsupported store value %s", value)
	}
	if fitsImm12(off) {
		e.emitf("%s %s, %d(%s)", mnemonic, regName(vr), off, regName(base))
		return nil
	}
	e.emitf("li %s, %d", regName(scratch0), off)
	e.emitf("add %s, %s, %s", regName(scratch0), regName(base), regName(scratch0))
	e.emitf("%s %s, 0(%s)", mnemonic, regName(vr), regName(scratch0))
	return nil
}

func (e *asmEmitter) emitParams(fn *machine.Function, paramColors []int) error {
	if len(fn.ParamBits) != len(fn.Params) {
		return fmt.Errorf("parameter signature mismatch (%d vs %d)", len(fn.ParamBits), len(fn.Params))
	}
	// 1. Spilled register parameters store the incoming ABI register before
	// any parallel parameter move can overwrite a0..a7.
	for i := range fn.Params {
		spilled := i < len(fn.ParamSlots) && fn.ParamSlots[i] >= 0
		if !spilled {
			continue
		}
		slot := fn.Slots[fn.ParamSlots[i]]
		slotOp := machine.StackOff(slot.ID, 0)
		if i < 8 {
			if err := e.emitMemStore("sw", slotOp, machine.Phys(RegA0+i)); err != nil {
				return err
			}
		} else {
			inOff := e.frame.size + int64(i-8)*4
			if err := e.emitMemLoad("lw", scratch1, spOff(inOff)); err != nil {
				return err
			}
			if err := e.emitMemStore("sw", slotOp, machine.Phys(scratch1)); err != nil {
				return err
			}
		}
	}
	// 2. Register parameters (a0..a7) are moved with a true parallel copy so
	// cycles like swap(a0,a1) are handled.
	var moves []parallelMove
	for i := range fn.Params {
		if i >= 8 || (i < len(fn.ParamSlots) && fn.ParamSlots[i] >= 0) {
			continue
		}
		if i >= len(paramColors) || paramColors[i] < 0 {
			return fmt.Errorf("parameter %d has no color", i)
		}
		moves = append(moves, parallelMove{dst: paramColors[i], src: machine.Phys(RegA0 + i)})
	}
	for _, in := range resolveParallel(moves, scratch0) {
		if err := e.emitInstr(in); err != nil {
			return err
		}
	}
	// 3. Stack parameters are loaded after register moves because their
	// destination colors may legally reuse a0..a7 once the sources are dead.
	for i := range fn.Params {
		if i < 8 || (i < len(fn.ParamSlots) && fn.ParamSlots[i] >= 0) {
			continue
		}
		if i >= len(paramColors) || paramColors[i] < 0 {
			return fmt.Errorf("parameter %d has no color", i)
		}
		inOff := e.frame.size + int64(i-8)*4
		if err := e.emitMemLoad("lw", paramColors[i], spOff(inOff)); err != nil {
			return err
		}
	}
	return nil
}

func (e *asmEmitter) emitPrologue(fn *machine.Function, paramColors []int) error {
	if e.frame.size > 0 {
		if fitsImm12(-e.frame.size) {
			e.emitf("addi sp, sp, %d", -e.frame.size)
		} else {
			e.emitf("li %s, %d", regName(scratch1), e.frame.size)
			e.emitf("sub sp, sp, %s", regName(scratch1))
		}
	}
	for _, r := range e.frame.savedRegs {
		if err := e.emitMemStore("sw", spOff(e.frame.saveOffsets[r]), machine.Phys(r)); err != nil {
			return err
		}
	}
	if e.frame.hasVaArea {
		// Save all eight argument registers before spilled-parameter stores or
		// parallel parameter moves can overwrite them.
		for i := 0; i < 8; i++ {
			if err := e.emitMemStore("sw", spOff(e.frame.vaOffset+int64(i)*4), machine.Phys(RegA0+i)); err != nil {
				return err
			}
		}
	}
	return e.emitParams(fn, paramColors)
}

func (e *asmEmitter) emitEpilogue(in *machine.Instr) error {
	if len(in.Args) == 2 {
		// Legalized 64-bit pair return in a0/a1; use a parallel copy so swaps
		// between a0/a1 are handled without clobbering a source.
		var moves []parallelMove
		for i, arg := range in.Args {
			r, err := e.regOf(arg)
			if err != nil {
				return err
			}
			moves = append(moves, parallelMove{dst: RegA0 + i, src: machine.Phys(r)})
		}
		for _, cp := range resolveParallel(moves, scratch0) {
			if err := e.emitInstr(cp); err != nil {
				return err
			}
		}
	} else if len(in.Args) == 1 {
		r, err := e.regOf(in.Args[0])
		if err != nil {
			return err
		}
		if r != RegA0 {
			e.emitf("addi a0, %s, 0", regName(r))
		}
	}
	for i := len(e.frame.savedRegs) - 1; i >= 0; i-- {
		r := e.frame.savedRegs[i]
		if err := e.emitMemLoad("lw", r, spOff(e.frame.saveOffsets[r])); err != nil {
			return err
		}
	}
	if e.frame.size > 0 {
		if fitsImm12(e.frame.size) {
			e.emitf("addi sp, sp, %d", e.frame.size)
		} else {
			e.emitf("li %s, %d", regName(scratch1), e.frame.size)
			e.emitf("add sp, sp, %s", regName(scratch1))
		}
	}
	e.emitf("ret")
	return nil
}

func (e *asmEmitter) emitCall(in *machine.Instr) error {
	args := in.Args
	var targetOp machine.Operand
	if in.Indirect {
		if len(args) == 0 {
			return fmt.Errorf("indirect call without target")
		}
		targetOp = args[0]
		args = args[1:]
	} else if in.Callee == "" {
		return fmt.Errorf("direct call without callee")
	}
	// Stack arguments first, before register moves clobber any source values.
	for i := 8; i < len(args); i++ {
		off := int64(i-8) * 4
		if err := e.emitMemStore("sw", spOff(off), args[i]); err != nil {
			return fmt.Errorf("call stack arg %d: %w", i, err)
		}
	}
	if in.Indirect {
		r, err := e.operandReg(targetOp, scratchTarget)
		if err != nil {
			return fmt.Errorf("indirect call target: %w", err)
		}
		if r != scratchTarget {
			e.emitf("addi %s, %s, 0", regName(scratchTarget), regName(r))
		}
	}
	var moves []parallelMove
	for i := 0; i < len(args) && i < 8; i++ {
		var src machine.Operand
		switch args[i].Kind {
		case machine.OpndReg, machine.OpndPhys:
			r, err := e.regOf(args[i])
			if err != nil {
				return err
			}
			src = machine.Phys(r)
		case machine.OpndImm, machine.OpndSym:
			src = args[i]
		default:
			return fmt.Errorf("call arg %d: unsupported operand %s", i, args[i])
		}
		moves = append(moves, parallelMove{dst: RegA0 + i, src: src})
	}
	for _, cp := range resolveParallel(moves, scratch0) {
		if err := e.emitInstr(cp); err != nil {
			return err
		}
	}
	if in.Indirect {
		e.emitf("jalr ra, %s, 0", regName(scratchTarget))
	} else {
		e.emitf("call %s", in.Callee)
	}
	if in.HasDstHi {
		d0, err := e.dstOf(in)
		if err != nil {
			return err
		}
		d1, err := e.regOf(machine.Reg(in.DstHi))
		if err != nil {
			return err
		}
		var moves []parallelMove
		moves = append(moves, parallelMove{dst: d0, src: machine.Phys(RegA0)})
		moves = append(moves, parallelMove{dst: d1, src: machine.Phys(RegA0 + 1)})
		for _, cp := range resolveParallel(moves, scratch0) {
			if err := e.emitInstr(cp); err != nil {
				return err
			}
		}
	} else if in.Dst >= 0 {
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if d != RegA0 {
			e.emitf("addi %s, a0, 0", regName(d))
		}
	}
	return nil
}

func (e *asmEmitter) emitCmp(dst int, in *machine.Instr) error {
	if len(in.Args) != 2 {
		return fmt.Errorf("cmp needs 2 operands")
	}
	a, err := e.regOf(in.Args[0])
	if err != nil {
		return fmt.Errorf("cmp lhs: %w", err)
	}
	b, err := e.regOf(in.Args[1])
	if err != nil {
		return fmt.Errorf("cmp rhs: %w", err)
	}
	rd := regName(dst)
	switch in.Cond {
	case machine.CondEq:
		e.emitf("sub %s, %s, %s", regName(scratch0), regName(a), regName(b))
		e.emitf("sltiu %s, %s, 1", rd, regName(scratch0))
	case machine.CondNe:
		e.emitf("sub %s, %s, %s", regName(scratch0), regName(a), regName(b))
		e.emitf("sltu %s, zero, %s", rd, regName(scratch0))
	case machine.CondLt:
		e.emitf("slt %s, %s, %s", rd, regName(a), regName(b))
	case machine.CondGt:
		e.emitf("slt %s, %s, %s", rd, regName(b), regName(a))
	case machine.CondLe:
		e.emitf("slt %s, %s, %s", rd, regName(b), regName(a))
		e.emitf("xori %s, %s, 1", rd, rd)
	case machine.CondGe:
		e.emitf("slt %s, %s, %s", rd, regName(a), regName(b))
		e.emitf("xori %s, %s, 1", rd, rd)
	case machine.CondLtu:
		e.emitf("sltu %s, %s, %s", rd, regName(a), regName(b))
	case machine.CondGtu:
		e.emitf("sltu %s, %s, %s", rd, regName(b), regName(a))
	case machine.CondLeu:
		e.emitf("sltu %s, %s, %s", rd, regName(b), regName(a))
		e.emitf("xori %s, %s, 1", rd, rd)
	case machine.CondGeu:
		e.emitf("sltu %s, %s, %s", rd, regName(a), regName(b))
		e.emitf("xori %s, %s, 1", rd, rd)
	default:
		return fmt.Errorf("unsupported cmp condition %s", in.Cond)
	}
	return nil
}

var binMnemonic = map[machine.Op]string{
	machine.OpAdd: "add", machine.OpSub: "sub", machine.OpMul: "mul", machine.OpMulhu: "mulhu",
	machine.OpDiv: "div", machine.OpRem: "rem",
	machine.OpAnd: "and", machine.OpOr: "or", machine.OpXor: "xor",
	machine.OpShl: "sll", machine.OpShr: "srl", machine.OpSar: "sra",
	machine.OpSlt: "slt", machine.OpSltu: "sltu",
}

func (e *asmEmitter) emitInstr(in *machine.Instr) error {
	if in == nil {
		return nil
	}
	if in.Op == machine.OpPhi {
		return fmt.Errorf("phi survived phi elimination")
	}
	switch in.Op {
	case machine.OpNop:
		return nil
	case machine.OpLi:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if len(in.Args) != 1 || in.Args[0].Kind != machine.OpndImm {
			return fmt.Errorf("li malformed")
		}
		e.emitf("li %s, %d", regName(d), in.Args[0].Imm)
		return nil
	case machine.OpLa:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if len(in.Args) != 1 || in.Args[0].Kind != machine.OpndSym {
			return fmt.Errorf("la malformed")
		}
		e.emitLa(d, in.Args[0])
		return nil
	case machine.OpMv:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if len(in.Args) != 1 {
			return fmt.Errorf("mv malformed")
		}
		return e.emitLoadOperand(d, in.Args[0])
	case machine.OpAlloca:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		off, ok := e.frame.allocaOffsets[in]
		if !ok {
			return fmt.Errorf("alloca has no frame slot")
		}
		e.emitAddImm(d, RegSP, off)
		return nil
	case machine.OpVaStart:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if !e.frame.hasVaArea {
			return fmt.Errorf("va_start in a function without a variadic save area")
		}
		fixedWords := in.Size
		var off int64
		if fixedWords <= 8 {
			off = e.frame.vaOffset + fixedWords*4
		} else {
			off = e.frame.size + (fixedWords-8)*4
		}
		e.emitAddImm(d, RegSP, off)
		return nil
	case machine.OpCmp:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		return e.emitCmp(d, in)
	case machine.OpSelect:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if len(in.Args) != 3 {
			return fmt.Errorf("select needs 3 operands")
		}
		cond, err := e.regOf(in.Args[0])
		if err != nil {
			return fmt.Errorf("select condition: %w", err)
		}
		lElse := e.newLabel("sel_else")
		lEnd := e.newLabel("sel_end")
		e.emitf("beq %s, zero, %s", regName(cond), lElse)
		if err := e.emitLoadOperand(d, in.Args[1]); err != nil {
			return err
		}
		e.emitf("j %s", lEnd)
		fmt.Fprintf(&e.b, "%s:\n", lElse)
		if err := e.emitLoadOperand(d, in.Args[2]); err != nil {
			return err
		}
		fmt.Fprintf(&e.b, "%s:\n", lEnd)
		return nil
	case machine.OpAdd, machine.OpSub, machine.OpMul, machine.OpMulhu, machine.OpDiv, machine.OpRem,
		machine.OpAnd, machine.OpOr, machine.OpXor, machine.OpShl, machine.OpShr, machine.OpSar,
		machine.OpSlt, machine.OpSltu:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if len(in.Args) != 2 {
			return fmt.Errorf("%s needs 2 operands", in.Op)
		}
		a, err := e.operandReg(in.Args[0], scratch1)
		if err != nil {
			return err
		}
		b, err := e.operandReg(in.Args[1], scratch0)
		if err != nil {
			return err
		}
		mn := binMnemonic[in.Op]
		if (in.Op == machine.OpDiv || in.Op == machine.OpRem) && in.Unsigned {
			mn += "u"
		}
		e.emitf("%s %s, %s, %s", mn, regName(d), regName(a), regName(b))
		return nil
	case machine.OpAddImm, machine.OpAndImm, machine.OpOrImm, machine.OpXorImm,
		machine.OpShlImm, machine.OpShrImm, machine.OpSarImm, machine.OpSltImm, machine.OpSltuImm:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if len(in.Args) != 2 || in.Args[1].Kind != machine.OpndImm {
			return fmt.Errorf("%s needs immediate second operand", in.Op)
		}
		a, err := e.operandReg(in.Args[0], scratch1)
		if err != nil {
			return err
		}
		imm := in.Args[1].Imm
		if err := e.emitImmBin(in.Op, d, a, imm); err != nil {
			return err
		}
		return nil
	case OpSeqz:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		a, err := e.regOf(in.Args[0])
		if err != nil {
			return err
		}
		e.emitf("sltiu %s, %s, 1", regName(d), regName(a))
		return nil
	case OpSnez:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		a, err := e.regOf(in.Args[0])
		if err != nil {
			return err
		}
		e.emitf("sltu %s, zero, %s", regName(d), regName(a))
		return nil
	case machine.OpLoad:
		d, err := e.dstOf(in)
		if err != nil {
			return err
		}
		if len(in.Args) != 1 {
			return fmt.Errorf("%s needs address operand", in.Op)
		}
		mn := ""
		switch in.Width {
		case 32:
			mn = "lw"
		case 16:
			if in.Signed {
				mn = "lh"
			} else {
				mn = "lhu"
			}
		case 8:
			if in.Signed {
				mn = "lb"
			} else {
				mn = "lbu"
			}
		default:
			return fmt.Errorf("RV32 emission: unsupported load width %d", in.Width)
		}
		return e.emitMemLoad(mn, d, in.Args[0])
	case machine.OpStore:
		if len(in.Args) != 2 {
			return fmt.Errorf("%s needs address and value", in.Op)
		}
		mn := ""
		switch in.Width {
		case 32:
			mn = "sw"
		case 16:
			mn = "sh"
		case 8:
			mn = "sb"
		default:
			return fmt.Errorf("RV32 emission: unsupported store width %d", in.Width)
		}
		return e.emitMemStore(mn, in.Args[0], in.Args[1])
	case machine.OpBr:
		if in.Target < 0 || in.Target >= len(e.fn.Blocks) {
			return fmt.Errorf("br bad target b%d", in.Target)
		}
		if in.Target == e.nextBlock {
			return nil // fallthrough
		}
		e.emitf("j %s", blockLabel(e.fn.Name, in.Target))
		return nil
	case machine.OpCondBr:
		if in.True < 0 || in.True >= len(e.fn.Blocks) || in.False < 0 || in.False >= len(e.fn.Blocks) {
			return fmt.Errorf("condbr bad target")
		}
		if len(in.Args) != 1 {
			return fmt.Errorf("condbr needs condition operand")
		}
		if in.True == in.False {
			if in.True != e.nextBlock {
				e.emitf("j %s", blockLabel(e.fn.Name, in.True))
			}
			return nil
		}
		cond, err := e.regOf(in.Args[0])
		if err != nil {
			return fmt.Errorf("condbr condition: %w", err)
		}
		// Branch reversal / fallthrough: if one arm is the next emitted block,
		// branch on the other condition and let layout supply the jump.
		if in.True == e.nextBlock {
			e.emitf("beq %s, zero, %s", regName(cond), blockLabel(e.fn.Name, in.False))
			return nil
		}
		if in.False == e.nextBlock {
			e.emitf("bne %s, zero, %s", regName(cond), blockLabel(e.fn.Name, in.True))
			return nil
		}
		e.emitf("bne %s, zero, %s", regName(cond), blockLabel(e.fn.Name, in.True))
		e.emitf("j %s", blockLabel(e.fn.Name, in.False))
		return nil
	case machine.OpSwitch:
		if len(in.Args) != 1 {
			return fmt.Errorf("switch needs value")
		}
		val, err := e.regOf(in.Args[0])
		if err != nil {
			return err
		}
		for _, c := range in.Cases {
			if c.Dest < 0 || c.Dest >= len(e.fn.Blocks) {
				return fmt.Errorf("switch bad case target b%d", c.Dest)
			}
			if c.Value == 0 {
				e.emitf("beq %s, zero, %s", regName(val), blockLabel(e.fn.Name, c.Dest))
			} else {
				e.emitf("li %s, %d", regName(scratch1), c.Value)
				e.emitf("beq %s, %s, %s", regName(val), regName(scratch1), blockLabel(e.fn.Name, c.Dest))
			}
		}
		if in.Default < 0 || in.Default >= len(e.fn.Blocks) {
			return fmt.Errorf("switch bad default target b%d", in.Default)
		}
		if in.Default != e.nextBlock {
			e.emitf("j %s", blockLabel(e.fn.Name, in.Default))
		}
		return nil
	case machine.OpCall:
		return e.emitCall(in)
	case machine.OpRet:
		before := e.instrs
		err := e.emitEpilogue(in)
		e.epilogueInstrs += e.instrs - before
		return err
	case machine.OpUnreachable:
		e.needTrap = true
		e.emitf("j %s", fmt.Sprintf(".L%s_trap", e.fn.Name))
		return nil
	}
	return fmt.Errorf("RV32 emission: unsupported machine op %s", in.Op)
}

func (e *asmEmitter) emitImmBin(op machine.Op, d, a int, imm int64) error {
	rd, ra := regName(d), regName(a)
	switch op {
	case machine.OpShlImm:
		e.emitf("slli %s, %s, %d", rd, ra, imm&31)
		return nil
	case machine.OpShrImm:
		e.emitf("srli %s, %s, %d", rd, ra, imm&31)
		return nil
	case machine.OpSarImm:
		e.emitf("srai %s, %s, %d", rd, ra, imm&31)
		return nil
	}
	if fitsImm12(imm) {
		mn := map[machine.Op]string{
			machine.OpAddImm: "addi", machine.OpAndImm: "andi", machine.OpOrImm: "ori",
			machine.OpXorImm: "xori", machine.OpSltImm: "slti", machine.OpSltuImm: "sltiu",
		}[op]
		e.emitf("%s %s, %s, %d", mn, rd, ra, imm)
		return nil
	}
	// Materialize the immediate into scratch1 and use the register form.
	e.emitf("li %s, %d", regName(scratch1), imm)
	var mn string
	switch op {
	case machine.OpAddImm:
		mn = "add"
	case machine.OpAndImm:
		mn = "and"
	case machine.OpOrImm:
		mn = "or"
	case machine.OpXorImm:
		mn = "xor"
	case machine.OpSltImm:
		mn = "slt"
	case machine.OpSltuImm:
		mn = "sltu"
	}
	if mn == "" {
		return fmt.Errorf("unsupported immediate op %s", op)
	}
	e.emitf("%s %s, %s, %s", mn, rd, ra, regName(scratch1))
	return nil
}

func emitGlobalData(b *strings.Builder, g *machine.Global, ptrBytes int) error {
	if g == nil || g.External {
		return nil
	}
	if g.Size < 0 {
		return fmt.Errorf("global @%s: negative size", g.Name)
	}
	if !g.Internal {
		fmt.Fprintf(b, "  .globl %s\n", g.Name)
	}
	if g.Align > 1 {
		fmt.Fprintf(b, "  .balign %d\n", g.Align)
	}
	fmt.Fprintf(b, "%s:\n", g.Name)
	size := g.Size
	relByOff := map[int64]machine.Reloc{}
	for _, r := range g.Relocs {
		relByOff[r.Offset] = r
	}
	var off int64
	for off < size {
		if r, ok := relByOff[off]; ok {
			if r.Addend != 0 {
				fmt.Fprintf(b, "  .word %s%+d\n", r.Symbol, r.Addend)
			} else {
				fmt.Fprintf(b, "  .word %s\n", r.Symbol)
			}
			off += int64(ptrBytes)
			continue
		}
		// Find next relocation boundary and emit plain bytes for the segment.
		next := size
		for ro := range relByOff {
			if ro > off && ro < next {
				next = ro
			}
		}
		segLen := next - off
		if len(g.Init) == 0 {
			fmt.Fprintf(b, "  .zero %d\n", segLen)
			off = next
			continue
		}
		end := next
		if end > int64(len(g.Init)) {
			end = int64(len(g.Init))
		}
		emitByteRange(b, g.Init[off:end])
		if end < next {
			fmt.Fprintf(b, "  .zero %d\n", next-end)
		}
		off = next
	}
	return nil
}

func emitByteRange(b *strings.Builder, data []byte) {
	i := 0
	for i < len(data) {
		// Compress runs of zeros.
		if data[i] == 0 {
			j := i
			for j < len(data) && data[j] == 0 {
				j++
			}
			if j-i >= 8 {
				fmt.Fprintf(b, "  .zero %d\n", j-i)
				i = j
				continue
			}
		}
		j := i
		if j < len(data) && data[j] == 0 {
			for j < len(data) && data[j] == 0 {
				j++
			}
		} else {
			for j < len(data) && data[j] != 0 && j-i < 16 {
				j++
			}
		}
		for k := i; k < j; k++ {
			if k > i {
				b.WriteString(",")
			} else {
				b.WriteString("  .byte ")
			}
			fmt.Fprintf(b, "%d", data[k])
		}
		b.WriteString("\n")
		i = j
	}
}

// EmitModule lowers typed core IR? No: it takes a pre-RA RV32 MachineIR module,
// runs register allocation, phi elimination and frame layout, and returns
// GNU-style RV32IM assembly text for the non-external functions and globals.
// The module is mutated by allocation (spill code, removed phis).
// EmitOptions controls RV32 emission behavior.
type EmitOptions struct {
	// Verify selects pre-emission verification. EmitModule defaults to full.
	Verify machine.VerifyLevel
}

// EmitModule emits RV32 assembly with full verification (test/debug default).
func EmitModule(m *machine.Module) (string, error) {
	return EmitModuleWithOptions(m, EmitOptions{Verify: machine.VerifyFull})
}

// EmitModuleWithOptions emits RV32 assembly with an explicit verify level.
// Production callers can use machine.VerifyLight (default CLI) or VerifyOff;
// tests and CI use VerifyFull.
func EmitModuleWithOptions(m *machine.Module, opts EmitOptions) (string, error) {
	text, _, err := emitModule(m, opts, false)
	return text, err
}

// EmitModuleWithStats emits RV32 assembly and returns per-function lowering,
// RA, phi, frame and emitter statistics. It performs the same transform as
// EmitModuleWithOptions; the stats path adds opt-in liveness snapshots.
func EmitModuleWithStats(m *machine.Module, opts EmitOptions) (*EmitResult, error) {
	text, stats, err := emitModule(m, opts, true)
	if err != nil {
		return nil, err
	}
	return &EmitResult{Text: text, Functions: stats}, nil
}

func emitModule(m *machine.Module, opts EmitOptions, collect bool) (string, []FunctionEmitStats, error) {
	if m == nil {
		return "", nil, fmt.Errorf("nil machine module")
	}
	if m.Info != nil && m.Info.WordBits() != 0 && m.Info.WordBits() != 32 {
		return "", nil, fmt.Errorf("RV32 emission requires a 32-bit target (got %s)", m.Info.Name)
	}
	if err := m.VerifyLevel(opts.Verify); err != nil {
		return "", nil, fmt.Errorf("RV32 emission pre-verify: %w", err)
	}
	// RV32 epilogues (save/restore/frame restore/ret) are longer than a branch,
	// so share identical return blocks before allocation. Run this as a
	// separate phase so full verification can check the transformed CFG.
	for _, fn := range m.Functions {
		if fn != nil && !fn.External {
			machine.FoldSharedEpilogues(fn)
		}
	}
	if opts.Verify == machine.VerifyFull {
		if err := m.Verify(); err != nil {
			return "", nil, fmt.Errorf("RV32 emission post-epilogue verify: %w", err)
		}
	}
	neededHelpers := neededRuntimeHelpers(m)
	var out strings.Builder
	wroteData := false
	for _, g := range m.Globals {
		if g == nil || g.External {
			continue
		}
		if !wroteData {
			out.WriteString(".data\n")
			wroteData = true
		}
		if err := emitGlobalData(&out, g, 4); err != nil {
			return "", nil, err
		}
	}
	out.WriteString(".text\n")
	var allStats []FunctionEmitStats
	for _, fn := range m.Functions {
		if fn == nil || fn.External {
			continue
		}
		var fs FunctionEmitStats
		if collect {
			fs = FunctionEmitStats{Name: fn.Name, PreRA: fn.StatsWithPressure()}
		}
		res, err := machine.AllocateRegisters(fn, rv32AllocSpec())
		if err != nil {
			return "", nil, fmt.Errorf("RV32 regalloc @%s: %w", fn.Name, err)
		}
		if collect {
			fs.RA = summarizeRA(res)
			fs.PostRA = fn.Stats()
			fs.SpillStores = fs.PostRA.SpillStores
			fs.SpillReloads = fs.PostRA.SpillLoads
		}
		machine.CleanupSpillSlots(fn)
		if collect {
			fs.PostCleanup = fn.Stats()
			fs.RemainingSpillSlots = fs.PostCleanup.ReferencedSpillSlots
		}
		if opts.Verify == machine.VerifyFull {
			if err := machine.VerifyRA(fn, res, rv32AllocSpec()); err != nil {
				return "", nil, fmt.Errorf("RV32 post-RA verify @%s: %w", fn.Name, err)
			}
		}
		phiStats, err := eliminatePhisWithStats(fn, res.Color)
		if err != nil {
			return "", nil, fmt.Errorf("RV32 phi elimination @%s: %w", fn.Name, err)
		}
		if collect {
			fs.Phi = phiStats
			fs.PostPhi = fn.Stats()
		}
		fr, err := layoutFrame(fn, res.Color)
		if err != nil {
			return "", nil, err
		}
		if opts.Verify == machine.VerifyFull {
			if err := VerifyPostRA(fn, res, fr); err != nil {
				return "", nil, fmt.Errorf("RV32 post-frame verify @%s: %w", fn.Name, err)
			}
		}
		fn.Unwind = rvUnwindInfo(fr)
		if err := fn.Unwind.Validate(); err != nil {
			return "", nil, fmt.Errorf("RV32 unwind metadata @%s: %w", fn.Name, err)
		}
		e := &asmEmitter{m: m, fn: fn, color: res.Color, frame: fr}
		if !fn.Internal {
			fmt.Fprintf(&e.b, "  .globl %s\n", fn.Name)
		}
		fmt.Fprintf(&e.b, "  .type %s, @function\n", fn.Name)
		fmt.Fprintf(&e.b, "%s:\n", fn.Name)
		beforePrologue := e.instrs
		if err := e.emitPrologue(fn, res.ParamColors); err != nil {
			return "", nil, fmt.Errorf("RV32 emit @%s: %w", fn.Name, err)
		}
		prologueInstrs := e.instrs - beforePrologue
		nextNonNil := func(idx int) int {
			for j := idx + 1; j < len(fn.Blocks); j++ {
				if fn.Blocks[j] != nil {
					return j
				}
			}
			return -1
		}
		for bi, b := range fn.Blocks {
			if b == nil {
				continue
			}
			e.nextBlock = nextNonNil(bi)
			fmt.Fprintf(&e.b, "%s:\n", blockLabel(fn.Name, bi))
			for _, in := range b.Instrs {
				if err := e.emitInstr(in); err != nil {
					return "", nil, fmt.Errorf("RV32 emit @%s b%d: %w", fn.Name, bi, err)
				}
			}
		}
		if e.needTrap {
			fmt.Fprintf(&e.b, ".L%s_trap:\n  j .L%s_trap\n", fn.Name, fn.Name)
		}
		fmt.Fprintf(&e.b, "  .size %s, .-%s\n", fn.Name, fn.Name)
		text := e.b.String()
		out.WriteString(text)
		if collect {
			fs.Frame = fr.stats()
			fs.PrologueInstrs = prologueInstrs
			fs.EpilogueInstrs = e.epilogueInstrs
			fs.AsmInstrs = e.instrs
			fs.AsmTextBytes = len(text)
			allStats = append(allStats, fs)
		}
	}
	if neededHelpers["__goc_udivdi3"] || neededHelpers["__goc_uremdi3"] {
		out.WriteString(rv32UDivAsm)
	}
	needSoftFloat := false
	for name := range neededHelpers {
		if isSoftFloatHelper(name) {
			needSoftFloat = true
			break
		}
	}
	if needSoftFloat && !moduleDefinesSoftFloatHelper(m) {
		out.WriteString(softFloatRuntimeAsm)
	}
	return out.String(), allStats, nil
}
