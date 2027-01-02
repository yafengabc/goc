package machine

// CleanupSpillSlots is a post-allocation, block-local cleanup over explicit
// spill stack slots (slots created by the register allocator, StackSlot.VReg >=
// 0). It is alias-safe by construction: spill slots are compiler-private and
// never have their address exposed, so only 4-byte OpLoad/OpStore with OpndSlot operands
// can access them; calls cannot alias them.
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
	isSpillSlot := func(op Operand) bool {
		if op.Kind != OpndSlot || op.Offset != 0 || op.Slot < 0 || op.Slot >= len(fn.Slots) {
			return false
		}
		s := fn.Slots[op.Slot]
		return s != nil && s.VReg >= 0
	}
	lv := ComputeLiveness(fn)
	changes := 0
	type knownVal struct {
		kind int // 0 unknown, 1 imm, 2 reg
		imm  int64
		reg  int
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		orig := append([]*Instr(nil), b.Instrs...)
		known := map[int]knownVal{}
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
			switch {
			case in.Op == OpStore && in.Width == 32:
				if len(in.Args) == 2 && in.Args[0].Kind == OpndSlot {
					slot := in.Args[0].Slot
					if isSpillSlot(in.Args[0]) {
						var nv knownVal
						switch in.Args[1].Kind {
						case OpndImm:
							nv = knownVal{kind: 1, imm: in.Args[1].Imm}
						case OpndReg:
							nv = knownVal{kind: 2, reg: in.Args[1].Reg}
						}
						if nv.kind != 0 && known[slot] == nv {
							changes++
							continue // redundant store to same slot
						}
						if nv.kind != 0 {
							known[slot] = nv
						} else {
							delete(known, slot)
						}
					} else if slot >= 0 && slot < len(fn.Slots) && fn.Slots[slot] != nil {
						// Non-spill slot: conservatively invalidate only if it
						// could be tracked later (currently not tracked).
						delete(known, slot)
					}
				}
			case in.Op == OpLoad && in.Width == 32:
				if len(in.Args) == 1 && in.Args[0].Kind == OpndSlot && in.Dst >= 0 {
					slot := in.Args[0].Slot
					if isSpillSlot(in.Args[0]) {
						if kv, ok := known[slot]; ok {
							switch kv.kind {
							case 1:
								li := &Instr{Op: OpLi, Dst: in.Dst, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
									Args: []Operand{Imm(kv.imm)}}
								out = append(out, li)
								known[slot] = knownVal{kind: 1, imm: kv.imm}
								changes++
								continue
							case 2:
								if liveAfter(idx, kv.reg) {
									mv := &Instr{Op: OpMv, Dst: in.Dst, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
										Args: []Operand{Reg(kv.reg)}}
									out = append(out, mv)
									known[slot] = knownVal{kind: 2, reg: in.Dst}
									changes++
									continue
								}
							}
						}
						known[slot] = knownVal{kind: 2, reg: in.Dst}
					} else if slot >= 0 && slot < len(fn.Slots) && fn.Slots[slot] != nil {
						delete(known, slot)
					}
				}
			}
			out = append(out, in)
		}
		b.Instrs = out
	}
	return changes
}
