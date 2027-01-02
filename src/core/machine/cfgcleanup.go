package machine

import "fmt"

func terminatorHasTarget(in *Instr, t int) bool {
	if in == nil {
		return false
	}
	switch in.Op {
	case OpBr:
		return in.Target == t
	case OpCondBr:
		return in.True == t || in.False == t
	case OpSwitch:
		if in.Default == t {
			return true
		}
		for _, c := range in.Cases {
			if c.Dest == t {
				return true
			}
		}
	default:
		if in.Op.IsTargetSpecific() {
			sw, cond, uncond := targetTerminatorShape(in)
			if sw {
				if in.Default == t {
					return true
				}
				for _, c := range in.Cases {
					if c.Dest == t {
						return true
					}
				}
			} else if cond {
				return in.True == t || in.False == t
			} else if uncond {
				return in.Target == t
			}
		}
	}
	return false
}

func redirectBlockTargets(in *Instr, from, to int) bool {
	if in == nil {
		return false
	}
	changed := false
	rep := func(t *int) {
		if *t == from {
			*t = to
			changed = true
		}
	}
	switch in.Op {
	case OpBr:
		rep(&in.Target)
	case OpCondBr:
		rep(&in.True)
		rep(&in.False)
	case OpSwitch:
		rep(&in.Default)
		for i := range in.Cases {
			rep(&in.Cases[i].Dest)
		}
	default:
		if in.Op.IsTargetSpecific() {
			sw, cond, uncond := targetTerminatorShape(in)
			if sw {
				rep(&in.Default)
				for i := range in.Cases {
					rep(&in.Cases[i].Dest)
				}
			} else if cond {
				rep(&in.True)
				rep(&in.False)
			} else if uncond {
				rep(&in.Target)
			}
		}
	}
	return changed
}

// ThreadBranches removes empty unconditional-branch trampoline blocks by
// redirecting every predecessor edge directly to the final target and
// rewriting phi incoming edges on the destination. It returns the number of
// removed trampolines/unreachable blocks.
func ThreadBranches(fn *Function) int {
	if fn == nil || len(fn.Blocks) == 0 {
		return 0
	}
	changes := 0
	for {
		cfg := BuildCFG(fn)
		done := false
		for t := 0; t < len(fn.Blocks); t++ {
			tb := fn.Blocks[t]
			if tb == nil || t == fn.Entry || len(tb.Instrs) != 1 || tb.Instrs[0] == nil || tb.Instrs[0].Op != OpBr {
				continue
			}
			u := tb.Instrs[0].Target
			if u < 0 || u >= len(fn.Blocks) || fn.Blocks[u] == nil || u == t {
				continue
			}
			preds := cfg.Preds[t]
			if len(preds) == 0 {
				continue
			}
			// Do not thread into a cycle or into a block that already has a
			// direct edge from one of the same predecessors (phi collision).
			bad := false
			predOfU := map[int]bool{}
			for _, p := range cfg.Preds[u] {
				predOfU[p] = true
			}
			for _, p := range preds {
				if p == u || predOfU[p] || p < 0 || p >= len(fn.Blocks) || fn.Blocks[p] == nil {
					bad = true
					break
				}
			}
			if bad {
				continue
			}
			ub := fn.Blocks[u]
			var phiVals []Operand
			for _, in := range ub.Instrs {
				if in == nil {
					continue
				}
				if in.Op != OpPhi {
					break
				}
				found := false
				var val Operand
				for _, inc := range in.Phi {
					if inc.Block == t {
						found = true
						val = inc.Value
						break
					}
				}
				if !found {
					bad = true
					break
				}
				phiVals = append(phiVals, val)
			}
			if bad {
				continue
			}
			// Verify every predecessor terminator really targets t before
			// changing any of them, so a failure can never leave a partial CFG.
			for _, p := range preds {
				pb := fn.Blocks[p]
				if len(pb.Instrs) == 0 || !terminatorHasTarget(pb.Instrs[len(pb.Instrs)-1], t) {
					bad = true
					break
				}
			}
			if bad {
				continue
			}
			// Redirect predecessor terminators.
			for _, p := range preds {
				pb := fn.Blocks[p]
				redirectBlockTargets(pb.Instrs[len(pb.Instrs)-1], t, u)
			}
			// Rewrite destination phis: drop incoming from t and add one for
			// each redirected predecessor using the same value as on t.
			pi := 0
			for _, in := range ub.Instrs {
				if in == nil {
					continue
				}
				if in.Op != OpPhi {
					break
				}
				kept := in.Phi[:0]
				for _, inc := range in.Phi {
					if inc.Block != t {
						kept = append(kept, inc)
					}
				}
				for _, p := range preds {
					kept = append(kept, PhiIncoming{Block: p, Value: phiVals[pi]})
				}
				in.Phi = kept
				pi++
			}
			removed := PruneUnreachable(fn)
			changes += removed + 1
			done = true
			break
		}
		if !done {
			return changes
		}
	}
}

// MergeBlocks merges a block B into its sole predecessor A when A ends in an
// unconditional branch to B and B has no phis. B's instructions replace the
// branch, successor phi incoming edges are retargeted from B to A, and B is
// pruned. It returns the number of merged/removed blocks.
func MergeBlocks(fn *Function) int {
	if fn == nil || len(fn.Blocks) == 0 {
		return 0
	}
	changes := 0
	for iter := 0; iter < 64; iter++ {
		cfg := BuildCFG(fn)
		merged := false
		for a := 0; a < len(fn.Blocks); a++ {
			A := fn.Blocks[a]
			if A == nil || len(A.Instrs) == 0 {
				continue
			}
			term := A.Instrs[len(A.Instrs)-1]
			if term == nil || term.Op != OpBr {
				continue
			}
			b := term.Target
			if b < 0 || b >= len(fn.Blocks) || b == a || b == fn.Entry {
				continue
			}
			B := fn.Blocks[b]
			if B == nil || len(B.Instrs) == 0 {
				continue
			}
			if len(cfg.Preds[b]) != 1 || cfg.Preds[b][0] != a {
				continue
			}
			hasPhi := false
			for _, in := range B.Instrs {
				if in != nil && in.Op == OpPhi {
					hasPhi = true
					break
				}
			}
			if hasPhi {
				continue
			}
			body := append([]*Instr(nil), B.Instrs...)
			A.Instrs = append(A.Instrs[:len(A.Instrs)-1], body...)
			for _, s := range cfg.Succs[b] {
				if s < 0 || s >= len(fn.Blocks) || fn.Blocks[s] == nil {
					continue
				}
				for _, in := range fn.Blocks[s].Instrs {
					if in == nil || in.Op != OpPhi {
						break
					}
					for i := range in.Phi {
						if in.Phi[i].Block == b {
							in.Phi[i].Block = a
						}
					}
				}
			}
			removed := PruneUnreachable(fn)
			changes += 1 + removed
			merged = true
			break
		}
		if !merged {
			return changes
		}
	}
	return changes
}

type retGroup struct {
	args   []Operand
	blocks []*Block
}

func retKey(args []Operand) string {
	if len(args) == 0 {
		return "void"
	}
	a := args[0]
	switch a.Kind {
	case OpndReg:
		return fmt.Sprintf("r%d+%d", a.Reg, a.Offset)
	case OpndPhys:
		return fmt.Sprintf("p%d+%d", a.Phys, a.Offset)
	case OpndImm:
		return fmt.Sprintf("i%d", a.Imm)
	case OpndSym:
		return fmt.Sprintf("s%s+%d", a.Sym, a.Offset)
	case OpndSlot:
		return fmt.Sprintf("slot%d+%d", a.Slot, a.Offset)
	}
	return "?"
}

// FoldReturnBlocks merges every return block of a function into one shared
// epilogue block. When the return operands differ, the shared block receives a
// phi per returned word; identical operands are reused directly. Source return
// blocks become unconditional branches to the shared block. The function is
// left in valid SSA form, so register allocation and phi elimination handle the
// join normally. Callers decide whether the target's epilogue is large enough
// to amortise the extra branches (see the RV32/x64 emission pipelines).
// It returns the number of source returns folded (0 when fewer than two return
// blocks exist).
func FoldReturnBlocks(fn *Function) int {
	if fn == nil || len(fn.Blocks) == 0 {
		return 0
	}
	var rets []*Block
	maxArgs := -1
	for _, b := range fn.Blocks {
		if b == nil || len(b.Instrs) == 0 {
			continue
		}
		last := b.Instrs[len(b.Instrs)-1]
		if last == nil || last.Op != OpRet {
			continue
		}
		if maxArgs < 0 {
			maxArgs = len(last.Args)
		}
		if len(last.Args) != maxArgs {
			return 0
		}
		good := true
		for _, a := range last.Args {
			if a.Kind != OpndReg || a.Offset != 0 {
				good = false
				break
			}
		}
		if !good {
			return 0
		}
		rets = append(rets, b)
	}
	if len(rets) < 2 {
		return 0
	}
	for _, b := range rets {
		for _, a := range b.Instrs[len(b.Instrs)-1].Args {
			if a.Reg < 0 || a.Reg >= len(fn.VRegs) || fn.VRegs[a.Reg] == nil {
				return 0
			}
		}
	}
	nb := fn.NewBlock(fmt.Sprintf("shared_ret%d", len(fn.Blocks)))
	newArgs := make([]Operand, 0, maxArgs)
	for ai := 0; ai < maxArgs; ai++ {
		first := rets[0].Instrs[len(rets[0].Instrs)-1].Args[ai]
		same := true
		for _, b := range rets[1:] {
			if b.Instrs[len(b.Instrs)-1].Args[ai] != first {
				same = false
				break
			}
		}
		if same {
			newArgs = append(newArgs, first)
			continue
		}
		v := fn.VRegs[first.Reg]
		nv := fn.NewVReg(v.Class, v.Bits, v.Signed, v.Ptr, v.Name+"_ret")
		ph := &Instr{Op: OpPhi, Dst: nv.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1}
		for _, b := range rets {
			a := b.Instrs[len(b.Instrs)-1].Args[ai]
			ph.Phi = append(ph.Phi, PhiIncoming{Block: b.Index, Value: a})
		}
		nb.Instrs = append(nb.Instrs, ph)
		newArgs = append(newArgs, Reg(nv.ID))
	}
	nb.Instrs = append(nb.Instrs, &Instr{
		Op: OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
		Args: newArgs,
	})
	for _, b := range rets {
		b.Instrs[len(b.Instrs)-1] = &Instr{
			Op: OpBr, Dst: -1, Slot: -1, Target: nb.Index, True: -1, False: -1, Default: -1,
		}
	}
	return len(rets) - 1
}

// FoldSharedEpilogues replaces multiple return blocks that return the same
// value (or all return void) with branches to one shared return block. This is
// target-independent CFG structure; targets whose epilogue sequence is larger
// than the extra branch (for example RV32 with save/restore) benefit most.
// It returns the number of source returns folded into shared blocks.
func FoldSharedEpilogues(fn *Function) int {
	if fn == nil || len(fn.Blocks) == 0 {
		return 0
	}
	groups := map[string]*retGroup{}
	var order []string
	for _, b := range fn.Blocks {
		if b == nil || len(b.Instrs) == 0 {
			continue
		}
		last := b.Instrs[len(b.Instrs)-1]
		if last == nil || last.Op != OpRet || len(last.Args) > 1 {
			continue
		}
		key := retKey(last.Args)
		g := groups[key]
		if g == nil {
			g = &retGroup{args: append([]Operand(nil), last.Args...)}
			groups[key] = g
			order = append(order, key)
		}
		g.blocks = append(g.blocks, b)
	}
	folded := 0
	for _, key := range order {
		g := groups[key]
		if len(g.blocks) < 2 {
			continue
		}
		nb := fn.NewBlock(fmt.Sprintf("shared_ret%d", len(fn.Blocks)))
		nb.Instrs = append(nb.Instrs, &Instr{
			Op: OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: append([]Operand(nil), g.args...),
		})
		moved := 0
		for _, b := range g.blocks {
			if b == nil || len(b.Instrs) == 0 {
				continue
			}
			last := b.Instrs[len(b.Instrs)-1]
			if last == nil || last.Op != OpRet {
				continue
			}
			b.Instrs[len(b.Instrs)-1] = &Instr{
				Op: OpBr, Dst: -1, Slot: -1, Target: nb.Index, True: -1, False: -1, Default: -1,
			}
			moved++
		}
		if moved >= 2 {
			folded += moved - 1
		}
	}
	return folded
}
