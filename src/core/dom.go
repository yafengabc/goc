package core

// CFG holds unique predecessor/successor block lists for one function.
type CFG struct {
	Preds map[*Block][]*Block
	Succs map[*Block][]*Block
}

// BuildCFG constructs the control-flow graph from block terminators. Duplicate
// edges (for example a conditional branch whose two targets are the same) are
// collapsed for dominance purposes; PHI verification still requires one
// incoming value per unique predecessor.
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

// Reachable returns the blocks reachable from f.Entry in deterministic order.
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

// DominatorTree holds the block dominator relation.
type DominatorTree struct {
	Entry *Block
	IDom  map[*Block]*Block
	Dom   map[*Block]map[*Block]bool
	CFG   *CFG
}

// Dominates reports whether a dominates b (a block dominates itself).
func (dt *DominatorTree) Dominates(a, b *Block) bool {
	if dt == nil || a == nil || b == nil {
		return false
	}
	return dt.Dom[b][a]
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
			if !dt.Dom[p][fn.Entry] && p != fn.Entry {
				// unreachable predecessors are excluded by verifier; keep guard
				// for passes running on temporarily unreachable IR.
				if _, ok := dt.Dom[p]; !ok {
					continue
				}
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

// Dominators computes block dominators for all reachable blocks using the
// classic iterative dataflow algorithm. Unreachable blocks are not inserted
// (the verifier rejects them first).
func Dominators(f *Function, cfg *CFG) *DominatorTree {
	dt := &DominatorTree{Entry: f.Entry, IDom: map[*Block]*Block{}, Dom: map[*Block]map[*Block]bool{}, CFG: cfg}
	reach := cfg.Reachable(f.Entry)
	all := reach
	for _, b := range f.Blocks {
		if !reach[b] {
			continue
		}
		if b == f.Entry {
			dt.Dom[b] = map[*Block]bool{b: true}
		} else {
			m := make(map[*Block]bool, len(all))
			for x := range all {
				m[x] = true
			}
			dt.Dom[b] = m
		}
	}
	changed := true
	for changed {
		changed = false
		for _, b := range f.Blocks {
			if b == f.Entry || !reach[b] {
				continue
			}
			preds := cfg.Preds[b]
			if len(preds) == 0 {
				continue
			}
			// New = {b} U intersection(Dom[p]) over reachable predecessors.
			newSet := map[*Block]bool{b: true}
			first := true
			for _, p := range preds {
				if !reach[p] {
					continue
				}
				if first {
					for x := range dt.Dom[p] {
						newSet[x] = true
					}
					first = false
					continue
				}
				for x := range newSet {
					if x != b && !dt.Dom[p][x] {
						delete(newSet, x)
					}
				}
			}
			old := dt.Dom[b]
			if len(old) != len(newSet) {
				changed = true
			} else {
				for x := range newSet {
					if !old[x] {
						changed = true
						break
					}
				}
			}
			if changed {
				dt.Dom[b] = newSet
			}
		}
	}
	// Immediate dominator: strict dominator closest to b (dominated by all
	// other strict dominators).
	for _, b := range f.Blocks {
		if b == f.Entry || !reach[b] {
			continue
		}
		var best *Block
		for d := range dt.Dom[b] {
			if d == b {
				continue
			}
			if best == nil {
				best = d
				continue
			}
			// If best dominates d, d is closer to b than best.
			if dt.Dom[d][best] {
				best = d
			}
		}
		if best != nil {
			dt.IDom[b] = best
		}
	}
	return dt
}
