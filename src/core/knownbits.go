package core

// Typed known-bits analysis and rewriting.
//
// For every <=64-bit integer SSA value we track bits that are provably always
// zero or always one. The analysis is a forward must-analysis with optimistic
// loop-phi handling: a phi starts "top" (no information yet), ignore incoming
// edges whose values are still top, and intersect all remaining incoming
// facts. If the optimistic fixed point does not converge, we fall back to
// constants only so a non-converged state can never justify an unsound fold.
//
// Rewrites only use facts that hold on every execution path:
//   - fully known results become integer constants
//   - `and`/`or` whose other operand adds no possible bits become that operand
//   - arithmetic right shift of a known-nonnegative value becomes logical
//   - integer comparisons proven by known-bit ranges fold to true/false
//   - selects with a known-constant condition choose their arm
//
// All masks and results are derived from Value.Type.Bits, so the pass is
// width-generic for 32/64-bit and narrow integer targets.

type kbPair struct {
	zero uint64
	one  uint64
}

func kbMask(t *Type) (uint64, int, bool) {
	if t == nil || !t.IsInt() || t.Bits <= 0 || t.Bits > 64 {
		return 0, 0, false
	}
	return intWidthMask(t.Bits), t.Bits, true
}

func kbClean(zero, one, mask uint64) kbPair {
	zero &= mask
	one &= mask
	conflict := zero & one
	return kbPair{zero: zero &^ conflict, one: one &^ conflict}
}

func kbConstValue(v *Value, mask uint64) kbPair {
	one := uint64(v.Int) & mask
	return kbPair{zero: ^one & mask, one: one}
}

func kbConstKB(kb kbPair, mask uint64) (uint64, bool) {
	if (kb.zero|kb.one)&mask != mask {
		return 0, false
	}
	return kb.one & mask, true
}

// kbTrailingZeros returns how many low bits of kb are known zero.
func kbTrailingZeros(kb kbPair, bits int) int {
	n := 0
	for n < bits {
		if kb.zero&(uint64(1)<<uint(n)) == 0 {
			break
		}
		n++
	}
	return n
}

func kbTrailingMask(bits int) uint64 {
	if bits <= 0 {
		return 0
	}
	if bits >= 64 {
		return ^uint64(0)
	}
	return (uint64(1) << uint(bits)) - 1
}

// kbAddSub computes known bits for x+y or x-y using per-bit possible-value
// sets. Unknown carry correlations are over-approximated, which keeps the
// result sound (facts may be lost but never invented).
func kbAddSub(x, y kbPair, mask uint64, bits int, sub bool) kbPair {
	yz, yo := y.zero, y.one
	if sub {
		// x - y == x + ^y + 1 (mod 2^bits)
		yz, yo = y.one, y.zero
	}
	// Possible-value set: bit0 = value 0 possible, bit1 = value 1 possible.
	const (
		valZero = uint8(1)
		valOne  = uint8(2)
		valBoth = valZero | valOne
	)
	carry := valZero
	if sub {
		carry = valOne
	}
	var zero, one uint64
	for i := 0; i < bits; i++ {
		bit := uint64(1) << uint(i)
		xp := uint8(0)
		if x.zero&bit == 0 {
			xp |= valOne
		}
		if x.one&bit == 0 {
			xp |= valZero
		}
		yp := uint8(0)
		if yz&bit == 0 {
			yp |= valOne
		}
		if yo&bit == 0 {
			yp |= valZero
		}
		sumPossible := uint8(0)
		nextCarry := uint8(0)
		for xb := 0; xb <= 1; xb++ {
			if xp&(uint8(1)<<uint(xb)) == 0 {
				continue
			}
			for yb := 0; yb <= 1; yb++ {
				if yp&(uint8(1)<<uint(yb)) == 0 {
					continue
				}
				for cb := 0; cb <= 1; cb++ {
					if carry&(uint8(1)<<uint(cb)) == 0 {
						continue
					}
					total := xb + yb + cb
					sumPossible |= uint8(1) << uint(total&1)
					nextCarry |= uint8(1) << uint(total>>1)
				}
			}
		}
		if sumPossible == valZero {
			zero |= bit
		} else if sumPossible == valOne {
			one |= bit
		}
		carry = nextCarry
	}
	return kbClean(zero, one, mask)
}

func kbTransfer(in *Instr, opBits func(*Value) kbPair, mask uint64, bits int) kbPair {
	if in == nil || len(in.Args) == 0 {
		return kbPair{}
	}
	binary := func() (kbPair, kbPair, bool) {
		if len(in.Args) != 2 || in.Args[0] == nil || in.Args[1] == nil {
			return kbPair{}, kbPair{}, false
		}
		return opBits(in.Args[0]), opBits(in.Args[1]), true
	}
	switch in.Op {
	case OpAnd:
		x, y, ok := binary()
		if !ok {
			return kbPair{}
		}
		return kbClean(x.zero|y.zero, x.one&y.one, mask)
	case OpOr:
		x, y, ok := binary()
		if !ok {
			return kbPair{}
		}
		return kbClean(x.zero&y.zero, x.one|y.one, mask)
	case OpXor:
		x, y, ok := binary()
		if !ok {
			return kbPair{}
		}
		z := (x.zero & y.zero) | (x.one & y.one)
		o := (x.zero & y.one) | (x.one & y.zero)
		return kbClean(z, o, mask)
	case OpAdd, OpSub:
		x, y, ok := binary()
		if !ok {
			return kbPair{}
		}
		return kbAddSub(x, y, mask, bits, in.Op == OpSub)
	case OpMul:
		x, y, ok := binary()
		if !ok {
			return kbPair{}
		}
		tz := kbTrailingZeros(x, bits) + kbTrailingZeros(y, bits)
		if tz > bits {
			tz = bits
		}
		return kbClean(kbTrailingMask(tz)&mask, 0, mask)
	case OpShl, OpLShr, OpAShr:
		if len(in.Args) != 2 || in.Args[0] == nil || in.Args[1] == nil {
			return kbPair{}
		}
		k := in.Args[1]
		if k.Kind != VConstInt || k.Int < 0 || k.Int >= int64(bits) {
			return kbPair{}
		}
		shift := int(k.Int)
		x := opBits(in.Args[0])
		if shift == 0 {
			return kbClean(x.zero, x.one, mask)
		}
		switch in.Op {
		case OpShl:
			low := (uint64(1) << uint(shift)) - 1
			z := ((x.zero << uint(shift)) | low) & mask
			o := (x.one << uint(shift)) & mask
			return kbClean(z, o, mask)
		case OpLShr:
			top := mask &^ ((uint64(1) << uint(bits-shift)) - 1)
			z := ((x.zero >> uint(shift)) | top) & mask
			o := (x.one >> uint(shift)) & mask
			return kbClean(z, o, mask)
		default: // OpAShr
			top := mask &^ ((uint64(1) << uint(bits-shift)) - 1)
			z := (x.zero >> uint(shift)) & mask
			o := (x.one >> uint(shift)) & mask
			sign := uint64(1) << uint(bits-1)
			if x.zero&sign != 0 {
				z |= top
			} else if x.one&sign != 0 {
				o |= top
			}
			return kbClean(z, o, mask)
		}
	case OpZExt:
		if len(in.Args) != 1 || in.Args[0] == nil {
			return kbPair{}
		}
		srcMask, srcBits, ok := kbMask(in.Args[0].Type)
		if !ok || in.Result == nil || in.Result.Type == nil || !in.Result.Type.IsInt() {
			return kbPair{}
		}
		dstBits := in.Result.Type.Bits
		if dstBits < srcBits {
			return kbPair{}
		}
		x := opBits(in.Args[0])
		z := x.zero & srcMask
		o := x.one & srcMask
		if dstBits > srcBits {
			z |= mask &^ srcMask
		}
		return kbClean(z, o, mask)
	case OpSExt:
		if len(in.Args) != 1 || in.Args[0] == nil {
			return kbPair{}
		}
		srcMask, srcBits, ok := kbMask(in.Args[0].Type)
		if !ok || in.Result == nil || in.Result.Type == nil || !in.Result.Type.IsInt() {
			return kbPair{}
		}
		dstBits := in.Result.Type.Bits
		if dstBits < srcBits {
			return kbPair{}
		}
		x := opBits(in.Args[0])
		z := x.zero & srcMask
		o := x.one & srcMask
		if dstBits > srcBits {
			high := mask &^ srcMask
			sign := uint64(1) << uint(srcBits-1)
			if x.zero&sign != 0 {
				z |= high
			} else if x.one&sign != 0 {
				o |= high
			}
		}
		return kbClean(z, o, mask)
	case OpTrunc:
		if len(in.Args) != 1 || in.Args[0] == nil {
			return kbPair{}
		}
		x := opBits(in.Args[0])
		return kbClean(x.zero&mask, x.one&mask, mask)
	case OpBitCast:
		if len(in.Args) != 1 || in.Args[0] == nil || in.Args[0].Type == nil ||
			!in.Args[0].Type.IsInt() || in.Args[0].Type.Bits != bits {
			return kbPair{}
		}
		x := opBits(in.Args[0])
		return kbClean(x.zero&mask, x.one&mask, mask)
	case OpSelect:
		if len(in.Args) != 3 || in.Args[0] == nil || in.Args[1] == nil || in.Args[2] == nil {
			return kbPair{}
		}
		cond := opBits(in.Args[0])
		if cMask, _, ok := kbMask(in.Args[0].Type); ok {
			if cv, known := kbConstKB(cond, cMask); known {
				if cv != 0 {
					return opBits(in.Args[1])
				}
				return opBits(in.Args[2])
			}
		}
		a := opBits(in.Args[1])
		b := opBits(in.Args[2])
		return kbClean(a.zero&b.zero, a.one&b.one, mask)
	default:
		return kbPair{}
	}
}

func computeFunctionKnownBits(fn *Function) map[*Value]kbPair {
	if fn == nil {
		return nil
	}
	tracked := make([]*Value, 0, len(fn.Values))
	known := make(map[*Value]kbPair, len(fn.Values))
	isPhi := map[*Value]bool{}
	for _, v := range fn.Values {
		if v == nil || v.Type == nil || !v.Type.IsInt() {
			continue
		}
		mask, _, ok := kbMask(v.Type)
		if !ok {
			continue
		}
		tracked = append(tracked, v)
		if v.Kind == VConstInt {
			known[v] = kbConstValue(v, mask)
		} else {
			known[v] = kbPair{}
		}
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && in.Op == OpPhi && in.Result != nil {
				if _, ok := known[in.Result]; ok {
					isPhi[in.Result] = true
				}
			}
		}
	}
	top := map[*Value]bool{}
	for v := range isPhi {
		top[v] = true
	}
	maxIter := len(tracked) + 8
	if maxIter > 256 {
		maxIter = 256
	}
	if maxIter < 8 {
		maxIter = 8
	}
	for iter := 0; iter < maxIter; iter++ {
		next := make(map[*Value]kbPair, len(known))
		for k, v := range known {
			next[k] = v
		}
		opBits := func(v *Value) kbPair {
			if v == nil || v.Type == nil || !v.Type.IsInt() {
				return kbPair{}
			}
			if v.Kind == VConstInt {
				if m, _, ok := kbMask(v.Type); ok {
					return kbConstValue(v, m)
				}
				return kbPair{}
			}
			if top[v] {
				return kbPair{}
			}
			kb, ok := known[v]
			if !ok {
				return kbPair{}
			}
			return kb
		}
		nextTop := map[*Value]bool{}
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			for _, in := range b.Instrs {
				if in == nil || in.Result == nil {
					continue
				}
				res := in.Result
				mask, bits, ok := kbMask(res.Type)
				if !ok {
					continue
				}
				if _, trackedVal := known[res]; !trackedVal {
					continue
				}
				if isPhi[res] {
					z, o := mask, mask
					count := 0
					for _, inc := range in.Incoming {
						v := inc.Value
						if v == nil || v == res || top[v] {
							continue
						}
						kb := opBits(v)
						z &= kb.zero
						o &= kb.one
						count++
					}
					if count == 0 {
						nextTop[res] = true
						next[res] = kbPair{}
					} else {
						next[res] = kbClean(z, o, mask)
					}
					continue
				}
				next[res] = kbTransfer(in, opBits, mask, bits)
			}
		}
		changed := false
		for _, v := range tracked {
			if v.Kind == VConstInt {
				continue
			}
			if next[v] != known[v] || nextTop[v] != top[v] {
				changed = true
				break
			}
		}
		known, top = next, nextTop
		if !changed {
			if len(top) != 0 {
				break
			}
			return known
		}
	}
	// Conservative fallback: only constants are unconditionally exact.
	safe := make(map[*Value]kbPair, len(tracked))
	for _, v := range tracked {
		if v.Kind == VConstInt {
			if mask, _, ok := kbMask(v.Type); ok {
				safe[v] = kbConstValue(v, mask)
			}
		}
	}
	return safe
}

func kbUnsignedRange(kb kbPair, mask uint64) (uint64, uint64) {
	lo := kb.one & mask
	hi := (kb.one | (mask &^ kb.zero)) & mask
	return lo, hi
}

func kbToSigned(u uint64, bits int, mask uint64) int64 {
	if bits < 64 && u&(uint64(1)<<uint(bits-1)) != 0 {
		return int64(u | ^mask)
	}
	return int64(u)
}

func kbSignedRange(kb kbPair, bits int, mask uint64) (int64, int64) {
	sign := uint64(1) << uint(bits-1)
	if kb.zero&sign != 0 {
		lo, hi := kbUnsignedRange(kb, mask)
		return kbToSigned(lo, bits, mask), kbToSigned(hi, bits, mask)
	}
	if kb.one&sign != 0 {
		lo, hi := kbUnsignedRange(kb, mask)
		return kbToSigned(lo, bits, mask), kbToSigned(hi, bits, mask)
	}
	// Sign unknown: the minimum signed value uses sign=1 and all unknown
	// lower bits 0; the maximum uses sign=0 and all unknown lower bits 1.
	minU := ((kb.one &^ sign) | sign) & mask
	maxU := (kb.one | ((mask &^ kb.zero) &^ sign)) & mask
	return kbToSigned(minU, bits, mask), kbToSigned(maxU, bits, mask)
}

func foldICmpKnownBits(fn *Function, in *Instr, bitsOf func(*Value) kbPair) *Value {
	if fn == nil || in == nil || len(in.Args) != 2 || in.Args[0] == nil || in.Args[1] == nil {
		return nil
	}
	t := in.Args[0].Type
	if t == nil || in.Args[1].Type == nil || !t.Equal(in.Args[1].Type) {
		return nil
	}
	mask, bits, ok := kbMask(t)
	if !ok {
		return nil
	}
	x := bitsOf(in.Args[0])
	y := bitsOf(in.Args[1])
	result := func(v int64) *Value { return intConstValue(fn, I1, v) }
	switch in.Pred {
	case CmpEq, CmpNe:
		// A bit known zero on one side and known one on the other proves
		// inequality even when neither operand is a constant.
		if ((x.zero & y.one) | (x.one & y.zero)) != 0 {
			if in.Pred == CmpNe {
				return result(1)
			}
			return result(0)
		}
		if _, xk := kbConstKB(x, mask); xk {
			if _, yk := kbConstKB(y, mask); yk {
				if in.Pred == CmpEq {
					return result(1)
				}
				return result(0)
			}
		}
		return nil
	case CmpUlt, CmpUle, CmpUgt, CmpUge:
		xlo, xhi := kbUnsignedRange(x, mask)
		ylo, yhi := kbUnsignedRange(y, mask)
		proven := false
		value := int64(0)
		switch in.Pred {
		case CmpUlt:
			if xhi < ylo {
				proven, value = true, 1
			} else if xlo >= yhi {
				proven, value = true, 0
			}
		case CmpUle:
			if xhi <= ylo {
				proven, value = true, 1
			} else if xlo > yhi {
				proven, value = true, 0
			}
		case CmpUgt:
			if xlo > yhi {
				proven, value = true, 1
			} else if xhi <= ylo {
				proven, value = true, 0
			}
		case CmpUge:
			if xlo >= yhi {
				proven, value = true, 1
			} else if xhi < ylo {
				proven, value = true, 0
			}
		}
		if proven {
			return result(value)
		}
		return nil
	case CmpSlt, CmpSle, CmpSgt, CmpSge:
		xlo, xhi := kbSignedRange(x, bits, mask)
		ylo, yhi := kbSignedRange(y, bits, mask)
		proven := false
		value := int64(0)
		switch in.Pred {
		case CmpSlt:
			if xhi < ylo {
				proven, value = true, 1
			} else if xlo >= yhi {
				proven, value = true, 0
			}
		case CmpSle:
			if xhi <= ylo {
				proven, value = true, 1
			} else if xlo > yhi {
				proven, value = true, 0
			}
		case CmpSgt:
			if xlo > yhi {
				proven, value = true, 1
			} else if xhi <= ylo {
				proven, value = true, 0
			}
		case CmpSge:
			if xlo >= yhi {
				proven, value = true, 1
			} else if xhi < ylo {
				proven, value = true, 0
			}
		}
		if proven {
			return result(value)
		}
		return nil
	}
	return nil
}

// runKnownBits simplifies integer instructions using known-bit facts and
// records replacements in repl. In-place opcode changes (ashr -> lshr) are
// returned as changed directly.
func runKnownBits(fn *Function, repl map[*Value]*Value) bool {
	if fn == nil {
		return false
	}
	known := computeFunctionKnownBits(fn)
	bitsOf := func(v *Value) kbPair {
		if v == nil || v.Type == nil || !v.Type.IsInt() {
			return kbPair{}
		}
		mask, _, ok := kbMask(v.Type)
		if !ok {
			return kbPair{}
		}
		if v.Kind == VConstInt {
			return kbConstValue(v, mask)
		}
		kb, ok := known[v]
		if !ok {
			return kbPair{}
		}
		return kb
	}
	changed := false
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Result == nil || in.Result.Type == nil || !in.Result.Type.IsInt() {
				continue
			}
			mask, bits, ok := kbMask(in.Result.Type)
			if !ok {
				continue
			}
			kb, tracked := known[in.Result]
			if !tracked {
				continue
			}
			if cv, full := kbConstKB(kb, mask); full {
				repl[in.Result] = intConstValue(fn, in.Result.Type, int64(cv))
				changed = true
				continue
			}
			switch in.Op {
			case OpAnd:
				if len(in.Args) != 2 || in.Args[0] == nil || in.Args[1] == nil {
					continue
				}
				x, y := bitsOf(in.Args[0]), bitsOf(in.Args[1])
				possibleX := mask &^ x.zero
				possibleY := mask &^ y.zero
				if possibleX&^y.one == 0 {
					repl[in.Result] = in.Args[0]
					changed = true
				} else if possibleY&^x.one == 0 {
					repl[in.Result] = in.Args[1]
					changed = true
				}
			case OpOr:
				if len(in.Args) != 2 || in.Args[0] == nil || in.Args[1] == nil {
					continue
				}
				x, y := bitsOf(in.Args[0]), bitsOf(in.Args[1])
				possibleX := mask &^ x.zero
				possibleY := mask &^ y.zero
				if possibleX&^y.one == 0 {
					repl[in.Result] = in.Args[1]
					changed = true
				} else if possibleY&^x.one == 0 {
					repl[in.Result] = in.Args[0]
					changed = true
				}
			case OpAShr:
				if len(in.Args) != 2 || in.Args[0] == nil {
					continue
				}
				x := bitsOf(in.Args[0])
				sign := uint64(1) << uint(bits-1)
				if x.zero&sign != 0 {
					in.Op = OpLShr
					changed = true
				}
			case OpICmp:
				if v := foldICmpKnownBits(fn, in, bitsOf); v != nil {
					repl[in.Result] = v
					changed = true
				}
			case OpSelect:
				if len(in.Args) != 3 || in.Args[0] == nil || in.Args[1] == nil || in.Args[2] == nil {
					continue
				}
				if cv, full := kbConstKB(bitsOf(in.Args[0]), 1); full {
					if cv != 0 {
						repl[in.Result] = in.Args[1]
					} else {
						repl[in.Result] = in.Args[2]
					}
					changed = true
				}
			}
		}
	}
	return changed
}
