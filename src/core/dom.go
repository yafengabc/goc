package core

import "math/bits"

// CFG holds unique predecessor/successor block lists for one function.
type CFG struct {
	Preds map[*Block][]*Block
	Succs map[*Block][]*Block
}

func BuildCFG(f *Function) *CFG {
	cfg := &CFG{
		Preds: make(map[*Block][]*Block),
		Succs: make(map[*Block][]*Block),
	}
	for _, b := range f.Blocks {
		cfg.Preds[b] = nil
		cfg.Succs[b] = nil
	}
	for _, b := range f.Blocks {
		if len(b.Instrs) == 0 {
			continue
		}
		term := b.Instrs[len(b.Instrs)-1]
		seen := map[*Block]bool{}
		for _, s := range term.Successors() {
			if s == nil || seen[s] {
				continue
			}
			seen[s] = true
			cfg.Succs[b] = append(cfg.Succs[b], s)
			cfg.Preds[s] = append(cfg.Preds[s], b)
		}
	}
	return cfg
}

func (cfg *CFG) Reachable(entry *Block) map[*Block]bool {
	seen := map[*Block]bool{}
	if entry == nil {
		return seen
	}
	queue := []*Block{entry}
	seen[entry] = true
	for len(queue) > 0 {
		b := queue[0]
		queue = queue[1:]
		for _, s := range cfg.Succs[b] {
			if !seen[s] {
				seen[s] = true
				queue = append(queue, s)
			}
		}
	}
	return seen
}

// DominatorTree holds the block dominator relation. Dominator sets are kept as
// bitsets indexed by f.Blocks order: constructing the tree is the hottest
// operation in the fixed-point optimiser, and the old map[*Block]bool-per-block
// representation spent most of its time in map allocation/rehashing.
type DominatorTree struct {
	Entry  *Block
	IDom   map[*Block]*Block
	CFG    *CFG
	blocks []*Block
	index  map[*Block]int
	reach  []bool
	dom    [][]uint64
}

func (dt *DominatorTree) reachable(b *Block) bool {
	if dt == nil || b == nil {
		return false
	}
	i, ok := dt.index[b]
	return ok && dt.reach[i]
}

func (dt *DominatorTree) hasDom(a, b *Block) bool {
	if dt == nil || a == nil || b == nil {
		return false
	}
	ai, ok := dt.index[a]
	if !ok || !dt.reach[ai] {
		return false
	}
	bi, ok := dt.index[b]
	if !ok || !dt.reach[bi] {
		return false
	}
	return dt.dom[bi][ai>>6]&(uint64(1)<<uint(ai&63)) != 0
}

// Dominates reports whether a dominates b (a block dominates itself).
func (dt *DominatorTree) Dominates(a, b *Block) bool {
	return dt.hasDom(a, b)
}

// DominanceFrontiers computes the dominance frontier of every reachable block.
func DominanceFrontiers(fn *Function, cfg *CFG, dt *DominatorTree) map[*Block][]*Block {
	df := map[*Block][]*Block{}
	seen := map[*Block]map[*Block]bool{}
	add := func(b, x *Block) {
		if seen[b] == nil {
			seen[b] = map[*Block]bool{}
		}
		if !seen[b][x] {
			seen[b][x] = true
			df[b] = append(df[b], x)
		}
	}
	for _, b := range fn.Blocks {
		if len(cfg.Preds[b]) < 2 {
			continue
		}
		idom := dt.IDom[b]
		for _, p := range cfg.Preds[b] {
			if !dt.reachable(p) {
				continue
			}
			runner := p
			for runner != nil && runner != idom {
				add(runner, b)
				runner = dt.IDom[runner]
			}
		}
	}
	return df
}

// Dominators computes block dominators for all reachable blocks using a
// bitset iterative dataflow algorithm.
func Dominators(f *Function, cfg *CFG) *DominatorTree {
	n := len(f.Blocks)
	dt := &DominatorTree{
		Entry:  f.Entry,
		IDom:   map[*Block]*Block{},
		CFG:    cfg,
		blocks: f.Blocks,
		index:  make(map[*Block]int, n),
		reach:  make([]bool, n),
		dom:    make([][]uint64, n),
	}
	for i, b := range f.Blocks {
		dt.index[b] = i
	}
	reach := cfg.Reachable(f.Entry)
	for i, b := range f.Blocks {
		dt.reach[i] = reach[b]
	}
	words := (n + 63) / 64
	if words == 0 {
		return dt
	}
	all := make([]uint64, words)
	for w := range all {
		all[w] = ^uint64(0)
	}
	if n%64 != 0 {
		all[words-1] = (uint64(1) << uint(n%64)) - 1
	}
	entryIdx := -1
	if f.Entry != nil {
		entryIdx = dt.index[f.Entry]
	}
	for i, b := range f.Blocks {
		if !dt.reach[i] {
			continue
		}
		if b == f.Entry {
			m := make([]uint64, words)
			m[i>>6] |= uint64(1) << uint(i&63)
			dt.dom[i] = m
		} else {
			dt.dom[i] = append([]uint64(nil), all...)
		}
	}
	changed := true
	for changed {
		changed = false
		for i, b := range f.Blocks {
			if i == entryIdx || !dt.reach[i] {
				continue
			}
			preds := cfg.Preds[b]
			var newSet []uint64
			first := true
			for _, p := range preds {
				pi, ok := dt.index[p]
				if !ok || !dt.reach[pi] {
					continue
				}
				if first {
					newSet = append([]uint64(nil), dt.dom[pi]...)
					first = false
					continue
				}
				for w := range newSet {
					newSet[w] &= dt.dom[pi][w]
				}
			}
			if newSet == nil {
				continue
			}
			newSet[i>>6] |= uint64(1) << uint(i&63)
			old := dt.dom[i]
			if len(old) != len(newSet) {
				changed = true
			} else {
				for w := range newSet {
					if old[w] != newSet[w] {
						changed = true
						break
					}
				}
			}
			if changed {
				dt.dom[i] = newSet
			}
		}
	}
	// Immediate dominator: the strict dominator with the largest dominator
	// set (the deepest strict dominator on the chain).
	for i, b := range f.Blocks {
		if i == entryIdx || !dt.reach[i] {
			continue
		}
		var best *Block
		bestCount := -1
		m := dt.dom[i]
		for j, d := range f.Blocks {
			if j == i || !dt.reach[j] {
				continue
			}
			if m[j>>6]&(uint64(1)<<uint(j&63)) == 0 {
				continue
			}
			cnt := 0
			for _, w := range dt.dom[j] {
				cnt += bits.OnesCount64(w)
			}
			if cnt > bestCount {
				bestCount = cnt
				best = d
			}
		}
		if best != nil {
			dt.IDom[b] = best
		}
	}
	return dt
}
