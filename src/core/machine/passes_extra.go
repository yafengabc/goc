package machine

// replaceReg replaces every use of virtual register from with to in
// instruction operands and phi incoming values. Definitions are untouched.
func replaceReg(fn *Function, from, to int) {
	if fn == nil || from == to {
		return
	}
	rep := func(op Operand) Operand {
		if op.Kind == OpndReg && op.Reg == from {
			op.Reg = to
		}
		return op
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			for i := range in.Args {
				in.Args[i] = rep(in.Args[i])
			}
			for i := range in.Phi {
				in.Phi[i].Value = rep(in.Phi[i].Value)
			}
		}
	}
}

type cseKey struct {
	op       Op
	nargs    int
	args     [3]Operand
	cond     Cond
	size     int64
	align    int64
	unsigned bool
	cls      RegClass
	bits     int
	signed   bool
	ptr      bool
}

func (fn *Function) vregKey(id int) (RegClass, int, bool, bool) {
	if fn == nil || id < 0 || id >= len(fn.VRegs) || fn.VRegs[id] == nil {
		return 0, 0, false, false
	}
	v := fn.VRegs[id]
	return v.Class, v.Bits, v.Signed, v.Ptr
}

// LocalCSE removes repeated pure instructions within each basic block. It is
// deliberately block-local: cross-block value reuse needs a dominance-aware
// table, while this cheap pass already catches repeated li/la and arithmetic
// introduced by lowering address calculations and constants.
func LocalCSE(fn *Function) int {
	if fn == nil {
		return 0
	}
	removed := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		table := map[cseKey]int{}
		kept := make([]*Instr, 0, len(b.Instrs))
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			if !in.Op.IsPure() || in.Op == OpPhi || in.Op == OpSelect || in.Dst < 0 || len(in.Args) > 3 {
				kept = append(kept, in)
				continue
			}
			cls, bits, signed, ptr := fn.vregKey(in.Dst)
			key := cseKey{
				op: in.Op, nargs: len(in.Args), cond: in.Cond,
				size: in.Size, align: in.Align, unsigned: in.Unsigned,
				cls: cls, bits: bits, signed: signed, ptr: ptr,
			}
			for i, a := range in.Args {
				key.args[i] = a
			}
			if prev, ok := table[key]; ok {
				replaceReg(fn, in.Dst, prev)
				removed++
				continue
			}
			table[key] = in.Dst
			kept = append(kept, in)
		}
		b.Instrs = kept
	}
	return removed
}

// FoldTrivialPhis removes a phi whose non-self incoming values are all the
// same register. It returns the number of phis removed.
func FoldTrivialPhis(fn *Function) int {
	if fn == nil {
		return 0
	}
	removed := 0
	for {
		changed := false
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			kept := b.Instrs[:0]
			for _, in := range b.Instrs {
				if in == nil || in.Op != OpPhi || in.Dst < 0 {
					kept = append(kept, in)
					continue
				}
				var chosen Operand
				ok := true
				found := false
				for _, inc := range in.Phi {
					v := inc.Value
					if v.Kind == OpndReg && v.Reg == in.Dst {
						continue
					}
					if v.Kind != OpndReg {
						ok = false
						break
					}
					if !found {
						chosen = v
						found = true
					} else if chosen != v {
						ok = false
						break
					}
				}
				if ok && found {
					replaceReg(fn, in.Dst, chosen.Reg)
					removed++
					changed = true
					continue
				}
				kept = append(kept, in)
			}
			b.Instrs = kept
		}
		if !changed {
			return removed
		}
	}
}

func evalCond(c Cond, a, b int64) bool {
	ua, ub := uint64(uint32(a)), uint64(uint32(b))
	switch c {
	case CondEq:
		return uint32(a) == uint32(b)
	case CondNe:
		return uint32(a) != uint32(b)
	case CondLt:
		return int64(int32(a)) < int64(int32(b))
	case CondLe:
		return int64(int32(a)) <= int64(int32(b))
	case CondGt:
		return int64(int32(a)) > int64(int32(b))
	case CondGe:
		return int64(int32(a)) >= int64(int32(b))
	case CondLtu:
		return ua < ub
	case CondLeu:
		return ua <= ub
	case CondGtu:
		return ua > ub
	case CondGeu:
		return ua >= ub
	}
	return false
}

// SimplifyBranches folds conditional branches with identical targets or two
// immediate operands into unconditional branches.
func SimplifyBranches(fn *Function) int {
	if fn == nil {
		return 0
	}
	changes := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != OpCondBr {
				continue
			}
			if in.True == in.False {
				in.Op = OpBr
				in.Target = in.True
				in.True, in.False = -1, -1
				in.Args = nil
				changes++
				continue
			}
			if len(in.Args) == 2 && in.Args[0].Kind == OpndImm && in.Args[1].Kind == OpndImm {
				target := in.False
				if evalCond(in.Cond, in.Args[0].Imm, in.Args[1].Imm) {
					target = in.True
				}
				in.Op = OpBr
				in.Target = target
				in.True, in.False = -1, -1
				in.Args = nil
				changes++
			}
		}
	}
	return changes
}

// Optimize runs the target-independent machine cleanup pipeline to a bounded
// fixed point and returns the number of removed/rewritten instructions.
func Optimize(fn *Function) int {
	if fn == nil {
		return 0
	}
	total := 0
	for round := 0; round < 16; round++ {
		changed := 0
		changed += CopyPropagate(fn)
		changed += LocalCSE(fn)
		changed += FoldTrivialPhis(fn)
		changed += SimplifyBranches(fn)
		changed += DeadCodeElim(fn)
		total += changed
		if changed == 0 {
			break
		}
	}
	return total
}
