package core

// PruneUnreachableFunctions removes defined functions that cannot be reached
// from main (direct calls, function-address operands and global function
// pointers). It mirrors toscc's pruneUnreachableFunctions for whole-program
// executable output. Modules without a defined main, or modules containing
// inline assembly (whose text may call symbols opaquely), are left untouched.
func PruneUnreachableFunctions(m *Module) int {
	if m == nil {
		return 0
	}
	var mainFn, exitFn *Function
	for _, fn := range m.Functions {
		if fn != nil && fn.Name == "main" && !fn.External {
			mainFn = fn
		}
		if fn != nil && fn.Name == "exit" && !fn.External {
			exitFn = fn
		}
	}
	if mainFn == nil {
		return 0
	}
	for _, fn := range m.Functions {
		if fn == nil || fn.External {
			continue
		}
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			for _, in := range b.Instrs {
				if in != nil && in.Op == OpInlineAsm {
					return 0
				}
			}
		}
	}

	reach := map[*Function]bool{}
	var work []*Function
	mark := func(fn *Function) {
		if fn == nil || fn.External || reach[fn] {
			return
		}
		reach[fn] = true
		work = append(work, fn)
	}
	markValue := func(v *Value) {
		if v != nil && v.Kind == VFunc && v.Func != nil {
			mark(v.Func)
		}
	}
	mark(mainFn)
	// The x64 entry stub may terminate through exit(); keep it (and its
	// atexit/flush dependencies) when the module defines one.
	if exitFn != nil {
		mark(exitFn)
	}
	// Any function address stored in global data must stay alive.
	for _, g := range m.Globals {
		if g == nil {
			continue
		}
		markValue(g.Init)
		for _, v := range g.InitElems {
			markValue(v)
		}
		for _, r := range g.InitPtrs {
			markValue(r.Value)
		}
	}
	for len(work) > 0 {
		fn := work[len(work)-1]
		work = work[:len(work)-1]
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			for _, in := range b.Instrs {
				if in == nil {
					continue
				}
				if in.Callee != nil && !in.Callee.External {
					mark(in.Callee)
				}
				for _, a := range in.Args {
					markValue(a)
				}
				markValue(in.Indirect)
				for _, inc := range in.Incoming {
					markValue(inc.Value)
				}
			}
		}
	}

	kept := m.Functions[:0]
	removed := 0
	for _, fn := range m.Functions {
		if fn != nil && !fn.External && !reach[fn] {
			removed++
			continue
		}
		kept = append(kept, fn)
	}
	m.Functions = kept
	return removed
}
