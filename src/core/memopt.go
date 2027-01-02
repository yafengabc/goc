package core

import "goc/core/alias"

// Local memory optimization: within one basic block, forward a stored value to
// a later load of the same address and remove stores overwritten by a later
// store to the same address when no intervening memory read/call/asm can
// observe the old value. Alias and barrier queries go through the shared
// alias.MemoryEffects contract so Core and MachineIR passes use one set of
// root/escape/volatile/atomic rules.
type memStoreState struct {
	value  *Value
	typ    *Type
	store  *Instr
	loc    alias.Location
	acc    alias.Access
	canDSE bool
}

// memoryZeroGEPBase strips GEPs whose index list is entirely zero: they
// denote the same address as their base pointer even when the pointer type
// changes (for example a struct's first field). Local variable addresses are
// frequently produced as GEP(alloca, 0, ...) in one place and used as the raw
// alloca in another; canonicalizing them lets store/load forwarding match.
func memoryZeroGEPBase(v *Value, resolve func(*Value) *Value) *Value {
	for depth := 0; depth < 8; depth++ {
		if resolve != nil {
			v = resolve(v)
		}
		if v == nil || v.Def == nil || v.Def.Op != OpGEP || len(v.Def.Args) == 0 {
			break
		}
		zero := true
		for _, a := range v.Def.Args[1:] {
			if a == nil || a.Kind != VConstInt || a.Int != 0 {
				zero = false
				break
			}
		}
		if !zero {
			break
		}
		v = v.Def.Args[0]
	}
	return v
}

func memoryPtrKey(v *Value, resolve func(*Value) *Value) string {
	if v == nil {
		return "<nil>"
	}
	v = memoryZeroGEPBase(v, resolve)
	return simplifyValueKey(v, resolve)
}

func runMemoryOpt(fn *Function, repl map[*Value]*Value, resolve func(*Value) *Value) bool {
	if fn == nil {
		return false
	}
	ca := newCoreAlias(resolve)
	fx := ca.effects
	removedStores := map[*Instr]bool{}
	anyRemoved := false
	changed := false
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		mem := map[string]*memStoreState{}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			switch in.Op {
			case OpLoad:
				if len(in.Args) != 1 || in.Result == nil || in.Args[0] == nil {
					continue
				}
				loadEff := ca.loadEffect(in.Args[0], in.Align, in.Volatile)
				if fx.IsBarrier(loadEff) {
					// A volatile/atomic load is an opaque memory observation
					// and barrier for this local pass.
					mem = map[string]*memStoreState{}
					continue
				}
				ptr := in.Args[0]
				if resolve != nil {
					ptr = resolve(ptr)
				}
				key := memoryPtrKey(ptr, resolve)
				if st := mem[key]; st != nil && st.value != nil && st.typ != nil &&
					in.Result.Type != nil && in.Result.Type.Equal(st.typ) {
					val := st.value
					if resolve != nil {
						val = resolve(val)
					}
					if val != nil {
						repl[in.Result] = val
						changed = true
						// Forwarded load needs no memory access, so it does not
						// make earlier stores observable.
						continue
					}
				}
				for _, st := range mem {
					if fx.MayRead(loadEff, st.loc) {
						st.canDSE = false
					}
				}
			case OpStore:
				if len(in.Args) != 2 || in.Args[0] == nil || in.Args[1] == nil {
					continue
				}
				ptr := in.Args[0]
				val := in.Args[1]
				if resolve != nil {
					ptr = resolve(ptr)
					val = resolve(val)
				}
				if ptr == nil {
					continue
				}
				storeAcc := ca.storeAccess(ptr, in.Align, in.Volatile)
				storeEff := alias.AccessEffect(storeAcc)
				if fx.IsBarrier(storeEff) || !fx.CanEliminateStore(storeAcc) {
					// Volatile/atomic stores are never tracked, removed or
					// forwarded; conservatively invalidate all tracked state.
					mem = map[string]*memStoreState{}
					continue
				}
				key := memoryPtrKey(ptr, resolve)
				if prev := mem[key]; prev != nil {
					if prev.canDSE && prev.store != nil && fx.CanEliminateStore(prev.acc) {
						removedStores[prev.store] = true
						anyRemoved = true
					}
					delete(mem, key)
				}
				for k, st := range mem {
					if fx.MayClobber(storeEff, st.loc) {
						delete(mem, k)
					}
				}
				typ := val.Type
				if typ == nil && ptr.Type != nil {
					typ = ptr.Type.Elem
				}
				mem[key] = &memStoreState{
					value:  val,
					typ:    typ,
					store:  in,
					loc:    storeAcc.Loc,
					acc:    storeAcc,
					canDSE: true,
				}
			case OpCall, OpInlineAsm:
				// Calls and inline asm may read or write arbitrary externally
				// visible or escaped memory.
				eff := alias.CallEffect()
				if in.Op == OpInlineAsm {
					eff = alias.InlineAsmEffect()
				}
				if fx.IsBarrier(eff) {
					mem = map[string]*memStoreState{}
				}
			}
		}
	}
	if anyRemoved {
		changed = true
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			out := b.Instrs[:0]
			for _, in := range b.Instrs {
				if in != nil && removedStores[in] {
					continue
				}
				out = append(out, in)
			}
			b.Instrs = out
		}
	}
	return changed
}
