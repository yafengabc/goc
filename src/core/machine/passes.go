package machine

// CopyPropagate removes register-to-register copies (mv vDst, vSrc) by
// replacing all uses of vDst with vSrc. It is the machine-level counterpart of
// QBE's copy pass and is target independent; returns the number of moves
// removed.
func CopyPropagate(fn *Function) int {
	if fn == nil {
		return 0
	}
	removed := 0
	for {
		var dst, src int
		var moveBlock *Block
		var moveIdx = -1
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			for i, in := range b.Instrs {
				if in == nil || in.Op != OpMv || in.Dst < 0 || len(in.Args) != 1 {
					continue
				}
				a := in.Args[0]
				if a.Kind != OpndReg || a.Offset != 0 || a.Reg == in.Dst {
					continue
				}
				dst, src, moveBlock, moveIdx = in.Dst, a.Reg, b, i
				break
			}
			if moveBlock != nil {
				break
			}
		}
		if moveBlock == nil {
			return removed
		}
		replace := func(op Operand) Operand {
			if op.Kind == OpndReg && op.Reg == dst {
				return Operand{Kind: OpndReg, Reg: src, Offset: op.Offset}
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
					in.Args[i] = replace(in.Args[i])
				}
				for i := range in.Phi {
					in.Phi[i].Value = replace(in.Phi[i].Value)
				}
			}
		}
		moveBlock.Instrs = append(moveBlock.Instrs[:moveIdx], moveBlock.Instrs[moveIdx+1:]...)
		removed++
	}
}

// DeadCodeElim removes unused pure instructions (including trivial phis and
// select results) from a machine function. It returns the number of
// instructions removed.
func DeadCodeElim(fn *Function) int {
	if fn == nil {
		return 0
	}
	removed := 0
	for {
		uses := map[int]int{}
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			for _, in := range b.Instrs {
				if in == nil {
					continue
				}
				for _, a := range in.Args {
					if a.Kind == OpndReg {
						uses[a.Reg]++
					}
				}
				for _, inc := range in.Phi {
					if inc.Value.Kind == OpndReg {
						uses[inc.Value.Reg]++
					}
				}
			}
		}
		changed := false
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			kept := b.Instrs[:0]
			for _, in := range b.Instrs {
				if in != nil && in.Op.IsPure() && in.Dst >= 0 && uses[in.Dst] == 0 {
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
