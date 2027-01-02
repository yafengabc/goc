package core

import "fmt"

// InlineSimpleCalls inlines direct calls to tiny single-block, call-free,
// alloca-free functions. It runs after mem2reg and before Simplify so the
// inlined body can participate in constant folding, GVN, LICM and CFG cleanup.
// Calls are replaced by cloned instructions in the caller block; callee
// parameters map to call arguments, callee constants/globals are cloned into
// the caller function, and the single return value replaces the call result.
func InlineSimpleCalls(m *Module) (bool, error) {
	if m == nil {
		return false, fmt.Errorf("nil module")
	}
	if err := m.Verify(); err != nil {
		return false, fmt.Errorf("inline input: %w", err)
	}
	inlinable := map[*Function]bool{}
	for _, fn := range m.Functions {
		if inlinableSimpleFunction(fn) {
			inlinable[fn] = true
		}
	}
	changed := false
	for _, caller := range m.Functions {
		if caller == nil || caller.External {
			continue
		}
		did, err := inlineIntoFunction(caller, inlinable)
		if err != nil {
			return changed, fmt.Errorf("func @%s: %w", caller.Name, err)
		}
		if did {
			changed = true
		}
	}
	if err := m.Verify(); err != nil {
		return changed, fmt.Errorf("inline output: %w", err)
	}
	return changed, nil
}

func inlinableSimpleFunction(fn *Function) bool {
	if fn == nil || fn.External || fn.NoInline || fn.Type == nil || fn.Type.Variadic {
		return false
	}
	if len(fn.Blocks) != 1 || fn.Blocks[0] == nil {
		return false
	}
	b := fn.Blocks[0]
	if len(b.Instrs) == 0 {
		return false
	}
	if len(b.Instrs) > 64 {
		return false
	}
	last := b.Instrs[len(b.Instrs)-1]
	if last == nil || last.Op != OpRet {
		return false
	}
	for i, in := range b.Instrs {
		if in == nil {
			return false
		}
		if i != len(b.Instrs)-1 && in.IsTerminator() {
			return false
		}
		switch in.Op {
		case OpAlloca, OpCall, OpInlineAsm, OpVaStart, OpPhi, OpBr, OpCondBr, OpSwitch, OpUnreachable:
			return false
		}
		if in.Indirect != nil {
			return false
		}
	}
	return true
}

func cloneCallerValue(caller *Function, v *Value) (*Value, bool) {
	if caller == nil || v == nil {
		return nil, false
	}
	switch v.Kind {
	case VConstInt:
		nv := caller.newValue(VConstInt, v.Type, "")
		nv.Int = v.Int
		return nv, true
	case VConstFloat:
		nv := caller.newValue(VConstFloat, v.Type, "")
		nv.Float = v.Float
		return nv, true
	case VConstNull:
		nv := caller.newValue(VConstNull, v.Type, "")
		return nv, true
	case VGlobal:
		nv := caller.newValue(VGlobal, v.Type, "")
		nv.Global = v.Global
		nv.Offset = v.Offset
		return nv, true
	case VFunc:
		nv := caller.newValue(VFunc, v.Type, "")
		nv.Func = v.Func
		return nv, true
	}
	return nil, false
}

func inlineIntoFunction(caller *Function, inlinable map[*Function]bool) (bool, error) {
	if caller == nil {
		return false, nil
	}
	changed := false
	repl := map[*Value]*Value{}
	removedVals := map[*Value]bool{}
	for _, b := range caller.Blocks {
		if b == nil {
			continue
		}
		out := make([]*Instr, 0, len(b.Instrs))
		for _, in := range b.Instrs {
			if in == nil || in.Op != OpCall || in.Callee == nil || in.Indirect != nil ||
				!inlinable[in.Callee] || in.Callee == caller {
				if in != nil {
					out = append(out, in)
				}
				continue
			}
			callee := in.Callee
			if len(in.Args) != len(callee.Params) {
				out = append(out, in)
				continue
			}
			if in.Result != nil && (callee.Type.Ret == nil || callee.Type.Ret.IsVoid()) {
				out = append(out, in)
				continue
			}
			typeOK := true
			for i, p := range callee.Params {
				if in.Args[i] == nil || p == nil || p.Type == nil || in.Args[i].Type == nil || !in.Args[i].Type.Equal(p.Type) {
					typeOK = false
					break
				}
			}
			if !typeOK {
				out = append(out, in)
				continue
			}
			clones, retVal, ok := cloneCalleeBody(caller, b, in, callee)
			if !ok {
				out = append(out, in)
				continue
			}
			changed = true
			out = append(out, clones...)
			if in.Result != nil {
				if retVal != nil {
					repl[in.Result] = retVal
				}
				removedVals[in.Result] = true
			}
		}
		b.Instrs = out
	}
	if len(repl) > 0 || len(removedVals) > 0 {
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
		for _, b := range caller.Blocks {
			for _, in := range b.Instrs {
				if in == nil {
					continue
				}
				for i, a := range in.Args {
					if a != nil {
						in.Args[i] = resolve(a)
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
		if len(removedVals) > 0 {
			kept := caller.Values[:0]
			for _, v := range caller.Values {
				if v != nil && removedVals[v] {
					continue
				}
				kept = append(kept, v)
			}
			caller.Values = kept
		}
	}
	return changed, nil
}

func calleeValueAvailable(v *Value, defined map[*Value]bool) bool {
	if v == nil {
		return true
	}
	if defined[v] {
		return true
	}
	switch v.Kind {
	case VConstInt, VConstFloat, VConstNull, VGlobal, VFunc:
		return true
	}
	return false
}

func cloneCalleeBody(caller *Function, dstBlock *Block, call *Instr, callee *Function) ([]*Instr, *Value, bool) {
	vmap := map[*Value]*Value{}
	defined := map[*Value]bool{}
	for i, p := range callee.Params {
		vmap[p] = call.Args[i]
		defined[p] = true
	}
	body := callee.Blocks[0]
	// Validate SSA operands before mutating the caller function.
	for _, in := range body.Instrs {
		if in == nil {
			return nil, nil, false
		}
		if in.Op == OpRet {
			if len(in.Args) > 1 {
				return nil, nil, false
			}
			if len(in.Args) == 1 && !calleeValueAvailable(in.Args[0], defined) {
				return nil, nil, false
			}
			continue
		}
		for _, a := range in.Args {
			if !calleeValueAvailable(a, defined) {
				return nil, nil, false
			}
		}
		if in.Indirect != nil {
			return nil, nil, false
		}
		if in.Result != nil {
			defined[in.Result] = true
		}
	}
	var mapVal func(*Value) *Value
	mapVal = func(v *Value) *Value {
		if v == nil {
			return nil
		}
		if nv, ok := vmap[v]; ok {
			return nv
		}
		nv, ok := cloneCallerValue(caller, v)
		if !ok {
			return nil
		}
		vmap[v] = nv
		return nv
	}
	clones := make([]*Instr, 0, len(body.Instrs))
	var retVal *Value
	for _, in := range body.Instrs {
		if in.Op == OpRet {
			if len(in.Args) == 1 {
				retVal = mapVal(in.Args[0])
				if retVal == nil {
					return nil, nil, false
				}
			}
			continue
		}
		ni := new(Instr)
		*ni = *in
		ni.Args = make([]*Value, len(in.Args))
		for i, a := range in.Args {
			ni.Args[i] = mapVal(a)
		}
		ni.Indirect = nil
		ni.Incoming = nil
		ni.Target, ni.True, ni.False, ni.Default = nil, nil, nil, nil
		ni.Cases = nil
		ni.Callee, ni.Indirect = nil, nil
		if in.Result != nil {
			nv := caller.newResult(in.Result.Type, "")
			ni.Result = nv
			nv.Def = ni
			nv.Block = dstBlock
			vmap[in.Result] = nv
		} else {
			ni.Result = nil
		}
		clones = append(clones, ni)
	}
	return clones, retVal, true
}
