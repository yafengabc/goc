package core

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Simplify runs the core scalar optimization pipeline to a fixed point per
// function. Each sub-pass is an independent helper returning whether it
// changed the IR:
//
//   - foldScalarPass: boolean/compare/select/cast constant folding, integer
//     algebraic identities and power-of-two strength reduction
//   - foldNarrowExtends / foldTruncCasts / runSignedPow2DivMod
//   - foldGEPIndexExts: redundant extension folding in GEP indices
//   - runMemoryOpt: local store-to-load forwarding and dead store elimination
//   - runGVN: dominator-scoped expression/load value numbering
//   - runKnownBits: typed known-zero/known-one analysis and mask/compare folds
//   - runLICM: natural-loop invariant code motion
//   - runLinearize: affine linear expression normalization
//   - foldTrivialPhis / foldDiamondSelect / runThreadPhiBranches /
//     runThreadImpliedCompareBranches / simplifyCFG: phi/select/branch threading
//     cleanup and linear block merging
//   - runFoldPureLoops: concrete evaluation of bounded, pure constant-init loops
//   - runCacheGlobalBases: hoist repeatedly indexed global-array base addresses
//   - runLSR: pointer induction strength reduction
//   - runDCE: transitive dead pure instruction elimination
//
// Sub-passes are driven until no change (bounded), unlike a single linear
// walk. The pipeline may change the CFG and is intended to run after
// PromoteAllocas and before the target back end.
func Simplify(m *Module) error {
	if m == nil {
		return fmt.Errorf("nil module")
	}
	if err := m.Verify(); err != nil {
		return fmt.Errorf("simplify input: %w", err)
	}
	for _, fn := range m.Functions {
		if fn == nil || fn.External {
			continue
		}
		if err := simplifyFunction(fn); err != nil {
			return fmt.Errorf("func @%s: %w", fn.Name, err)
		}
	}
	if err := m.Verify(); err != nil {
		return fmt.Errorf("simplify output: %w", err)
	}
	return nil
}

func canonicalInt64(v int64, t *Type) int64 {
	if t == nil || !t.IsInt() || t.Bits <= 0 || t.Bits >= 64 {
		return v
	}
	mask := (uint64(1) << uint(t.Bits)) - 1
	u := uint64(v) & mask
	if t.Signed && u&(uint64(1)<<uint(t.Bits-1)) != 0 {
		u |= ^mask
	}
	return int64(u)
}

func intConstValue(fn *Function, t *Type, v int64) *Value {
	c := fn.newValue(VConstInt, t, "")
	c.Int = canonicalInt64(v, t)
	return c
}

func powerOfTwo64(v int64) (int, bool) {
	if v <= 0 {
		return 0, false
	}
	u := uint64(v)
	if u&(u-1) != 0 {
		return 0, false
	}
	k := 0
	for u > 1 {
		u >>= 1
		k++
	}
	return k, true
}

func foldIntBinary(op Opcode, t *Type, a, b int64) (int64, bool) {
	if t == nil || !t.IsInt() || t.Bits <= 0 || t.Bits > 64 {
		return 0, false
	}
	a = canonicalInt64(a, t)
	b = canonicalInt64(b, t)
	bits := t.Bits
	var mask uint64 = ^uint64(0)
	if bits < 64 {
		mask = (uint64(1) << uint(bits)) - 1
	}
	var raw uint64
	switch op {
	case OpAdd:
		raw = uint64(a) + uint64(b)
	case OpSub:
		raw = uint64(a) - uint64(b)
	case OpMul:
		raw = uint64(a) * uint64(b)
	case OpAnd:
		raw = uint64(a) & uint64(b)
	case OpOr:
		raw = uint64(a) | uint64(b)
	case OpXor:
		raw = uint64(a) ^ uint64(b)
	case OpShl:
		if b < 0 {
			return 0, false
		}
		if b >= int64(bits) {
			return 0, true // matches goc's historical constant-shift result
		}
		raw = uint64(a) << uint(b)
	case OpLShr:
		if b < 0 {
			return 0, false
		}
		if b >= int64(bits) {
			return 0, true
		}
		raw = (uint64(a) & mask) >> uint(b)
	case OpAShr:
		if b < 0 {
			return 0, false
		}
		if b >= int64(bits) {
			if t.Signed && a < 0 {
				return -1, true
			}
			return 0, true
		}
		raw = uint64(a >> uint(b))
	case OpUDiv:
		if b == 0 {
			return 0, false
		}
		raw = (uint64(a) & mask) / (uint64(b) & mask)
	case OpURem:
		if b == 0 {
			return 0, false
		}
		raw = (uint64(a) & mask) % (uint64(b) & mask)
	case OpSDiv:
		if b == 0 {
			return 0, false
		}
		if bits < 64 {
			min := -(int64(1) << uint(bits-1))
			if a == min && b == -1 {
				return 0, false
			}
		}
		return canonicalInt64(a/b, t), true
	case OpSRem:
		if b == 0 {
			return 0, false
		}
		if bits < 64 {
			min := -(int64(1) << uint(bits-1))
			if a == min && b == -1 {
				return 0, true
			}
		}
		return canonicalInt64(a%b, t), true
	default:
		return 0, false
	}
	return canonicalInt64(int64(raw), t), true
}

func foldICmpConst(pred CmpPred, t *Type, a, b int64) (int64, bool) {
	if t == nil || !t.IsInt() || t.Bits <= 0 || t.Bits > 64 {
		return 0, false
	}
	a = canonicalInt64(a, t)
	b = canonicalInt64(b, t)
	sa, sb := a, b
	ua, ub := uint64(a), uint64(b)
	var r bool
	switch pred {
	case CmpEq:
		r = a == b
	case CmpNe:
		r = a != b
	case CmpSlt:
		r = sa < sb
	case CmpSle:
		r = sa <= sb
	case CmpSgt:
		r = sa > sb
	case CmpSge:
		r = sa >= sb
	case CmpUlt:
		r = ua < ub
	case CmpUle:
		r = ua <= ub
	case CmpUgt:
		r = ua > ub
	case CmpUge:
		r = ua >= ub
	default:
		return 0, false
	}
	if r {
		return 1, true
	}
	return 0, true
}

func simplifyIntBinary(fn *Function, in *Instr) *Value {
	if fn == nil || in == nil || len(in.Args) != 2 || in.Result == nil {
		return nil
	}
	t := in.Result.Type
	if t == nil || !t.IsInt() || t.Bits <= 0 || t.Bits > 64 {
		return nil
	}
	a, b := in.Args[0], in.Args[1]
	if a == nil || b == nil {
		return nil
	}
	if a.Kind == VConstInt && b.Kind == VConstInt {
		if v, ok := foldIntBinary(in.Op, t, a.Int, b.Int); ok {
			return intConstValue(fn, t, v)
		}
		return nil
	}
	isZero := func(v *Value) bool { return v != nil && v.Kind == VConstInt && v.Int == 0 }
	isOne := func(v *Value) bool { return v != nil && v.Kind == VConstInt && v.Int == 1 }
	zero := func() *Value { return intConstValue(fn, t, 0) }
	switch in.Op {
	case OpAdd:
		if isZero(b) {
			return a
		}
		if isZero(a) {
			return b
		}
	case OpSub:
		if isZero(b) {
			return a
		}
		if a == b {
			return zero()
		}
	case OpMul:
		if isZero(a) || isZero(b) {
			return zero()
		}
		if isOne(b) {
			return a
		}
		if isOne(a) {
			return b
		}
		var pv *Value
		if b.Kind == VConstInt {
			pv = b
		} else if a.Kind == VConstInt {
			pv = a
		}
		if pv != nil {
			if k, ok := powerOfTwo64(pv.Int); ok && k > 0 && k < t.Bits {
				in.Op = OpShl
				if pv == a {
					in.Args[0], in.Args[1] = b, intConstValue(fn, t, int64(k))
				} else {
					in.Args[1] = intConstValue(fn, t, int64(k))
				}
				return nil
			}
		}
	case OpAnd:
		if isZero(a) || isZero(b) {
			return zero()
		}
		if a == b {
			return a
		}
		wmask := intWidthMask(t.Bits)
		if b.Kind == VConstInt && uint64(b.Int)&wmask == wmask {
			return a
		}
		if a.Kind == VConstInt && uint64(a.Int)&wmask == wmask {
			return b
		}
	case OpOr:
		if a == b {
			return a
		}
		if isZero(b) {
			return a
		}
		if isZero(a) {
			return b
		}
	case OpXor:
		if a == b {
			return zero()
		}
		if isZero(b) {
			return a
		}
		if isZero(a) {
			return b
		}
	case OpShl, OpLShr, OpAShr:
		if b.Kind == VConstInt {
			if b.Int == 0 {
				return a
			}
			// C shift counts are modulo-width undefined when >= width; only
			// keep values that the target shift instruction handles cleanly.
			if b.Int < 0 || b.Int >= int64(t.Bits) {
				in.Args[1] = intConstValue(fn, t, b.Int%int64(t.Bits))
			}
		}
	case OpUDiv:
		if isOne(b) {
			return a
		}
		if b.Kind == VConstInt {
			if k, ok := powerOfTwo64(b.Int); ok && k < t.Bits {
				in.Op = OpLShr
				in.Args[1] = intConstValue(fn, t, int64(k))
			}
		}
	case OpURem:
		if b.Kind == VConstInt {
			if k, ok := powerOfTwo64(b.Int); ok && k < t.Bits {
				in.Op = OpAnd
				in.Args[1] = intConstValue(fn, t, b.Int-1)
			}
		}
	case OpSDiv:
		if isOne(b) {
			return a
		}
	case OpSRem:
		if isOne(b) {
			return zero()
		}
	}
	return nil
}

func invertIntCmpPred(p CmpPred) (CmpPred, bool) {
	switch p {
	case CmpEq:
		return CmpNe, true
	case CmpNe:
		return CmpEq, true
	case CmpSlt:
		return CmpSge, true
	case CmpSle:
		return CmpSgt, true
	case CmpSgt:
		return CmpSle, true
	case CmpSge:
		return CmpSlt, true
	case CmpUlt:
		return CmpUge, true
	case CmpUle:
		return CmpUgt, true
	case CmpUgt:
		return CmpUle, true
	case CmpUge:
		return CmpUlt, true
	}
	return p, false
}

func zextI1Source(v *Value) *Value {
	if v == nil || v.Def == nil || v.Def.Op != OpZExt || len(v.Def.Args) != 1 {
		return nil
	}
	src := v.Def.Args[0]
	if src == nil || src.Type == nil || !src.Type.Equal(I1) {
		return nil
	}
	return src
}

func isZeroIntConst(v *Value) bool {
	return v != nil && v.Kind == VConstInt && v.Int == 0
}

func foldIntCast(op Opcode, src, dst *Type, v int64) (int64, bool) {
	if src == nil || dst == nil || !src.IsInt() || !dst.IsInt() ||
		src.Bits <= 0 || src.Bits > 64 || dst.Bits <= 0 || dst.Bits > 64 {
		return 0, false
	}
	var srcMask uint64 = ^uint64(0)
	if src.Bits < 64 {
		srcMask = (uint64(1) << uint(src.Bits)) - 1
	}
	raw := uint64(v) & srcMask
	switch op {
	case OpTrunc:
		if dst.Bits > src.Bits {
			return 0, false
		}
		return int64(raw), true
	case OpZExt:
		if dst.Bits < src.Bits {
			return 0, false
		}
		return int64(raw), true
	case OpSExt:
		if dst.Bits < src.Bits {
			return 0, false
		}
		if src.Bits < 64 && raw&(uint64(1)<<uint(src.Bits-1)) != 0 {
			raw |= ^srcMask
		}
		return int64(raw), true
	case OpBitCast:
		if src.Bits != dst.Bits {
			return 0, false
		}
		return int64(raw), true
	}
	return 0, false
}

func foldScalarPass(fn *Function, repl map[*Value]*Value, resolve func(*Value) *Value) bool {
	changed := false
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			for i, a := range in.Args {
				if a != nil {
					in.Args[i] = resolve(a)
				}
			}
			if in.Result == nil {
				continue
			}
			switch in.Op {
			case OpTrunc, OpZExt, OpSExt, OpBitCast:
				if len(in.Args) == 1 && in.Args[0] != nil && in.Args[0].Kind == VConstInt {
					if v, ok := foldIntCast(in.Op, in.Args[0].Type, in.Result.Type, in.Args[0].Int); ok {
						repl[in.Result] = intConstValue(fn, in.Result.Type, v)
						changed = true
					}
				}
			case OpAdd, OpSub, OpMul, OpUDiv, OpSDiv, OpURem, OpSRem,
				OpShl, OpLShr, OpAShr, OpAnd, OpOr, OpXor:
				oldOp := in.Op
				var old0, old1 *Value
				if len(in.Args) == 2 {
					old0, old1 = in.Args[0], in.Args[1]
				}
				if v := simplifyIntBinary(fn, in); v != nil {
					repl[in.Result] = v
					changed = true
				} else if in.Op != oldOp || (len(in.Args) == 2 && (in.Args[0] != old0 || in.Args[1] != old1)) {
					changed = true
				}
			case OpICmp:
				if len(in.Args) != 2 || !in.Result.Type.Equal(I1) {
					continue
				}
				if in.Args[0] != nil && in.Args[1] != nil &&
					in.Args[0].Kind == VConstInt && in.Args[1].Kind == VConstInt && in.Args[0].Type != nil {
					if v, ok := foldICmpConst(in.Pred, in.Args[0].Type, in.Args[0].Int, in.Args[1].Int); ok {
						repl[in.Result] = intConstValue(fn, I1, v)
						changed = true
						continue
					}
				}
				if in.Args[0] != nil && in.Args[0] == in.Args[1] {
					v := int64(0)
					switch in.Pred {
					case CmpEq, CmpSle, CmpSge, CmpUle, CmpUge:
						v = 1
					}
					repl[in.Result] = intConstValue(fn, I1, v)
					changed = true
					continue
				}
				if in.Pred == CmpNe {
					if src := zextI1Source(in.Args[0]); src != nil && isZeroIntConst(in.Args[1]) {
						repl[in.Result] = src
						changed = true
					} else if src := zextI1Source(in.Args[1]); src != nil && isZeroIntConst(in.Args[0]) {
						repl[in.Result] = src
						changed = true
					} else if in.Args[0] != nil && in.Args[0].Type != nil && in.Args[0].Type.Equal(I1) && isZeroIntConst(in.Args[1]) {
						repl[in.Result] = in.Args[0]
						changed = true
					} else if in.Args[1] != nil && in.Args[1].Type != nil && in.Args[1].Type.Equal(I1) && isZeroIntConst(in.Args[0]) {
						repl[in.Result] = in.Args[1]
						changed = true
					}
				} else if in.Pred == CmpEq {
					// icmp eq i1 %x, false -> !%x; when %x is an integer
					// comparison, invert that comparison in place.
					var other *Value
					if in.Args[0] != nil && in.Args[0].Type != nil && in.Args[0].Type.Equal(I1) && isZeroIntConst(in.Args[1]) {
						other = in.Args[0]
					} else if in.Args[1] != nil && in.Args[1].Type != nil && in.Args[1].Type.Equal(I1) && isZeroIntConst(in.Args[0]) {
						other = in.Args[1]
					}
					if other != nil && other.Def != nil && other.Def.Op == OpICmp && len(other.Def.Args) == 2 {
						if inv, ok := invertIntCmpPred(other.Def.Pred); ok {
							in.Pred = inv
							in.Args = []*Value{other.Def.Args[0], other.Def.Args[1]}
							changed = true
						}
					}
				}
			case OpSelect:
				if len(in.Args) != 3 || in.Args[0] == nil {
					continue
				}
				if in.Args[0].Kind == VConstInt {
					if in.Args[0].Int != 0 {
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

func runGVN(fn *Function, repl map[*Value]*Value, resolve func(*Value) *Value) bool {
	changed := false
	cfg := BuildCFG(fn)
	dt := Dominators(fn, cfg)
	if dt == nil {
		return false
	}
	children := map[*Block][]*Block{}
	for b, idom := range dt.IDom {
		if b == fn.Entry || idom == nil {
			continue
		}
		children[idom] = append(children[idom], b)
	}
	var visit func(b *Block, parentExpr map[string]*Value)
	visit = func(b *Block, parentExpr map[string]*Value) {
		avail := make(map[string]*Value, len(parentExpr))
		for k, v := range parentExpr {
			avail[k] = v
		}
		// Loads are only value-numbered within one basic block. Carrying an
		// available load down the dominator tree is unsound: a store in a
		// dominated sibling (or a loop backedge) can reach the use without
		// passing through that load. Cross-block must-available forwarding is
		// handled by runCFGMemoryOpt with a real dataflow analysis.
		loads := map[string]*Value{}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			switch in.Op {
			case OpLoad:
				if in.Volatile {
					loads = map[string]*Value{}
					continue
				}
				if in.Result == nil || len(in.Args) != 1 || in.Args[0] == nil || repl[in.Result] != nil {
					continue
				}
				key := "load|" + in.Result.Type.String() + "|" + simplifyValueKey(in.Args[0], resolve)
				if prev := loads[key]; prev != nil && prev != in.Result {
					repl[in.Result] = prev
					changed = true
					continue
				}
				loads[key] = in.Result
				continue
			case OpStore, OpCall, OpInlineAsm:
				loads = map[string]*Value{}
				continue
			}
			if in.Result == nil || repl[in.Result] != nil {
				continue
			}
			key, ok := gvnKey(in, resolve)
			if !ok {
				continue
			}
			if prev, exists := avail[key]; exists && prev != nil && prev != in.Result {
				// Keep integer compares local to their block so the x64
				// backend can still fuse cmp+jcc at each branch. Sharing an
				// ICmp across blocks forces it to be materialized with
				// setcc/movzx and is usually larger than recomputing it.
				if in.Op == OpICmp && prev.Block != nil && in.Result != nil &&
					in.Result.Block != nil && prev.Block != in.Result.Block {
					continue
				}
				repl[in.Result] = prev
				changed = true
				continue
			}
			avail[key] = in.Result
		}
		for _, child := range children[b] {
			visit(child, avail)
		}
	}
	visit(fn.Entry, map[string]*Value{})
	return changed
}

func runDCE(fn *Function) bool {
	live := map[*Instr]bool{}
	var markInstr func(in *Instr)
	var markVal func(v *Value)
	markVal = func(v *Value) {
		if v == nil || v.Def == nil {
			return
		}
		def := v.Def
		if live[def] {
			return
		}
		live[def] = true
		markInstr(def)
	}
	markInstr = func(in *Instr) {
		if in == nil {
			return
		}
		for _, a := range in.Args {
			markVal(a)
		}
		markVal(in.Indirect)
		for _, inc := range in.Incoming {
			markVal(inc.Value)
		}
	}
	// All non-pure instructions (memory effects, calls, asm, terminators,
	// volatile accesses) are roots; pure definitions are live only when
	// transitively needed by a root. This also removes dead self-feeding phi
	// cycles that a use-count worklist can never reach.
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && !isPureInstr(in) {
				live[in] = true
				markInstr(in)
			}
		}
	}
	removedVals := map[*Value]bool{}
	removed := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && isPureInstr(in) && !live[in] {
				if in.Result != nil {
					removedVals[in.Result] = true
				}
				removed++
			}
		}
	}
	if removed == 0 {
		return false
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		out := b.Instrs[:0]
		for _, in := range b.Instrs {
			if in != nil && isPureInstr(in) && !live[in] {
				continue
			}
			out = append(out, in)
		}
		b.Instrs = out
	}
	outVals := fn.Values[:0]
	for _, v := range fn.Values {
		if v != nil && removedVals[v] {
			continue
		}
		outVals = append(outVals, v)
	}
	fn.Values = outVals
	return true
}

func simplifyFunction(fn *Function) error {
	repl := map[*Value]*Value{}
	var resolve func(*Value) *Value
	resolve = func(v *Value) *Value {
		seen := 0
		for v != nil {
			r := repl[v]
			if r == nil || r == v {
				return v
			}
			v = r
			seen++
			if seen > 64 {
				return v
			}
		}
		return v
	}
	applyRewrites := func() {
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				if in == nil {
					continue
				}
				for i, v := range in.Args {
					if v != nil {
						in.Args[i] = resolve(v)
					}
				}
				if in.Indirect != nil {
					in.Indirect = resolve(in.Indirect)
				}
				for i := range in.Incoming {
					if in.Incoming[i].Value != nil {
						in.Incoming[i].Value = resolve(in.Incoming[i].Value)
					}
				}
			}
		}
	}

	for round := 0; round < 64; round++ {
		changed := false
		if foldScalarPass(fn, repl, resolve) {
			changed = true
			applyRewrites()
		}
		if foldNarrowExtends(fn, repl) {
			changed = true
			applyRewrites()
		}
		if foldTruncCasts(fn) {
			changed = true
		}
		if runSignedPow2DivMod(fn) {
			changed = true
		}
		if foldGEPIndexExts(fn) {
			changed = true
		}
		if runMemoryOpt(fn, repl, resolve) {
			changed = true
			applyRewrites()
		}
		if runCFGMemoryOpt(fn, repl, resolve) {
			changed = true
			applyRewrites()
		}
		if runCFGLoadCSE(fn, repl, resolve) {
			changed = true
			applyRewrites()
		}
		if runGVN(fn, repl, resolve) {
			changed = true
			applyRewrites()
		}
		if foldGEPIndexExts(fn) {
			changed = true
		}
		if runKnownBits(fn, repl) {
			changed = true
			applyRewrites()
		}
		if runLICM(fn) {
			changed = true
		}
		if runLinearize(fn, repl) {
			changed = true
			applyRewrites()
		}
		for inner := 0; inner < 16; inner++ {
			phiChanged := foldTrivialPhis(fn, repl, resolve)
			selChanged := foldDiamondSelect(fn, repl)
			impliedChanged := foldImpliedSelects(fn, repl, resolve)
			threadChanged := runThreadPhiBranches(fn)
			cmpThreadChanged := false
			if !threadChanged {
				cmpThreadChanged = runThreadImpliedCompareBranches(fn)
			}
			if phiChanged || selChanged || impliedChanged {
				applyRewrites()
			}
			cfgChanged, err := simplifyCFG(fn)
			if err != nil {
				return err
			}
			if phiChanged || selChanged || impliedChanged || threadChanged || cmpThreadChanged || cfgChanged {
				changed = true
			} else {
				break
			}
		}
		if runFoldPureLoops(fn) {
			changed = true
			if _, err := simplifyCFG(fn); err != nil {
				return err
			}
		}
		if runCacheGlobalBases(fn) {
			changed = true
		}
		if runLSR(fn) {
			changed = true
		}
		if runDCE(fn) {
			changed = true
		}
		if !changed {
			break
		}
	}
	return nil
}

func simplifyValueKey(v *Value, resolve func(*Value) *Value) string {
	v = resolve(v)
	if v == nil {
		return "<nil>"
	}
	switch v.Kind {
	case VConstInt:
		return fmt.Sprintf("ci:%s:%d", v.Type, v.Int)
	case VConstFloat:
		return fmt.Sprintf("cf:%s:%x", v.Type, math.Float64bits(v.Float))
	case VConstNull:
		return fmt.Sprintf("cn:%s", v.Type)
	case VGlobal:
		name := ""
		if v.Global != nil {
			name = v.Global.Name
		}
		return fmt.Sprintf("g:%s:%d", name, v.Offset)
	case VFunc:
		name := ""
		if v.Func != nil {
			name = v.Func.Name
		}
		return "f:" + name
	}
	return fmt.Sprintf("v:%d", v.ID)
}

func gvnKey(in *Instr, resolve func(*Value) *Value) (string, bool) {
	switch in.Op {
	case OpAdd, OpSub, OpMul, OpUDiv, OpSDiv, OpURem, OpSRem,
		OpShl, OpLShr, OpAShr, OpAnd, OpOr, OpXor,
		OpFAdd, OpFSub, OpFMul, OpFDiv,
		OpICmp, OpFCmp,
		OpTrunc, OpZExt, OpSExt, OpPtrToInt, OpIntToPtr, OpBitCast,
		OpSIToFP, OpUIToFP, OpFPToSI, OpFPToUI, OpFPExt, OpFPTrunc,
		OpGEP, OpSelect:
	default:
		return "", false
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "%d|%d|%s", in.Op, in.Pred, in.Result.Type)
	for _, a := range in.Args {
		sb.WriteByte('|')
		sb.WriteString(simplifyValueKey(a, resolve))
	}
	return sb.String(), true
}

func isIdentityIntExt(op Opcode, src, dst *Type) bool {
	if src == nil || dst == nil || !src.IsInt() || !dst.IsInt() {
		return false
	}
	if src.Bits <= 0 || dst.Bits <= 0 || src.Bits > 64 || dst.Bits > 64 || dst.Bits < src.Bits {
		return false
	}
	switch op {
	case OpSExt:
		return src.Signed && (dst.Signed || dst.Bits == 64)
	case OpZExt:
		return !src.Signed && (!dst.Signed || dst.Bits == 64)
	}
	return false
}

// foldGEPIndexExts narrows index extensions before GEP: a canonical signed i32
// is already sign-extended to 64 bits, so `sext i32 -> i64` (and matching
// unsigned zext) in a GEP index carries no additional bits. GEP accepts any
// integer index width, and the x64 backend reloads the canonical 64-bit value,
// so the extension instruction can be dropped and become dead.
func foldGEPIndexExts(fn *Function) bool {
	changed := false
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in == nil || in.Op != OpGEP || len(in.Args) < 2 {
				continue
			}
			for i := 1; i < len(in.Args); i++ {
				for depth := 0; depth < 8; depth++ {
					a := in.Args[i]
					if a == nil || a.Def == nil || len(a.Def.Args) != 1 {
						break
					}
					d := a.Def
					if d.Op != OpSExt && d.Op != OpZExt {
						break
					}
					src := d.Args[0]
					if src == nil || !isIdentityIntExt(d.Op, src.Type, a.Type) {
						break
					}
					if in.Args[i] != src {
						in.Args[i] = src
						changed = true
					}
				}
			}
		}
	}
	return changed
}

func valueDefinedInLoop(v *Value, loop map[*Block]bool) bool {
	if v == nil {
		return false
	}
	switch v.Kind {
	case VConstInt, VConstFloat, VConstNull, VGlobal, VFunc, VParam:
		return false
	}
	if v.Def == nil || v.Block == nil {
		return false
	}
	return loop[v.Block]
}

func isHoistableInstr(in *Instr, loop map[*Block]bool) bool {
	if in == nil || in.Result == nil {
		return false
	}
	switch in.Op {
	case OpAdd, OpSub, OpMul,
		OpShl, OpLShr, OpAShr, OpAnd, OpOr, OpXor,
		OpFAdd, OpFSub, OpFMul, OpFDiv,
		// Comparisons are cheap to rematerialize and are usually consumed by
		// a branch/select; hoisting one out of a loop turns a fused compare
		// into a long-lived boolean that tends to be spilled and later tested
		// with cmp/test again. Keep them in place.
		OpTrunc, OpZExt, OpSExt, OpPtrToInt, OpIntToPtr, OpBitCast,
		OpSIToFP, OpUIToFP, OpFPToSI, OpFPToUI, OpFPExt, OpFPTrunc,
		OpGEP, OpSelect:
	default:
		// Div/rem can trap and loads/calls/allocas have side effects or
		// memory semantics; only pure, non-trapping values are hoisted.
		return false
	}
	for _, a := range in.Args {
		if valueDefinedInLoop(a, loop) {
			return false
		}
	}
	if valueDefinedInLoop(in.Indirect, loop) {
		return false
	}
	return true
}

// runLICM performs a simple natural-loop loop-invariant code motion pass for
// pure non-trapping SSA instructions. Loops are processed innermost first, so
// an expression hoisted from an inner loop into an outer-loop preheader can be
// hoisted again by the outer loop if its operands are invariant there too.
func runLICM(fn *Function) bool {
	if fn == nil {
		return false
	}
	cfg := BuildCFG(fn)
	dt := Dominators(fn, cfg)
	if cfg == nil || dt == nil {
		return false
	}
	changed := false
	loopByHeader := map[*Block]map[*Block]bool{}
	for _, b := range fn.Blocks {
		for _, s := range cfg.Succs[b] {
			if !dt.Dominates(s, b) {
				continue
			}
			loop := loopByHeader[s]
			if loop == nil {
				loop = map[*Block]bool{s: true}
				loopByHeader[s] = loop
			}
			stack := []*Block{b}
			for len(stack) > 0 {
				x := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if loop[x] {
					continue
				}
				loop[x] = true
				if x == s {
					continue
				}
				for _, p := range cfg.Preds[x] {
					stack = append(stack, p)
				}
			}
		}
	}
	type loopInfo struct {
		header    *Block
		blocks    map[*Block]bool
		preheader *Block
	}
	var loops []loopInfo
	for h, blocks := range loopByHeader {
		var pre *Block
		outside := 0
		for _, p := range cfg.Preds[h] {
			if !blocks[p] {
				outside++
				pre = p
			}
		}
		if outside != 1 || pre == nil || len(pre.Instrs) == 0 {
			continue
		}
		term := pre.Instrs[len(pre.Instrs)-1]
		if term.Op != OpBr || term.Target != h {
			continue
		}
		loops = append(loops, loopInfo{header: h, blocks: blocks, preheader: pre})
	}
	sort.Slice(loops, func(i, j int) bool {
		if len(loops[i].blocks) != len(loops[j].blocks) {
			return len(loops[i].blocks) < len(loops[j].blocks)
		}
		return loops[i].header.Name < loops[j].header.Name
	})
	for _, li := range loops {
		for {
			moved := false
			for _, b := range fn.Blocks {
				if !li.blocks[b] {
					continue
				}
				kept := make([]*Instr, 0, len(b.Instrs))
				for _, in := range b.Instrs {
					if !isHoistableInstr(in, li.blocks) {
						kept = append(kept, in)
						continue
					}
					ph := li.preheader
					term := ph.Instrs[len(ph.Instrs)-1]
					ph.Instrs = append(ph.Instrs[:len(ph.Instrs)-1], in, term)
					in.Result.Block = ph
					moved = true
					changed = true
				}
				b.Instrs = kept
			}
			if !moved {
				break
			}
		}
	}
	return changed
}

func isTrivialBranchBlock(b *Block) (*Block, bool) {
	if b == nil || len(b.Instrs) != 1 {
		return nil, false
	}
	in := b.Instrs[0]
	if in == nil || in.Op != OpBr || in.Target == nil || in.Target == b {
		return nil, false
	}
	return in.Target, true
}

// simplifyCFG folds constant conditional branches/switch terminators, threads
// branches through empty unconditional-branch blocks, and deletes blocks that
// become unreachable. It keeps phi incoming edges and the function value list
// consistent with the pruned CFG.
// threadBlockEdge redirects an edge src -> *dst through a chain of empty
// unconditional-branch blocks to the first non-trivial block. When the final
// target has phis, it propagates the incoming value from the last trivial block
// to a new incoming edge keyed by src (declining when src already has a
// conflicting incoming value or the phi has no entry for the chain).
func threadBlockEdge(src *Block, dst **Block) bool {
	if src == nil || dst == nil || *dst == nil {
		return false
	}
	old := *dst
	cur := old
	last := old
	seen := map[*Block]bool{}
	for cur != nil && !seen[cur] {
		seen[cur] = true
		next, ok := isTrivialBranchBlock(cur)
		if !ok {
			break
		}
		last = cur
		cur = next
	}
	final := cur
	if final == nil || final == old || final == src {
		return false
	}
	if len(final.Instrs) > 0 && final.Instrs[0] != nil && final.Instrs[0].Op == OpPhi {
		for _, in := range final.Instrs {
			if in == nil || in.Op != OpPhi {
				break
			}
			var lastVal, existing *Value
			for _, inc := range in.Incoming {
				if inc.Block == last {
					lastVal = inc.Value
				}
				if inc.Block == src {
					existing = inc.Value
				}
			}
			if lastVal == nil {
				return false
			}
			if existing != nil && existing != lastVal {
				return false
			}
		}
		for _, in := range final.Instrs {
			if in == nil || in.Op != OpPhi {
				break
			}
			var lastVal *Value
			hasSrc := false
			for _, inc := range in.Incoming {
				if inc.Block == last {
					lastVal = inc.Value
				}
				if inc.Block == src {
					hasSrc = true
				}
			}
			if !hasSrc && lastVal != nil {
				in.Incoming = append(in.Incoming, PhiIncoming{Value: lastVal, Block: src})
			}
		}
	}
	*dst = final
	return true
}

// foldTrivialPhis removes phis whose non-self incoming values are all the same
// (including a lone entry edge after CFG pruning). This is the core IR
// equivalent of toscc's trivial-phi cleanup; it exposes constant branches that
// simplifyCFG can then fold away.
func foldTrivialPhis(fn *Function, repl map[*Value]*Value, resolve func(*Value) *Value) bool {
	if fn == nil {
		return false
	}
	changed := false
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != OpPhi || in.Result == nil {
				continue
			}
			var chosen *Value
			differs := false
			for _, inc := range in.Incoming {
				v := inc.Value
				if resolve != nil {
					v = resolve(v)
				}
				if v == nil || v == in.Result {
					continue
				}
				if chosen == nil {
					chosen = v
					continue
				}
				if chooseKey := simplifyValueKey(chosen, resolve); chooseKey != simplifyValueKey(v, resolve) {
					differs = true
					break
				}
			}
			if chosen == nil || differs {
				continue
			}
			repl[in.Result] = chosen
			changed = true
		}
	}
	return changed
}

// foldDiamondSelect converts a one-arm empty diamond into OpSelect:
//
//	B: condbr cond, M, F        B: s = select cond, trueVal, falseVal
//	F: br M                 =>      br M
//	M: p = phi [B: trueVal], [F: falseVal]
//
// and the mirrored form where the false edge goes directly to M. It removes
// conditional branches, phi nodes and the now-empty arm block, reducing code
// size and enabling a branchless backend select.
// isDiamondArmInstr reports whether an instruction in a small diamond arm is
// safe and cheap enough to speculate into the predecessor before selecting the
// phi result. Trapping/side-effecting operations (loads, stores, calls, div/rem,
// allocas, volatile) are excluded.
func isDiamondArmInstr(in *Instr) bool {
	if in == nil || in.Result == nil || in.Volatile {
		return false
	}
	switch in.Op {
	case OpAdd, OpSub, OpMul, OpShl, OpLShr, OpAShr, OpAnd, OpOr, OpXor,
		OpFAdd, OpFSub, OpFMul, OpICmp, OpFCmp,
		OpTrunc, OpZExt, OpSExt, OpPtrToInt, OpIntToPtr, OpBitCast,
		OpSIToFP, OpUIToFP, OpFPToSI, OpFPToUI, OpFPExt, OpFPTrunc,
		OpGEP, OpSelect:
		return true
	}
	return false
}

func foldDiamondSelect(fn *Function, repl map[*Value]*Value) bool {
	if fn == nil || len(fn.Blocks) < 3 {
		return false
	}
	cfg := BuildCFG(fn)
	dt := Dominators(fn, cfg)
	dropped := map[*Value]bool{}
	for _, b := range fn.Blocks {
		if b == nil || len(b.Instrs) == 0 {
			continue
		}
		term := b.Instrs[len(b.Instrs)-1]
		if term == nil || term.Op != OpCondBr || len(term.Args) != 1 || term.Args[0] == nil {
			continue
		}
		cond := term.Args[0]
		try := func(M, arm *Block, trueDirect bool) bool {
			if M == nil || arm == nil || M == b || arm == b || M == arm || M == fn.Entry {
				return false
			}
			if trueDirect {
				if term.True != M || term.False != arm {
					return false
				}
			} else {
				if term.False != M || term.True != arm {
					return false
				}
			}
			if len(arm.Instrs) != 1 {
				return false
			}
			at := arm.Instrs[0]
			if at == nil || at.Op != OpBr || at.Target != M {
				return false
			}
			if len(cfg.Preds[arm]) != 1 || cfg.Preds[arm][0] != b {
				return false
			}
			pm := cfg.Preds[M]
			if len(pm) != 2 || !((pm[0] == b && pm[1] == arm) || (pm[0] == arm && pm[1] == b)) {
				return false
			}
			if dt != nil && (!dt.Dominates(b, M) || dt.Dominates(M, b)) {
				return false
			}
			var phis []*Instr
			for _, in := range M.Instrs {
				if in == nil || in.Op != OpPhi {
					break
				}
				phis = append(phis, in)
			}
			if len(phis) == 0 {
				return false
			}
			type selInfo struct {
				phi    *Instr
				tv, fv *Value
			}
			infos := make([]selInfo, 0, len(phis))
			for _, phi := range phis {
				if len(phi.Incoming) != 2 {
					return false
				}
				var vb, va *Value
				for _, inc := range phi.Incoming {
					if inc.Block == b {
						vb = inc.Value
					} else if inc.Block == arm {
						va = inc.Value
					}
				}
				if vb == nil || va == nil {
					return false
				}
				tv, fv := vb, va
				if !trueDirect {
					tv, fv = va, vb
				}
				infos = append(infos, selInfo{phi: phi, tv: tv, fv: fv})
			}
			termIdx := len(b.Instrs) - 1
			selInstrs := make([]*Instr, 0, len(infos))
			for _, si := range infos {
				res := fn.newValue(VReg, si.phi.Result.Type, "")
				sel := &Instr{Op: OpSelect, Args: []*Value{cond, si.tv, si.fv}, Result: res}
				res.Def = sel
				res.Block = b
				repl[si.phi.Result] = res
				dropped[si.phi.Result] = true
				selInstrs = append(selInstrs, sel)
			}
			M.Instrs = M.Instrs[len(phis):]
			tail := make([]*Instr, 0, len(selInstrs)+1)
			tail = append(tail, selInstrs...)
			tail = append(tail, term)
			b.Instrs = append(b.Instrs[:termIdx], tail...)
			term.Op = OpBr
			term.Args = nil
			term.Target = M
			term.True, term.False = nil, nil
			if len(dropped) > 0 {
				kept := fn.Values[:0]
				for _, v := range fn.Values {
					if v != nil && !dropped[v] {
						kept = append(kept, v)
					}
				}
				fn.Values = kept
			}
			return true
		}
		// Both arms compute small pure expressions and jump to a common
		// merge block with phis. Speculate both arms and select the merged
		// values so later GVN/CSE can factor shared work and the block layout
		// becomes branchless.
		tryBoth := func() bool {
			T, F := term.True, term.False
			if T == nil || F == nil || T == F || T == b || F == b || T == fn.Entry || F == fn.Entry {
				return false
			}
			fail := false
			armInstrs := func(arm *Block) []*Instr {
				if fail || arm == nil || len(arm.Instrs) == 0 {
					fail = true
					return nil
				}
				if len(cfg.Preds[arm]) != 1 || cfg.Preds[arm][0] != b {
					fail = true
					return nil
				}
				n := len(arm.Instrs)
				at := arm.Instrs[n-1]
				if at == nil || at.Op != OpBr || at.Target == nil || n-1 > 3 {
					fail = true
					return nil
				}
				for _, in := range arm.Instrs[:n-1] {
					if !isDiamondArmInstr(in) {
						fail = true
						return nil
					}
				}
				return arm.Instrs[:n-1]
			}
			rt := armInstrs(T)
			rf := armInstrs(F)
			// Both arms must do real work. Converting a one-sided if (empty
			// else) to a select does not expose shared work and tends to
			// increase loop code/register pressure.
			if fail || len(rt) == 0 || len(rf) == 0 || len(rt)+len(rf) > 4 {
				return false
			}
			M := T.Instrs[len(T.Instrs)-1].Target
			if F.Instrs[len(F.Instrs)-1].Target != M {
				return false
			}
			if M == nil || M == b || M == T || M == F || M == fn.Entry {
				return false
			}
			pm := cfg.Preds[M]
			if len(pm) != 2 || !((pm[0] == T && pm[1] == F) || (pm[0] == F && pm[1] == T)) {
				return false
			}
			if dt != nil && (!dt.Dominates(b, M) || dt.Dominates(M, b)) {
				return false
			}
			var phis []*Instr
			for _, in := range M.Instrs {
				if in == nil || in.Op != OpPhi {
					break
				}
				phis = append(phis, in)
			}
			if len(phis) == 0 || len(phis) > 2 {
				return false
			}
			type selInfo struct {
				phi    *Instr
				tv, fv *Value
			}
			infos := make([]selInfo, 0, len(phis))
			for _, phi := range phis {
				if len(phi.Incoming) != 2 {
					return false
				}
				var tv, fv *Value
				for _, inc := range phi.Incoming {
					if inc.Block == T {
						tv = inc.Value
					} else if inc.Block == F {
						fv = inc.Value
					}
				}
				if tv == nil || fv == nil {
					return false
				}
				infos = append(infos, selInfo{phi: phi, tv: tv, fv: fv})
			}
			selInstrs := make([]*Instr, 0, len(infos))
			for _, si := range infos {
				res := fn.newValue(VReg, si.phi.Result.Type, "")
				sel := &Instr{Op: OpSelect, Args: []*Value{cond, si.tv, si.fv}, Result: res}
				res.Def = sel
				res.Block = b
				repl[si.phi.Result] = res
				dropped[si.phi.Result] = true
				selInstrs = append(selInstrs, sel)
			}
			termIdx := len(b.Instrs) - 1
			tail := make([]*Instr, 0, len(rt)+len(rf)+len(selInstrs)+1)
			for _, in := range rt {
				in.Result.Block = b
				tail = append(tail, in)
			}
			for _, in := range rf {
				in.Result.Block = b
				tail = append(tail, in)
			}
			tail = append(tail, selInstrs...)
			tail = append(tail, term)
			b.Instrs = append(b.Instrs[:termIdx], tail...)
			// Arms become unreachable single-terminator blocks; CFG cleanup
			// removes them.
			T.Instrs = T.Instrs[len(rt):]
			F.Instrs = F.Instrs[len(rf):]
			M.Instrs = M.Instrs[len(phis):]
			term.Op = OpBr
			term.Args = nil
			term.Target = M
			term.True, term.False = nil, nil
			if len(dropped) > 0 {
				kept := fn.Values[:0]
				for _, v := range fn.Values {
					if v != nil && !dropped[v] {
						kept = append(kept, v)
					}
				}
				fn.Values = kept
			}
			return true
		}
		if tryBoth() {
			return true
		}
		// False arm is an empty block jumping to the direct true target M.
		if term.False != nil && term.False != b && term.False != term.True &&
			len(term.False.Instrs) == 1 && term.False.Instrs[0] != nil &&
			term.False.Instrs[0].Op == OpBr {
			if try(term.False.Instrs[0].Target, term.False, true) {
				return true
			}
		}
		// True arm is an empty block jumping to the direct false target M.
		if term.True != nil && term.True != b && term.True != term.False &&
			len(term.True.Instrs) == 1 && term.True.Instrs[0] != nil &&
			term.True.Instrs[0].Op == OpBr {
			if try(term.True.Instrs[0].Target, term.True, false) {
				return true
			}
		}
	}
	return false
}

// sameCondition reports whether two branch/select conditions compute the same
// value. GVN intentionally avoids sharing integer comparisons across blocks,
// so the same source condition may survive as two equal ICmp definitions; an
// edge proven by one still determines the other.
func sameCondition(a, b *Value, resolve func(*Value) *Value) bool {
	if resolve != nil {
		a = resolve(a)
		b = resolve(b)
	}
	if a == nil || b == nil {
		return false
	}
	if a == b {
		return true
	}
	if a.Def == nil || b.Def == nil || a.Def.Op != b.Def.Op {
		return false
	}
	if a.Def.Op != OpICmp && a.Def.Op != OpFCmp {
		return false
	}
	if a.Def.Pred != b.Def.Pred || len(a.Def.Args) != 2 || len(b.Def.Args) != 2 {
		return false
	}
	for i := 0; i < 2; i++ {
		x, y := a.Def.Args[i], b.Def.Args[i]
		if resolve != nil {
			x, y = resolve(x), resolve(y)
		}
		if simplifyValueKey(x, resolve) != simplifyValueKey(y, resolve) {
			return false
		}
	}
	return true
}

// foldImpliedSelects simplifies a select in a block with a single conditional
// predecessor when the select condition is the same condition that selected
// this edge: on the true edge the select always takes its true arm and on the
// false edge its false arm. This removes the duplicate compare/select left by
// if-conversion of else-if chains.
func foldImpliedSelects(fn *Function, repl map[*Value]*Value, resolve func(*Value) *Value) bool {
	if fn == nil {
		return false
	}
	cfg := BuildCFG(fn)
	changed := false
	for _, b := range fn.Blocks {
		if b == nil || b == fn.Entry {
			continue
		}
		preds := cfg.Preds[b]
		if len(preds) != 1 || preds[0] == nil || preds[0] == b {
			continue
		}
		p := preds[0]
		if len(p.Instrs) == 0 {
			continue
		}
		term := p.Instrs[len(p.Instrs)-1]
		if term == nil || term.Op != OpCondBr || len(term.Args) != 1 || term.Args[0] == nil {
			continue
		}
		if term.True != b && term.False != b {
			continue
		}
		if term.True == term.False {
			continue
		}
		cond := term.Args[0]
		takeTrue := term.True == b
		for _, in := range b.Instrs {
			if in == nil || in.Op != OpSelect || in.Result == nil || len(in.Args) != 3 {
				continue
			}
			if !sameCondition(cond, in.Args[0], resolve) {
				continue
			}
			arm := in.Args[2]
			if takeTrue {
				arm = in.Args[1]
			}
			if arm == nil {
				continue
			}
			if resolve != nil {
				arm = resolve(arm)
			}
			if arm == in.Result {
				continue
			}
			repl[in.Result] = arm
			changed = true
		}
	}
	return changed
}

func simplifyCFG(fn *Function) (bool, error) {
	anyChanged := false
	for {
		changed := false
		// Fold constant terminators and same-target conditional branches.
		for _, b := range fn.Blocks {
			if len(b.Instrs) == 0 {
				continue
			}
			term := b.Instrs[len(b.Instrs)-1]
			switch term.Op {
			case OpCondBr:
				if term.True != nil && term.True == term.False {
					term.Op = OpBr
					term.Args = nil
					term.Target = term.True
					term.True, term.False = nil, nil
					changed = true
					continue
				}
				if len(term.Args) == 1 && term.Args[0] != nil && term.Args[0].Kind == VConstInt {
					target := term.False
					if term.Args[0].Int != 0 {
						target = term.True
					}
					term.Op = OpBr
					term.Args = nil
					term.Target = target
					term.True, term.False = nil, nil
					changed = true
				}
			case OpSwitch:
				if len(term.Args) == 1 && term.Args[0] != nil && term.Args[0].Kind == VConstInt {
					v := term.Args[0].Int
					target := term.Default
					for _, c := range term.Cases {
						if c.Value == v {
							target = c.Dest
							break
						}
					}
					if target != nil {
						term.Op = OpBr
						term.Args = nil
						term.Target = target
						term.Default = nil
						term.Cases = nil
						changed = true
					}
				}
			}
		}
		// Thread branch edges through empty unconditional-branch blocks,
		// including phi predecessor bookkeeping when the final target has phis.
		for _, b := range fn.Blocks {
			if len(b.Instrs) == 0 {
				continue
			}
			term := b.Instrs[len(b.Instrs)-1]
			switch term.Op {
			case OpBr:
				if threadBlockEdge(b, &term.Target) {
					changed = true
				}
			case OpCondBr:
				if threadBlockEdge(b, &term.True) {
					changed = true
				}
				if threadBlockEdge(b, &term.False) {
					changed = true
				}
				if term.True != nil && term.True == term.False {
					term.Op = OpBr
					term.Args = nil
					term.Target = term.True
					term.True, term.False = nil, nil
					changed = true
				}
			case OpSwitch:
				if threadBlockEdge(b, &term.Default) {
					changed = true
				}
				for i := range term.Cases {
					if threadBlockEdge(b, &term.Cases[i].Dest) {
						changed = true
					}
				}
			}
		}
		// Remove unreachable blocks and prune phi incoming edges from them.
		cfg := BuildCFG(fn)
		reach := cfg.Reachable(fn.Entry)
		removedBlocks := map[*Block]bool{}
		for _, b := range fn.Blocks {
			if !reach[b] {
				removedBlocks[b] = true
			}
		}
		// Prune phi incoming entries whose predecessor edge disappeared (due to
		// constant branch folding) or whose predecessor block is unreachable.
		for _, b := range fn.Blocks {
			if removedBlocks[b] {
				continue
			}
			predSet := map[*Block]bool{}
			for _, p := range cfg.Preds[b] {
				if reach[p] {
					predSet[p] = true
				}
			}
			for _, in := range b.Instrs {
				if in == nil || in.Op != OpPhi {
					continue
				}
				kept := in.Incoming[:0]
				for _, inc := range in.Incoming {
					if inc.Block == nil || !predSet[inc.Block] {
						continue
					}
					kept = append(kept, inc)
				}
				in.Incoming = kept
			}
		}
		if len(removedBlocks) > 0 {
			kept := fn.Blocks[:0]
			for _, b := range fn.Blocks {
				if removedBlocks[b] {
					continue
				}
				b.Index = len(kept)
				kept = append(kept, b)
			}
			fn.Blocks = kept
			keptVals := fn.Values[:0]
			for _, v := range fn.Values {
				if v != nil && v.Block != nil && removedBlocks[v.Block] {
					continue
				}
				keptVals = append(keptVals, v)
			}
			fn.Values = keptVals
			changed = true
		}
		if !changed {
			// Merge linear blocks A -> B when B has exactly one predecessor A
			// and neither block has phis. This ports toscc's cleanupCFG block
			// merging and exposes larger straight-line regions to memory/GVN
			// folds.
			mergeCFG := BuildCFG(fn)
			for _, a := range fn.Blocks {
				if a == nil || len(a.Instrs) == 0 {
					continue
				}
				term := a.Instrs[len(a.Instrs)-1]
				if term == nil || term.Op != OpBr || term.Target == nil {
					continue
				}
				bb := term.Target
				if bb == a || bb == fn.Entry || len(bb.Instrs) == 0 {
					continue
				}
				if bb.Instrs[0] != nil && bb.Instrs[0].Op == OpPhi {
					continue
				}
				preds := mergeCFG.Preds[bb]
				if len(preds) != 1 || preds[0] != a {
					continue
				}
				a.Instrs = append(a.Instrs[:len(a.Instrs)-1], bb.Instrs...)
				for _, in := range bb.Instrs {
					if in != nil && in.Result != nil {
						in.Result.Block = a
					}
				}
				for _, blk := range fn.Blocks {
					for _, in := range blk.Instrs {
						if in == nil || in.Op != OpPhi {
							continue
						}
						for i := range in.Incoming {
							if in.Incoming[i].Block == bb {
								in.Incoming[i].Block = a
							}
						}
					}
				}
				keptBlocks := fn.Blocks[:0]
				for _, blk := range fn.Blocks {
					if blk == bb {
						continue
					}
					blk.Index = len(keptBlocks)
					keptBlocks = append(keptBlocks, blk)
				}
				fn.Blocks = keptBlocks
				changed = true
				break
			}
		}
		if !changed {
			return anyChanged, nil
		}
		anyChanged = true
	}
}

func isPureInstr(in *Instr) bool {
	if in == nil {
		return false
	}
	switch in.Op {
	case OpAdd, OpSub, OpMul, OpUDiv, OpSDiv, OpURem, OpSRem,
		OpShl, OpLShr, OpAShr, OpAnd, OpOr, OpXor,
		OpFAdd, OpFSub, OpFMul, OpFDiv,
		OpICmp, OpFCmp,
		OpTrunc, OpZExt, OpSExt, OpPtrToInt, OpIntToPtr, OpBitCast,
		OpSIToFP, OpUIToFP, OpFPToSI, OpFPToUI, OpFPExt, OpFPTrunc,
		OpAlloca, OpGEP, OpPhi, OpSelect:
		return true
	case OpLoad:
		return !in.Volatile
	}
	return false
}
