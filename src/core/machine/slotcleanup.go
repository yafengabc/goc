package machine

import (
	"strconv"

	"goc/core/alias"
)

// CleanupSpillSlots is a post-allocation, block-local cleanup over explicit
// spill stack slots (slots created by the register allocator, StackSlot.VReg >=
// 0). It is alias-safe by construction: spill slots are compiler-private and
// never have their address exposed, so only 4/8-byte OpLoad/OpStore with OpndSlot
// operands can access them; calls cannot alias them. Alias and memory-effect
// queries use the shared alias.MemoryEffects interface, including the
// private-slot rule for calls/unknown clobbers.
//
// Transformations:
//   - repeated store of the same value to a spill slot is removed;
//   - a load from a slot whose last stored value is an immediate is replaced by
//     OpLi of that immediate;
//   - a load from a slot whose last stored value is a vreg still live at the
//     load point is replaced by a register copy (safe because the vreg's color
//     is preserved along its live range).
//
// The function stays in SSA form so the strong verifier can check it.
func CleanupSpillSlots(fn *Function) int {
	if fn == nil {
		return 0
	}
	effects := alias.NewAnalyzer()

	slotLoc := func(op Operand, width int) (alias.Location, bool) {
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
		loc := alias.Location{
			Object:      alias.Object{Kind: alias.StackSlotObject, Name: strconv.Itoa(s.ID)},
			Offset:      op.Offset,
			OffsetKnown: true,
			Size:        int64((width + 7) / 8),
			Align:       int(s.Align),
		}
		return loc, true
	}

	lv := ComputeLiveness(fn)
	changes := 0
	type knownVal struct {
		kind int // 0 unknown, 1 imm, 2 reg
		imm  int64
		reg  int
		loc  alias.Location
		acc  alias.Access
	}
	type slotKey struct {
		slot int
		off  int64
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		orig := append([]*Instr(nil), b.Instrs...)
		known := map[slotKey]knownVal{}
		liveAfter := func(idx, v int) bool {
			if lv != nil && bi < len(lv.LiveOut) && lv.LiveOut[bi].Has(v) {
				return true
			}
			for j := idx + 1; j < len(orig); j++ {
				in := orig[j]
				if in == nil {
					continue
				}
				for _, a := range in.Args {
					if a.Kind == OpndReg && a.Reg == v {
						return true
					}
				}
			}
			return false
		}
		out := make([]*Instr, 0, len(orig))
		for idx, in := range orig {
			if in == nil {
				continue
			}
			// Calls and opaque/target-specific memory operations may clobber
			// escaped memory, but the shared analysis knows a private spill
			// slot cannot be reached by them.
			if in.Op == OpCall || (in.Op != OpLoad && in.Op != OpStore && in.Op.IsTargetSpecific()) {
				eff := alias.CallEffect()
				if in.Op != OpCall {
					eff = alias.UnknownEffect()
				}
				for k, kv := range known {
					if effects.MayClobber(eff, kv.loc) {
						delete(known, k)
					}
				}
			}
			switch {
			case in.Op == OpStore && (in.Width == 32 || in.Width == 64):
				if len(in.Args) == 2 && in.Args[0].Kind == OpndSlot {
					if loc, ok := slotLoc(in.Args[0], in.Width); ok {
						storeAcc := alias.Access{Kind: alias.Write, Loc: loc, Align: int(loc.Align)}
						storeEff := alias.AccessEffect(storeAcc)
						if !effects.CanEliminateStore(storeAcc) {
							for k, kv := range known {
								if effects.MayClobber(storeEff, kv.loc) {
									delete(known, k)
								}
							}
						} else {
							key := slotKey{slot: in.Args[0].Slot, off: in.Args[0].Offset}
							var nv knownVal
							nv.kind = 1
							switch in.Args[1].Kind {
							case OpndImm:
								nv.imm = in.Args[1].Imm
							case OpndReg:
								nv.kind = 2
								nv.reg = in.Args[1].Reg
							default:
								nv.kind = 0
							}
							if prev, ok := known[key]; ok && nv.kind != 0 && prev.kind == nv.kind &&
								prev.imm == nv.imm && prev.reg == nv.reg &&
								effects.CanEliminateStore(prev.acc) &&
								effects.Alias(prev.loc, loc) == alias.MustAlias {
								changes++
								continue // redundant store to same slot
							}
							for k, kv := range known {
								if effects.MayClobber(storeEff, kv.loc) {
									delete(known, k)
								}
							}
							if nv.kind != 0 {
								nv.loc = loc
								nv.acc = storeAcc
								known[key] = nv
							}
						}
					}
				}
			case in.Op == OpLoad && (in.Width == 32 || in.Width == 64):
				if len(in.Args) == 1 && in.Args[0].Kind == OpndSlot && in.Dst >= 0 {
					if loc, ok := slotLoc(in.Args[0], in.Width); ok {
						key := slotKey{slot: in.Args[0].Slot, off: in.Args[0].Offset}
						loadAcc := alias.Access{Kind: alias.Read, Loc: loc, Align: int(loc.Align)}
						if kv, ok := known[key]; ok && effects.CanForward(kv.acc, loadAcc) {
							switch kv.kind {
							case 1:
								li := &Instr{Op: OpLi, Dst: in.Dst, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
									Args: []Operand{Imm(kv.imm)}}
								out = append(out, li)
								changes++
								continue
							case 2:
								if liveAfter(idx, kv.reg) {
									mv := &Instr{Op: OpMv, Dst: in.Dst, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
										Args: []Operand{Reg(kv.reg)}}
									out = append(out, mv)
									known[key] = knownVal{kind: 2, reg: in.Dst, loc: kv.loc, acc: kv.acc}
									changes++
									continue
								}
							}
						}
						// The load now defines a known vreg value for this slot.
						known[key] = knownVal{kind: 2, reg: in.Dst, loc: loc,
							acc: alias.Access{Kind: alias.Write, Loc: loc, Align: int(loc.Align)}}
					}
				}
			}
			out = append(out, in)
		}
		b.Instrs = out
	}
	return changes
}
