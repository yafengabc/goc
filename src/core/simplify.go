package core

import (
	"fmt"
	"math"
	"strings"
)

// Simplify runs a small SSA scalar simplification pass:
//
//   - folds boolean comparisons of the form `icmp ne (zext i1 %x), 0` to %x
//     (the pattern produced by lowering C conditions through an i32 boolean)
//   - folds selects with constant conditions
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
		var visit func(b *Block, parent map[string]*Value)
		visit = func(b *Block, parent map[string]*Value) {
			avail := make(map[string]*Value, len(parent))
			for k, v := range parent {
				avail[k] = v
			}
			for _, in := range b.Instrs {
				if in == nil || in.Result == nil || repl[in.Result] != nil {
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
				visit(child, avail)
			}
		}
		visit(fn.Entry, map[string]*Value{})
	}
	applyRewrites()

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
	}
	return false
}
