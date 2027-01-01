package machine

import "fmt"

// CFG holds block predecessor/successor lists indexed by block position.
type CFG struct {
	N     int
	Preds [][]int
	Succs [][]int
}

// BuildCFG builds the machine CFG from terminators. Duplicate edges (for
// example a condbr whose true and false targets are equal) are collapsed.
func BuildCFG(fn *Function) *CFG {
	if fn == nil {
		return &CFG{}
	}
	n := len(fn.Blocks)
	cfg := &CFG{N: n, Preds: make([][]int, n), Succs: make([][]int, n)}
	hasEdge := func(list []int, v int) bool {
		for _, x := range list {
			if x == v {
				return true
			}
		}
		return false
	}
	add := func(u, v int) {
		if u < 0 || u >= n || v < 0 || v >= n {
			return
		}
		if !hasEdge(cfg.Succs[u], v) {
			cfg.Succs[u] = append(cfg.Succs[u], v)
			cfg.Preds[v] = append(cfg.Preds[v], u)
		}
	}
	for i, b := range fn.Blocks {
		if b == nil || len(b.Instrs) == 0 {
			continue
		}
		term := b.Instrs[len(b.Instrs)-1]
		if term == nil {
			continue
		}
		switch term.Op {
		case OpBr:
			add(i, term.Target)
		case OpCondBr:
			add(i, term.True)
			add(i, term.False)
		case OpSwitch:
			add(i, term.Default)
			for _, c := range term.Cases {
				add(i, c.Dest)
			}
		}
	}
	return cfg
}

// Reachable returns blocks reachable from fn.Entry.
func (c *CFG) Reachable(fn *Function) []bool {
	n := 0
	if fn != nil {
		n = len(fn.Blocks)
	}
	reach := make([]bool, n)
	if fn == nil || fn.Entry < 0 || fn.Entry >= n || c == nil {
		return reach
	}
	stack := []int{fn.Entry}
	reach[fn.Entry] = true
	for len(stack) > 0 {
		u := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if u < 0 || u >= len(c.Succs) {
			continue
		}
		for _, v := range c.Succs[u] {
			if v >= 0 && v < n && !reach[v] {
				reach[v] = true
				stack = append(stack, v)
			}
		}
	}
	return reach
}

// Dominators stores a bitset dominator set for each block.
type Dominators struct {
	N     int
	words int
	sets  [][]uint64
	reach []bool
}

func computeDominators(fn *Function, cfg *CFG) *Dominators {
	n := 0
	if fn != nil {
		n = len(fn.Blocks)
	}
	words := (n + 63) / 64
	if words < 1 {
		words = 1
	}
	d := &Dominators{N: n, words: words, reach: cfg.Reachable(fn)}
	d.sets = make([][]uint64, n)
	for i := range d.sets {
		d.sets[i] = make([]uint64, words)
		for w := 0; w < words; w++ {
			d.sets[i][w] = ^uint64(0)
		}
	}
	if n == 0 || fn.Entry < 0 || fn.Entry >= n {
		return d
	}
	for w := range d.sets[fn.Entry] {
		d.sets[fn.Entry][w] = 0
	}
	d.sets[fn.Entry][fn.Entry>>6] = uint64(1) << uint(fn.Entry&63)
	for iter := 0; iter < n+5; iter++ {
		changed := false
		for i := 0; i < n; i++ {
			if i == fn.Entry || !d.reach[i] {
				continue
			}
			inter := make([]uint64, words)
			preds := cfg.Preds[i]
			if len(preds) == 0 {
				for w := range inter {
					inter[w] = 0
				}
			} else {
				for w := 0; w < words; w++ {
					inter[w] = ^uint64(0)
				}
				for _, p := range preds {
					if p < 0 || p >= n {
						continue
					}
					for w := 0; w < words; w++ {
						inter[w] &= d.sets[p][w]
					}
				}
			}
			inter[i>>6] |= uint64(1) << uint(i&63)
			same := true
			for w := 0; w < words; w++ {
				if inter[w] != d.sets[i][w] {
					same = false
					break
				}
			}
			if !same {
				copy(d.sets[i], inter)
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return d
}

func (d *Dominators) Dominates(a, b int) bool {
	if d == nil || a < 0 || b < 0 || a >= d.N || b >= d.N {
		return false
	}
	if a == b {
		return true
	}
	return d.sets[b][a>>6]&(uint64(1)<<uint(a&63)) != 0
}

type defSite struct {
	block int
	idx   int // instruction index; -1 for parameters
}

func (m *Module) verifyStrong() error {
	for _, f := range m.Functions {
		if f == nil || f.External {
			continue
		}
		if err := verifyFunctionStrong(f); err != nil {
			return err
		}
	}
	return nil
}

func verifyFunctionStrong(f *Function) error {
	nb := len(f.Blocks)
	if nb == 0 {
		return fmt.Errorf("func @%s: no blocks", f.Name)
	}
	for i, b := range f.Blocks {
		if b == nil || b.Index != i {
			if b != nil {
				return fmt.Errorf("func @%s: block index mismatch at %d (have %d)", f.Name, i, b.Index)
			}
			return fmt.Errorf("func @%s: nil block %d", f.Name, i)
		}
	}
	if f.Entry < 0 || f.Entry >= nb {
		return fmt.Errorf("func @%s: bad entry block %d", f.Name, f.Entry)
	}
	for i, v := range f.VRegs {
		if v == nil || v.ID != i {
			return fmt.Errorf("func @%s: bad vreg entry %d", f.Name, i)
		}
	}
	defs := map[int]defSite{}
	paramSeen := map[int]bool{}
	for _, p := range f.Params {
		if p < 0 || p >= len(f.VRegs) {
			return fmt.Errorf("func @%s: bad param v%d", f.Name, p)
		}
		if paramSeen[p] {
			return fmt.Errorf("func @%s: duplicate param v%d", f.Name, p)
		}
		if _, dup := defs[p]; dup {
			return fmt.Errorf("func @%s: param v%d already defined", f.Name, p)
		}
		paramSeen[p] = true
		defs[p] = defSite{block: f.Entry, idx: -1}
	}
	for bi, b := range f.Blocks {
		for ii, in := range b.Instrs {
			if in == nil {
				continue
			}
			if in.Dst >= 0 {
				if in.Dst >= len(f.VRegs) {
					return fmt.Errorf("func @%s: b%d bad def v%d", f.Name, bi, in.Dst)
				}
				if _, dup := defs[in.Dst]; dup {
					return fmt.Errorf("func @%s: duplicate definition of v%d in b%d", f.Name, in.Dst, bi)
				}
				defs[in.Dst] = defSite{block: bi, idx: ii}
			}
		}
	}
	cfg := BuildCFG(f)
	reach := cfg.Reachable(f)
	dom := computeDominators(f, cfg)
	checkReg := func(op Operand) (defSite, bool, error) {
		if op.Kind != OpndReg {
			return defSite{}, false, nil
		}
		if op.Reg < 0 || op.Reg >= len(f.VRegs) {
			return defSite{}, false, fmt.Errorf("bad vreg v%d", op.Reg)
		}
		ds, ok := defs[op.Reg]
		if !ok {
			return defSite{}, false, fmt.Errorf("use of undefined vreg v%d", op.Reg)
		}
		return ds, true, nil
	}
	checkUse := func(op Operand, block, idx int, phiPred int) error {
		ds, hasDef, err := checkReg(op)
		if err != nil || !hasDef {
			return err
		}
		if phiPred >= 0 {
			if ds.block == phiPred {
				if ds.idx >= len(f.Blocks[phiPred].Instrs) {
					return fmt.Errorf("v%d defined after phi edge in b%d", op.Reg, phiPred)
				}
				return nil
			}
			if reach[phiPred] && !dom.Dominates(ds.block, phiPred) {
				return fmt.Errorf("definition of v%d in b%d does not dominate phi edge from b%d", op.Reg, ds.block, phiPred)
			}
			return nil
		}
		if ds.block == block {
			if ds.idx >= idx {
				return fmt.Errorf("v%d used before its definition in b%d", op.Reg, block)
			}
			return nil
		}
		if reach[block] && !dom.Dominates(ds.block, block) {
			return fmt.Errorf("definition of v%d in b%d does not dominate use in b%d", op.Reg, ds.block, block)
		}
		return nil
	}
	checkTarget := func(t int) error {
		if t < 0 || t >= nb {
			return fmt.Errorf("bad target block %d", t)
		}
		return nil
	}
	for bi, b := range f.Blocks {
		for ii, in := range b.Instrs {
			if in == nil {
				return fmt.Errorf("func @%s: nil instruction in b%d", f.Name, bi)
			}
			if in.Op == OpPhi {
				if ii != 0 && b.Instrs[ii-1] != nil && b.Instrs[ii-1].Op != OpPhi {
					return fmt.Errorf("func @%s: phi after non-phi in b%d", f.Name, bi)
				}
				predSet := map[int]bool{}
				for _, p := range cfg.Preds[bi] {
					predSet[p] = true
				}
				seen := map[int]bool{}
				for _, inc := range in.Phi {
					if err := checkTarget(inc.Block); err != nil {
						return fmt.Errorf("func @%s: b%d phi: %w", f.Name, bi, err)
					}
					if !predSet[inc.Block] {
						return fmt.Errorf("func @%s: b%d phi incoming from non-predecessor b%d", f.Name, bi, inc.Block)
					}
					if seen[inc.Block] {
						return fmt.Errorf("func @%s: b%d phi duplicate incoming from b%d", f.Name, bi, inc.Block)
					}
					seen[inc.Block] = true
					if err := checkUse(inc.Value, bi, ii, inc.Block); err != nil {
						return fmt.Errorf("func @%s: b%d phi: %w", f.Name, bi, err)
					}
				}
				if len(seen) != len(predSet) {
					return fmt.Errorf("func @%s: b%d phi incoming blocks do not match predecessors", f.Name, bi)
				}
				continue
			}
			for _, a := range in.Args {
				if err := checkUse(a, bi, ii, -1); err != nil {
					return fmt.Errorf("func @%s: b%d: %w", f.Name, bi, err)
				}
			}
			// Operand shape and result/terminator checks.
			needResult := false
			switch in.Op {
			case OpMv, OpLi, OpLa, OpTrunc, OpZExt, OpSExt, OpBitCast,
				OpLb, OpLbu, OpLh, OpLhu, OpLw, OpLd,
				OpSeqz, OpSnez:
				if len(in.Args) != 1 {
					return fmt.Errorf("func @%s: b%d %s needs 1 operand", f.Name, bi, in.Op)
				}
				needResult = true
			case OpAlloca:
				if len(in.Args) != 0 {
					return fmt.Errorf("func @%s: b%d alloca takes no operands", f.Name, bi)
				}
				needResult = true
			case OpAdd, OpSub, OpMul, OpDiv, OpRem, OpAnd, OpOr, OpXor,
				OpShl, OpShr, OpSar, OpSlt, OpSltu, OpCmp,
				OpAddi, OpAndi, OpOri, OpXori, OpSlli, OpSrli, OpSrai,
				OpSlti, OpSltiu:
				if len(in.Args) != 2 {
					return fmt.Errorf("func @%s: b%d %s needs 2 operands", f.Name, bi, in.Op)
				}
				needResult = true
			case OpSb, OpSh, OpSw, OpSt:
				if len(in.Args) != 2 || in.Dst != -1 {
					return fmt.Errorf("func @%s: b%d %s malformed", f.Name, bi, in.Op)
				}
			case OpSelect:
				if len(in.Args) != 3 {
					return fmt.Errorf("func @%s: b%d select needs 3 operands", f.Name, bi)
				}
				needResult = true
			case OpBr:
				if len(in.Args) != 0 || in.Dst != -1 {
					return fmt.Errorf("func @%s: b%d br malformed", f.Name, bi)
				}
				if err := checkTarget(in.Target); err != nil {
					return fmt.Errorf("func @%s: b%d: %w", f.Name, bi, err)
				}
			case OpCondBr:
				if len(in.Args) != 2 || in.Dst != -1 {
					return fmt.Errorf("func @%s: b%d condbr malformed", f.Name, bi)
				}
				if in.Width != 0 && (in.Width < 8 || in.Width > 64) {
					return fmt.Errorf("func @%s: b%d condbr bad width %d", f.Name, bi, in.Width)
				}
				if err := checkTarget(in.True); err != nil {
					return fmt.Errorf("func @%s: b%d: %w", f.Name, bi, err)
				}
				if err := checkTarget(in.False); err != nil {
					return fmt.Errorf("func @%s: b%d: %w", f.Name, bi, err)
				}
			case OpSwitch:
				if len(in.Args) != 1 || in.Dst != -1 {
					return fmt.Errorf("func @%s: b%d switch malformed", f.Name, bi)
				}
				if err := checkTarget(in.Default); err != nil {
					return fmt.Errorf("func @%s: b%d: %w", f.Name, bi, err)
				}
				for _, c := range in.Cases {
					if err := checkTarget(c.Dest); err != nil {
						return fmt.Errorf("func @%s: b%d: %w", f.Name, bi, err)
					}
				}
			case OpCall:
				if !in.Indirect && in.Callee == "" {
					return fmt.Errorf("func @%s: b%d direct call without callee", f.Name, bi)
				}
				if in.Indirect && len(in.Args) == 0 {
					return fmt.Errorf("func @%s: b%d indirect call without target", f.Name, bi)
				}
			case OpRet:
				if in.Dst != -1 {
					return fmt.Errorf("func @%s: b%d ret has dst", f.Name, bi)
				}
				if f.RetBits == 0 {
					if len(in.Args) != 0 {
						return fmt.Errorf("func @%s: b%d void ret has value", f.Name, bi)
					}
				} else if len(in.Args) != 1 {
					return fmt.Errorf("func @%s: b%d ret needs value", f.Name, bi)
				}
			case OpUnreachable, OpNop:
				if len(in.Args) != 0 || in.Dst != -1 {
					return fmt.Errorf("func @%s: b%d %s malformed", f.Name, bi, in.Op)
				}
			default:
				return fmt.Errorf("func @%s: b%d unknown op %d", f.Name, bi, in.Op)
			}
			if needResult && in.Dst < 0 {
				return fmt.Errorf("func @%s: b%d %s missing result", f.Name, bi, in.Op)
			}
			if !in.Op.IsTerminator() && in.Op != OpPhi && ii == len(b.Instrs)-1 {
				return fmt.Errorf("func @%s: b%d last instruction is not a terminator", f.Name, bi)
			}
		}
	}
	return nil
}

// PruneUnreachable removes blocks not reachable from entry, remaps terminator
// and phi block indices, and drops phi incoming edges from removed blocks.
func PruneUnreachable(fn *Function) int {
	if fn == nil || len(fn.Blocks) == 0 {
		return 0
	}
	cfg := BuildCFG(fn)
	reach := cfg.Reachable(fn)
	oldLen := len(fn.Blocks)
	oldToNew := map[int]int{}
	kept := make([]*Block, 0, oldLen)
	for old, b := range fn.Blocks {
		if b == nil || !reach[old] {
			continue
		}
		oldToNew[old] = len(kept)
		b.Index = len(kept)
		kept = append(kept, b)
	}
	if len(kept) == oldLen {
		return 0
	}
	for _, b := range kept {
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			switch in.Op {
			case OpBr:
				in.Target = oldToNew[in.Target]
			case OpCondBr:
				in.True = oldToNew[in.True]
				in.False = oldToNew[in.False]
			case OpSwitch:
				in.Default = oldToNew[in.Default]
				for i := range in.Cases {
					in.Cases[i].Dest = oldToNew[in.Cases[i].Dest]
				}
			case OpPhi:
				keptIn := in.Phi[:0]
				for _, inc := range in.Phi {
					if ni, ok := oldToNew[inc.Block]; ok {
						inc.Block = ni
						keptIn = append(keptIn, inc)
					}
				}
				in.Phi = keptIn
			}
		}
	}
	if ne, ok := oldToNew[fn.Entry]; ok {
		fn.Entry = ne
	}
	fn.Blocks = kept
	return oldLen - len(kept)
}
