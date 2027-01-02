package machine

import (
	"strconv"

	"goc/core/alias"
)

// This file implements the shared post-RA copy and stack-slot cleanup passes
// used by the x64 and RV32 machine backends. The passes run after register
// allocation (and, for the physical form, after phi elimination), when the
// function may still be in SSA virtual-register form or in physical-register
// form (HasPhysDst/DstPhys and OpndPhys operands). They are deliberately
// target independent: they only consult OpInfo, OpLoad/OpStore/OpndSlot
// shapes, and the shared alias.MemoryEffects interface, and never hardcode a
// target mnemonic or physical-register name.

// EliminateSelfMoves removes register-to-register copies whose source and
// destination are the same register (a no-op). It understands both the SSA
// virtual-register form (OpMv with Dst == Args[0].Reg) and the post-phi
// physical form (OpMv with HasPhysDst and DstPhys == Args[0].Phys). Operands
// carrying a non-zero Offset are treated as address computations, not copies,
// so they are never removed. OpMv is pure (OpInfo), so this pass cannot delete
// an instruction with side effects. It returns the number of moves removed.
func EliminateSelfMoves(fn *Function) int {
	if fn == nil {
		return 0
	}
	removed := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		kept := b.Instrs[:0]
		for _, in := range b.Instrs {
			if in == nil || in.Op != OpMv || len(in.Args) != 1 {
				kept = append(kept, in)
				continue
			}
			a := in.Args[0]
			switch {
			case in.HasPhysDst && a.Kind == OpndPhys && a.Offset == 0 && a.Phys == in.DstPhys:
				removed++
				continue
			case !in.HasPhysDst && !in.HasDstHi && in.Dst >= 0 && a.Kind == OpndReg && a.Offset == 0 && a.Reg == in.Dst:
				removed++
				continue
			}
			kept = append(kept, in)
		}
		b.Instrs = kept
	}
	return removed
}

// physLiveness is a conservative backward liveness analysis over physical
// registers in the post-RA physical form. Because the shared Function carries
// no caller-saved register set, a call is treated as clobbering only its own
// result register; liveness is therefore over-approximated, which is safe for
// dead-code removal (it may keep a dead copy but never deletes a live one). A
// target-aware caller may later refine this with an explicit call-clobber set.
type physLiveness struct {
	liveIn    []Bitset
	liveOut   []Bitset
	liveAfter [][]Bitset // liveAfter[b][i] = physical registers live after instr i of block b
}

func computePhysLiveness(fn *Function) *physLiveness {
	n := len(fn.Blocks)
	p := &physLiveness{
		liveIn:  make([]Bitset, n),
		liveOut: make([]Bitset, n),
	}
	for i := 0; i < n; i++ {
		p.liveIn[i] = NewBitset(0)
		p.liveOut[i] = NewBitset(0)
	}
	cfg := BuildCFG(fn)
	transfer := func(b int, liveOut Bitset) Bitset {
		live := liveOut.Clone()
		for ii := len(fn.Blocks[b].Instrs) - 1; ii >= 0; ii-- {
			in := fn.Blocks[b].Instrs[ii]
			if in == nil {
				continue
			}
			if in.HasPhysDst {
				live = live.Clear(in.DstPhys)
			}
			for _, a := range in.Args {
				if a.Kind == OpndPhys {
					live = live.Set(a.Phys)
				}
			}
		}
		return live
	}
	for iter := 0; iter < n+5; iter++ {
		changed := false
		for b := n - 1; b >= 0; b-- {
			if fn.Blocks[b] == nil {
				continue
			}
			out := NewBitset(0)
			for _, s := range cfg.Succs[b] {
				if s >= 0 && s < n {
					out.OrWith(p.liveIn[s])
				}
			}
			if !out.Equal(p.liveOut[b]) {
				p.liveOut[b] = out
				changed = true
			}
			in := transfer(b, p.liveOut[b])
			if !in.Equal(p.liveIn[b]) {
				p.liveIn[b] = in
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	p.liveAfter = make([][]Bitset, n)
	for b := 0; b < n; b++ {
		bb := fn.Blocks[b]
		if bb == nil {
			continue
		}
		live := p.liveOut[b].Clone()
		p.liveAfter[b] = make([]Bitset, len(bb.Instrs))
		for ii := len(bb.Instrs) - 1; ii >= 0; ii-- {
			p.liveAfter[b][ii] = live.Clone()
			in := bb.Instrs[ii]
			if in == nil {
				continue
			}
			if in.HasPhysDst {
				live = live.Clear(in.DstPhys)
			}
			for _, a := range in.Args {
				if a.Kind == OpndPhys {
					live = live.Set(a.Phys)
				}
			}
		}
	}
	return p
}

// vregLiveAfter computes, for every instruction in block bi, the set of
// virtual registers live immediately after it, via a backward scan seeded from
// the SSA liveness live-out. Phi instructions are treated as ordinary def/use
// sites; this only over-approximates liveness, which is safe for the dead-copy
// query (which only asks about non-phi copy destinations).
func vregLiveAfter(fn *Function, lv *Liveness, bi int) []Bitset {
	b := fn.Blocks[bi]
	if b == nil {
		return nil
	}
	out := make([]Bitset, len(b.Instrs))
	live := NewBitset(len(fn.VRegs))
	if lv != nil && bi < len(lv.LiveOut) {
		live = lv.LiveOut[bi].Clone()
	}
	for ii := len(b.Instrs) - 1; ii >= 0; ii-- {
		out[ii] = live.Clone()
		in := b.Instrs[ii]
		if in == nil {
			continue
		}
		if in.Dst >= 0 {
			live = live.Clear(in.Dst)
		}
		if in.HasDstHi && in.DstHi >= 0 {
			live = live.Clear(in.DstHi)
		}
		for _, a := range in.Args {
			if a.Kind == OpndReg {
				live = live.Set(a.Reg)
			}
		}
		for _, inc := range in.Phi {
			if inc.Value.Kind == OpndReg {
				live = live.Set(inc.Value.Reg)
			}
		}
	}
	return out
}

// isDeadCopy reports whether in is a pure OpMv/OpLi/OpLa whose destination is
// dead immediately after the instruction. Virtual destinations use the SSA
// liveness bitset; physical destinations use the conservative physical
// liveness bitset. Only these three pure opcodes are ever considered, so
// calls, terminators and side-effecting instructions are never removed.
func isDeadCopy(in *Instr, vregAfter Bitset, physAfter Bitset) bool {
	switch in.Op {
	case OpMv, OpLi, OpLa:
	default:
		return false
	}
	if in.HasPhysDst {
		return physAfter != nil && !physAfter.Has(in.DstPhys)
	}
	if in.Dst >= 0 {
		return vregAfter != nil && !vregAfter.Has(in.Dst)
	}
	return false
}

// foldPhysicalCopyChains folds physical register copy chains block-locally.
// When a move's source register is itself a tracked copy of another register
// and that register has not been redefined in between, the move is rewritten
// to use the original source (e.g. mv c, a after mv a, b becomes mv c, b).
// This is value-preserving and does not depend on liveness: any redefinition
// of a tracked register invalidates the tracked copies. It only ever rewrites
// OpMv sources in the physical form, never virtual registers, so it cannot
// break the SSA/verifier invariants. It returns the number of rewritten moves.
func foldPhysicalCopyChains(fn *Function) int {
	if fn == nil {
		return 0
	}
	changes := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		copySrc := map[int]int{}
		invalidate := func(d int) {
			delete(copySrc, d)
			for r, s := range copySrc {
				if s == d {
					delete(copySrc, r)
				}
			}
		}
		for _, in := range b.Instrs {
			if in == nil || !in.HasPhysDst {
				continue
			}
			d := in.DstPhys
			if in.Op == OpMv && len(in.Args) == 1 && in.Args[0].Kind == OpndPhys {
				s := in.Args[0].Phys
				if s == d {
					// Direct self move; EliminateSelfMoves handles removal.
					invalidate(d)
					continue
				}
				if x, ok := copySrc[s]; ok {
					if x == d {
						// s currently holds a copy of d, so d == s: an
						// indirect self move. Do not track a cycle.
						invalidate(d)
						continue
					}
					in.Args[0] = Phys(x)
					changes++
					invalidate(d)
					copySrc[d] = x
					continue
				}
				invalidate(d)
				copySrc[d] = s
				continue
			}
			invalidate(d)
		}
	}
	return changes
}

// CleanupPostRACopies performs conservative post-RA dead-copy elimination and
// physical copy-chain folding over a function in either virtual- or
// physical-register form. It removes pure OpMv/OpLi/OpLa instructions whose
// destination register is no longer live: virtual destinations use the
// existing SSA liveness, while physical destinations use a conservative
// block-local/cross-block live-out analysis that treats a call as clobbering
// only its result (so a value is conservatively considered live across a
// call). Calls, terminators and side-effecting instructions are never removed.
// The copy-chain fold runs interleaved with dead-copy elimination to a fixed
// point. The function is not required to be in physical form; the virtual form
// is handled without breaking SSA. It returns the number of changes (removed
// instructions plus rewritten move sources).
func CleanupPostRACopies(fn *Function) int {
	if fn == nil {
		return 0
	}
	total := 0
	for {
		n := cleanupPostRACopiesOnce(fn)
		m := foldPhysicalCopyChains(fn)
		if n == 0 && m == 0 {
			return total
		}
		total += n + m
	}
}

func cleanupPostRACopiesOnce(fn *Function) int {
	if fn == nil {
		return 0
	}
	lv := ComputeLiveness(fn)
	pl := computePhysLiveness(fn)
	removed := 0
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		vregAfter := vregLiveAfter(fn, lv, bi)
		kept := b.Instrs[:0]
		for ii, in := range b.Instrs {
			if in == nil {
				continue
			}
			var va, pa Bitset
			if ii < len(vregAfter) {
				va = vregAfter[ii]
			}
			if pl != nil && bi < len(pl.liveAfter) && ii < len(pl.liveAfter[bi]) {
				pa = pl.liveAfter[bi][ii]
			}
			if isDeadCopy(in, va, pa) {
				removed++
				continue
			}
			kept = append(kept, in)
		}
		b.Instrs = kept
	}
	return removed
}

// slotAccess builds the alias.Location for a private spill-slot operand
// (StackSlot.VReg >= 0). Non-private slots (whose address may escape), invalid
// slots and negative offsets are rejected so the analysis never treats an
// escapable location as compiler-private.
func slotAccess(fn *Function, op Operand, width int) (alias.Location, bool) {
	if op.Kind != OpndSlot || op.Slot < 0 || op.Slot >= len(fn.Slots) {
		return alias.Location{}, false
	}
	s := fn.Slots[op.Slot]
	if s == nil || s.VReg < 0 {
		return alias.Location{}, false
	}
	if width <= 0 || op.Offset < 0 {
		return alias.Location{}, false
	}
	return alias.Location{
		Object:      alias.Object{Kind: alias.StackSlotObject, Name: strconv.Itoa(s.ID)},
		Offset:      op.Offset,
		OffsetKnown: true,
		Size:        int64((width + 7) / 8),
		Align:       int(s.Align),
	}, true
}

// FoldPostRAStackReloads forwards loads of a private spill slot when the slot's
// most recent store is still known and no intervening store/call/unknown
// clobber may have invalidated it. It reuses the shared alias.MemoryEffects
// interface: a forward only happens when the stored and loaded locations are
// provably identical (same slot, offset and width), and a call or opaque
// memory operation invalidates a known register source (a compiler-private
// slot itself is not clobbered by a call, so immediate values forward across
// calls). Volatile and atomic accesses are rejected by the alias layer;
// because the shared Instr currently carries no volatile/atomic flag, all
// slot accesses are treated as ordinary here, and a future flag should be
// plumbed into the alias.Access constructed below.
//
// Forwarding rules (all require the canonical full-word 32-bit spill width
// established by the shared allocator, see CleanupSpillSlots):
//   - an immediate store is forwarded to OpLi of that immediate;
//   - a virtual-register store is forwarded to OpMv when that vreg is still
//     live (its SSA color is guaranteed to still hold the value);
//   - a physical-register store is forwarded to OpMv when that register has
//     not been redefined since the store and no call has intervened.
//
// It returns the number of forwarded loads.
func FoldPostRAStackReloads(fn *Function) int {
	if fn == nil {
		return 0
	}
	effects := alias.NewAnalyzer()
	lv := ComputeLiveness(fn)
	changes := 0

	type knownVal struct {
		kind int // 1 imm, 2 vreg, 3 phys
		imm  int64
		reg  int
		phys int
		loc  alias.Location
		acc  alias.Access
	}
	type slotKey struct {
		slot  int
		off   int64
		width int
	}

	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		orig := append([]*Instr(nil), b.Instrs...)
		known := map[slotKey]knownVal{}
		vregAfter := vregLiveAfter(fn, lv, bi)

		invalidateBySrc := func(vreg, phys int) {
			for k, kv := range known {
				if (vreg >= 0 && kv.kind == 2 && kv.reg == vreg) ||
					(phys >= 0 && kv.kind == 3 && kv.phys == phys) {
					delete(known, k)
				}
			}
		}
		// Calls and opaque/target-specific operations may clobber caller-saved
		// registers, so any known value sourced from a register (vreg or phys)
		// is conservatively dropped; immediate values (a private slot holds a
		// constant) survive because a call cannot reach a compiler-private slot.
		invalidateRegSources := func() {
			for k, kv := range known {
				if kv.kind != 1 {
					delete(known, k)
				}
			}
		}

		out := make([]*Instr, 0, len(orig))
		for idx, in := range orig {
			if in == nil {
				continue
			}

			// A definition of a register invalidates any known store value
			// that came from that register.
			if in.Dst >= 0 {
				invalidateBySrc(in.Dst, -1)
			}
			if in.HasPhysDst {
				invalidateBySrc(-1, in.DstPhys)
			}

			// Calls and opaque/target-specific memory operations may clobber
			// escaped memory and caller-saved registers. A private spill slot
			// is not clobbered by a call, but a known register source is.
			switch in.Op {
			case OpCall:
				invalidateRegSources()
			case OpStore:
				if len(in.Args) != 2 || in.Args[0].Kind != OpndSlot {
					// Unknown/register-addressed store: conservatively barrier.
					for k, kv := range known {
						if effects.MayClobber(alias.UnknownEffect(), kv.loc) {
							delete(known, k)
						}
					}
					break
				}
				if loc, ok := slotAccess(fn, in.Args[0], in.Width); ok {
					storeAcc := alias.Access{Kind: alias.Write, Loc: loc, Align: int(loc.Align)}
					storeEff := alias.AccessEffect(storeAcc)
					key := slotKey{slot: in.Args[0].Slot, off: in.Args[0].Offset, width: in.Width}
					for k, kv := range known {
						if effects.MayClobber(storeEff, kv.loc) {
							delete(known, k)
						}
					}
					var nv knownVal
					nv.kind = 1
					switch in.Args[1].Kind {
					case OpndImm:
						nv.imm = in.Args[1].Imm
					case OpndReg:
						nv.kind = 2
						nv.reg = in.Args[1].Reg
					case OpndPhys:
						nv.kind = 3
						nv.phys = in.Args[1].Phys
					default:
						nv.kind = 0
					}
					if nv.kind != 0 {
						nv.loc = loc
						nv.acc = storeAcc
						known[key] = nv
					}
				}
			case OpLoad:
				if len(in.Args) != 1 || in.Args[0].Kind != OpndSlot {
					// Unknown/register-addressed load: conservatively barrier.
					for k, kv := range known {
						if effects.MayClobber(alias.UnknownEffect(), kv.loc) {
							delete(known, k)
						}
					}
					break
				}
				if loc, ok := slotAccess(fn, in.Args[0], in.Width); ok {
					key := slotKey{slot: in.Args[0].Slot, off: in.Args[0].Offset, width: in.Width}
					loadAcc := alias.Access{Kind: alias.Read, Loc: loc, Align: int(loc.Align)}
					if kv, ok := known[key]; ok && effects.CanForward(kv.acc, loadAcc) && in.Width == 32 {
						forwarded := false
						trackForwarded := func() {
							switch {
							case in.HasPhysDst:
								known[key] = knownVal{kind: 3, phys: in.DstPhys, loc: kv.loc, acc: kv.acc}
							case in.Dst >= 0:
								known[key] = knownVal{kind: 2, reg: in.Dst, loc: kv.loc, acc: kv.acc}
							default:
								delete(known, key)
							}
						}
						switch kv.kind {
						case 1:
							out = append(out, newDstInstr(in, OpLi, []Operand{Imm(kv.imm)}))
							forwarded = true
						case 2:
							if idx < len(vregAfter) && vregAfter[idx].Has(kv.reg) {
								out = append(out, newDstInstr(in, OpMv, []Operand{Reg(kv.reg)}))
								trackForwarded()
								forwarded = true
							}
						case 3:
							out = append(out, newDstInstr(in, OpMv, []Operand{Phys(kv.phys)}))
							trackForwarded()
							forwarded = true
						}
						if forwarded {
							changes++
							continue
						}
					}
					// The load now defines a known value for this slot.
					if in.Dst >= 0 {
						known[key] = knownVal{kind: 2, reg: in.Dst, loc: loc,
							acc: alias.Access{Kind: alias.Write, Loc: loc, Align: int(loc.Align)}}
					} else if in.HasPhysDst {
						known[key] = knownVal{kind: 3, phys: in.DstPhys, loc: loc,
							acc: alias.Access{Kind: alias.Write, Loc: loc, Align: int(loc.Align)}}
					}
				}
			default:
				if in.Op.IsTargetSpecific() {
					// Opaque target-specific instruction: conservatively drop
					// register-sourced values (may clobber caller-saved
					// registers) and any escaped location the shared analysis
					// cannot prove disjoint from the tracked slot.
					invalidateRegSources()
					for k, kv := range known {
						if effects.MayClobber(alias.UnknownEffect(), kv.loc) {
							delete(known, k)
						}
					}
				}
			}
			out = append(out, in)
		}
		b.Instrs = out
	}
	return changes
}

// newDstInstr builds a replacement instruction that preserves the destination
// form (virtual or physical) of src while carrying the new opcode and
// operands. All control-flow/slot fields are reset to their neutral values.
func newDstInstr(src *Instr, op Op, args []Operand) *Instr {
	return &Instr{
		Op:         op,
		Dst:        src.Dst,
		HasDstHi:   src.HasDstHi,
		DstHi:      src.DstHi,
		HasPhysDst: src.HasPhysDst,
		DstPhys:    src.DstPhys,
		Width:      src.Width,
		Unsigned:   src.Unsigned,
		Loc:        src.Loc,
		Slot:       -1,
		Target:     -1,
		True:       -1,
		False:      -1,
		Default:    -1,
		Args:       args,
	}
}

// OptimizePostRA runs the shared post-RA cleanup passes in a fixed, documented
// order to a bounded fixed point, and returns the total number of changes. It
// is deliberately separate from the pre-RA Optimize pipeline so callers can
// invoke it after register allocation/phi elimination without altering the
// default machine.Optimize order. The passes are each idempotent, so a second
// run of OptimizePostRA returns 0.
//
// Order:
//  1. EliminateSelfMoves — remove no-op self copies;
//  2. CleanupPostRACopies — dead-copy elimination plus physical copy-chain
//     folding;
//  3. FoldPostRAStackReloads — alias-safe private spill-slot reload forwarding.
func OptimizePostRA(fn *Function) int {
	if fn == nil {
		return 0
	}
	total := 0
	for round := 0; round < 8; round++ {
		changed := 0
		changed += EliminateSelfMoves(fn)
		changed += CleanupPostRACopies(fn)
		changed += FoldPostRAStackReloads(fn)
		total += changed
		if changed == 0 {
			break
		}
	}
	return total
}
