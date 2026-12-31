package core

// Thread boolean-phi branches through their predecessors.
//
// Short-circuit && / || and ternary conditions often lower to a merge block
// that only selects an i1 value and immediately branches on it:
//
//	P1: ...; condbr c, P2, M      P1: ...; condbr c, P2, Exit
//	P2: ...; v = cmp ...; jmp M   P2: ...; v = cmp ...; condbr v, Body, Exit
//	M:  b = phi [P1: 0], [P2: v]  =>   (M and the redundant phi disappear)
//	    condbr b, Body, Exit
//
// Each incoming edge of M is redirected according to the phi's incoming value:
// a constant 0/1 edge goes directly to the false/true target, while a dynamic
// i1 value turns the predecessor's jump into a conditional branch. When the
// predecessor itself ends in a conditional branch with M on one side and a
// dynamic value arrives, a small edge block carries the second branch.
//
// Only a merge block consisting of exactly one phi plus its condbr, with the
// phi used only by that branch, is threaded. Target phis are updated to replace
// the old incoming edge from M with the new predecessor (or edge block) edges.

type threadEdgeInfo struct {
	block    *Block
	side     int // 0 = unconditional br, 1 = condbr true, 2 = condbr false
	val      *Value
	constVal int // -1 dynamic, otherwise 0/1
}

func runThreadPhiBranches(fn *Function) bool {
	if fn == nil || len(fn.Blocks) < 2 {
		return false
	}
	uses := map[*Value]int{}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			for _, a := range in.Args {
				if a != nil {
					uses[a]++
				}
			}
			if in.Indirect != nil {
				uses[in.Indirect]++
			}
			for _, inc := range in.Incoming {
				if inc.Value != nil {
					uses[inc.Value]++
				}
			}
		}
	}
	cfg := BuildCFG(fn)
	for _, m := range fn.Blocks {
		if m == nil || m == fn.Entry || len(m.Instrs) != 2 {
			continue
		}
		phi, br := m.Instrs[0], m.Instrs[1]
		if phi == nil || phi.Op != OpPhi || br == nil || br.Op != OpCondBr ||
			len(br.Args) != 1 || br.Args[0] == nil || phi.Result == nil {
			continue
		}
		if br.Args[0] != phi.Result || uses[phi.Result] != 1 {
			continue
		}
		if phi.Result.Type == nil || !phi.Result.Type.Equal(I1) {
			continue
		}
		if br.True == nil || br.False == nil || br.True == br.False ||
			br.True == m || br.False == m || br.True == fn.Entry || br.False == fn.Entry {
			continue
		}
		preds := cfg.Preds[m]
		if len(preds) == 0 || len(phi.Incoming) != len(preds) {
			continue
		}
		byPred := map[*Block]*Value{}
		ok := true
		for _, inc := range phi.Incoming {
			if inc.Block == nil || inc.Value == nil {
				ok = false
				break
			}
			if _, dup := byPred[inc.Block]; dup {
				ok = false
				break
			}
			byPred[inc.Block] = inc.Value
		}
		if !ok {
			continue
		}

		var infos []threadEdgeInfo
		seenPred := map[*Block]bool{}
		for _, p := range preds {
			if p == nil || p == m || seenPred[p] {
				ok = false
				break
			}
			seenPred[p] = true
			val, exists := byPred[p]
			if !exists || val == nil || val.Type == nil || !val.Type.Equal(I1) {
				ok = false
				break
			}
			info := threadEdgeInfo{block: p, val: val, constVal: -1}
			if val.Kind == VConstInt {
				if val.Int != 0 && val.Int != 1 {
					ok = false
					break
				}
				info.constVal = int(val.Int)
			}
			if len(p.Instrs) == 0 {
				ok = false
				break
			}
			pt := p.Instrs[len(p.Instrs)-1]
			if pt == nil {
				ok = false
				break
			}
			switch pt.Op {
			case OpBr:
				if pt.Target != m {
					ok = false
					break
				}
				info.side = 0
			case OpCondBr:
				if pt.True != m && pt.False != m {
					ok = false
					break
				}
				if pt.True == m && pt.False == m {
					ok = false
					break
				}
				if pt.True == m {
					info.side = 1
					// A constant edge must not collapse both branch
					// outcomes onto the same target block.
					if info.constVal >= 0 {
						chosen := br.True
						if info.constVal == 0 {
							chosen = br.False
						}
						if chosen == pt.False {
							ok = false
						}
					}
				} else {
					info.side = 2
					if info.constVal >= 0 {
						chosen := br.True
						if info.constVal == 0 {
							chosen = br.False
						}
						if chosen == pt.True {
							ok = false
						}
					}
				}
			default:
				ok = false
			}
			if !ok {
				break
			}
			infos = append(infos, info)
		}
		if !ok || len(infos) == 0 {
			continue
		}

		var flowsTrue, flowsFalse []*Block
		for _, info := range infos {
			p := info.block
			pt := p.Instrs[len(p.Instrs)-1]
			switch info.side {
			case 0: // unconditional branch to M
				if info.constVal >= 0 {
					dst := br.True
					if info.constVal == 0 {
						dst = br.False
					}
					pt.Target = dst
					if dst == br.True {
						flowsTrue = append(flowsTrue, p)
					} else {
						flowsFalse = append(flowsFalse, p)
					}
				} else {
					pt.Op = OpCondBr
					pt.Args = []*Value{info.val}
					pt.Target = nil
					pt.True, pt.False = br.True, br.False
					flowsTrue = append(flowsTrue, p)
					flowsFalse = append(flowsFalse, p)
				}
			case 1, 2: // one side of an existing conditional branch
				if info.constVal >= 0 {
					dst := br.True
					if info.constVal == 0 {
						dst = br.False
					}
					if info.side == 1 {
						pt.True = dst
					} else {
						pt.False = dst
					}
					if dst == br.True {
						flowsTrue = append(flowsTrue, p)
					} else {
						flowsFalse = append(flowsFalse, p)
					}
				} else {
					// Preserve the predecessor's original condition on its
					// other edge; a tiny edge block carries the second test.
					e := fn.NewBlock("")
					et := &Instr{Op: OpCondBr, Args: []*Value{info.val},
						True: br.True, False: br.False, Line: pt.Line}
					e.Instrs = []*Instr{et}
					if info.side == 1 {
						pt.True = e
					} else {
						pt.False = e
					}
					flowsTrue = append(flowsTrue, e)
					flowsFalse = append(flowsFalse, e)
				}
			}
		}

		// Replace each target's incoming edge from M with the new predecessor
		// (or edge-block) edges that now reach it.
		rewriteTargetPhis := func(target *Block, flows []*Block) {
			if target == nil {
				return
			}
			for _, in := range target.Instrs {
				if in == nil || in.Op != OpPhi {
					break
				}
				var mVal *Value
				hadM := false
				kept := in.Incoming[:0]
				for _, inc := range in.Incoming {
					if inc.Block == m {
						mVal = inc.Value
						hadM = true
						continue
					}
					kept = append(kept, inc)
				}
				if !hadM {
					in.Incoming = kept
					continue
				}
				for _, f := range flows {
					kept = append(kept, PhiIncoming{Value: mVal, Block: f})
				}
				in.Incoming = kept
			}
		}
		rewriteTargetPhis(br.True, flowsTrue)
		rewriteTargetPhis(br.False, flowsFalse)
		return true
	}
	return false
}
