package machine

// LayoutBlocks greedily reorders basic blocks to increase fallthrough and
// reduce explicit jumps. For each unconditional branch A -> B it tries moving
// A immediately before B (cold stub beside its target) or B immediately after A
// and accepts only a strict reduction in the target-independent jump cost
// (OpBr, CondBr/Switch, and target-private terminators). Entry stays first;
// terminator targets and phi incoming block indices are remapped after the
// final order is chosen. It returns the number of jumps removed.
func LayoutBlocks(fn *Function) int {
	if fn == nil || len(fn.Blocks) < 2 || fn.Entry < 0 || fn.Entry >= len(fn.Blocks) {
		return 0
	}
	n := len(fn.Blocks)
	for _, b := range fn.Blocks {
		if b == nil {
			return 0
		}
	}
	order := make([]int, n)
	for i := range order {
		order[i] = i
	}
	base := layoutOrderCost(fn, order)
	cfg := BuildCFG(fn)
	greedy := func(onlyBr bool) ([]int, int) {
		cur := append([]int(nil), order...)
		curBest := base
		maxRounds := n + 16
		for round := 0; round < maxRounds; round++ {
			bestCand := []int(nil)
			bestCost := curBest
			for i := 0; i < n; i++ {
				b := fn.Blocks[i]
				if b == nil || len(b.Instrs) == 0 {
					continue
				}
				targets := cfg.Succs[i]
				if onlyBr {
					last := b.Instrs[len(b.Instrs)-1]
					if last == nil || last.Op != OpBr {
						continue
					}
					targets = []int{last.Target}
				}
				for _, j := range targets {
					if j < 0 || j >= n || j == i {
						continue
					}
					var cands [][]int
					if i != fn.Entry {
						if cand, ok := layoutMoveBefore(cur, i, j); ok {
							cands = append(cands, cand)
						}
					}
					if j != fn.Entry {
						if cand, ok := layoutMoveAfter(cur, i, j); ok {
							cands = append(cands, cand)
						}
					}
					for _, cand := range cands {
						if cand[0] != fn.Entry {
							continue
						}
						c := layoutOrderCost(fn, cand)
						if c < bestCost {
							bestCand = cand
							bestCost = c
						}
					}
				}
			}
			if bestCand == nil {
				break
			}
			cur = bestCand
			curBest = bestCost
		}
		return cur, curBest
	}
	orderBr, costBr := greedy(true)
	orderAll, costAll := greedy(false)
	order, best := orderBr, costBr
	if costAll < costBr {
		order, best = orderAll, costAll
	}
	if best >= base {
		return 0
	}
	oldToNew := make([]int, n)
	for pos, old := range order {
		oldToNew[old] = pos
	}
	remap := func(old int) int {
		if old < 0 || old >= n {
			return old
		}
		return oldToNew[old]
	}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			switch in.Op {
			case OpBr:
				in.Target = remap(in.Target)
			case OpCondBr:
				in.True = remap(in.True)
				in.False = remap(in.False)
			case OpSwitch:
				in.Default = remap(in.Default)
				for ci := range in.Cases {
					in.Cases[ci].Dest = remap(in.Cases[ci].Dest)
				}
			case OpPhi:
				for pi := range in.Phi {
					in.Phi[pi].Block = remap(in.Phi[pi].Block)
				}
			default:
				if in.Op.IsTargetSpecific() {
					sw, cond, uncond := targetTerminatorShape(in)
					switch {
					case sw:
						in.Default = remap(in.Default)
						for ci := range in.Cases {
							in.Cases[ci].Dest = remap(in.Cases[ci].Dest)
						}
					case cond:
						in.True = remap(in.True)
						in.False = remap(in.False)
					case uncond:
						in.Target = remap(in.Target)
					}
				}
			}
		}
	}
	reordered := make([]*Block, n)
	for pos, old := range order {
		reordered[pos] = fn.Blocks[old]
		reordered[pos].Index = pos
	}
	fn.Blocks = reordered
	fn.Entry = oldToNew[fn.Entry]
	return base - best
}

// layoutOrderCost estimates the number of explicit jmp instructions an order
// would need beyond conditional branches, matching the x64/RV32 fallthrough
// emission rules (one successor placed next avoids the extra jump).
func layoutOrderCost(fn *Function, order []int) int {
	cost := 0
	for pos, old := range order {
		b := fn.Blocks[old]
		if b == nil || len(b.Instrs) == 0 {
			continue
		}
		next := -1
		if pos+1 < len(order) {
			next = order[pos+1]
		}
		last := b.Instrs[len(b.Instrs)-1]
		if last == nil {
			continue
		}
		switch last.Op {
		case OpBr:
			if last.Target != next {
				cost++
			}
		case OpCondBr:
			if last.True == last.False {
				if last.True != next {
					cost++
				}
			} else if last.True != next && last.False != next {
				cost++
			}
		case OpSwitch:
			if last.Default != next {
				cost++
			}
		default:
			if last.Op.IsTargetSpecific() {
				sw, cond, uncond := targetTerminatorShape(last)
				switch {
				case sw:
					if last.Default != next {
						cost++
					}
				case cond:
					if last.True == last.False {
						if last.True != next {
							cost++
						}
					} else if last.True != next && last.False != next {
						cost++
					}
				case uncond:
					if last.Target != next {
						cost++
					}
				}
			}
		}
	}
	return cost
}

func layoutWithout(order []int, val int) []int {
	out := make([]int, 0, len(order))
	for _, x := range order {
		if x != val {
			out = append(out, x)
		}
	}
	return out
}

func layoutIndexOf(order []int, val int) int {
	for i, x := range order {
		if x == val {
			return i
		}
	}
	return -1
}

func layoutMoveBefore(order []int, src, dst int) ([]int, bool) {
	if src == dst {
		return nil, false
	}
	rest := layoutWithout(order, src)
	pos := layoutIndexOf(rest, dst)
	if pos < 0 || pos == 0 {
		return nil, false
	}
	out := make([]int, 0, len(order))
	out = append(out, rest[:pos]...)
	out = append(out, src)
	out = append(out, rest[pos:]...)
	return out, true
}

func layoutMoveAfter(order []int, src, dst int) ([]int, bool) {
	if src == dst {
		return nil, false
	}
	rest := layoutWithout(order, dst)
	pos := layoutIndexOf(rest, src)
	if pos < 0 || pos+1 >= len(order) {
		return nil, false
	}
	out := make([]int, 0, len(order))
	out = append(out, rest[:pos+1]...)
	out = append(out, dst)
	out = append(out, rest[pos+1:]...)
	return out, true
}
