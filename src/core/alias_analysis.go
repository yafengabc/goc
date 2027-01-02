package core

import (
	"fmt"

	"goc/core/alias"
)

// coreAlias adapts Core SSA values to the shared alias package. All passes
// that ask alias/memory-effect questions go through this adapter so the
// concrete-root rules (globals, allocas, GEP zero offset, phi root merging)
// live in one place instead of being reimplemented per pass.
type coreAlias struct {
	resolve func(*Value) *Value
	effects *alias.Analyzer
}

func newCoreAlias(resolve func(*Value) *Value) *coreAlias {
	return &coreAlias{resolve: resolve, effects: alias.NewAnalyzer()}
}

func coreObjectRoot(o alias.Object) string {
	switch o.Kind {
	case alias.GlobalObject:
		return "global:" + o.Name
	case alias.AllocaObject:
		return "alloca:" + o.Name
	case alias.StackSlotObject:
		return "stackslot:" + o.Name
	case alias.NullObject:
		return "null"
	}
	return ""
}

// classifyRoot returns a concrete root and byte offset when it can be proven.
// GEPs with all-zero indices are folded to their base (even across a pointer
// type change); a non-zero/unknown GEP keeps the concrete root but marks the
// offset unknown, so same-root accesses stay conservatively MayAlias.
func (ca *coreAlias) classifyRoot(v *Value, seen map[*Value]bool) (alias.Object, int64, bool) {
	if v == nil {
		return alias.Object{}, 0, false
	}
	if ca.resolve != nil {
		v = ca.resolve(v)
	}
	if v == nil || seen[v] {
		return alias.Object{}, 0, false
	}
	seen[v] = true
	defer delete(seen, v)
	switch v.Kind {
	case VGlobal:
		if v.Global == nil {
			return alias.Object{}, 0, false
		}
		return alias.Object{Kind: alias.GlobalObject, Name: v.Global.Name}, v.Offset, true
	case VConstNull:
		return alias.Object{Kind: alias.NullObject, Name: "null"}, 0, true
	case VReg, VParam:
		if v.Def == nil {
			return alias.Object{}, 0, false
		}
		switch v.Def.Op {
		case OpAlloca:
			return alias.Object{Kind: alias.AllocaObject, Name: fmt.Sprintf("%d", v.ID)}, 0, true
		case OpGEP:
			if len(v.Def.Args) == 0 {
				return alias.Object{}, 0, false
			}
			obj, off, ok := ca.classifyRoot(v.Def.Args[0], seen)
			if obj.Kind == alias.UnknownObject {
				return alias.Object{}, 0, false
			}
			zero := true
			for _, a := range v.Def.Args[1:] {
				if a == nil || a.Kind != VConstInt || a.Int != 0 {
					zero = false
					break
				}
			}
			if zero {
				return obj, off, ok
			}
			return obj, 0, false
		case OpBitCast:
			if len(v.Def.Args) == 1 {
				return ca.classifyRoot(v.Def.Args[0], seen)
			}
		case OpPhi:
			var root alias.Object
			var off int64
			offsetKnown := true
			found := false
			for _, inc := range v.Def.Incoming {
				obj, io, ok := ca.classifyRoot(inc.Value, seen)
				if obj.Kind == alias.UnknownObject {
					return alias.Object{}, 0, false
				}
				if !found {
					root, off, offsetKnown, found = obj, io, ok, true
					continue
				}
				if obj != root {
					return alias.Object{}, 0, false
				}
				if !ok || !offsetKnown || io != off {
					offsetKnown = false
				}
			}
			if found {
				return root, off, offsetKnown
			}
		}
	}
	return alias.Object{}, 0, false
}

func (ca *coreAlias) root(v *Value) (alias.Object, int64, bool) {
	return ca.classifyRoot(v, map[*Value]bool{})
}

func memoryAccessBytes(v *Value) int64 {
	if v == nil || v.Type == nil || v.Type.Kind != PtrKind || v.Type.Elem == nil {
		return 0
	}
	t := v.Type.Elem
	switch t.Kind {
	case IntKind, FloatKind:
		if t.Bits > 0 {
			return int64((t.Bits + 7) / 8)
		}
		return 0
	}
	if v.Owner != nil && v.Owner.Module != nil && v.Owner.Module.Target != nil {
		if sz, err := v.Owner.Module.Target.SizeOf(t); err == nil && sz > 0 {
			return sz
		}
	}
	return 0
}

// location builds a shared Location for a pointer value. Access size comes
// from the pointee type; unknown sizes remain 0 so alias queries stay
// conservative. Core passes that do not compute escape state get Escaped=true
// by default, so an unknown pointer may conservatively alias an alloca; the
// flow-sensitive CFG memory pass re-applies its escape map through
// escapedLocation before querying the shared analyzer.
func (ca *coreAlias) location(v *Value, align int) alias.Location {
	obj, off, offKnown := ca.root(v)
	return alias.Location{
		Object:      obj,
		Offset:      off,
		OffsetKnown: offKnown,
		Size:        memoryAccessBytes(v),
		Align:       align,
		Escaped:     true,
	}
}

func (ca *coreAlias) loadEffect(ptr *Value, align int, volatile bool) alias.Effect {
	return alias.LoadEffect(ca.location(ptr, align), align, volatile, false)
}

func (ca *coreAlias) storeEffect(ptr *Value, align int, volatile bool) alias.Effect {
	return alias.StoreEffect(ca.location(ptr, align), align, volatile, false)
}

func (ca *coreAlias) loadAccess(ptr *Value, align int, volatile bool) alias.Access {
	loc := ca.location(ptr, align)
	return alias.Access{Kind: alias.Read, Loc: loc, Align: align, Volatile: volatile}
}

func (ca *coreAlias) storeAccess(ptr *Value, align int, volatile bool) alias.Access {
	loc := ca.location(ptr, align)
	return alias.Access{Kind: alias.Write, Loc: loc, Align: align, Volatile: volatile}
}
