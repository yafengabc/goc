package machine

import "math/bits"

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
	width    int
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
				op: in.Op, nargs: len(in.Args), cond: in.Cond, width: in.Width,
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

// GlobalCSE removes repeated pure instructions across blocks when the earlier
// definition dominates the duplicate (QBE gvn / LLVM EarlyCSE style). It uses
// the dominator tree to carry the available-expression table into dominated
// blocks; expressions in sibling branches are not merged because neither
// dominates the other. Only pure, non-phi/non-select single-result ops with up
// to three operands are considered (matching LocalCSE's key shape).
func GlobalCSE(fn *Function) int {
	if fn == nil || len(fn.Blocks) == 0 || fn.Entry < 0 || fn.Entry >= len(fn.Blocks) {
		return 0
	}
	cfg := BuildCFG(fn)
	dom := computeDominators(fn, cfg)
	reach := cfg.Reachable(fn)
	children := make([][]int, len(fn.Blocks))
	for b := 0; b < len(fn.Blocks); b++ {
		if b == fn.Entry || !reach[b] {
			continue
		}
		best, bestDepth := -1, -1
		for d := 0; d < len(fn.Blocks); d++ {
			if d == b || !reach[d] || !dom.Dominates(d, b) {
				continue
			}
			depth := 0
			for _, w := range dom.sets[d] {
				depth += bits.OnesCount64(w)
			}
			if depth > bestDepth {
				best, bestDepth = d, depth
			}
		}
		if best >= 0 {
			children[best] = append(children[best], b)
		}
	}
	removed := 0
	type frame struct {
		b     int
		table map[cseKey]int
	}
	stack := []frame{{b: fn.Entry, table: map[cseKey]int{}}}
	for len(stack) > 0 {
		f := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		b := fn.Blocks[f.b]
		if b == nil {
			continue
		}
		kept := make([]*Instr, 0, len(b.Instrs))
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			// Cheap rematerializable constants/addresses stay local: sharing
			// them across blocks extends their live range and blocks target
			// folds (immediate compare / direct RIP-relative load/store).
			if !in.Op.IsPure() || in.Op == OpPhi || in.Op == OpSelect ||
				in.Op == OpLi || in.Op == OpLa || in.Op == OpAddImm ||
				in.Dst < 0 || len(in.Args) > 3 || in.HasDstHi || in.HasPhysDst {
				kept = append(kept, in)
				continue
			}
			cls, bits, signed, ptr := fn.vregKey(in.Dst)
			key := cseKey{
				op: in.Op, nargs: len(in.Args), cond: in.Cond, width: in.Width,
				size: in.Size, align: in.Align, unsigned: in.Unsigned,
				cls: cls, bits: bits, signed: signed, ptr: ptr,
			}
			for i, a := range in.Args {
				key.args[i] = a
			}
			if prev, ok := f.table[key]; ok && prev != in.Dst {
				replaceReg(fn, in.Dst, prev)
				removed++
				continue
			}
			f.table[key] = in.Dst
			kept = append(kept, in)
		}
		b.Instrs = kept
		for i := len(children[f.b]) - 1; i >= 0; i-- {
			child := children[f.b][i]
			copyTable := make(map[cseKey]int, len(f.table))
			for k, v := range f.table {
				copyTable[k] = v
			}
			stack = append(stack, frame{b: child, table: copyTable})
		}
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

func evalCond(c Cond, a, b int64, width int) bool {
	if width <= 0 || width > 64 {
		return false
	}
	var ua, ub uint64
	var sa, sb int64
	if width == 64 {
		ua, ub = uint64(a), uint64(b)
		sa, sb = a, b
	} else {
		mask := (uint64(1) << uint(width)) - 1
		ua, ub = uint64(a)&mask, uint64(b)&mask
		sa, sb = int64(ua), int64(ub)
		shift := uint(64 - width)
		sa, sb = sa<<shift>>shift, sb<<shift>>shift
	}
	switch c {
	case CondEq:
		return ua == ub
	case CondNe:
		return ua != ub
	case CondLt:
		return sa < sb
	case CondLe:
		return sa <= sb
	case CondGt:
		return sa > sb
	case CondGe:
		return sa >= sb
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

// constCondValue evaluates a condition vreg whose definition is visible
// earlier in the same block. It understands constant OpCmp comparisons (using
// their explicit operand width) and constant OpLi boolean loads. Unknown or
// non-local definitions are reported as not foldable.
func constCondValue(b *Block, before, condReg int) (bool, bool) {
	for i := before - 1; i >= 0; i-- {
		in := b.Instrs[i]
		if in == nil || in.Dst != condReg {
			continue
		}
		switch in.Op {
		case OpCmp:
			if in.Width > 0 && len(in.Args) == 2 &&
				in.Args[0].Kind == OpndImm && in.Args[1].Kind == OpndImm {
				return evalCond(in.Cond, in.Args[0].Imm, in.Args[1].Imm, in.Width), true
			}
		case OpLi:
			if len(in.Args) == 1 && in.Args[0].Kind == OpndImm {
				return in.Args[0].Imm != 0, true
			}
		}
		return false, false
	}
	return false, false
}

// SimplifyBranches folds conditional branches with identical targets or a
// statically known condition value (constant OpCmp/OpLi in the same block,
// using OpCmp's explicit width) into unconditional branches, updates phi
// incoming edges, and prunes unreachable blocks so the CFG remains
// verifier-valid.
func SimplifyBranches(fn *Function) int {
	if fn == nil {
		return 0
	}
	changes := 0
	type lostEdge struct{ from, to int }
	var lost []lostEdge
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for ii, in := range b.Instrs {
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
			if len(in.Args) != 1 {
				continue
			}
			cond := in.Args[0]
			var value bool
			known := false
			switch cond.Kind {
			case OpndImm:
				value, known = cond.Imm != 0, true
			case OpndReg:
				value, known = constCondValue(b, ii, cond.Reg)
			}
			if !known {
				continue
			}
			target, dropped := in.False, in.True
			if value {
				target, dropped = in.True, in.False
			}
			lost = append(lost, lostEdge{from: bi, to: dropped})
			in.Op = OpBr
			in.Target = target
			in.True, in.False = -1, -1
			in.Args = nil
			changes++
		}
	}
	for _, le := range lost {
		if le.to < 0 || le.to >= len(fn.Blocks) {
			continue
		}
		tb := fn.Blocks[le.to]
		if tb == nil {
			continue
		}
		for _, in := range tb.Instrs {
			if in == nil || in.Op != OpPhi {
				continue
			}
			kept := in.Phi[:0]
			for _, inc := range in.Phi {
				if inc.Block != le.from {
					kept = append(kept, inc)
				}
			}
			in.Phi = kept
		}
	}
	if changes > 0 {
		changes += PruneUnreachable(fn)
	}
	return changes
}

// Optimize runs the target-independent machine cleanup pipeline to a bounded
// fixed point and returns the number of removed/rewritten instructions.
func Optimize(fn *Function) int {
	return optimizeMachine(fn, nil)
}

// PassDelta records one machine optimization pass invocation. Before/After are
// cheap structural Stats snapshots (without liveness pressure).
type PassDelta struct {
	Round   int    `json:"round"`
	Pass    string `json:"pass"`
	Changes int    `json:"changes"`
	Before  Stats  `json:"before"`
	After   Stats  `json:"after"`
}

// OptimizeReport is the detailed result of OptimizeWithReport.
type OptimizeReport struct {
	TotalChanges int         `json:"total_changes"`
	Rounds       int         `json:"rounds"`
	Passes       []PassDelta `json:"passes"`
}

// OptimizeWithReport runs the same fixed-point pipeline as Optimize while
// recording per-pass change counts and before/after stats snapshots.
func OptimizeWithReport(fn *Function) OptimizeReport {
	rep := OptimizeReport{}
	rep.TotalChanges = optimizeMachine(fn, &rep)
	return rep
}

func optimizeMachine(fn *Function, report *OptimizeReport) int {
	if fn == nil {
		return 0
	}
	total := 0
	for round := 0; round < 16; round++ {
		changed := 0
		roundChanges := 0
		run := func(name string, pass func(*Function) int) {
			var before Stats
			if report != nil {
				before = fn.Stats()
			}
			n := pass(fn)
			if report != nil {
				after := fn.Stats()
				report.Passes = append(report.Passes, PassDelta{
					Round: round, Pass: name, Changes: n,
					Before: before, After: after,
				})
			}
			changed += n
			roundChanges += n
		}
		run("CopyPropagate", CopyPropagate)
		run("LocalCSE", LocalCSE)
		run("GlobalCSE", GlobalCSE)
		run("FoldTrivialPhis", FoldTrivialPhis)
		run("SimplifyBranches", SimplifyBranches)
		run("ThreadBranches", ThreadBranches)
		run("MergeBlocks", MergeBlocks)
		run("LayoutBlocks", LayoutBlocks)
		run("DeadCodeElim", DeadCodeElim)
		total += changed
		if report != nil {
			report.Rounds++
		}
		if roundChanges == 0 {
			break
		}
	}
	return total
}
