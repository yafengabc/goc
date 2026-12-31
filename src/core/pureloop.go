package core

// Compile-time evaluation of deterministic pure counted loops.
//
// A natural loop whose region contains only integer phis, arithmetic/bitwise
// operations, comparisons, selects and integer casts, with constant initial
// header-phi values from a single preheader, is deterministic. We execute it
// concretely using the typed SSA width and signedness semantics. If it
// terminates within a bounded step budget, the preheader edge is redirected to
// the observed exit block, externally used loop values are replaced with their
// final constants, and exit-block phis receive the preheader incoming edge.
// CFG cleanup/DCE then removes the unreachable loop.
//
// Anything impure (memory, calls, asm, floating point, unknown values),
// division by zero, signed overflow/UB cases, or non-termination within the
// step budget is left unchanged. This is a conservative constant-folding pass,
// not an assumption that arbitrary loops terminate.

const pureLoopStepLimit = 100000

func pureLoopValueMask(t *Type) (uint64, int, bool) {
	return kbMask(t)
}

func pureLoopSignExtend(raw uint64, bits int) int64 {
	mask := intWidthMask(bits)
	if bits < 64 && raw&(uint64(1)<<uint(bits-1)) != 0 {
		raw |= ^mask
	}
	return int64(raw)
}

func pureLoopEvalValue(v *Value, vals map[*Value]uint64) (uint64, bool) {
	if v == nil {
		return 0, false
	}
	if v.Kind == VConstInt {
		mask, _, ok := pureLoopValueMask(v.Type)
		if !ok {
			return 0, false
		}
		return uint64(v.Int) & mask, true
	}
	raw, ok := vals[v]
	return raw, ok
}

func pureLoopEvalICmp(pred CmpPred, bits int, a, b uint64) (uint64, bool) {
	mask := intWidthMask(bits)
	a &= mask
	b &= mask
	var r bool
	switch pred {
	case CmpEq:
		r = a == b
	case CmpNe:
		r = a != b
	case CmpSlt:
		r = pureLoopSignExtend(a, bits) < pureLoopSignExtend(b, bits)
	case CmpSle:
		r = pureLoopSignExtend(a, bits) <= pureLoopSignExtend(b, bits)
	case CmpSgt:
		r = pureLoopSignExtend(a, bits) > pureLoopSignExtend(b, bits)
	case CmpSge:
		r = pureLoopSignExtend(a, bits) >= pureLoopSignExtend(b, bits)
	case CmpUlt:
		r = a < b
	case CmpUle:
		r = a <= b
	case CmpUgt:
		r = a > b
	case CmpUge:
		r = a >= b
	default:
		return 0, false
	}
	if r {
		return 1, true
	}
	return 0, true
}

func pureLoopEvalBinary(op Opcode, t *Type, a, b uint64) (uint64, bool) {
	mask, bits, ok := pureLoopValueMask(t)
	if !ok {
		return 0, false
	}
	a &= mask
	b &= mask
	switch op {
	case OpAdd:
		return (a + b) & mask, true
	case OpSub:
		return (a - b) & mask, true
	case OpMul:
		return (a * b) & mask, true
	case OpAnd:
		return a & b, true
	case OpOr:
		return a | b, true
	case OpXor:
		return a ^ b, true
	case OpShl:
		if b >= uint64(bits) {
			return 0, false
		}
		return (a << uint(b)) & mask, true
	case OpLShr:
		if b >= uint64(bits) {
			return 0, false
		}
		return (a >> uint(b)) & mask, true
	case OpAShr:
		if b >= uint64(bits) {
			return 0, false
		}
		return uint64(pureLoopSignExtend(a, bits)>>uint(b)) & mask, true
	case OpUDiv:
		if b == 0 {
			return 0, false
		}
		return (a / b) & mask, true
	case OpURem:
		if b == 0 {
			return 0, false
		}
		return (a % b) & mask, true
	case OpSDiv, OpSRem:
		sa := pureLoopSignExtend(a, bits)
		sb := pureLoopSignExtend(b, bits)
		if sb == 0 {
			return 0, false
		}
		min := int64(-1) << uint(bits-1)
		if sa == min && sb == -1 {
			return 0, false
		}
		if op == OpSDiv {
			return uint64(sa/sb) & mask, true
		}
		return uint64(sa%sb) & mask, true
	}
	return 0, false
}

func isPureLoopEvalInstr(in *Instr) bool {
	if in == nil || in.Result == nil || in.Result.Type == nil || !in.Result.Type.IsInt() {
		return false
	}
	switch in.Op {
	case OpAdd, OpSub, OpMul, OpUDiv, OpSDiv, OpURem, OpSRem,
		OpShl, OpLShr, OpAShr, OpAnd, OpOr, OpXor,
		OpICmp, OpSelect,
		OpTrunc, OpZExt, OpSExt, OpBitCast:
		return true
	}
	return false
}

func pureLoopEvalInstr(in *Instr, vals map[*Value]uint64) (uint64, bool) {
	if in == nil || in.Result == nil || in.Result.Type == nil || !in.Result.Type.IsInt() {
		return 0, false
	}
	mask, bits, ok := pureLoopValueMask(in.Result.Type)
	if !ok {
		return 0, false
	}
	switch in.Op {
	case OpAdd, OpSub, OpMul, OpUDiv, OpSDiv, OpURem, OpSRem,
		OpShl, OpLShr, OpAShr, OpAnd, OpOr, OpXor:
		if len(in.Args) != 2 {
			return 0, false
		}
		a, ok1 := pureLoopEvalValue(in.Args[0], vals)
		b, ok2 := pureLoopEvalValue(in.Args[1], vals)
		if !ok1 || !ok2 {
			return 0, false
		}
		return pureLoopEvalBinary(in.Op, in.Result.Type, a, b)
	case OpICmp:
		if len(in.Args) != 2 || in.Args[0] == nil || in.Args[0].Type == nil {
			return 0, false
		}
		amask, abits, ok := pureLoopValueMask(in.Args[0].Type)
		if !ok {
			return 0, false
		}
		a, ok1 := pureLoopEvalValue(in.Args[0], vals)
		b, ok2 := pureLoopEvalValue(in.Args[1], vals)
		if !ok1 || !ok2 {
			return 0, false
		}
		r, ok := pureLoopEvalICmp(in.Pred, abits, a&amask, b&amask)
		if !ok {
			return 0, false
		}
		return r & mask, true
	case OpSelect:
		if len(in.Args) != 3 || in.Args[0] == nil {
			return 0, false
		}
		c, ok := pureLoopEvalValue(in.Args[0], vals)
		if !ok {
			return 0, false
		}
		v := in.Args[2]
		if c != 0 {
			v = in.Args[1]
		}
		raw, ok := pureLoopEvalValue(v, vals)
		if !ok {
			return 0, false
		}
		return raw & mask, true
	case OpTrunc, OpZExt, OpSExt, OpBitCast:
		if len(in.Args) != 1 || in.Args[0] == nil || in.Args[0].Type == nil ||
			!in.Args[0].Type.IsInt() {
			return 0, false
		}
		smask, sbits, ok := pureLoopValueMask(in.Args[0].Type)
		if !ok {
			return 0, false
		}
		raw, ok := pureLoopEvalValue(in.Args[0], vals)
		if !ok {
			return 0, false
		}
		raw &= smask
		switch in.Op {
		case OpTrunc:
			return raw & mask, true
		case OpZExt:
			return raw & mask, true
		case OpSExt:
			return uint64(pureLoopSignExtend(raw, sbits)) & mask, true
		case OpBitCast:
			if sbits != bits {
				return 0, false
			}
			return raw & mask, true
		}
	}
	return 0, false
}

// runFoldPureLoops folds at most one deterministic pure natural loop in fn.
func runFoldPureLoops(fn *Function) bool {
	if fn == nil || len(fn.Blocks) < 2 {
		return false
	}
	cfg := BuildCFG(fn)
	dt := Dominators(fn, cfg)
	if cfg == nil || dt == nil {
		return false
	}
	for _, header := range fn.Blocks {
		if header == nil {
			continue
		}
		var backedges, outside []*Block
		for _, p := range cfg.Preds[header] {
			if p == nil {
				continue
			}
			if p == header || dt.Dominates(header, p) {
				backedges = append(backedges, p)
			} else {
				outside = append(outside, p)
			}
		}
		if len(backedges) == 0 || len(outside) != 1 {
			continue
		}
		pre := outside[0]
		if pre == nil || pre == header || len(pre.Instrs) == 0 {
			continue
		}
		pt := pre.Instrs[len(pre.Instrs)-1]
		if pt == nil || pt.Op != OpBr || pt.Target != header {
			continue
		}

		// Natural loop region: header plus all blocks that reach a latch
		// without passing through the header's outside edge.
		body := map[*Block]bool{header: true}
		var stack []*Block
		for _, latch := range backedges {
			if latch != header && !body[latch] {
				body[latch] = true
				stack = append(stack, latch)
			}
		}
		for len(stack) > 0 {
			x := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			for _, q := range cfg.Preds[x] {
				if q != nil && !body[q] {
					body[q] = true
					stack = append(stack, q)
				}
			}
		}
		if body[pre] {
			continue
		}
		allDominated := true
		for b := range body {
			if b == nil || !dt.Dominates(header, b) {
				allDominated = false
				break
			}
		}
		if !allDominated {
			continue
		}

		// The loop must be pure, with only phis + integer pure instructions
		// and br/condbr terminators.
		ok := true
		defBlock := map[*Value]*Block{}
		var headerPhis []*Instr
		for b := range body {
			if b == nil || len(b.Instrs) == 0 {
				ok = false
				break
			}
			term := b.Instrs[len(b.Instrs)-1]
			if term == nil || (term.Op != OpBr && term.Op != OpCondBr) {
				ok = false
				break
			}
			seenNonPhi := false
			for i, in := range b.Instrs {
				if i == len(b.Instrs)-1 {
					continue
				}
				if in == nil {
					ok = false
					break
				}
				if in.Op == OpPhi {
					if seenNonPhi || in.Result == nil || in.Result.Type == nil ||
						!in.Result.Type.IsInt() {
						ok = false
						break
					}
					if _, _, mok := pureLoopValueMask(in.Result.Type); !mok {
						ok = false
						break
					}
					defBlock[in.Result] = b
					if b == header {
						headerPhis = append(headerPhis, in)
					}
					continue
				}
				seenNonPhi = true
				if !isPureLoopEvalInstr(in) {
					ok = false
					break
				}
				defBlock[in.Result] = b
			}
			if !ok {
				break
			}
		}
		if !ok || len(headerPhis) == 0 {
			continue
		}

		// Header phi initial values from the preheader must be constants.
		initOK := true
		for _, phi := range headerPhis {
			found := false
			for _, inc := range phi.Incoming {
				if inc.Block == pre {
					if inc.Value == nil || inc.Value.Kind != VConstInt {
						initOK = false
					}
					found = true
					break
				}
			}
			if !found {
				initOK = false
			}
		}
		if !initOK {
			continue
		}

		// Externally used loop-defined values are replaced with final
		// constants after a successful simulation.
		extUsed := map[*Value]bool{}
		for _, b := range fn.Blocks {
			if b == nil || body[b] {
				continue
			}
			for _, in := range b.Instrs {
				if in == nil {
					continue
				}
				for _, a := range in.Args {
					if a != nil {
						if _, defined := defBlock[a]; defined {
							extUsed[a] = true
						}
					}
				}
				if in.Indirect != nil {
					if _, defined := defBlock[in.Indirect]; defined {
						extUsed[in.Indirect] = true
					}
				}
				for _, inc := range in.Incoming {
					if inc.Value != nil {
						if _, defined := defBlock[inc.Value]; defined {
							extUsed[inc.Value] = true
						}
					}
				}
			}
		}

		// Concrete execution over the loop CFG.
		vals := map[*Value]uint64{}
		prev := pre
		cur := header
		steps := 0
		var exitFrom, exitTarget *Block
		simOK := true
		for {
			steps++
			if steps > pureLoopStepLimit || cur == nil || !body[cur] || len(cur.Instrs) == 0 {
				simOK = false
				break
			}
			blk := cur
			type phiUpdate struct {
				v   *Value
				raw uint64
			}
			var updates []phiUpdate
			nphi := 0
			for nphi < len(blk.Instrs) && blk.Instrs[nphi] != nil && blk.Instrs[nphi].Op == OpPhi {
				phi := blk.Instrs[nphi]
				var val *Value
				found := false
				for _, inc := range phi.Incoming {
					if inc.Block == prev {
						val = inc.Value
						found = true
						break
					}
				}
				if !found || val == nil {
					simOK = false
					break
				}
				raw, ok := pureLoopEvalValue(val, vals)
				if !ok {
					simOK = false
					break
				}
				mask, _, mok := pureLoopValueMask(phi.Result.Type)
				if !mok {
					simOK = false
					break
				}
				updates = append(updates, phiUpdate{phi.Result, raw & mask})
				nphi++
			}
			if !simOK {
				break
			}
			for _, u := range updates {
				vals[u.v] = u.raw
			}

			var next *Block
			for i := nphi; i < len(blk.Instrs); i++ {
				in := blk.Instrs[i]
				if in == nil {
					simOK = false
					break
				}
				if in.Op == OpBr {
					if i != len(blk.Instrs)-1 {
						simOK = false
						break
					}
					next = in.Target
					break
				}
				if in.Op == OpCondBr {
					if i != len(blk.Instrs)-1 || len(in.Args) != 1 {
						simOK = false
						break
					}
					cond, ok := pureLoopEvalValue(in.Args[0], vals)
					if !ok {
						simOK = false
						break
					}
					if cond != 0 {
						next = in.True
					} else {
						next = in.False
					}
					break
				}
				if !isPureLoopEvalInstr(in) {
					simOK = false
					break
				}
				raw, ok := pureLoopEvalInstr(in, vals)
				if !ok {
					simOK = false
					break
				}
				vals[in.Result] = raw
			}
			if !simOK || next == nil {
				simOK = false
				break
			}
			if body[next] {
				prev = cur
				cur = next
				continue
			}
			exitFrom, exitTarget = cur, next
			break
		}
		if !simOK || exitFrom == nil || exitTarget == nil || exitTarget == pre || body[exitTarget] {
			continue
		}

		// Validate that every external value has a known final value and
		// was defined on a path that dominates the observed exit block.
		valid := true
		for v := range extUsed {
			if _, ok := vals[v]; !ok {
				valid = false
				break
			}
			if db := defBlock[v]; db == nil || !dt.Dominates(db, exitFrom) {
				valid = false
				break
			}
		}
		if !valid {
			continue
		}

		// Validate exit-block phis and remember their incoming values from
		// the loop exit edge.
		type exitPhi struct {
			phi *Instr
			val *Value
		}
		var exitPhis []exitPhi
		for _, in := range exitTarget.Instrs {
			if in == nil || in.Op != OpPhi {
				break
			}
			var val *Value
			found := false
			for _, inc := range in.Incoming {
				if inc.Block == exitFrom {
					val = inc.Value
					found = true
					break
				}
			}
			if !found {
				valid = false
				break
			}
			exitPhis = append(exitPhis, exitPhi{phi: in, val: val})
		}
		if !valid {
			continue
		}

		// Commit: replace external loop values with constants, redirect the
		// preheader edge to the exit target, and append matching exit-phi
		// incoming entries from the preheader.
		repl := map[*Value]*Value{}
		for v := range extUsed {
			repl[v] = intConstValue(fn, v.Type, int64(vals[v]))
		}
		apply := func(v *Value) *Value {
			if v == nil {
				return nil
			}
			if r := repl[v]; r != nil {
				return r
			}
			return v
		}
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			for _, in := range b.Instrs {
				if in == nil {
					continue
				}
				for i, a := range in.Args {
					if a != nil {
						in.Args[i] = apply(a)
					}
				}
				if in.Indirect != nil {
					in.Indirect = apply(in.Indirect)
				}
				for i := range in.Incoming {
					if in.Incoming[i].Value != nil {
						in.Incoming[i].Value = apply(in.Incoming[i].Value)
					}
				}
			}
		}
		for _, ep := range exitPhis {
			ep.phi.Incoming = append(ep.phi.Incoming, PhiIncoming{Value: apply(ep.val), Block: pre})
		}
		pt = pre.Instrs[len(pre.Instrs)-1]
		pt.Target = exitTarget
		return true
	}
	return false
}
