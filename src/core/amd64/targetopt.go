package amd64

import "goc/core/machine"

// x64TargetOpt runs target-local MIR rewrites before RA: fold constant
// address offsets and symbol addresses into memory operands, and fold
// single-use immediate materialisations into compare operands. It only uses
// target-independent MIR fields (Operand.Offset/Sym/Imm) and the target-private
// OpX64Lea, so the shared MIR stays free of x64 addressing forms.
func x64TargetOpt(fn *machine.Function) int {
	if fn == nil {
		return 0
	}
	total := 0
	for round := 0; round < 8; round++ {
		changed := 0
		changed += x64FoldAddressImm(fn)
		changed += x64FoldAddressSym(fn)
		changed += x64FoldLeaIntoMem(fn)
		changed += x64FoldCompareImm(fn)
		changed += x64FoldCmpSelect(fn)
		changed += x64FoldMulImm(fn)
		changed += x64FoldAddImmMask(fn)
		changed += x64FoldStoreImm(fn)
		changed += x64FoldLoadMul(fn)
		changed += x64FoldLoadCmpBranch(fn)
		changed += x64FoldRedundantExtend(fn)
		changed += x64FoldShlAdd(fn)
		changed += x64FoldCompareChain(fn)
		total += changed
		if changed == 0 {
			break
		}
	}
	total += x64DropUnusedSignExtend(fn)
	return total
}

// x64FoldTailCalls turns a zero-argument wrapper function whose entire body is
// `result = call callee(); ret result` into OpX64TailCall (a direct jmp to the
// internal callee). The callee inherits the caller's return address and stack
// alignment, so the wrapper needs no frame, call, or epilogue. Only internal
// callees known in the module are considered.
func x64TailCallArgOK(a machine.Operand) bool {
	switch a.Kind {
	case machine.OpndReg, machine.OpndPhys, machine.OpndImm, machine.OpndSym:
		return true
	}
	return false
}

func x64FoldTailCalls(fn *machine.Function, internal map[string]bool) int {
	if fn == nil || fn.External || fn.Variadic || fn.RetWords > 1 || len(fn.Params) != 0 {
		return 0
	}
	var only *machine.Block
	onlyIdx := -1
	for i, b := range fn.Blocks {
		if b == nil {
			continue
		}
		if only != nil {
			return 0
		}
		only, onlyIdx = b, i
	}
	if only == nil || len(only.Instrs) < 2 {
		return 0
	}
	n := len(only.Instrs)
	call, ret := only.Instrs[n-2], only.Instrs[n-1]
	if call == nil || ret == nil || call.Op != machine.OpCall || call.Indirect || call.Callee == "" ||
		call.Dst < 0 || call.HasPhysDst || call.HasDstHi || len(call.Args) > 4 {
		return 0
	}
	for _, a := range call.Args {
		if !x64TailCallArgOK(a) {
			return 0
		}
	}
	if call.Callee == fn.Name || !internal[call.Callee] {
		return 0
	}
	if ret.Op != machine.OpRet || len(ret.Args) != 1 || ret.Args[0].Kind != machine.OpndReg ||
		ret.Args[0].Reg != call.Dst || ret.Args[0].Offset != 0 {
		return 0
	}
	// Any instructions before the call must be simple straight-line setup
	// that does not require a stack frame or prior call/ABI side effects.
	seen := map[int]bool{}
	for _, in := range only.Instrs[:n-2] {
		if in == nil {
			return 0
		}
		if in.IsTerminator() {
			return 0
		}
		switch in.Op {
		case machine.OpCall, machine.OpAlloca, machine.OpVaStart, machine.OpPhi, OpX64InlineAsm, OpX64TailCall:
			return 0
		}
		if in.Dst >= 0 && !in.HasPhysDst {
			seen[in.Dst] = true
		}
		for _, a := range in.Args {
			if a.Kind == machine.OpndReg {
				seen[a.Reg] = true
			}
		}
	}
	for _, a := range call.Args {
		if a.Kind == machine.OpndReg {
			seen[a.Reg] = true
		}
	}
	if len(seen) > 4 || len(fn.VRegs) > 5 {
		return 0
	}
	// Target-specific terminators use Target >= 0 to carry the terminator
	// shape required by the shared verifier/CFG; point it at the block itself.
	tail := &machine.Instr{
		Op: OpX64TailCall, Dst: -1, Slot: -1, Target: onlyIdx, True: -1, False: -1, Default: -1,
		Callee: call.Callee, Loc: call.Loc,
	}
	if len(call.Args) > 0 {
		tail.Args = append([]machine.Operand(nil), call.Args...)
	}
	kept := append([]*machine.Instr(nil), only.Instrs[:n-2]...)
	only.Instrs = append(kept, tail)
	return 1
}

// x64TailCallAliasTarget returns the callee of a function whose entire body
// was folded to a single OpX64TailCall, or "" for any other function.
func x64TailCallAliasTarget(fn *machine.Function) string {
	if fn == nil || fn.External || fn.Variadic || fn.RetWords > 1 || len(fn.Params) != 0 {
		return ""
	}
	var only *machine.Block
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		if only != nil {
			return ""
		}
		only = b
	}
	if only == nil || len(only.Instrs) != 1 {
		return ""
	}
	in := only.Instrs[0]
	if in == nil || in.Op != OpX64TailCall || in.Callee == "" || len(in.Args) != 0 {
		return ""
	}
	return in.Callee
}

// x64SignExtendProducer reports whether the emitter canonicalizes this op's
// 32-bit result by consulting its destination vreg's Signed flag. Only these
// producers can drop the trailing movsxd by marking the result unsigned when
// every consumer only needs the low 32 bits.
func x64SignExtendProducer(op machine.Op) bool {
	switch op {
	case machine.OpAdd, machine.OpSub, machine.OpMul, machine.OpAnd, machine.OpOr, machine.OpXor,
		machine.OpAddImm, machine.OpAndImm, machine.OpOrImm, machine.OpXorImm,
		machine.OpShl, machine.OpShr, machine.OpSar,
		machine.OpShlImm, machine.OpShrImm, machine.OpSarImm, OpX64MulMem:
		return true
	}
	return false
}

func x64InstrResultBits(fn *machine.Function, in *machine.Instr) int {
	if fn == nil || in == nil || in.Dst < 0 || in.Dst >= len(fn.VRegs) || fn.VRegs[in.Dst] == nil {
		return 64
	}
	b := fn.VRegs[in.Dst].Bits
	if b <= 0 {
		return 64
	}
	return b
}

// x64UseReadsLow32Only reports whether the use of operand arg only consumes
// the low 32 bits (or narrower) of a signed i32 value. 32-bit ALU ops and
// compares, narrow stores and low-byte/word masks are insensitive to the
// upper half of the register, so the producer's sign-extension is dead.
func x64UseReadsLow32Only(fn *machine.Function, in *machine.Instr, arg int) bool {
	if in == nil {
		return false
	}
	switch in.Op {
	case machine.OpStore:
		return arg == 1 && in.Width > 0 && in.Width <= 32
	case machine.OpCmp:
		return in.Width > 0 && in.Width <= 32
	case OpX64CmpJcc:
		return in.Width > 0 && in.Width <= 32
	case OpX64CmpLoadJcc:
		return arg == 0 && in.Width > 0 && in.Width <= 32
	case OpX64CmpSelect:
		return (arg == 0 || arg == 1) && in.Width > 0 && in.Width <= 32
	case machine.OpAdd, machine.OpSub, machine.OpMul, machine.OpAnd, machine.OpOr, machine.OpXor:
		return x64InstrResultBits(fn, in) <= 32
	case machine.OpAddImm, machine.OpAndImm, machine.OpOrImm, machine.OpXorImm,
		machine.OpShl, machine.OpShr, machine.OpSar,
		machine.OpShlImm, machine.OpShrImm, machine.OpSarImm:
		return arg == 0 && x64InstrResultBits(fn, in) <= 32
	case OpX64MulMem:
		return arg == 0 && x64InstrResultBits(fn, in) <= 32
	case OpX64AddImmMask8:
		return arg == 0 && x64InstrResultBits(fn, in) <= 32
	case machine.OpCall, OpX64TailCall:
		// Scalar <=32-bit call arguments are passed in the low bits of the
		// ABI register/stack slot; upper bits are unspecified by the ABI and
		// our callee prologues normalize incoming narrow parameters.
		if arg < 0 || arg >= len(in.Args) {
			return false
		}
		a := in.Args[arg]
		if a.Kind != machine.OpndReg || a.Reg < 0 || a.Reg >= len(fn.VRegs) || fn.VRegs[a.Reg] == nil {
			return false
		}
		vr := fn.VRegs[a.Reg]
		return vr.Class == machine.GPR64 && vr.Bits > 0 && vr.Bits <= 32
	}
	return false
}

// x64DropUnusedSignExtend clears Signed on 32-bit producer vregs whose every
// use only reads the low 32 bits. This avoids emitting a canonicalizing movsxd
// that a following 32-bit operation or narrow store immediately ignores.
func x64DropUnusedSignExtend(fn *machine.Function) int {
	if fn == nil {
		return 0
	}
	type use struct {
		in  *machine.Instr
		arg int
		phi bool
	}
	defs := map[int]*machine.Instr{}
	uses := map[int][]use{}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			if in.Dst >= 0 && !in.HasPhysDst {
				defs[in.Dst] = in
			}
			for ai, a := range in.Args {
				if a.Kind == machine.OpndReg {
					uses[a.Reg] = append(uses[a.Reg], use{in: in, arg: ai})
				}
			}
			for _, inc := range in.Phi {
				if inc.Value.Kind == machine.OpndReg {
					uses[inc.Value.Reg] = append(uses[inc.Value.Reg], use{in: in, phi: true})
				}
			}
		}
	}
	// Mark values whose uses only consume the low 32 bits. Copies and phis
	// propagate the requirement to their sources, so loop counters that are
	// only used by 32-bit compares/updates also lose their movsxd.
	low32 := map[int]bool{}
	for changed := true; changed; {
		changed = false
		for v, list := range uses {
			if low32[v] || len(list) == 0 {
				continue
			}
			ok := true
			for _, u := range list {
				propagate := false
				switch {
				case u.phi:
					propagate = true
				case u.in != nil && u.in.Op == machine.OpMv && u.arg == 0:
					propagate = true
				case u.in != nil && u.in.Op == machine.OpSelect && u.arg > 0:
					propagate = true
				case u.in != nil && u.in.Op == OpX64CmpSelect && u.arg >= 2:
					propagate = true
				case u.in != nil && u.in.Op == machine.OpSelect && u.arg == 0:
					// A condition only tests zero/nonzero; zero- vs sign-
					// extension of the low 32 bits both preserve that.
					continue
				}
				if propagate {
					if u.in == nil || u.in.Dst < 0 || !low32[u.in.Dst] {
						ok = false
						break
					}
					continue
				}
				if !x64UseReadsLow32Only(fn, u.in, u.arg) {
					ok = false
					break
				}
			}
			if ok {
				low32[v] = true
				changed = true
			}
		}
	}
	changes := 0
	for v, def := range defs {
		if v < 0 || v >= len(fn.VRegs) || fn.VRegs[v] == nil {
			continue
		}
		vr := fn.VRegs[v]
		if !low32[v] {
			continue
		}
		// A signed 32-bit load only differs from a zero-extended load in its
		// upper 32 bits; if every consumer only reads the low 32 bits, a plain
		// 32-bit mov (zero-extending) is sufficient and shorter. Narrower
		// signed loads are excluded because sign extension also changes the
		// low 32-bit value pattern.
		if def.Op == machine.OpLoad {
			if def.Width == 32 && def.Signed {
				def.Signed = false
				vr.Signed = false
				changes++
			}
			continue
		}
		if vr.Bits != 32 || !vr.Signed || !x64SignExtendProducer(def.Op) {
			continue
		}
		vr.Signed = false
		changes++
	}
	return changes
}

type x64UseSite struct {
	bi, ii, arg int
	phi         bool
}

// x64UseInfo counts every vreg use (operands and phi incoming values) and
// records the unique use site for vregs used exactly once.
func x64UseInfo(fn *machine.Function) (map[int]int, map[int]x64UseSite) {
	uses := map[int]int{}
	single := map[int]x64UseSite{}
	note := func(reg int, site x64UseSite) {
		if reg < 0 {
			return
		}
		uses[reg]++
		if uses[reg] == 1 {
			single[reg] = site
		} else {
			delete(single, reg)
		}
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for ii, in := range b.Instrs {
			if in == nil {
				continue
			}
			for ai, a := range in.Args {
				if a.Kind == machine.OpndReg {
					note(a.Reg, x64UseSite{bi: bi, ii: ii, arg: ai})
				}
			}
			for _, inc := range in.Phi {
				if inc.Value.Kind == machine.OpndReg {
					note(inc.Value.Reg, x64UseSite{bi: bi, ii: ii, phi: true})
				}
			}
		}
	}
	return uses, single
}

func x64RemoveInstrs(fn *machine.Function, removed map[*machine.Instr]bool) {
	if len(removed) == 0 {
		return
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		kept := b.Instrs[:0]
		for _, in := range b.Instrs {
			if in != nil && removed[in] {
				continue
			}
			kept = append(kept, in)
		}
		b.Instrs = kept
	}
}

func x64MemUse(fn *machine.Function, site x64UseSite, dst int, removed map[*machine.Instr]bool) (*machine.Instr, bool) {
	if site.phi || site.arg != 0 || site.bi < 0 || site.bi >= len(fn.Blocks) {
		return nil, false
	}
	b := fn.Blocks[site.bi]
	if b == nil || site.ii < 0 || site.ii >= len(b.Instrs) {
		return nil, false
	}
	use := b.Instrs[site.ii]
	if use == nil || removed[use] {
		return nil, false
	}
	if use.Op != machine.OpLoad && use.Op != machine.OpStore {
		return nil, false
	}
	if len(use.Args) == 0 {
		return nil, false
	}
	addr := use.Args[0]
	if addr.Kind != machine.OpndReg || addr.Reg != dst {
		return nil, false
	}
	return use, true
}

// x64FoldAddressImm folds `dst = addimm base, imm` into the sole load/store
// address use of dst as a base+disp operand.
func x64FoldAddressImm(fn *machine.Function) int {
	uses, single := x64UseInfo(fn)
	removed := map[*machine.Instr]bool{}
	changes := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != machine.OpAddImm || in.Dst < 0 || len(in.Args) != 2 {
				continue
			}
			if in.Args[0].Kind != machine.OpndReg || in.Args[1].Kind != machine.OpndImm {
				continue
			}
			dst := in.Dst
			if uses[dst] != 1 {
				continue
			}
			site, ok := single[dst]
			if !ok {
				continue
			}
			use, ok := x64MemUse(fn, site, dst, removed)
			if !ok {
				continue
			}
			base := in.Args[0]
			off := base.Offset + in.Args[1].Imm + use.Args[0].Offset
			if !fitsImm32(off) {
				continue
			}
			base.Offset = off
			use.Args[0] = base
			removed[in] = true
			changes++
		}
	}
	x64RemoveInstrs(fn, removed)
	return changes
}

// x64FoldAddressSym folds `dst = la sym` into the sole load/store address use
// as a RIP-relative memory operand.
func x64FoldAddressSym(fn *machine.Function) int {
	uses, single := x64UseInfo(fn)
	removed := map[*machine.Instr]bool{}
	changes := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != machine.OpLa || in.Dst < 0 || len(in.Args) != 1 ||
				in.Args[0].Kind != machine.OpndSym {
				continue
			}
			dst := in.Dst
			if uses[dst] != 1 {
				continue
			}
			site, ok := single[dst]
			if !ok {
				continue
			}
			use, ok := x64MemUse(fn, site, dst, removed)
			if !ok {
				continue
			}
			sym := in.Args[0]
			off := sym.Offset + use.Args[0].Offset
			if !fitsImm32(off) {
				continue
			}
			sym.Offset = off
			use.Args[0] = sym
			removed[in] = true
			changes++
		}
	}
	x64RemoveInstrs(fn, removed)
	return changes
}

// x64FoldLeaIntoMem folds a single-use OpX64Lea into the load/store that
// consumes its result, exposing the same address operand to memOperand.
func x64FoldLeaIntoMem(fn *machine.Function) int {
	uses, single := x64UseInfo(fn)
	removed := map[*machine.Instr]bool{}
	changes := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != OpX64Lea || in.Dst < 0 || len(in.Args) != 1 {
				continue
			}
			dst := in.Dst
			if uses[dst] != 1 {
				continue
			}
			site, ok := single[dst]
			if !ok {
				continue
			}
			use, ok := x64MemUse(fn, site, dst, removed)
			if !ok {
				continue
			}
			addr := in.Args[0]
			if addr.Kind == machine.OpndReg && addr.Reg == dst && addr.Offset == 0 {
				continue
			}
			off := addr.Offset + use.Args[0].Offset
			if !fitsImm32(off) {
				continue
			}
			addr.Offset = off
			use.Args[0] = addr
			removed[in] = true
			changes++
		}
	}
	x64RemoveInstrs(fn, removed)
	return changes
}

// x64FoldCmpSelect fuses an adjacent single-use comparison and OpSelect into
// OpX64CmpSelect, emitted as cmp + mov/cmovcc without materialising a 0/1
// condition or branching.
func x64FoldCmpSelect(fn *machine.Function) int {
	uses, _ := x64UseInfo(fn)
	changes := 0
	for _, b := range fn.Blocks {
		if b == nil || len(b.Instrs) < 2 {
			continue
		}
		out := make([]*machine.Instr, 0, len(b.Instrs))
		for i := 0; i < len(b.Instrs); {
			in := b.Instrs[i]
			if i+1 < len(b.Instrs) && in != nil && in.Op == machine.OpCmp && in.Dst >= 0 &&
				len(in.Args) == 2 && uses[in.Dst] == 1 {
				sel := b.Instrs[i+1]
				if sel != nil && sel.Op == machine.OpSelect && sel.Dst >= 0 && len(sel.Args) == 3 &&
					sel.Args[0].Kind == machine.OpndReg && sel.Args[0].Reg == in.Dst &&
					sel.Args[0].Offset == 0 && sel.Dst < len(fn.VRegs) && fn.VRegs[sel.Dst] != nil &&
					fn.VRegs[sel.Dst].Class == machine.GPR64 &&
					x64SelectGPROperand(sel.Args[1]) && x64SelectGPROperand(sel.Args[2]) {
					okClasses := true
					for _, op := range []machine.Operand{in.Args[0], in.Args[1], sel.Args[1], sel.Args[2]} {
						if op.Kind != machine.OpndReg {
							continue
						}
						if op.Reg < 0 || op.Reg >= len(fn.VRegs) || fn.VRegs[op.Reg] == nil ||
							fn.VRegs[op.Reg].Class != machine.GPR64 {
							okClasses = false
							break
						}
					}
					if okClasses {
						ns := &machine.Instr{
							Op: OpX64CmpSelect, Dst: sel.Dst, Cond: in.Cond, Width: in.Width,
							Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
							Args: []machine.Operand{in.Args[0], in.Args[1], sel.Args[1], sel.Args[2]},
							Loc:  in.Loc,
						}
						if !ns.Loc.IsValid() {
							ns.Loc = sel.Loc
						}
						out = append(out, ns)
						changes++
						i += 2
						continue
					}
				}
			}
			out = append(out, in)
			i++
		}
		b.Instrs = out
	}
	return changes
}

func x64SwapCond(c machine.Cond) (machine.Cond, bool) {
	switch c {
	case machine.CondEq:
		return machine.CondEq, true
	case machine.CondNe:
		return machine.CondNe, true
	case machine.CondLt:
		return machine.CondGt, true
	case machine.CondLe:
		return machine.CondGe, true
	case machine.CondGt:
		return machine.CondLt, true
	case machine.CondGe:
		return machine.CondLe, true
	case machine.CondLtu:
		return machine.CondGtu, true
	case machine.CondLeu:
		return machine.CondGeu, true
	case machine.CondGtu:
		return machine.CondLtu, true
	case machine.CondGeu:
		return machine.CondLeu, true
	}
	return 0, false
}

// x64FoldLoadMulBarrier reports whether an instruction between a load and its
// consuming multiply may write memory, alter the stack, or otherwise prevent
// moving the memory read into the multiply. Pure reads and register-only work
// can be crossed safely.
func x64FoldLoadMulBarrier(in *machine.Instr) bool {
	if in == nil {
		return false
	}
	switch in.Op {
	case machine.OpStore, machine.OpCall, machine.OpVaStart, machine.OpAlloca,
		machine.OpBr, machine.OpCondBr, machine.OpSwitch, machine.OpRet,
		machine.OpUnreachable, OpX64CmpJcc, OpX64Jcc, OpX64BitTestBranch,
		OpX64CmpLoadJcc, OpX64TailCall, OpX64InlineAsm:
		return true
	}
	if in.Op.IsTargetSpecific() {
		switch in.Op {
		case OpX64Lea, OpX64LeaIdx, OpX64CmpSelect, OpX64MulMem, OpX64AddImmMask8:
			return false
		}
		return true
	}
	return false
}

// x64FoldLoadMul folds a single-use 32-bit load feeding a 32-bit multiply into
// OpX64MulMem, emitted as a two-address `imul dst, dword [addr]`. The low 32
// bits of a multiply depend only on the low 32 bits of each operand, so the
// load's sign/zero extension is irrelevant. This removes the load instruction
// and shortens the live range of the loaded value.
func x64FoldLoadMul(fn *machine.Function) int {
	uses, single := x64UseInfo(fn)
	defOp := map[int]machine.Op{}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && in.Dst >= 0 && !in.HasPhysDst {
				defOp[in.Dst] = in.Op
			}
		}
	}
	removed := map[*machine.Instr]bool{}
	changes := 0
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for ii, ld := range b.Instrs {
			if ld == nil || ld.Op != machine.OpLoad || ld.Dst < 0 || ld.Width != 32 ||
				len(ld.Args) != 1 || removed[ld] || uses[ld.Dst] != 1 {
				continue
			}
			site, ok := single[ld.Dst]
			if !ok || site.phi || site.bi != bi || site.ii <= ii || site.ii >= len(b.Instrs) {
				continue
			}
			mul := b.Instrs[site.ii]
			if mul == nil || mul.Op != machine.OpMul || mul.Dst < 0 || removed[mul] || len(mul.Args) != 2 {
				continue
			}
			if site.arg < 0 || site.arg > 1 {
				continue
			}
			if mul.Dst >= len(fn.VRegs) || fn.VRegs[mul.Dst] == nil {
				continue
			}
			bits := fn.VRegs[mul.Dst].Bits
			if bits <= 0 {
				bits = 64
			}
			if bits > 32 {
				continue
			}
			other := mul.Args[1-site.arg]
			if other.Kind != machine.OpndReg && other.Kind != machine.OpndPhys {
				continue
			}
			if other.Offset != 0 {
				continue
			}
			if other.Kind == machine.OpndReg && defOp[other.Reg] == machine.OpLoad && uses[other.Reg] == 1 {
				continue
			}
			addr := ld.Args[0]
			switch addr.Kind {
			case machine.OpndPhys, machine.OpndReg, machine.OpndSlot, machine.OpndSym:
			default:
				continue
			}
			barrier := false
			for k := ii + 1; k < site.ii; k++ {
				if x64FoldLoadMulBarrier(b.Instrs[k]) {
					barrier = true
					break
				}
			}
			if barrier {
				continue
			}
			nm := *mul
			nm.Op = OpX64MulMem
			nm.Args = []machine.Operand{other, addr}
			b.Instrs[site.ii] = &nm
			removed[ld] = true
			changes++
		}
	}
	if len(removed) > 0 {
		x64RemoveInstrs(fn, removed)
	}
	return changes
}

// x64FoldLoadCmpBranch folds the adjacent tail pattern
//
//	v = load.w addr
//	c = cmp cond v, other
//	condbr c, T, F
//
// into OpX64CmpLoadJcc (cmp other, [addr]; jcc T/F), when v and c are
// single-use and load width equals compare width (32 or 64). If the load is
// the left compare operand, the condition is mirrored so the register stays
// the LHS of x86 cmp and the memory operand is the RHS.
func x64FoldLoadCmpBranch(fn *machine.Function) int {
	uses, _ := x64UseInfo(fn)
	changes := 0
	for bi := 0; bi < len(fn.Blocks); bi++ {
		b := fn.Blocks[bi]
		if b == nil || len(b.Instrs) < 3 {
			continue
		}
		n := len(b.Instrs)
		ld, cmp, br := b.Instrs[n-3], b.Instrs[n-2], b.Instrs[n-1]
		if ld == nil || cmp == nil || br == nil {
			continue
		}
		if ld.Op != machine.OpLoad || ld.Dst < 0 || (ld.Width != 32 && ld.Width != 64) {
			continue
		}
		if len(ld.Args) != 1 {
			continue
		}
		addr := ld.Args[0]
		switch addr.Kind {
		case machine.OpndPhys, machine.OpndReg, machine.OpndSlot, machine.OpndSym:
		default:
			continue
		}
		if cmp.Op != machine.OpCmp || cmp.Dst < 0 || len(cmp.Args) != 2 || cmp.Width != ld.Width {
			continue
		}
		if br.Op != machine.OpCondBr || len(br.Args) != 1 || br.Args[0].Kind != machine.OpndReg ||
			br.Args[0].Reg != cmp.Dst || br.Args[0].Offset != 0 {
			continue
		}
		if uses[ld.Dst] != 1 || uses[cmp.Dst] != 1 {
			continue
		}
		var other machine.Operand
		swapped := false
		if cmp.Args[0].Kind == machine.OpndReg && cmp.Args[0].Reg == ld.Dst && cmp.Args[0].Offset == 0 {
			other = cmp.Args[1]
			swapped = true
		} else if cmp.Args[1].Kind == machine.OpndReg && cmp.Args[1].Reg == ld.Dst && cmp.Args[1].Offset == 0 {
			other = cmp.Args[0]
			swapped = false
		} else {
			continue
		}
		if other.Kind == machine.OpndReg {
			if other.Offset != 0 || other.Reg < 0 || other.Reg >= len(fn.VRegs) ||
				fn.VRegs[other.Reg] == nil || fn.VRegs[other.Reg].Class != machine.GPR64 {
				continue
			}
		} else if other.Kind != machine.OpndPhys {
			continue
		}
		cond := cmp.Cond
		if swapped {
			var ok bool
			cond, ok = x64SwapCond(cond)
			if !ok {
				continue
			}
		}
		nb := &machine.Instr{
			Op: OpX64CmpLoadJcc, Dst: -1, Cond: cond, Width: ld.Width,
			Slot: -1, Target: -1, True: br.True, False: br.False, Default: -1,
			Args: []machine.Operand{other, addr}, Loc: br.Loc,
		}
		if !nb.Loc.IsValid() {
			nb.Loc = cmp.Loc
		}
		b.Instrs = append(b.Instrs[:n-3], nb)
		changes++
	}
	return changes
}

// x64FoldMulImm folds a single-use `li reg, imm` into an OpMul operand so the
// emitter can use x86 three-operand imul dst, src, imm32. 32-bit results accept
// the low imm32 bits; 64-bit results require the immediate to fit signed imm32
// (x86 sign-extends it).
func x64FoldMulImm(fn *machine.Function) int {
	uses, single := x64UseInfo(fn)
	removed := map[*machine.Instr]bool{}
	changes := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != machine.OpLi || in.Dst < 0 || len(in.Args) != 1 ||
				in.Args[0].Kind != machine.OpndImm {
				continue
			}
			dst := in.Dst
			if uses[dst] != 1 {
				continue
			}
			site, ok := single[dst]
			if !ok || site.phi || (site.arg != 0 && site.arg != 1) ||
				site.bi < 0 || site.bi >= len(fn.Blocks) {
				continue
			}
			ub := fn.Blocks[site.bi]
			if ub == nil || site.ii < 0 || site.ii >= len(ub.Instrs) {
				continue
			}
			use := ub.Instrs[site.ii]
			if use == nil || removed[use] || use.Op != machine.OpMul || len(use.Args) != 2 || use.Dst < 0 {
				continue
			}
			arg := use.Args[site.arg]
			if arg.Kind != machine.OpndReg || arg.Reg != dst || arg.Offset != 0 {
				continue
			}
			other := use.Args[1-site.arg]
			if other.Kind != machine.OpndReg && other.Kind != machine.OpndPhys {
				continue
			}
			imm := in.Args[0].Imm
			bits := 64
			if use.Dst >= 0 && use.Dst < len(fn.VRegs) && fn.VRegs[use.Dst] != nil &&
				fn.VRegs[use.Dst].Bits > 0 {
				bits = fn.VRegs[use.Dst].Bits
			}
			if bits <= 32 {
				imm = int64(int32(imm))
			} else if !fitsImm32(imm) {
				continue
			}
			use.Args[site.arg] = machine.Imm(imm)
			removed[in] = true
			changes++
		}
	}
	x64RemoveInstrs(fn, removed)
	return changes
}

// x64FoldAddImmMask fuses the adjacent pattern
//
//	v = addimm x, imm8
//	w = andimm v, 255
//
// into OpX64AddImmMask8. The emitter can then use a byte add in place (when
// dst aliases x) followed by movzx, avoiding the larger 32-bit lea encoding.
func x64FoldAddImmMask(fn *machine.Function) int {
	uses, single := x64UseInfo(fn)
	changes := 0
	for bi, b := range fn.Blocks {
		if b == nil || len(b.Instrs) < 2 {
			continue
		}
		out := make([]*machine.Instr, 0, len(b.Instrs))
		for i := 0; i < len(b.Instrs); {
			p := b.Instrs[i]
			if i+1 < len(b.Instrs) && p != nil && p.Op == machine.OpAddImm && p.Dst >= 0 &&
				len(p.Args) == 2 && p.Args[0].Kind == machine.OpndReg && p.Args[1].Kind == machine.OpndImm {
				imm := p.Args[1].Imm
				use, ok := single[p.Dst]
				if imm >= -128 && imm <= 127 && uses[p.Dst] == 1 && ok && !use.phi &&
					use.bi == bi && use.ii == i+1 && use.arg == 0 {
					c := b.Instrs[i+1]
					if c != nil && c.Op == machine.OpAndImm && c.Dst >= 0 && len(c.Args) == 2 &&
						c.Args[0].Kind == machine.OpndReg && c.Args[0].Reg == p.Dst &&
						c.Args[0].Offset == 0 && c.Args[1].Kind == machine.OpndImm && c.Args[1].Imm == 255 {
						nc := *c
						nc.Op = OpX64AddImmMask8
						nc.Args = []machine.Operand{p.Args[0], p.Args[1]}
						if !nc.Loc.IsValid() {
							nc.Loc = p.Loc
						}
						out = append(out, &nc)
						changes++
						i += 2
						continue
					}
				}
			}
			if p != nil {
				out = append(out, p)
			}
			i++
		}
		b.Instrs = out
	}
	return changes
}

// x64FoldStoreImm folds a single-use `li reg, imm` into the value operand of
// an OpStore. The emitter can then use x86 `mov [mem], imm` directly. 8/16/32
// bit stores take the low bits of imm; 64-bit immediate stores require imm32
// because x86 sign-extends the immediate to 64 bits.
func x64FoldStoreImm(fn *machine.Function) int {
	uses, single := x64UseInfo(fn)
	removed := map[*machine.Instr]bool{}
	changes := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != machine.OpLi || in.Dst < 0 || len(in.Args) != 1 ||
				in.Args[0].Kind != machine.OpndImm {
				continue
			}
			dst := in.Dst
			if uses[dst] != 1 {
				continue
			}
			site, ok := single[dst]
			if !ok || site.phi || site.arg != 1 || site.bi < 0 || site.bi >= len(fn.Blocks) {
				continue
			}
			ub := fn.Blocks[site.bi]
			if ub == nil || site.ii < 0 || site.ii >= len(ub.Instrs) {
				continue
			}
			use := ub.Instrs[site.ii]
			if use == nil || removed[use] || use.Op != machine.OpStore || len(use.Args) != 2 ||
				use.Args[1].Kind != machine.OpndReg || use.Args[1].Reg != dst || use.Args[1].Offset != 0 {
				continue
			}
			imm := in.Args[0].Imm
			switch use.Width {
			case 8:
				imm = int64(int8(imm))
			case 16:
				imm = int64(int16(imm))
			case 32:
				imm = int64(int32(imm))
			case 64:
				if !fitsImm32(imm) {
					continue
				}
			default:
				continue
			}
			use.Args[1] = machine.Imm(imm)
			removed[in] = true
			changes++
		}
	}
	x64RemoveInstrs(fn, removed)
	return changes
}

// x64Canonical32 marks 32-bit GPR vregs whose physical register already holds
// the canonical 64-bit sign/zero extension required by the emitter's 32-bit
// value invariant (signed values sign-extended, unsigned values zero-extended).
func x64Canonical32(fn *machine.Function) []bool {
	canon := make([]bool, len(fn.VRegs))
	v32 := func(id int) (*machine.VReg, bool) {
		if id < 0 || id >= len(fn.VRegs) || fn.VRegs[id] == nil {
			return nil, false
		}
		v := fn.VRegs[id]
		return v, v.Class == machine.GPR64 && v.Bits == 32
	}
	for _, p := range fn.Params {
		if _, ok := v32(p); ok {
			canon[p] = true
		}
	}
	mark := func(id int) bool {
		if _, ok := v32(id); !ok || canon[id] {
			return false
		}
		canon[id] = true
		return true
	}
	for round := 0; round < 16; round++ {
		changed := false
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			for _, in := range b.Instrs {
				if in == nil || in.Dst < 0 {
					continue
				}
				switch in.Op {
				case machine.OpAdd, machine.OpSub, machine.OpMul,
					machine.OpAnd, machine.OpOr, machine.OpXor,
					machine.OpShl, machine.OpShr, machine.OpSar,
					machine.OpAddImm, machine.OpAndImm, machine.OpOrImm, machine.OpXorImm,
					machine.OpShlImm, machine.OpShrImm, machine.OpSarImm,
					machine.OpTrunc, machine.OpLoad, OpX64LeaIdx:
					if mark(in.Dst) {
						changed = true
					}
				case machine.OpLi:
					v, ok := v32(in.Dst)
					if !ok || canon[in.Dst] || len(in.Args) != 1 || in.Args[0].Kind != machine.OpndImm {
						continue
					}
					imm := in.Args[0].Imm
					good := false
					if v.Signed {
						good = int64(int32(imm)) == imm
					} else {
						good = imm >= 0 && imm <= 0xffffffff
					}
					if good && mark(in.Dst) {
						changed = true
					}
				case machine.OpMv:
					if _, ok := v32(in.Dst); !ok || len(in.Args) != 1 || in.Args[0].Kind != machine.OpndReg {
						continue
					}
					src := in.Args[0].Reg
					if src >= 0 && src < len(fn.VRegs) && fn.VRegs[src] != nil &&
						fn.VRegs[src].Bits == 32 && canon[src] && mark(in.Dst) {
						changed = true
					}
				case machine.OpSelect:
					if _, ok := v32(in.Dst); !ok || len(in.Args) != 3 {
						continue
					}
					if in.Args[1].Kind == machine.OpndReg && in.Args[2].Kind == machine.OpndReg &&
						canon[in.Args[1].Reg] && canon[in.Args[2].Reg] && mark(in.Dst) {
						changed = true
					}
				case machine.OpPhi:
					if _, ok := v32(in.Dst); !ok || len(in.Phi) == 0 {
						continue
					}
					all := true
					for _, inc := range in.Phi {
						if inc.Value.Kind != machine.OpndReg || !canon[inc.Value.Reg] {
							all = false
							break
						}
					}
					if all && mark(in.Dst) {
						changed = true
					}
				}
			}
		}
		if !changed {
			break
		}
	}
	return canon
}

// x64FoldRedundantExtend rewrites SExt/ZExt to a plain register copy when the
// source already holds the canonical 64-bit value at its 32-bit type (or is
// already 64-bit). This removes duplicate movsxd emitted after an arithmetic
// producer that already normalized its 32-bit result, and lets RA coalesce the
// copy when the source dies at the extension.
func x64FoldRedundantExtend(fn *machine.Function) int {
	canon := x64Canonical32(fn)
	changes := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || (in.Op != machine.OpSExt && in.Op != machine.OpZExt) || in.Dst < 0 ||
				len(in.Args) != 1 || in.Args[0].Kind != machine.OpndReg || in.Args[0].Offset != 0 {
				continue
			}
			src := in.Args[0].Reg
			if src < 0 || src >= len(fn.VRegs) || fn.VRegs[src] == nil {
				continue
			}
			sv := fn.VRegs[src]
			ok := false
			switch sv.Bits {
			case 64:
				ok = true
			case 32:
				if sv.Signed {
					ok = in.Op == machine.OpSExt && canon[src]
				} else {
					ok = in.Op == machine.OpZExt && canon[src]
				}
			}
			if !ok || in.Dst >= len(fn.VRegs) || fn.VRegs[in.Dst] == nil || fn.VRegs[in.Dst].Bits != 64 {
				continue
			}
			in.Op = machine.OpMv
			changes++
		}
	}
	return changes
}

type x64CmpBlockInfo struct {
	xReg     int
	cond     machine.Cond
	width    int
	val      int64
	shared   int
	fallback int
}

// x64ParseCmpBlock recognises a two-instruction equality-test block:
// `cmp.eq x, imm; condbr cond, shared, fallback` where the compare result is
// used only by that branch.
func x64ParseCmpBlock(fn *machine.Function, uses map[int]int, bi int) (x64CmpBlockInfo, bool) {
	if bi < 0 || bi >= len(fn.Blocks) {
		return x64CmpBlockInfo{}, false
	}
	b := fn.Blocks[bi]
	if b == nil {
		return x64CmpBlockInfo{}, false
	}
	var instrs []*machine.Instr
	for _, in := range b.Instrs {
		if in != nil {
			instrs = append(instrs, in)
		}
	}
	if len(instrs) != 2 {
		return x64CmpBlockInfo{}, false
	}
	cmp, br := instrs[0], instrs[1]
	if cmp.Op != machine.OpCmp || len(cmp.Args) != 2 || cmp.Dst < 0 ||
		cmp.Args[0].Kind != machine.OpndReg || cmp.Args[0].Offset != 0 ||
		cmp.Args[1].Kind != machine.OpndImm {
		return x64CmpBlockInfo{}, false
	}
	if uses[cmp.Dst] != 1 {
		return x64CmpBlockInfo{}, false
	}
	if br.Op != machine.OpCondBr || len(br.Args) != 1 || br.Args[0].Kind != machine.OpndReg ||
		br.Args[0].Reg != cmp.Dst || br.Args[0].Offset != 0 {
		return x64CmpBlockInfo{}, false
	}
	return x64CmpBlockInfo{
		xReg: cmp.Args[0].Reg, cond: cmp.Cond, width: cmp.Width, val: cmp.Args[1].Imm,
		shared: br.True, fallback: br.False,
	}, true
}

func x64BlockHasPhi(fn *machine.Function, bi int) bool {
	if bi < 0 || bi >= len(fn.Blocks) || fn.Blocks[bi] == nil {
		return false
	}
	for _, in := range fn.Blocks[bi].Instrs {
		if in != nil && in.Op == machine.OpPhi {
			return true
		}
	}
	return false
}

// x64FoldCompareChain folds a linear chain of >=4 equality-test blocks that
// share the same compared value and success target into a range check plus a
// 64-bit membership bit test (bt). Pattern:
//
//	b0: cmp.eq x, v0; condbr shared, b2
//	b2: cmp.eq x, v1; condbr shared, b3
//	...
//	bN: cmp.eq x, vN; condbr shared, fallback
//
// The first block is rewritten to compute index = x-min and branch out of range
// to fallback, the second block becomes the mask materialisation + bt branch,
// and the remaining chain blocks are pruned as unreachable.
func x64FoldCompareChain(fn *machine.Function) int {
	if fn == nil || len(fn.Blocks) < 5 {
		return 0
	}
	uses, _ := x64UseInfo(fn)
	cfg := machine.BuildCFG(fn)
	for start := 0; start < len(fn.Blocks); start++ {
		first, ok := x64ParseCmpBlock(fn, uses, start)
		if !ok || first.cond != machine.CondEq {
			continue
		}
		chain := []int{start}
		seen := map[int]bool{start: true}
		shared := first.shared
		width := first.width
		xReg := first.xReg
		curInfo := first
		for {
			next := curInfo.fallback
			if next < 0 || next >= len(fn.Blocks) || seen[next] {
				break
			}
			info, ok := x64ParseCmpBlock(fn, uses, next)
			if !ok || info.cond != machine.CondEq || info.xReg != xReg ||
				info.width != width || info.shared != shared {
				break
			}
			if len(cfg.Preds[next]) != 1 || cfg.Preds[next][0] != chain[len(chain)-1] {
				break
			}
			chain = append(chain, next)
			seen[next] = true
			curInfo = info
		}
		if len(chain) < 4 {
			continue
		}
		fallback := curInfo.fallback
		if fallback < 0 || fallback >= len(fn.Blocks) || fallback == shared || seen[fallback] ||
			shared < 0 || shared >= len(fn.Blocks) || seen[shared] {
			continue
		}
		if x64BlockHasPhi(fn, shared) || x64BlockHasPhi(fn, fallback) {
			continue
		}
		vals := make([]int64, len(chain))
		valid := true
		for i, bi := range chain {
			info, ok := x64ParseCmpBlock(fn, uses, bi)
			if !ok {
				valid = false
				break
			}
			v := info.val
			if width > 0 && width <= 32 {
				v = int64(int32(v))
			}
			vals[i] = v
		}
		if !valid {
			continue
		}
		minV, maxV := vals[0], vals[0]
		for _, v := range vals[1:] {
			if v < minV {
				minV = v
			}
			if v > maxV {
				maxV = v
			}
		}
		if maxV-minV < 0 || maxV-minV > 63 ||
			!fitsImm32(minV) || !fitsImm32(maxV) || !fitsImm32(-minV) {
			continue
		}
		var mask uint64
		for _, v := range vals {
			mask |= uint64(1) << uint(v-minV)
		}
		var xv *machine.VReg
		if xReg >= 0 && xReg < len(fn.VRegs) {
			xv = fn.VRegs[xReg]
		}
		if xv == nil {
			continue
		}
		idxReg := xReg
		var idxVReg int = -1
		rangeOp := maxV - minV
		b0 := fn.Blocks[chain[0]]
		b1 := fn.Blocks[chain[1]]
		var newInstrs0 []*machine.Instr
		if minV != 0 {
			iv := fn.NewVReg(xv.Class, xv.Bits, xv.Signed, xv.Ptr, xv.Name+"_idx")
			idxVReg = iv.ID
			idxReg = iv.ID
			newInstrs0 = append(newInstrs0, &machine.Instr{
				Op: machine.OpAddImm, Dst: iv.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
				Args: []machine.Operand{machine.Reg(xReg), machine.Imm(-minV)},
			})
		}
		cv := fn.NewVReg(machine.GPR64, 1, false, false, "")
		newInstrs0 = append(newInstrs0,
			&machine.Instr{
				Op: machine.OpCmp, Dst: cv.ID, Cond: machine.CondGtu, Width: width,
				Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
				Args: []machine.Operand{machine.Reg(idxReg), machine.Imm(rangeOp)},
			},
			&machine.Instr{
				Op: machine.OpCondBr, Dst: -1, Slot: -1, Target: -1,
				True: fallback, False: chain[1], Default: -1,
				Args: []machine.Operand{machine.Reg(cv.ID)},
			},
		)
		mv := fn.NewVReg(machine.GPR64, 64, false, false, "")
		b1.Instrs = []*machine.Instr{
			{
				Op: machine.OpLi, Dst: mv.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
				Args: []machine.Operand{machine.Imm(int64(mask))},
			},
			{
				Op: OpX64BitTestBranch, Dst: -1, Width: 64, Slot: -1,
				Target: -1, True: shared, False: fallback, Default: -1,
				Args: []machine.Operand{machine.Reg(mv.ID), machine.Reg(idxReg)},
			},
		}
		b0.Instrs = newInstrs0
		_ = idxVReg
		machine.PruneUnreachable(fn)
		machine.LayoutBlocks(fn)
		return 1
	}
	return 0
}

// x64FoldShlAdd folds `scaled = shlimm idx, k` (k 1..3) feeding a single-use
// `dst = add base, scaled` into the target-private scaled-index LEA
// `x64leaidx dst, base, idx, 1<<k, 0`. It is legal for both 32- and 64-bit
// values because the emitter applies the same signed/zero-extension convention
// as OpAdd; only the low result bits are affected by the shift scale.
func x64FoldShlAdd(fn *machine.Function) int {
	uses, single := x64UseInfo(fn)
	removed := map[*machine.Instr]bool{}
	changes := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != machine.OpShlImm || in.Dst < 0 || len(in.Args) != 2 {
				continue
			}
			if in.Args[0].Kind != machine.OpndReg || in.Args[1].Kind != machine.OpndImm {
				continue
			}
			k := in.Args[1].Imm
			if k < 1 || k > 3 {
				continue
			}
			dst := in.Dst
			if uses[dst] != 1 {
				continue
			}
			site, ok := single[dst]
			if !ok || site.phi || site.bi < 0 || site.bi >= len(fn.Blocks) {
				continue
			}
			ub := fn.Blocks[site.bi]
			if ub == nil || site.ii < 0 || site.ii >= len(ub.Instrs) {
				continue
			}
			use := ub.Instrs[site.ii]
			if use == nil || removed[use] || use.Op != machine.OpAdd || use.Dst < 0 || len(use.Args) != 2 {
				continue
			}
			if site.arg != 0 && site.arg != 1 {
				continue
			}
			scaledArg := use.Args[site.arg]
			if scaledArg.Kind != machine.OpndReg || scaledArg.Reg != dst || scaledArg.Offset != 0 {
				continue
			}
			base := use.Args[1-site.arg]
			if base.Kind != machine.OpndReg {
				continue
			}
			disp := base.Offset
			if !fitsImm32(disp) {
				continue
			}
			base.Offset = 0
			use.Op = OpX64LeaIdx
			use.Args = []machine.Operand{
				base, machine.Reg(in.Args[0].Reg),
				machine.Imm(int64(1) << uint(k)), machine.Imm(disp),
			}
			removed[in] = true
			changes++
		}
	}
	x64RemoveInstrs(fn, removed)
	return changes
}

// x64FoldCompareImm folds a single-use `li reg, imm` into the RHS immediate
// of a compare / fused compare-branch. 32-bit compares normalize through
// int32; 64-bit compares require the displacement to fit a sign-extended imm32.
func x64FoldCompareImm(fn *machine.Function) int {
	uses, single := x64UseInfo(fn)
	removed := map[*machine.Instr]bool{}
	changes := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != machine.OpLi || in.Dst < 0 || len(in.Args) != 1 ||
				in.Args[0].Kind != machine.OpndImm {
				continue
			}
			dst := in.Dst
			if uses[dst] != 1 {
				continue
			}
			site, ok := single[dst]
			if !ok || site.phi || site.arg != 1 || site.bi < 0 || site.bi >= len(fn.Blocks) {
				continue
			}
			ub := fn.Blocks[site.bi]
			if ub == nil || site.ii < 0 || site.ii >= len(ub.Instrs) {
				continue
			}
			use := ub.Instrs[site.ii]
			if use == nil || removed[use] {
				continue
			}
			if use.Op != machine.OpCmp && use.Op != OpX64CmpJcc {
				continue
			}
			if len(use.Args) != 2 || use.Args[1].Kind != machine.OpndReg ||
				use.Args[1].Reg != dst || use.Args[1].Offset != 0 {
				continue
			}
			imm := in.Args[0].Imm
			if use.Width > 0 && use.Width <= 32 {
				imm = int64(int32(imm))
			} else if !fitsImm32(imm) {
				continue
			}
			use.Args[1] = machine.Imm(imm)
			removed[in] = true
			changes++
		}
	}
	x64RemoveInstrs(fn, removed)
	return changes
}
