package rir8

// Optimize runs the target-local RIR8/V2 bytecode cleanup pipeline to a
// bounded fixed point: nop removal, trivial-jump threading and unreachable
// block pruning. Branch-length selection/relaxation is deliberately left to
// the encoder.
func Optimize(m *Module) error {
	if m == nil {
		return nil
	}
	if err := m.Verify(); err != nil {
		return err
	}
	for iter := 0; iter < 16; iter++ {
		changes := 0
		changes += removeNops(m)
		changes += threadJumps(m)
		changes += pruneUnreachable(m)
		if changes == 0 {
			break
		}
	}
	return m.Verify()
}

func removeNops(m *Module) int {
	changes := 0
	for _, fn := range m.Functions {
		if fn == nil || fn.External {
			continue
		}
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			out := b.Instrs[:0]
			for _, in := range b.Instrs {
				if in != nil && in.Op == OpNop {
					changes++
					continue
				}
				out = append(out, in)
			}
			b.Instrs = out
		}
	}
	return changes
}

func threadJumps(m *Module) int {
	changes := 0
	for _, fn := range m.Functions {
		if fn == nil || fn.External {
			continue
		}
		redirect := make([]int, len(fn.Blocks))
		for i := range redirect {
			redirect[i] = i
		}
		for i, b := range fn.Blocks {
			if b != nil && len(b.Instrs) == 1 && b.Instrs[0] != nil && b.Instrs[0].Op == OpJmp {
				redirect[i] = b.Instrs[0].Target
			}
		}
		resolve := func(t int) int {
			seen := map[int]bool{}
			for t >= 0 && t < len(redirect) && redirect[t] != t && !seen[t] {
				seen[t] = true
				t = redirect[t]
			}
			return t
		}
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			for _, in := range b.Instrs {
				if in == nil {
					continue
				}
				info, ok := rir8Ops[in.Op]
				if !ok || !info.Branch {
					continue
				}
				nt := resolve(in.Target)
				if nt != in.Target {
					in.Target = nt
					changes++
				}
			}
		}
	}
	return changes
}

func pruneUnreachable(m *Module) int {
	changes := 0
	for _, fn := range m.Functions {
		if fn == nil || fn.External || len(fn.Blocks) == 0 {
			continue
		}
		reach := make([]bool, len(fn.Blocks))
		stack := []int{0}
		reach[0] = true
		for len(stack) > 0 {
			bi := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if bi < 0 || bi >= len(fn.Blocks) || fn.Blocks[bi] == nil {
				continue
			}
			for _, in := range fn.Blocks[bi].Instrs {
				if in == nil {
					continue
				}
				info, ok := rir8Ops[in.Op]
				if !ok || !info.Branch {
					continue
				}
				t := in.Target
				if t >= 0 && t < len(fn.Blocks) && !reach[t] {
					reach[t] = true
					stack = append(stack, t)
				}
			}
		}
		removed := 0
		for _, r := range reach {
			if !r {
				removed++
			}
		}
		if removed == 0 {
			continue
		}
		remap := make([]int, len(fn.Blocks))
		var kept []*Block
		for i, b := range fn.Blocks {
			if reach[i] {
				remap[i] = len(kept)
				kept = append(kept, b)
			} else {
				remap[i] = -1
			}
		}
		for _, b := range kept {
			for _, in := range b.Instrs {
				if in == nil {
					continue
				}
				info, ok := rir8Ops[in.Op]
				if ok && info.Branch {
					in.Target = remap[in.Target]
				}
			}
		}
		fn.Blocks = kept
		changes += removed
	}
	return changes
}
