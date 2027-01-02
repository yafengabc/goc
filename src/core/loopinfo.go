package core

import "sort"

// Loop describes one natural loop of a Core IR function.
//
// A natural loop is formed by a dominance-backed edge: an edge L -> H where H
// dominates L (including the self-loop H == L). H is the loop header, L is a
// back-edge source (latch), and Blocks contains H plus every block that can
// reach a latch without passing through H. Multiple backedges to the same
// header are merged into one Loop.
type Loop struct {
	Header    *Block
	BackEdges []*Block // source blocks of backedges into Header (latches)
	Blocks    map[*Block]bool
	BlockList []*Block // loop blocks in Function.Blocks order

	// Predecessors lists Header's predecessors that are not in Blocks.
	Predecessors []*Block
	// Preheader is set only when Header has exactly one outside predecessor
	// and that predecessor ends in an unconditional branch to Header. Loops
	// whose entry edge comes from a conditional branch have a nil Preheader.
	Preheader *Block

	// Nesting relation: Parent is the smallest enclosing natural loop, or nil
	// for a top-level loop. Children are ordered by header order in the
	// function; Depth is 0 for top-level loops.
	Parent   *Loop
	Children []*Loop
	Depth    int
}

// Contains reports whether b is part of the loop.
func (l *Loop) Contains(b *Block) bool {
	if l == nil || b == nil {
		return false
	}
	return l.Blocks[b]
}

// LoopInfo is the shared natural-loop and nesting analysis for a Core IR
// function. Loops are in Function.Blocks header order; use InnermostFirst for
// passes that process inner loops before enclosing loops.
type LoopInfo struct {
	Function   *Function
	CFG        *CFG
	Dominators *DominatorTree
	Loops      []*Loop

	byHeader map[*Block]*Loop
}

// ComputeLoopInfo builds the natural-loop analysis for fn. It returns nil for
// a nil function.
func ComputeLoopInfo(fn *Function) *LoopInfo {
	if fn == nil {
		return nil
	}
	cfg := BuildCFG(fn)
	dt := Dominators(fn, cfg)
	li := &LoopInfo{
		Function:   fn,
		CFG:        cfg,
		Dominators: dt,
		byHeader:   make(map[*Block]*Loop),
	}
	if cfg == nil || dt == nil {
		return li
	}

	loopsByHeader := make(map[*Block]*Loop)
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, s := range cfg.Succs[b] {
			if s == nil || !dt.Dominates(s, b) {
				continue
			}
			loop := loopsByHeader[s]
			if loop == nil {
				loop = &Loop{
					Header: s,
					Blocks: map[*Block]bool{s: true},
				}
				loopsByHeader[s] = loop
			}
			loop.BackEdges = append(loop.BackEdges, b)

			// Add all blocks that can reach this latch without passing
			// through the header.
			stack := []*Block{b}
			for len(stack) > 0 {
				x := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if x == nil || loop.Blocks[x] {
					continue
				}
				loop.Blocks[x] = true
				if x == s {
					continue
				}
				for _, p := range cfg.Preds[x] {
					if p != nil {
						stack = append(stack, p)
					}
				}
			}
		}
	}

	for _, h := range fn.Blocks {
		if h == nil {
			continue
		}
		loop := loopsByHeader[h]
		if loop == nil {
			continue
		}
		for _, b := range fn.Blocks {
			if b != nil && loop.Blocks[b] {
				loop.BlockList = append(loop.BlockList, b)
			}
		}
		for _, p := range cfg.Preds[h] {
			if p == nil || loop.Blocks[p] {
				continue
			}
			loop.Predecessors = append(loop.Predecessors, p)
		}
		if len(loop.Predecessors) == 1 {
			p := loop.Predecessors[0]
			if blockUncondBranchTo(p, h) {
				loop.Preheader = p
			}
		}
		li.Loops = append(li.Loops, loop)
		li.byHeader[h] = loop
	}

	// Nesting: natural loops are nested or disjoint. Pick the smallest
	// enclosing loop as the parent.
	for _, inner := range li.Loops {
		var parent *Loop
		for _, outer := range li.Loops {
			if inner == outer || len(outer.Blocks) <= len(inner.Blocks) {
				continue
			}
			encloses := true
			for b := range inner.Blocks {
				if !outer.Blocks[b] {
					encloses = false
					break
				}
			}
			if !encloses {
				continue
			}
			if parent == nil || len(outer.Blocks) < len(parent.Blocks) {
				parent = outer
			}
		}
		inner.Parent = parent
		if parent != nil {
			parent.Children = append(parent.Children, inner)
		}
	}
	for _, loop := range li.Loops {
		depth := 0
		for p := loop.Parent; p != nil; p = p.Parent {
			depth++
		}
		loop.Depth = depth
	}
	return li
}

// LoopFor returns the loop with header h, or nil.
func (li *LoopInfo) LoopFor(h *Block) *Loop {
	if li == nil || h == nil {
		return nil
	}
	return li.byHeader[h]
}

// InnermostFirst returns a copy of Loops ordered innermost first (by block
// count, then header name), matching the ordering used by loop optimization
// passes.
func (li *LoopInfo) InnermostFirst() []*Loop {
	if li == nil || len(li.Loops) == 0 {
		return nil
	}
	out := append([]*Loop(nil), li.Loops...)
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].Blocks) != len(out[j].Blocks) {
			return len(out[i].Blocks) < len(out[j].Blocks)
		}
		return out[i].Header.Name < out[j].Header.Name
	})
	return out
}

func blockUncondBranchTo(b, target *Block) bool {
	if b == nil || target == nil || len(b.Instrs) == 0 {
		return false
	}
	term := b.Instrs[len(b.Instrs)-1]
	return term != nil && term.Op == OpBr && term.Target == target
}

func blockBranchesTo(b, target *Block) bool {
	if b == nil || target == nil || len(b.Instrs) == 0 {
		return false
	}
	term := b.Instrs[len(b.Instrs)-1]
	if term == nil {
		return false
	}
	switch term.Op {
	case OpBr:
		return term.Target == target
	case OpCondBr:
		return term.True == target || term.False == target
	}
	return false
}
