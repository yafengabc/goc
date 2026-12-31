package core

// runCacheGlobalBases hoists the element-zero base address of frequently used
// one-dimensional global arrays into the function entry block. Rewriting
//
//	gep @arr, 0, idx
//
// into
//
//	base = gep @arr, 0, 0      (once in entry)
//	gep base, idx
//
// lets the backend keep the global base in a register instead of emitting a
// RIP-relative lea at every indexed access. Direct scalar global loads/stores
// and constant-zero accesses are untouched, and a global is only cached when
// at least four indexed GEP sites use it (smaller counts lose to the extra
// live base register and prologue/save cost).

type globalBaseKey struct {
	g      *Global
	offset int64
}

type globalBaseSite struct {
	in  *Instr
	idx *Value
}

func runCacheGlobalBases(fn *Function) bool {
	if fn == nil || fn.Entry == nil {
		return false
	}
	sites := map[globalBaseKey][]globalBaseSite{}
	baseVals := map[globalBaseKey]*Value{}
	var order []globalBaseKey
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != OpGEP || len(in.Args) != 3 || in.Result == nil ||
				in.Args[0] == nil || in.Args[0].Kind != VGlobal || in.Args[0].Global == nil {
				continue
			}
			base := in.Args[0]
			g := base.Global
			if g.Type == nil || g.Type.Kind != ArrayKind || g.Type.Elem == nil || g.Type.Elem.IsVoid() {
				continue
			}
			if in.Args[1] == nil || in.Args[1].Kind != VConstInt || in.Args[1].Int != 0 {
				continue
			}
			if in.Args[2] == nil {
				continue
			}
			// Exclude the pure base materialization `gep @arr, 0, 0` (also
			// avoids re-caching our own inserted instruction next round).
			if in.Args[2].Kind == VConstInt && in.Args[2].Int == 0 {
				continue
			}
			key := globalBaseKey{g: g, offset: base.Offset}
			if _, exists := sites[key]; !exists {
				order = append(order, key)
				baseVals[key] = base
			}
			sites[key] = append(sites[key], globalBaseSite{in: in, idx: in.Args[2]})
		}
	}
	if len(order) == 0 {
		return false
	}
	type chosen struct {
		ptr *Value
	}
	var picks []chosen
	for _, key := range order {
		if len(sites[key]) < 4 || key.g == nil || key.g.Type == nil || key.g.Type.Kind != ArrayKind {
			continue
		}
		baseVal := baseVals[key]
		if baseVal == nil {
			continue
		}
		ptrType := PtrTo(key.g.Type.Elem)
		ptr := fn.newValue(VReg, ptrType, "")
		zero1 := intConstValue(fn, I32, 0)
		zero2 := intConstValue(fn, I32, 0)
		gep := &Instr{Op: OpGEP, Args: []*Value{baseVal, zero1, zero2}, Result: ptr}
		ptr.Def = gep
		ptr.Block = fn.Entry
		picks = append(picks, chosen{ptr: ptr})
		for _, site := range sites[key] {
			site.in.Args = []*Value{ptr, site.idx}
		}
	}
	if len(picks) == 0 {
		return false
	}
	// Materialize the cached base pointers at entry after any phis.
	pos := 0
	for pos < len(fn.Entry.Instrs) && fn.Entry.Instrs[pos] != nil && fn.Entry.Instrs[pos].Op == OpPhi {
		pos++
	}
	instrs := make([]*Instr, 0, len(fn.Entry.Instrs)+len(picks))
	instrs = append(instrs, fn.Entry.Instrs[:pos]...)
	for _, c := range picks {
		instrs = append(instrs, c.ptr.Def)
	}
	instrs = append(instrs, fn.Entry.Instrs[pos:]...)
	fn.Entry.Instrs = instrs
	return true
}
