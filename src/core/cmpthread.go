package core

// Thread branch edges that enter a two-instruction compare/branch block when
// the incoming edge already proves the second comparison's result.
//
//	P: c1 = icmp sgt x, 0; condbr c1, H, E
//	H: c2 = icmp eq  x, 0; condbr c2, Zero, NonZero
//
// On P's true edge x > 0 implies x != 0, so P can branch directly to NonZero
// and H becomes unreachable if this was its only incoming edge. Target phi
// nodes receive the value that previously flowed through H.
//
// The value-set reasoning is width- and signedness-aware: constants are
// interpreted using Value.Type.Bits and each predicate's signed/unsigned
// domain. Only integer widths up to 64 bits are considered; unsupported or
// ambiguous cases are left unchanged.

func flipIntCmpPred(p CmpPred) CmpPred {
	switch p {
	case CmpSlt:
		return CmpSgt
	case CmpSle:
		return CmpSge
	case CmpSgt:
		return CmpSlt
	case CmpSge:
		return CmpSle
	case CmpUlt:
		return CmpUgt
	case CmpUle:
		return CmpUge
	case CmpUgt:
		return CmpUlt
	case CmpUge:
		return CmpUle
	}
	return p
}

func cmpPredSigned(p CmpPred) bool {
	switch p {
	case CmpSlt, CmpSle, CmpSgt, CmpSge:
		return true
	}
	return false
}

func cmpPredOrdered(p CmpPred) bool {
	switch p {
	case CmpSlt, CmpSle, CmpSgt, CmpSge, CmpUlt, CmpUle, CmpUgt, CmpUge:
		return true
	}
	return false
}

// cmpOrderKey maps a bit pattern to an unsigned key whose natural ordering
// matches the signed or unsigned interpretation of the predicate domain.
func cmpOrderKey(raw uint64, bits int, signed bool) uint64 {
	mask := intWidthMask(bits)
	raw &= mask
	if signed {
		return raw ^ (uint64(1) << uint(bits-1))
	}
	return raw
}

func cmpRawFromKey(key uint64, bits int, signed bool) uint64 {
	mask := intWidthMask(bits)
	if signed {
		key ^= uint64(1) << uint(bits-1)
	}
	return key & mask
}

func cmpEvalOrderedKey(p CmpPred, a, b uint64) bool {
	switch p {
	case CmpSlt, CmpUlt:
		return a < b
	case CmpSle, CmpUle:
		return a <= b
	case CmpSgt, CmpUgt:
		return a > b
	case CmpSge, CmpUge:
		return a >= b
	}
	return false
}

func cmpEvalRaw(p CmpPred, aRaw, bRaw uint64, bits int) bool {
	mask := intWidthMask(bits)
	a := aRaw & mask
	b := bRaw & mask
	switch p {
	case CmpEq:
		return a == b
	case CmpNe:
		return a != b
	}
	signed := cmpPredSigned(p)
	return cmpEvalOrderedKey(p, cmpOrderKey(a, bits, signed), cmpOrderKey(b, bits, signed))
}

const (
	cmpSetEmpty = iota
	cmpSetRange
	cmpSetExcept
)

type cmpKeySet struct {
	kind   int
	lo, hi uint64
	val    uint64
	signed bool
}

func cmpNormConstCompare(in *Instr) (x *Value, raw uint64, pred CmpPred, bits int, ok bool) {
	if in == nil || in.Op != OpICmp || len(in.Args) != 2 || in.Args[0] == nil || in.Args[1] == nil {
		return nil, 0, 0, 0, false
	}
	t := in.Args[0].Type
	if t == nil || !t.IsInt() || t.Bits <= 0 || t.Bits > 64 ||
		in.Args[1].Type == nil || !t.Equal(in.Args[1].Type) {
		return nil, 0, 0, 0, false
	}
	x, c := in.Args[0], in.Args[1]
	pred = in.Pred
	if x.Kind == VConstInt && c.Kind != VConstInt {
		x, c = c, x
		pred = flipIntCmpPred(pred)
	}
	if x.Kind == VConstInt || c.Kind != VConstInt {
		return nil, 0, 0, 0, false
	}
	mask := intWidthMask(t.Bits)
	return x, uint64(c.Int) & mask, pred, t.Bits, true
}

// cmpSetForPred returns the set of x values for which `x pred c` evaluates to
// branchResult. Keys are in the predicate's signed/unsigned order domain.
func cmpSetForPred(pred CmpPred, cRaw uint64, bits int, branchResult bool) cmpKeySet {
	if !branchResult {
		var ok bool
		pred, ok = invertIntCmpPred(pred)
		if !ok {
			return cmpKeySet{kind: cmpSetEmpty}
		}
	}
	signed := cmpPredSigned(pred)
	key := cmpOrderKey(cRaw, bits, signed)
	maxKey := intWidthMask(bits)
	mkRange := func(lo, hi uint64) cmpKeySet {
		if lo > hi {
			return cmpKeySet{kind: cmpSetEmpty}
		}
		return cmpKeySet{kind: cmpSetRange, lo: lo, hi: hi, signed: signed}
	}
	switch pred {
	case CmpEq:
		return mkRange(key, key)
	case CmpNe:
		return cmpKeySet{kind: cmpSetExcept, val: key, signed: signed}
	case CmpSlt, CmpUlt:
		if key == 0 {
			return cmpKeySet{kind: cmpSetEmpty}
		}
		return mkRange(0, key-1)
	case CmpSle, CmpUle:
		return mkRange(0, key)
	case CmpSgt, CmpUgt:
		if key == maxKey {
			return cmpKeySet{kind: cmpSetEmpty}
		}
		return mkRange(key+1, maxKey)
	case CmpSge, CmpUge:
		return mkRange(key, maxKey)
	}
	return cmpKeySet{kind: cmpSetEmpty}
}

// cmpSetImplies reports whether the second comparison has a fixed result for
// every value in set. cRaw is the second comparison's constant bit pattern.
func cmpSetImplies(set cmpKeySet, pred CmpPred, cRaw uint64, bits int) (bool, bool) {
	if set.kind == cmpSetEmpty {
		return false, false
	}
	if set.kind == cmpSetRange && set.lo == set.hi {
		raw := cmpRawFromKey(set.lo, bits, set.signed)
		return cmpEvalRaw(pred, raw, cRaw, bits), true
	}
	if set.kind == cmpSetRange {
		switch pred {
		case CmpEq, CmpNe:
			ck := cmpOrderKey(cRaw, bits, set.signed)
			if ck < set.lo || ck > set.hi {
				return pred == CmpNe, true
			}
			return false, false
		}
		if !cmpPredOrdered(pred) || cmpPredSigned(pred) != set.signed {
			return false, false
		}
		ck := cmpOrderKey(cRaw, bits, set.signed)
		a := cmpEvalOrderedKey(pred, set.lo, ck)
		b := cmpEvalOrderedKey(pred, set.hi, ck)
		if a == b {
			return a, true
		}
		return false, false
	}
	if set.kind == cmpSetExcept {
		if pred == CmpEq || pred == CmpNe {
			ck := cmpOrderKey(cRaw, bits, set.signed)
			if ck == set.val {
				return pred == CmpNe, true
			}
			if bits == 1 {
				// A 1-bit domain has exactly two values; excluding one leaves
				// the other as the only possible value.
				return pred == CmpEq, true
			}
		}
	}
	return false, false
}

func runThreadImpliedCompareBranches(fn *Function) bool {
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
	for _, p := range fn.Blocks {
		if p == nil || len(p.Instrs) < 2 {
			continue
		}
		br := p.Instrs[len(p.Instrs)-1]
		cmp := p.Instrs[len(p.Instrs)-2]
		if br == nil || br.Op != OpCondBr || len(br.Args) != 1 || br.Args[0] == nil {
			continue
		}
		if cmp == nil || cmp.Op != OpICmp || cmp.Result == nil || br.Args[0] != cmp.Result {
			continue
		}
		px, pRaw, pPred, bits, ok := cmpNormConstCompare(cmp)
		if !ok {
			continue
		}
		for edge := 0; edge < 2; edge++ {
			target := br.True
			edgeResult := true
			if edge == 1 {
				target = br.False
				edgeResult = false
			}
			if target == nil || target == p || target == fn.Entry || br.True == br.False {
				continue
			}
			h := target
			if len(h.Instrs) != 2 {
				continue
			}
			hcmp, hbr := h.Instrs[0], h.Instrs[1]
			if hcmp == nil || hcmp.Op != OpICmp || hcmp.Result == nil ||
				hbr == nil || hbr.Op != OpCondBr || len(hbr.Args) != 1 ||
				hbr.Args[0] == nil || hbr.Args[0] != hcmp.Result {
				continue
			}
			if hbr.True == nil || hbr.False == nil || hbr.True == hbr.False {
				continue
			}
			if uses[hcmp.Result] != 1 {
				continue
			}
			hx, hRaw, hPred, hBits, hok := cmpNormConstCompare(hcmp)
			if !hok || hx != px || hBits != bits {
				continue
			}
			set := cmpSetForPred(pPred, pRaw, bits, edgeResult)
			res, known := cmpSetImplies(set, hPred, hRaw, bits)
			if !known {
				continue
			}
			newTarget := hbr.True
			if !res {
				newTarget = hbr.False
			}
			if newTarget == nil || newTarget == h || newTarget == p || newTarget == target || newTarget == fn.Entry {
				continue
			}
			other := br.True
			if edge == 1 {
				other = br.False
			}
			if other == newTarget {
				continue
			}
			// Validate that every target phi has an incoming edge from H and
			// that it is the only edge P contributes to newTarget.
			phiBad := false
			for _, in := range newTarget.Instrs {
				if in == nil || in.Op != OpPhi {
					break
				}
				foundH := false
				for _, inc := range in.Incoming {
					if inc.Block == h {
						foundH = true
					}
					if inc.Block == p {
						phiBad = true
						break
					}
				}
				if !foundH || phiBad {
					phiBad = true
					break
				}
			}
			if phiBad {
				continue
			}
			if edge == 0 {
				br.True = newTarget
			} else {
				br.False = newTarget
			}
			for _, in := range newTarget.Instrs {
				if in == nil || in.Op != OpPhi {
					break
				}
				var val *Value
				for _, inc := range in.Incoming {
					if inc.Block == h {
						val = inc.Value
						break
					}
				}
				in.Incoming = append(in.Incoming, PhiIncoming{Value: val, Block: p})
			}
			return true
		}
	}
	return false
}
