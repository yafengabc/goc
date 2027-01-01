package core

import "fmt"

// PromoteAllocas is the first core optimization pass: classical mem2reg for
// scalar/pointer allocas. It promotes allocas whose address never escapes
// (only direct OpLoad/OpStore on the alloca result) to SSA values, inserting
// PHIs at iterated dominance frontiers. Non-scalar/array allocas, volatile
// accesses and escaped allocas are left untouched.
func PromoteAllocas(m *Module) error {
	if m == nil {
		return fmt.Errorf("nil module")
	}
	if err := m.Verify(); err != nil {
		return fmt.Errorf("promote allocas input: %w", err)
	}
	for _, fn := range m.Functions {
		if fn.External {
			continue
		}
		if err := promoteFunctionAllocas(fn, m.Target); err != nil {
			return fmt.Errorf("func @%s: %w", fn.Name, err)
		}
	}
	if err := m.Verify(); err != nil {
		return fmt.Errorf("promote allocas output: %w", err)
	}
	return nil
}

type mem2regState struct {
	fn      *Function
	cfg     *CFG
	dt      *DominatorTree
	df      map[*Block][]*Block
	allocas map[*Instr]*Value // promoted alloca instr -> result value
	byValue map[*Value]*Instr // result value -> alloca instr
	// aliasRoot maps a pointer value that is exactly an alloca address or a
	// same-sized pointer bitcast chain over it back to the alloca instruction.
	// This lets scalar type-punning locals (e.g. *(u64*)&d) promote to SSA too.
	aliasRoot   map[*Value]*Instr
	aliasInstrs map[*Instr]bool
	order       []*Instr // promoted allocas in deterministic order
	phiAt       map[*Block]map[*Instr]*Instr
	repl        map[*Value]*Value
	removedI    map[*Instr]bool
	removedV    map[*Value]bool
	cur         map[*Instr]*Value
}

func promoteFunctionAllocas(fn *Function, ti *TargetInfo) error {
	cfg := BuildCFG(fn)
	dt := Dominators(fn, cfg)
	df := DominanceFrontiers(fn, cfg, dt)
	st := &mem2regState{
		fn: fn, cfg: cfg, dt: dt, df: df,
		allocas:     map[*Instr]*Value{},
		byValue:     map[*Value]*Instr{},
		aliasRoot:   map[*Value]*Instr{},
		aliasInstrs: map[*Instr]bool{},
		phiAt:       map[*Block]map[*Instr]*Instr{},
		repl:        map[*Value]*Value{},
		removedI:    map[*Instr]bool{},
		removedV:    map[*Value]bool{},
		cur:         map[*Instr]*Value{},
	}

	// Collect scalar/pointer candidates in deterministic program order.
	var order []*Instr
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in.Op != OpAlloca || in.Result == nil || in.AllocType == nil {
				continue
			}
			if !(in.AllocType.IsInt() || in.AllocType.IsPtr() || in.AllocType.IsFloat()) {
				continue
			}
			st.allocas[in] = in.Result
			st.byValue[in.Result] = in
			st.aliasRoot[in.Result] = in
			order = append(order, in)
		}
	}
	if len(order) == 0 {
		return nil
	}
	if ti == nil {
		ti = X86_64Windows()
	}
	// Propagate same-sized pointer bitcasts as aliases of the alloca address.
	// Only non-volatile accesses through these aliases are promoted; any other
	// use is caught by the escape scan below.
	for iter := 0; iter < len(fn.Values)+2; iter++ {
		changed := false
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				if in == nil || in.Op != OpBitCast || in.Result == nil || len(in.Args) != 1 || in.Args[0] == nil {
					continue
				}
				root := st.aliasRoot[in.Args[0]]
				if root == nil || st.aliasInstrs[in] {
					continue
				}
				srcT, dstT := in.Args[0].Type, in.Result.Type
				if srcT == nil || dstT == nil || !srcT.IsPtr() || !dstT.IsPtr() {
					continue
				}
				sa, errA := ti.SizeOf(srcT.Elem)
				sb, errB := ti.SizeOf(dstT.Elem)
				if errA != nil || errB != nil || sa != sb || sa <= 0 {
					continue
				}
				st.aliasRoot[in.Result] = root
				st.aliasInstrs[in] = true
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	// A candidate is promotable only if every use of its address is a direct,
	// non-volatile load/store pointer operand (possibly through an alias
	// bitcast). Anything else escapes the address and keeps it in memory.
	bad := map[*Instr]bool{}
	markBad := func(v *Value) {
		if v == nil {
			return
		}
		if ai, ok := st.aliasRoot[v]; ok {
			bad[ai] = true
		}
	}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			switch in.Op {
			case OpLoad:
				if len(in.Args) > 0 {
					if in.Volatile {
						markBad(in.Args[0])
					}
					for _, a := range in.Args[1:] {
						markBad(a)
					}
					if st.aliasRoot[in.Args[0]] != nil && !in.Volatile {
						ai := st.aliasRoot[in.Args[0]]
						if in.Result != nil && !samePromotedWidth(ti, ai.AllocType, in.Result.Type) {
							bad[ai] = true
						}
					}
				}
			case OpStore:
				if len(in.Args) == 2 {
					if in.Volatile {
						markBad(in.Args[0])
					}
					// Storing the alloca's own address (or an alias) as a value
					// escapes it.
					markBad(in.Args[1])
					if st.aliasRoot[in.Args[0]] != nil && !in.Volatile {
						ai := st.aliasRoot[in.Args[0]]
						if !samePromotedWidth(ti, ai.AllocType, in.Args[1].Type) {
							bad[ai] = true
						}
					}
				} else {
					for _, a := range in.Args {
						markBad(a)
					}
				}
			case OpBitCast:
				if in.Result != nil && st.aliasRoot[in.Result] != nil && st.aliasInstrs[in] {
					continue
				}
				for _, a := range in.Args {
					markBad(a)
				}
			default:
				for _, a := range in.Args {
					markBad(a)
				}
				if in.Indirect != nil {
					markBad(in.Indirect)
				}
				for _, inc := range in.Incoming {
					markBad(inc.Value)
				}
			}
		}
	}
	filtered := order[:0]
	for _, ai := range order {
		if bad[ai] {
			delete(st.byValue, st.allocas[ai])
			delete(st.allocas, ai)
			continue
		}
		filtered = append(filtered, ai)
	}
	order = filtered
	st.order = order
	if len(order) == 0 {
		return nil
	}
	liveRoot := map[*Instr]bool{}
	for _, ai := range order {
		liveRoot[ai] = true
	}
	for v, ai := range st.aliasRoot {
		if !liveRoot[ai] {
			delete(st.aliasRoot, v)
		}
	}
	for in := range st.aliasInstrs {
		if in.Result == nil || st.aliasRoot[in.Result] == nil {
			delete(st.aliasInstrs, in)
		}
	}

	// Compute iterated dominance frontiers of store blocks for each alloca and
	// create empty phis. New phis are collected per block so their final order
	// follows deterministic alloca order.
	newPhis := map[*Block][]*Instr{}
	for _, ai := range order {
		var defBlocks []*Block
		seenDef := map[*Block]bool{}
		hasLoad := false
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				if in.Op == OpStore && len(in.Args) == 2 && st.addrAlloca(in.Args[0]) == ai {
					if !seenDef[b] {
						seenDef[b] = true
						defBlocks = append(defBlocks, b)
					}
				}
				if in.Op == OpLoad && len(in.Args) == 1 && st.addrAlloca(in.Args[0]) == ai {
					hasLoad = true
				}
			}
		}
		// With no loads, stores are dead and no phis are needed.
		if len(defBlocks) == 0 || !hasLoad {
			continue
		}
		added := map[*Block]bool{}
		var phiBlocks []*Block
		work := append([]*Block(nil), defBlocks...)
		for len(work) > 0 {
			b := work[0]
			work = work[1:]
			for _, d := range st.df[b] {
				if !added[d] {
					added[d] = true
					phiBlocks = append(phiBlocks, d)
					work = append(work, d)
				}
			}
		}
		typ := ai.AllocType
		for _, b := range fn.Blocks {
			if !added[b] {
				continue
			}
			pv := fn.newValue(VReg, typ, "")
			pv.Owner = fn
			pv.Block = b
			phi := &Instr{Op: OpPhi, Result: pv}
			pv.Def = phi
			newPhis[b] = append(newPhis[b], phi)
			if st.phiAt[b] == nil {
				st.phiAt[b] = map[*Instr]*Instr{}
			}
			st.phiAt[b][ai] = phi
		}
	}
	for _, b := range fn.Blocks {
		if len(newPhis[b]) > 0 {
			b.Instrs = append(newPhis[b], b.Instrs...)
		}
	}

	// Initial value for each promoted alloca before its first store on a path:
	// deterministic zero (C reads of uninitialized locals are UB).
	for _, ai := range order {
		typ := ai.AllocType
		var z *Value
		switch {
		case typ.IsPtr():
			z = fn.newValue(VConstNull, typ, "")
		case typ.IsFloat():
			z = fn.newValue(VConstFloat, typ, "")
			z.Float = 0
		default:
			z = fn.newValue(VConstInt, typ, "")
			z.Int = 0
		}
		st.cur[ai] = z
	}

	// Rename over the dominator tree.
	children := map[*Block][]*Block{}
	for _, b := range fn.Blocks {
		if b == fn.Entry {
			continue
		}
		if p := dt.IDom[b]; p != nil {
			children[p] = append(children[p], b)
		}
	}
	st.rename(fn.Entry, children)

	// Rewrite all remaining operands through the replacement map (removed
	// loads may have been used by later instructions or phi incomings).
	resolve := st.resolve
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if st.removedI[in] {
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

	// Remove promoted allocas, loads and stores, then prune their values.
	removedInstrs := map[*Instr]bool{}
	for in := range st.removedI {
		removedInstrs[in] = true
	}
	for _, ai := range order {
		removedInstrs[ai] = true
		st.removedV[st.allocas[ai]] = true
	}
	for in := range st.aliasInstrs {
		removedInstrs[in] = true
		if in.Result != nil {
			st.removedV[in.Result] = true
		}
	}
	for _, b := range fn.Blocks {
		out := b.Instrs[:0]
		for _, in := range b.Instrs {
			if !removedInstrs[in] {
				out = append(out, in)
			}
		}
		b.Instrs = out
	}
	outVals := fn.Values[:0]
	for _, v := range fn.Values {
		if v == nil || st.removedV[v] {
			continue
		}
		outVals = append(outVals, v)
	}
	fn.Values = outVals
	return nil
}

func (st *mem2regState) resolve(v *Value) *Value {
	for i := 0; i < 64; i++ {
		nv, ok := st.repl[v]
		if !ok || nv == nil || nv == v {
			return v
		}
		v = nv
	}
	return v
}

func (st *mem2regState) addrAlloca(v *Value) *Instr {
	if v == nil {
		return nil
	}
	return st.aliasRoot[v]
}

func samePromotedWidth(ti *TargetInfo, a, b *Type) bool {
	if ti == nil || a == nil || b == nil {
		return false
	}
	if !(b.IsInt() || b.IsPtr() || b.IsFloat()) {
		return false
	}
	sa, errA := ti.SizeOf(a)
	sb, errB := ti.SizeOf(b)
	return errA == nil && errB == nil && sa == sb && sa > 0
}

func (st *mem2regState) rename(b *Block, children map[*Block][]*Block) {
	if b == nil {
		return
	}
	// Save current values for restore when returning from this subtree.
	saved := make(map[*Instr]*Value, len(st.cur))
	for k, v := range st.cur {
		saved[k] = v
	}
	// Incoming phi results become the current value at block entry.
	for ai, phi := range st.phiAt[b] {
		st.cur[ai] = phi.Result
	}
	// Walk instructions, dropping loads/stores on promoted allocas.
	var kept []*Instr
	for _, in := range b.Instrs {
		if in.Op == OpLoad && len(in.Args) == 1 && in.Result != nil {
			if ai := st.addrAlloca(in.Args[0]); ai != nil {
				cur := st.resolve(st.cur[ai])
				if cur != nil && cur.Type != nil && in.Result.Type != nil && !cur.Type.Equal(in.Result.Type) {
					nv := st.fn.newValue(VReg, in.Result.Type, "")
					nv.Owner = st.fn
					nv.Block = b
					bc := &Instr{Op: OpBitCast, Args: []*Value{cur}, Result: nv}
					nv.Def = bc
					kept = append(kept, bc)
					cur = nv
				}
				st.repl[in.Result] = cur
				st.removedI[in] = true
				st.removedV[in.Result] = true
				continue
			}
		}
		if in.Op == OpStore && len(in.Args) == 2 {
			if ai := st.addrAlloca(in.Args[0]); ai != nil {
				v := st.resolve(in.Args[1])
				canon := ai.AllocType
				if v != nil && v.Type != nil && canon != nil && !v.Type.Equal(canon) {
					nv := st.fn.newValue(VReg, canon, "")
					nv.Owner = st.fn
					nv.Block = b
					bc := &Instr{Op: OpBitCast, Args: []*Value{v}, Result: nv}
					nv.Def = bc
					kept = append(kept, bc)
					v = nv
				}
				st.cur[ai] = v
				st.removedI[in] = true
				continue
			}
		}
		kept = append(kept, in)
	}
	b.Instrs = kept
	// Populate phi incoming values in CFG successors after processing b.
	for _, succ := range st.cfg.Succs[b] {
		phis := st.phiAt[succ]
		if phis == nil {
			continue
		}
		for _, ai := range st.order {
			if phi := phis[ai]; phi != nil {
				phi.Incoming = append(phi.Incoming, PhiIncoming{Value: st.resolve(st.cur[ai]), Block: b})
			}
		}
	}
	for _, c := range children[b] {
		st.rename(c, children)
	}
	// Restore state for sibling subtrees.
	for k, v := range saved {
		st.cur[k] = v
	}
}
