package amd64

import (
	"goc/core/machine"
)

// x64CoalesceableOp reports whether a producer's SSA destination color can be
// retargeted to the destination of an immediately following phi copy. These
// ops have ordinary three-address MIR semantics and any target-private
// constraints are handled by their emitter (which supports source/dest
// aliasing, including in-place lea and two-address arithmetic).
func x64CoalesceableOp(op machine.Op) bool {
	switch op {
	case machine.OpMv, machine.OpLi, machine.OpLa,
		machine.OpAdd, machine.OpSub, machine.OpMul, machine.OpAnd, machine.OpOr, machine.OpXor,
		machine.OpAddImm, machine.OpAndImm, machine.OpOrImm, machine.OpXorImm,
		machine.OpShlImm, machine.OpShrImm, machine.OpSarImm,
		machine.OpLoad, machine.OpSExt, machine.OpZExt, machine.OpTrunc, machine.OpBitCast,
		machine.OpCmp, machine.OpSelect, OpX64Lea, OpX64LeaIdx, OpX64CmpSelect, OpX64MulMem:
		return true
	}
	return false
}

func x64ResolvePhys(op machine.Operand, color map[int]int) (int, bool) {
	switch op.Kind {
	case machine.OpndPhys:
		return op.Phys, true
	case machine.OpndReg:
		c, ok := color[op.Reg]
		return c, ok
	}
	return 0, false
}

type x64PhysLive struct {
	liveOut   []machine.Bitset
	liveAfter [][]machine.Bitset
}

// x64ComputePhysLive computes conservative physical-register liveness over a
// post-phi mixed MIR function: SSA operands resolve through color and physical
// operands already carry their register number. Calls are treated as not
// clobbering registers (over-approximation), which is safe for deciding that a
// register is dead.
func x64ComputePhysLive(fn *machine.Function, color map[int]int) *x64PhysLive {
	n := len(fn.Blocks)
	res := &x64PhysLive{
		liveOut:   make([]machine.Bitset, n),
		liveAfter: make([][]machine.Bitset, n),
	}
	if n == 0 {
		return res
	}
	for i := range res.liveOut {
		res.liveOut[i] = machine.NewBitset(32)
	}
	cfg := machine.BuildCFG(fn)
	transfer := func(bi int, out machine.Bitset) machine.Bitset {
		live := out.Clone()
		b := fn.Blocks[bi]
		if b == nil {
			return live
		}
		for ii := len(b.Instrs) - 1; ii >= 0; ii-- {
			in := b.Instrs[ii]
			if in == nil {
				continue
			}
			if in.HasPhysDst {
				live = live.Clear(in.DstPhys)
			} else if in.Dst >= 0 {
				if c, ok := color[in.Dst]; ok {
					live = live.Clear(c)
				}
			}
			if in.HasDstHi {
				if c, ok := color[in.DstHi]; ok {
					live = live.Clear(c)
				}
			}
			for _, a := range in.Args {
				if r, ok := x64ResolvePhys(a, color); ok {
					live = live.Set(r)
				}
			}
		}
		return live
	}
	liveIn := make([]machine.Bitset, n)
	for i := range liveIn {
		liveIn[i] = machine.NewBitset(32)
	}
	for iter := 0; iter < n+5; iter++ {
		changed := false
		for bi := n - 1; bi >= 0; bi-- {
			if fn.Blocks[bi] == nil {
				continue
			}
			out := machine.NewBitset(32)
			for _, s := range cfg.Succs[bi] {
				if s >= 0 && s < n {
					out = out.OrWith(liveIn[s])
				}
			}
			if !out.Equal(res.liveOut[bi]) {
				res.liveOut[bi] = out
				changed = true
			}
			in := transfer(bi, res.liveOut[bi])
			if !in.Equal(liveIn[bi]) {
				liveIn[bi] = in
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		res.liveAfter[bi] = make([]machine.Bitset, len(b.Instrs))
		live := res.liveOut[bi].Clone()
		for ii := len(b.Instrs) - 1; ii >= 0; ii-- {
			res.liveAfter[bi][ii] = live.Clone()
			in := b.Instrs[ii]
			if in == nil {
				continue
			}
			if in.HasPhysDst {
				live = live.Clear(in.DstPhys)
			} else if in.Dst >= 0 {
				if c, ok := color[in.Dst]; ok {
					live = live.Clear(c)
				}
			}
			if in.HasDstHi {
				if c, ok := color[in.DstHi]; ok {
					live = live.Clear(c)
				}
			}
			for _, a := range in.Args {
				if r, ok := x64ResolvePhys(a, color); ok {
					live = live.Set(r)
				}
			}
		}
	}
	return res
}

func x64InstrPhysAccess(in *machine.Instr, color map[int]int) (reads, writes uint32) {
	if in == nil {
		return 0, 0
	}
	if in.HasPhysDst {
		if in.DstPhys >= 0 && in.DstPhys < 32 {
			writes |= uint32(1) << uint(in.DstPhys)
		}
	} else if in.Dst >= 0 {
		if c, ok := color[in.Dst]; ok && c >= 0 && c < 32 {
			writes |= uint32(1) << uint(c)
		}
	}
	if in.HasDstHi {
		if c, ok := color[in.DstHi]; ok && c >= 0 && c < 32 {
			writes |= uint32(1) << uint(c)
		}
	}
	for _, a := range in.Args {
		if r, ok := x64ResolvePhys(a, color); ok && r >= 0 && r < 32 {
			reads |= uint32(1) << uint(r)
		}
	}
	return reads, writes
}

func x64CoalesceBarrier(in *machine.Instr) bool {
	if in == nil {
		return true
	}
	switch in.Op {
	case machine.OpCall, machine.OpDiv, machine.OpRem,
		machine.OpVaStart, machine.OpAlloca,
		machine.OpBr, machine.OpCondBr, machine.OpSwitch, machine.OpRet,
		machine.OpUnreachable, OpX64CmpJcc, OpX64Jcc, OpX64CmpLoadJcc,
		OpX64BitTestBranch, OpX64InlineAsm:
		return true
	}
	return false
}

func x64CallResultConsumerOK(in *machine.Instr) bool {
	if in == nil {
		return false
	}
	switch in.Op {
	case machine.OpCall, machine.OpDiv, machine.OpRem, machine.OpAlloca,
		machine.OpVaStart, OpX64InlineAsm:
		return false
	case machine.OpRet:
		return len(in.Args) == 1
	}
	return true
}

func x64CallResultUsesIn(in *machine.Instr, reg int) int {
	if in == nil {
		return 0
	}
	n := 0
	for _, a := range in.Args {
		if a.Kind == machine.OpndReg && a.Reg == reg {
			n++
		}
	}
	return n
}

// x64FoldCallResults retargets a single-use call result directly into the ABI
// return register when its only use is the immediately following instruction.
// The emitter would otherwise move rax/xmm0 into the allocated result color;
// consuming the result directly from rax/xmm0 removes that move, and for a
// direct return also removes the epilogue's move back. The transform never
// touches parameters, multi-register results, or consumers that clobber the
// return register internally (calls, div/rem, alloca, va_start, inline asm).
func x64FoldCallResults(fn *machine.Function, color map[int]int) int {
	if fn == nil || color == nil {
		return 0
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && in.Op == OpX64InlineAsm {
				return 0
			}
		}
	}
	params := map[int]bool{}
	for _, p := range fn.Params {
		params[p] = true
	}
	uses := map[int]int{}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			for _, a := range in.Args {
				if a.Kind == machine.OpndReg {
					uses[a.Reg]++
				}
			}
		}
	}
	lv := x64ComputePhysLive(fn, color)
	changes := 0
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for ii := 0; ii+1 < len(b.Instrs); ii++ {
			call, next := b.Instrs[ii], b.Instrs[ii+1]
			if call == nil || next == nil || call.Op != machine.OpCall || call.Dst < 0 ||
				call.HasPhysDst || call.HasDstHi || params[call.Dst] {
				continue
			}
			if !x64CallResultConsumerOK(next) {
				continue
			}
			inNext := x64CallResultUsesIn(next, call.Dst)
			if inNext == 0 || inNext != uses[call.Dst] {
				continue
			}
			if call.Dst >= len(fn.VRegs) || fn.VRegs[call.Dst] == nil {
				continue
			}
			var target int
			switch fn.VRegs[call.Dst].Class {
			case machine.GPR64:
				target = RegRAX
			case machine.FPR32, machine.FPR64:
				target = RegXMM0
			default:
				continue
			}
			old, ok := color[call.Dst]
			if !ok || old == target {
				continue
			}
			if bi >= len(lv.liveAfter) || ii+1 >= len(lv.liveAfter[bi]) {
				continue
			}
			// The old color may be reused as the next instruction's destination;
			// in that case its post-instruction liveness refers to the new value,
			// not to the call result. Otherwise the old color must be dead after
			// the consumer.
			if old < 0 || old >= 32 {
				continue
			}
			_, writes := x64InstrPhysAccess(next, color)
			oldMask := uint32(1) << uint(old)
			if writes&oldMask == 0 && lv.liveAfter[bi][ii+1].Has(old) {
				continue
			}
			// Ensure the next instruction does not also define the target.
			if d, ok := x64InstrDstPhys(next, color); ok && d == target {
				continue
			}
			color[call.Dst] = target
			changes++
		}
	}
	return changes
}

func x64InstrDstPhys(in *machine.Instr, color map[int]int) (int, bool) {
	if in == nil {
		return 0, false
	}
	if in.HasPhysDst {
		return in.DstPhys, true
	}
	if in.Dst >= 0 {
		c, ok := color[in.Dst]
		return c, ok
	}
	return 0, false
}

// x64CoalescePhiCopies retargets a producer directly into the destination of a
// later physical phi copy in the same block when no intervening instruction
// touches either register and the producer's old physical register is dead
// after the copy. Example:
//
//	x64lea v1, rbx, 4      ; color[v1] = r9
//	...                    ; does not touch r9 or rbx
//	mv     rbx, r9         ; phi copy inserted after RA
//
// becomes `x64lea v1, rbx, 4` with color[v1] = rbx and the copy removed. This
// recovers in-place `lea rbx, [rbx+4]` / extended loop induction updates that
// register allocation cannot coalesce across phi-driven copies. The pass is
// careful to keep implicit-reserved registers out of the rewrite and skips
// functions containing opaque inline asm.
func x64CoalescePhiCopies(fn *machine.Function, color map[int]int) int {
	if fn == nil || color == nil {
		return 0
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && in.Op == OpX64InlineAsm {
				return 0
			}
		}
	}
	params := map[int]bool{}
	for _, p := range fn.Params {
		params[p] = true
	}
	// Coalescing may target any register the function's allocation palette
	// can assign. Leaf functions allow RAX/RCX/RDX as well as the base GPR set.
	allowedPalette := x64Palette()
	if x64LeafAllowsExtraGPR(fn) {
		allowedPalette = x64LeafPalette()
	}
	inPalette := func(r int) bool {
		for _, p := range allowedPalette {
			if p == r {
				return true
			}
		}
		return false
	}
	changes := 0
	for {
		lv := x64ComputePhysLive(fn, color)
		did := false
		for bi, b := range fn.Blocks {
			if b == nil || len(b.Instrs) < 2 {
				continue
			}
			for ii := 0; ii+1 < len(b.Instrs); ii++ {
				p := b.Instrs[ii]
				if p == nil {
					continue
				}
				if p.HasPhysDst || p.Dst < 0 || p.HasDstHi || params[p.Dst] {
					continue
				}
				if !x64CoalesceableOp(p.Op) {
					continue
				}
				pReg, ok := color[p.Dst]
				if !ok || !inPalette(pReg) {
					continue
				}
				pMask := uint32(1) << uint(pReg)
				touched := uint32(0)
				for jj := ii + 1; jj < len(b.Instrs); jj++ {
					m := b.Instrs[jj]
					if m == nil {
						break
					}
					if m.HasPhysDst && m.Op == machine.OpMv && len(m.Args) == 1 &&
						m.Args[0].Kind == machine.OpndPhys && m.Args[0].Offset == 0 &&
						m.Args[0].Phys == pReg {
						q := m.DstPhys
						qMask := uint32(1) << uint(q)
						if q != pReg && q >= 0 && q < 32 && inPalette(q) &&
							touched&qMask == 0 && bi < len(lv.liveAfter) &&
							jj < len(lv.liveAfter[bi]) && !lv.liveAfter[bi][jj].Has(pReg) {
							color[p.Dst] = q
							b.Instrs = append(b.Instrs[:jj], b.Instrs[jj+1:]...)
							changes++
							did = true
							break
						}
					}
					if x64CoalesceBarrier(m) {
						break
					}
					reads, writes := x64InstrPhysAccess(m, color)
					if (reads|writes)&pMask != 0 {
						break
					}
					touched |= reads | writes
				}
				if did {
					break
				}
			}
			if did {
				break
			}
		}
		if !did {
			break
		}
	}
	return changes
}
