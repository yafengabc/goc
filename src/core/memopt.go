package core

import "fmt"

// Local memory optimization: within one basic block, forward a stored value to
// a later load of the same address and remove stores overwritten by a later
// store to the same address when no intervening memory read/call/asm can
// observe the old value. Pointers rooted at distinct globals or distinct
// allocas are treated as disjoint; anything else is conservatively may-alias.
type memStoreState struct {
	value  *Value
	typ    *Type
	store  *Instr
	root   string
	rootOK bool
	canDSE bool
}

// memoryRoot returns a conservative alias-class identifier for a pointer. A
// non-empty identifier is only returned when the pointer is provably rooted at
// one specific global object or alloca; two different concrete roots cannot
// alias. Unknown/escaped pointers return ok=false and may alias anything.
func memoryRoot(v *Value, resolve func(*Value) *Value, seen map[*Value]bool) (string, bool) {
	if v == nil {
		return "", false
	}
	if resolve != nil {
		v = resolve(v)
	}
	if v == nil || seen[v] {
		return "", false
	}
	seen[v] = true
	defer delete(seen, v)
	switch v.Kind {
	case VGlobal:
		if v.Global == nil {
			return "", false
		}
		return "global:" + v.Global.Name, true
	case VConstNull:
		return "null", true
	case VReg, VParam:
		if v.Def == nil {
			return "", false
		}
		switch v.Def.Op {
		case OpAlloca:
			return fmt.Sprintf("alloca:%d", v.ID), true
		case OpGEP:
			if len(v.Def.Args) > 0 {
				return memoryRoot(v.Def.Args[0], resolve, seen)
			}
		case OpBitCast:
			if len(v.Def.Args) == 1 {
				return memoryRoot(v.Def.Args[0], resolve, seen)
			}
		case OpPhi:
			// A merge pointer is concrete only if every incoming edge has the
			// same concrete root.
			root := ""
			ok := false
			for _, inc := range v.Def.Incoming {
				r, rok := memoryRoot(inc.Value, resolve, seen)
				if !rok {
					return "", false
				}
				if !ok {
					root, ok = r, true
				} else if r != root {
					return "", false
				}
			}
			if ok {
				return root, true
			}
		}
	}
	return "", false
}

func memoryRootsMayAlias(aRoot string, aOK bool, bRoot string, bOK bool) bool {
	if !aOK || !bOK {
		return true
	}
	return aRoot == bRoot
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
				if in.Volatile {
					// A volatile access is an opaque memory observation/barrier
					// for this local pass.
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
				root, ok := memoryRoot(ptr, resolve, map[*Value]bool{})
				for _, st := range mem {
					if memoryRootsMayAlias(st.root, st.rootOK, root, ok) {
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
				root, rok := memoryRoot(ptr, resolve, map[*Value]bool{})
				key := memoryPtrKey(ptr, resolve)
				if in.Volatile {
					for k, st := range mem {
						if k == key || memoryRootsMayAlias(st.root, st.rootOK, root, rok) {
							delete(mem, k)
						}
					}
					continue
				}
				if prev := mem[key]; prev != nil {
					if prev.canDSE && prev.store != nil && !prev.store.Volatile {
						removedStores[prev.store] = true
						anyRemoved = true
					}
					delete(mem, key)
				}
				for k, st := range mem {
					if memoryRootsMayAlias(st.root, st.rootOK, root, rok) {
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
					root:   root,
					rootOK: rok,
					canDSE: true,
				}
			case OpCall, OpInlineAsm:
				// Calls and inline asm may read or write arbitrary memory.
				mem = map[string]*memStoreState{}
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
