package core

import (
	"fmt"
	"math"
	"sort"
	"strings"
)

// Simplify runs a small SSA scalar simplification pass:
//
//   - folds boolean comparisons of the form `icmp ne (zext i1 %x), 0` to %x
//     (the pattern produced by lowering C conditions through an i32 boolean)
//   - folds selects with constant conditions
//   - dominator-scoped GVN for pure scalar/address expressions and
//     non-volatile loads (loads are invalidated by stores, calls and asm)
//   - natural-loop LICM for pure non-trapping instructions
//   - removes dead pure instructions transitively and drops their values
//
// The pass preserves types and the CFG; it is intended to run after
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

func simplifyFunction(fn *Function) error {
	repl := map[*Value]*Value{}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in == nil || in.Result == nil {
				continue
			}
			switch in.Op {
			case OpICmp:
				if len(in.Args) != 2 || !in.Result.Type.Equal(I1) {
					continue
				}
				if in.Pred == CmpNe {
					if src := zextI1Source(in.Args[0]); src != nil && isZeroIntConst(in.Args[1]) {
						repl[in.Result] = src
					} else if src := zextI1Source(in.Args[1]); src != nil && isZeroIntConst(in.Args[0]) {
						repl[in.Result] = src
					} else if in.Args[0] != nil && in.Args[0].Type != nil && in.Args[0].Type.Equal(I1) && isZeroIntConst(in.Args[1]) {
						// icmp ne i1 %x, false -> %x
						repl[in.Result] = in.Args[0]
					} else if in.Args[1] != nil && in.Args[1].Type != nil && in.Args[1].Type.Equal(I1) && isZeroIntConst(in.Args[0]) {
						repl[in.Result] = in.Args[1]
					}
				} else if in.Pred == CmpEq {
					// icmp eq i1 %x, false -> !%x; when %x is an integer
					// comparison, invert that comparison in place. This removes
					// double compare materialization from C logical negation.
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
				}
			}
		}
	}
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
	applyRewrites()

	// Dominator-tree scoped global value numbering for pure expressions.
	// Identical casts/addressing/arithmetic that dominate a later occurrence
	// are forwarded to the first one.
	cfg := BuildCFG(fn)
	dt := Dominators(fn, cfg)
	if dt != nil {
		children := map[*Block][]*Block{}
		for b, idom := range dt.IDom {
			if b == fn.Entry || idom == nil {
				continue
			}
			children[idom] = append(children[idom], b)
		}
		var visit func(b *Block, parentExpr, parentLoads map[string]*Value)
		visit = func(b *Block, parentExpr, parentLoads map[string]*Value) {
			avail := make(map[string]*Value, len(parentExpr))
			for k, v := range parentExpr {
				avail[k] = v
			}
			loads := make(map[string]*Value, len(parentLoads))
			for k, v := range parentLoads {
				loads[k] = v
			}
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
						continue
					}
					loads[key] = in.Result
					continue
				case OpStore, OpCall, OpInlineAsm:
					// Any write/call/opaque asm may invalidate available loads.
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
					repl[in.Result] = prev
					continue
				}
				avail[key] = in.Result
			}
			for _, child := range children[b] {
				visit(child, avail, loads)
			}
		}
		visit(fn.Entry, map[string]*Value{}, map[string]*Value{})
	}
	applyRewrites()
	runLICM(fn, cfg, dt)

	// Count uses and transitively remove dead pure instructions.
	uses := map[*Value]int{}
	for _, b := range fn.Blocks {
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
	removed := map[*Instr]bool{}
	removedVals := map[*Value]bool{}
	queue := make([]*Instr, 0)
	enqueue := func(in *Instr) {
		if in != nil && in.Result != nil && !removed[in] && isPureInstr(in) && uses[in.Result] == 0 {
			queue = append(queue, in)
		}
	}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			enqueue(in)
		}
	}
	for len(queue) > 0 {
		in := queue[len(queue)-1]
		queue = queue[:len(queue)-1]
		if in == nil || removed[in] || in.Result == nil || uses[in.Result] != 0 || !isPureInstr(in) {
			continue
		}
		removed[in] = true
		removedVals[in.Result] = true
		decr := func(v *Value) {
			if v == nil {
				return
			}
			if uses[v] > 0 {
				uses[v]--
			}
			if uses[v] == 0 && v.Def != nil {
				enqueue(v.Def)
			}
		}
		for _, a := range in.Args {
			decr(a)
		}
		if in.Indirect != nil {
			decr(in.Indirect)
		}
		for _, inc := range in.Incoming {
			decr(inc.Value)
		}
	}
	if len(removed) > 0 {
		for _, b := range fn.Blocks {
			out := b.Instrs[:0]
			for _, in := range b.Instrs {
				if in != nil && removed[in] {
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
		OpICmp, OpFCmp,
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
func runLICM(fn *Function, cfg *CFG, dt *DominatorTree) {
	if fn == nil || cfg == nil || dt == nil {
		return
	}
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
				}
				b.Instrs = kept
			}
			if !moved {
				break
			}
		}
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
