package core

func intWidthMask(bits int) uint64 {
	if bits >= 64 {
		return ^uint64(0)
	}
	if bits <= 0 {
		return 0
	}
	return (uint64(1) << uint(bits)) - 1
}

// runSignedPow2DivMod ports toscc's speeddiv fold to typed core IR:
// signed division/remainder by a positive power of two becomes a short
// bias-and-shift sequence, avoiding a multi-cycle idiv.
func runSignedPow2DivMod(fn *Function) bool {
	if fn == nil {
		return false
	}
	changed := false
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		out := make([]*Instr, 0, len(b.Instrs))
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			if (in.Op != OpSDiv && in.Op != OpSRem) || len(in.Args) != 2 || in.Result == nil ||
				in.Result.Type == nil || !in.Result.Type.IsInt() || !in.Result.Type.Signed {
				out = append(out, in)
				continue
			}
			t := in.Result.Type
			yv := in.Args[1]
			if yv == nil || yv.Kind != VConstInt || t.Bits <= 1 || t.Bits > 64 {
				out = append(out, in)
				continue
			}
			k, ok := powerOfTwo64(yv.Int)
			if !ok || k <= 0 || k >= t.Bits {
				out = append(out, in)
				continue
			}
			x := in.Args[0]
			if x == nil {
				out = append(out, in)
				continue
			}
			emit := func(op Opcode, args ...*Value) *Value {
				v := fn.newValue(VReg, t, "")
				ni := &Instr{Op: op, Args: args, Result: v, Line: in.Line}
				v.Def = ni
				v.Block = b
				out = append(out, ni)
				return v
			}
			sign := emit(OpAShr, x, intConstValue(fn, t, int64(t.Bits-1)))
			bias := emit(OpLShr, sign, intConstValue(fn, t, int64(t.Bits-k)))
			biased := emit(OpAdd, x, bias)
			shiftConst := intConstValue(fn, t, int64(k))
			if in.Op == OpSDiv {
				in.Op = OpAShr
				in.Args = []*Value{biased, shiftConst}
			} else {
				quot := emit(OpAShr, biased, shiftConst)
				scaled := emit(OpShl, quot, shiftConst)
				in.Op = OpSub
				in.Args = []*Value{x, scaled}
			}
			out = append(out, in)
			changed = true
		}
		b.Instrs = out
	}
	return changed
}

// foldNarrowExtends removes a redundant sign/zero-extension pair around a
// value masked to a small range:
//
//	(and x, mask) << k >> k == (and x, mask)
//
// when mask keeps the shifted-back result non-negative (ashr) or inside the
// low (bits-k) bits (lshr), mirroring toscc's foldNarrowExtends.
func foldNarrowExtends(fn *Function, repl map[*Value]*Value) bool {
	if fn == nil {
		return false
	}
	changed := false
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || (in.Op != OpAShr && in.Op != OpLShr) || len(in.Args) != 2 ||
				in.Result == nil || in.Result.Type == nil || !in.Result.Type.IsInt() {
				continue
			}
			t := in.Result.Type
			if t.Bits <= 1 || t.Bits > 64 {
				continue
			}
			kVal := in.Args[1]
			if kVal == nil || kVal.Kind != VConstInt || kVal.Int <= 0 || kVal.Int >= int64(t.Bits) {
				continue
			}
			shVal := in.Args[0]
			if shVal == nil || shVal.Def == nil || shVal.Def.Op != OpShl || len(shVal.Def.Args) != 2 {
				continue
			}
			sh := shVal.Def
			if sh.Result == nil || sh.Result.Type == nil || !sh.Result.Type.Equal(t) {
				continue
			}
			k2 := sh.Args[1]
			if k2 == nil || k2.Kind != VConstInt || k2.Int != kVal.Int {
				continue
			}
			andVal := sh.Args[0]
			if andVal == nil || andVal.Def == nil || andVal.Def.Op != OpAnd || len(andVal.Def.Args) != 2 {
				continue
			}
			andIn := andVal.Def
			if andIn.Result == nil || andIn.Result.Type == nil || !andIn.Result.Type.Equal(t) {
				continue
			}
			var x, maskVal *Value
			a0, a1 := andIn.Args[0], andIn.Args[1]
			if a1 != nil && a1.Kind == VConstInt {
				x, maskVal = a0, a1
			} else if a0 != nil && a0.Kind == VConstInt {
				x, maskVal = a1, a0
			}
			if x == nil || maskVal == nil {
				continue
			}
			width := t.Bits - int(kVal.Int)
			if width <= 0 {
				continue
			}
			mask := uint64(maskVal.Int) & intWidthMask(t.Bits)
			var limit uint64
			if in.Op == OpAShr {
				limit = uint64(1) << uint(width-1)
			} else {
				limit = uint64(1) << uint(width)
			}
			if mask >= limit {
				continue
			}
			repl[in.Result] = andVal
			changed = true
		}
	}
	return changed
}

// foldTruncCasts removes masks that are guaranteed to be dropped by a
// following trunc: trunc(and(x, mask)) == trunc(x) when mask preserves every
// low bit of the truncation destination. This mirrors the cast-language part
// of toscc's foldTruncatingStores.
func foldTruncCasts(fn *Function) bool {
	if fn == nil {
		return false
	}
	changed := false
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != OpTrunc || len(in.Args) != 1 || in.Result == nil ||
				in.Result.Type == nil || !in.Result.Type.IsInt() {
				continue
			}
			dst := in.Result.Type
			src := in.Args[0]
			if src == nil || src.Def == nil || src.Def.Op != OpAnd || len(src.Def.Args) != 2 ||
				src.Type == nil || !src.Type.IsInt() || dst.Bits <= 0 || dst.Bits > 64 {
				continue
			}
			var x, maskVal *Value
			a0, a1 := src.Def.Args[0], src.Def.Args[1]
			if a1 != nil && a1.Kind == VConstInt {
				x, maskVal = a0, a1
			} else if a0 != nil && a0.Kind == VConstInt {
				x, maskVal = a1, a0
			}
			if x == nil || maskVal == nil {
				continue
			}
			low := intWidthMask(dst.Bits)
			if uint64(maskVal.Int)&low != low {
				continue
			}
			in.Args[0] = x
			changed = true
		}
	}
	return changed
}
