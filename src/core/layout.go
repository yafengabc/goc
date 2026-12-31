package core

// LayoutBlocks reorders each function's reachable blocks using a deterministic
// greedy fallthrough layout. The entry block stays first; after each block the
// layout prefers an unplaced successor (true/default/likely-taken first) so the
// backend can fall through instead of emitting an extra jmp. Deferred branch
// targets are laid out after the current trace ends. Semantics and SSA/phi
// operands are unchanged; only Block order and Index are updated.

func layoutBlockSuccessors(b *Block) []*Block {
	if b == nil || len(b.Instrs) == 0 {
		return nil
	}
	term := b.Instrs[len(b.Instrs)-1]
	if term == nil {
		return nil
	}
	var raw []*Block
	switch term.Op {
	case OpBr:
		raw = []*Block{term.Target}
	case OpCondBr:
		raw = []*Block{term.True, term.False}
	case OpSwitch:
		raw = append(raw, term.Default)
		for _, c := range term.Cases {
			raw = append(raw, c.Dest)
		}
	}
	seen := map[*Block]bool{}
	out := make([]*Block, 0, len(raw))
	for _, s := range raw {
		if s != nil && !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

func layoutFunctionBlocks(fn *Function) {
	if fn == nil || len(fn.Blocks) < 2 || fn.Entry == nil {
		return
	}
	orig := append([]*Block(nil), fn.Blocks...)
	placed := make(map[*Block]bool, len(orig))
	order := make([]*Block, 0, len(orig))
	var deferred []*Block
	deferredSet := map[*Block]bool{}
	addDeferred := func(b *Block) {
		if b != nil && !placed[b] && !deferredSet[b] {
			deferredSet[b] = true
			deferred = append(deferred, b)
		}
	}

	cur := fn.Entry
	placed[cur] = true
	order = append(order, cur)
	for len(order) < len(orig) {
		var next *Block
		succs := layoutBlockSuccessors(cur)
		for _, s := range succs {
			if !placed[s] {
				next = s
				break
			}
		}
		for _, s := range succs {
			if s != next {
				addDeferred(s)
			}
		}
		if next == nil {
			for len(deferred) > 0 {
				b := deferred[len(deferred)-1]
				deferred = deferred[:len(deferred)-1]
				if !placed[b] {
					next = b
					break
				}
			}
		}
		if next == nil {
			for _, b := range orig {
				if b != nil && !placed[b] {
					next = b
					break
				}
			}
		}
		if next == nil {
			break
		}
		placed[next] = true
		order = append(order, next)
		cur = next
	}
	for _, b := range orig {
		if b != nil && !placed[b] {
			placed[b] = true
			order = append(order, b)
		}
	}
	for i, b := range order {
		b.Index = i
	}
	fn.Blocks = order
}

// LayoutBlocks applies greedy fallthrough layout to all functions in m. It is
// intended to run after CFG-changing optimization and before code emission.
func LayoutBlocks(m *Module) {
	if m == nil {
		return
	}
	for _, fn := range m.Functions {
		if fn == nil || fn.External {
			continue
		}
		layoutFunctionBlocks(fn)
	}
}
