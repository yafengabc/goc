package core

import "fmt"

// GEPResultType computes the pointer result type of a GEP. The first index
// steps through the pointee T (so GEP(ptr T, i) keeps type ptr T); further
// indices walk arrays and structs. Struct indices must be integer constants.
func GEPResultType(ti *TargetInfo, base *Type, indices []*Value) (*Type, error) {
	if base == nil || base.Kind != PtrKind || base.Elem == nil {
		return nil, fmt.Errorf("gep base must be a pointer")
	}
	if ti == nil {
		ti = X86_64Windows()
	}
	cur := base.Elem
	if len(indices) == 0 {
		return PtrTo(cur), nil
	}
	// First index steps through the pointee type; result still points at cur.
	if indices[0] == nil || !indices[0].Type.IsInt() {
		return nil, fmt.Errorf("gep index must be an integer")
	}
	for i := 1; i < len(indices); i++ {
		idx := indices[i]
		if idx == nil || !idx.Type.IsInt() {
			return nil, fmt.Errorf("gep index %d must be an integer", i)
		}
		switch cur.Kind {
		case ArrayKind:
			cur = cur.Elem
		case StructKind:
			if idx.Kind != VConstInt {
				return nil, fmt.Errorf("gep struct index %d must be a constant", i)
			}
			if idx.Int < 0 || idx.Int >= int64(len(cur.Fields)) {
				return nil, fmt.Errorf("gep struct index %d out of range", idx.Int)
			}
			cur = cur.Fields[idx.Int].Type
		default:
			return nil, fmt.Errorf("gep cannot index into %s", cur)
		}
	}
	return PtrTo(cur), nil
}

// GEPByteOffset computes a constant byte offset for a GEP whose indices are
// all constants. It returns an error if any index is non-constant or invalid.
func GEPByteOffset(ti *TargetInfo, base *Type, indices []*Value) (int64, error) {
	if base == nil || base.Kind != PtrKind || base.Elem == nil {
		return 0, fmt.Errorf("gep base must be a pointer")
	}
	if ti == nil {
		ti = X86_64Windows()
	}
	cur := base.Elem
	var off int64
	if len(indices) == 0 {
		return 0, nil
	}
	sz, err := ti.SizeOf(cur)
	if err != nil {
		return 0, err
	}
	idx := indices[0]
	if idx == nil || !idx.Type.IsInt() || idx.Kind != VConstInt {
		return 0, fmt.Errorf("first gep index must be constant for offset evaluation")
	}
	off += idx.Int * sz
	for i := 1; i < len(indices); i++ {
		v := indices[i]
		if v == nil || !v.Type.IsInt() || v.Kind != VConstInt {
			return 0, fmt.Errorf("gep index %d must be constant for offset evaluation", i)
		}
		switch cur.Kind {
		case ArrayKind:
			es, err := ti.SizeOf(cur.Elem)
			if err != nil {
				return 0, err
			}
			off += v.Int * es
			cur = cur.Elem
		case StructKind:
			if v.Int < 0 || v.Int >= int64(len(cur.Fields)) {
				return 0, fmt.Errorf("gep struct index %d out of range", v.Int)
			}
			fo, _, err := ti.FieldOffset(cur, int(v.Int))
			if err != nil {
				return 0, err
			}
			off += fo
			cur = cur.Fields[v.Int].Type
		default:
			return 0, fmt.Errorf("gep cannot index into %s", cur)
		}
	}
	return off, nil
}
