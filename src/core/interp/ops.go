package interp

import (
	"fmt"
	"math"

	"goc/core"
)

func evalIntBinary(op core.Opcode, a, b Value, t *core.Type) (Value, error) {
	if !t.IsInt() || t.Bits <= 0 || t.Bits > 64 {
		return Value{}, fmt.Errorf("integer op %s has unsupported type %s", op, t)
	}
	bits := t.Bits
	mask := maskBits(bits)
	ua := a.lo & mask
	ub := b.lo & mask
	var raw uint64
	switch op {
	case core.OpAdd:
		raw = ua + ub
	case core.OpSub:
		raw = ua - ub
	case core.OpMul:
		raw = ua * ub
	case core.OpUDiv:
		if ub == 0 {
			return Value{}, fmt.Errorf("unsigned division by zero")
		}
		raw = ua / ub
	case core.OpURem:
		if ub == 0 {
			return Value{}, fmt.Errorf("unsigned remainder by zero")
		}
		raw = ua % ub
	case core.OpSDiv:
		y := signExtend64(ub, bits)
		if y == 0 {
			return Value{}, fmt.Errorf("signed division by zero")
		}
		x := signExtend64(ua, bits)
		raw = uint64(x / y)
	case core.OpSRem:
		y := signExtend64(ub, bits)
		if y == 0 {
			return Value{}, fmt.Errorf("signed remainder by zero")
		}
		x := signExtend64(ua, bits)
		raw = uint64(x % y)
	case core.OpShl:
		if ub >= uint64(bits) {
			return Value{}, fmt.Errorf("shift count %d out of range for %s", ub, t)
		}
		raw = ua << uint(ub)
	case core.OpLShr:
		if ub >= uint64(bits) {
			return Value{}, fmt.Errorf("shift count %d out of range for %s", ub, t)
		}
		raw = ua >> uint(ub)
	case core.OpAShr:
		if ub >= uint64(bits) {
			return Value{}, fmt.Errorf("shift count %d out of range for %s", ub, t)
		}
		raw = uint64(signExtend64(ua, bits) >> uint(ub))
	case core.OpAnd:
		raw = ua & ub
	case core.OpOr:
		raw = ua | ub
	case core.OpXor:
		raw = ua ^ ub
	default:
		return Value{}, fmt.Errorf("unsupported integer binary op %s", op)
	}
	return intScalar(t, raw), nil
}

func evalICmp(pred core.CmpPred, a, b Value, t *core.Type, ptrBits int) (Value, error) {
	width := 0
	if t != nil {
		width = t.BitWidthOf(ptrBits)
	}
	if width <= 0 || width > 64 {
		return Value{}, fmt.Errorf("icmp operand width %d is unsupported", width)
	}
	mask := maskBits(width)
	ua := a.lo & mask
	ub := b.lo & mask
	var r bool
	switch pred {
	case core.CmpEq:
		r = ua == ub
	case core.CmpNe:
		r = ua != ub
	case core.CmpUlt:
		r = ua < ub
	case core.CmpUle:
		r = ua <= ub
	case core.CmpUgt:
		r = ua > ub
	case core.CmpUge:
		r = ua >= ub
	case core.CmpSlt:
		r = signExtend64(ua, width) < signExtend64(ub, width)
	case core.CmpSle:
		r = signExtend64(ua, width) <= signExtend64(ub, width)
	case core.CmpSgt:
		r = signExtend64(ua, width) > signExtend64(ub, width)
	case core.CmpSge:
		r = signExtend64(ua, width) >= signExtend64(ub, width)
	default:
		return Value{}, fmt.Errorf("unsupported icmp predicate %s", pred)
	}
	return boolValue(r), nil
}

func evalFCmp(pred core.CmpPred, a, b Value, t *core.Type) (Value, error) {
	if t == nil || !t.IsFloat() || (t.Bits != 32 && t.Bits != 64) {
		return Value{}, fmt.Errorf("fcmp operand type %s is not supported", t)
	}
	var af, bf float64
	if t.Bits == 32 {
		af = float64(floatBitsToFloat32(a.lo))
		bf = float64(floatBitsToFloat32(b.lo))
	} else {
		af = floatBitsToFloat64(a.lo)
		bf = floatBitsToFloat64(b.lo)
	}
	nan := math.IsNaN(af) || math.IsNaN(bf)
	var r bool
	switch pred {
	case core.CmpOeq, core.CmpEq:
		r = !nan && af == bf
	case core.CmpOne, core.CmpNe:
		r = !nan && af != bf
	case core.CmpOlt:
		r = !nan && af < bf
	case core.CmpOle:
		r = !nan && af <= bf
	case core.CmpOgt:
		r = !nan && af > bf
	case core.CmpOge:
		r = !nan && af >= bf
	default:
		return Value{}, fmt.Errorf("unsupported fcmp predicate %s", pred)
	}
	return boolValue(r), nil
}

func evalFloatBinary(op core.Opcode, a, b Value, t *core.Type) (Value, error) {
	if t == nil || !t.IsFloat() {
		return Value{}, fmt.Errorf("float op %s has non-float type %s", op, t)
	}
	switch t.Bits {
	case 32:
		af := floatBitsToFloat32(a.lo)
		bf := floatBitsToFloat32(b.lo)
		var r float32
		switch op {
		case core.OpFAdd:
			r = af + bf
		case core.OpFSub:
			r = af - bf
		case core.OpFMul:
			r = af * bf
		case core.OpFDiv:
			r = af / bf
		default:
			return Value{}, fmt.Errorf("unsupported float binary op %s", op)
		}
		return float32Value(t, r), nil
	case 64:
		af := floatBitsToFloat64(a.lo)
		bf := floatBitsToFloat64(b.lo)
		var r float64
		switch op {
		case core.OpFAdd:
			r = af + bf
		case core.OpFSub:
			r = af - bf
		case core.OpFMul:
			r = af * bf
		case core.OpFDiv:
			r = af / bf
		default:
			return Value{}, fmt.Errorf("unsupported float binary op %s", op)
		}
		return float64Value(t, r), nil
	}
	return Value{}, fmt.Errorf("float type %s is not supported by interpreter", t)
}

func (vm *VM) evalCast(in *core.Instr, a Value) (Value, error) {
	t := in.Result.Type
	ptrBits := vm.ti.PointerBits
	maskPtr := maskBits(ptrBits)
	switch in.Op {
	case core.OpTrunc:
		if a.IsAggregate() || t.IsAggregate() || a.typ.IsFloat() || t.IsFloat() ||
			!((a.typ.IsInt() || a.typ.IsPtr()) && (t.IsInt() || t.IsPtr())) {
			return Value{}, fmt.Errorf("trunc needs integer/pointer operands")
		}
		if t.IsPtr() {
			return Value{typ: t, lo: a.lo & maskPtr}, nil
		}
		return intScalar(t, a.lo), nil
	case core.OpZExt:
		if a.IsAggregate() || !a.typ.IsInt() || !(t.IsInt() || t.IsPtr()) {
			return Value{}, fmt.Errorf("zext needs integer source and integer/pointer destination")
		}
		raw := a.lo & maskBits(a.typ.Bits)
		if t.IsPtr() {
			return Value{typ: t, lo: raw & maskPtr}, nil
		}
		return intScalar(t, raw), nil
	case core.OpSExt:
		if a.IsAggregate() || !a.typ.IsInt() || !(t.IsInt() || t.IsPtr()) {
			return Value{}, fmt.Errorf("sext needs integer source and integer/pointer destination")
		}
		raw := uint64(signExtend64(a.lo, a.typ.Bits))
		if t.IsPtr() {
			return Value{typ: t, lo: raw & maskPtr}, nil
		}
		return intScalar(t, raw), nil
	case core.OpPtrToInt:
		if a.IsAggregate() || !a.typ.IsPtr() || !t.IsInt() {
			return Value{}, fmt.Errorf("ptrtoint needs pointer source and integer destination")
		}
		return intScalar(t, a.lo), nil
	case core.OpIntToPtr:
		if a.IsAggregate() || !a.typ.IsInt() || !t.IsPtr() {
			return Value{}, fmt.Errorf("inttoptr needs integer source and pointer destination")
		}
		return Value{typ: t, lo: a.lo & maskPtr}, nil
	case core.OpBitCast:
		if a.IsAggregate() || t.IsAggregate() || a.typ.IsVoid() || t.IsVoid() {
			return Value{}, fmt.Errorf("bitcast needs scalar operands")
		}
		sw := a.typ.BitWidthOf(ptrBits)
		dw := t.BitWidthOf(ptrBits)
		if sw <= 0 || sw != dw {
			return Value{}, fmt.Errorf("bitcast width mismatch: %s vs %s", a.typ, t)
		}
		return Value{typ: t, lo: a.lo & maskBits(dw)}, nil
	case core.OpSIToFP:
		if !a.typ.IsInt() || !t.IsFloat() {
			return Value{}, fmt.Errorf("sitofp needs integer source and float destination")
		}
		x := signExtend64(a.lo, a.typ.Bits)
		switch t.Bits {
		case 32:
			return float32Value(t, float32(x)), nil
		case 64:
			return float64Value(t, float64(x)), nil
		}
		return Value{}, fmt.Errorf("float type %s is not supported by interpreter", t)
	case core.OpUIToFP:
		if !a.typ.IsInt() || !t.IsFloat() {
			return Value{}, fmt.Errorf("uitofp needs integer source and float destination")
		}
		x := a.lo & maskBits(a.typ.Bits)
		switch t.Bits {
		case 32:
			return float32Value(t, float32(x)), nil
		case 64:
			return float64Value(t, float64(x)), nil
		}
		return Value{}, fmt.Errorf("float type %s is not supported by interpreter", t)
	case core.OpFPToSI:
		if !a.typ.IsFloat() || !t.IsInt() {
			return Value{}, fmt.Errorf("fptosi needs float source and integer destination")
		}
		if a.typ.Bits != 32 && a.typ.Bits != 64 {
			return Value{}, fmt.Errorf("float type %s is not supported by interpreter", a.typ)
		}
		if t.Bits <= 0 || t.Bits > 64 {
			return Value{}, fmt.Errorf("integer width %d is not supported by interpreter", t.Bits)
		}
		f := a.Float64()
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return Value{}, fmt.Errorf("fptosi of non-finite value")
		}
		f = math.Trunc(f)
		if f < -9223372036854775808.0 || f >= 9223372036854775808.0 {
			return Value{}, fmt.Errorf("fptosi value out of int64 range")
		}
		v := int64(f)
		if t.Bits < 64 {
			min := -int64(1) << uint(t.Bits-1)
			max := int64(1)<<uint(t.Bits-1) - 1
			if v < min || v > max {
				return Value{}, fmt.Errorf("fptosi value out of range for %s", t)
			}
		}
		return intScalar(t, uint64(v)), nil
	case core.OpFPToUI:
		if !a.typ.IsFloat() || !t.IsInt() {
			return Value{}, fmt.Errorf("fptoui needs float source and integer destination")
		}
		if a.typ.Bits != 32 && a.typ.Bits != 64 {
			return Value{}, fmt.Errorf("float type %s is not supported by interpreter", a.typ)
		}
		if t.Bits <= 0 || t.Bits > 64 {
			return Value{}, fmt.Errorf("integer width %d is not supported by interpreter", t.Bits)
		}
		f := a.Float64()
		if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
			return Value{}, fmt.Errorf("fptoui value out of range")
		}
		f = math.Trunc(f)
		if f >= math.Ldexp(1, 64) {
			return Value{}, fmt.Errorf("fptoui value out of uint64 range")
		}
		var v uint64
		if f < 9223372036854775808.0 {
			v = uint64(int64(f))
		} else {
			v = uint64(int64(f-9223372036854775808.0)) | (uint64(1) << 63)
		}
		if t.Bits < 64 && v > maskBits(t.Bits) {
			return Value{}, fmt.Errorf("fptoui value out of range for %s", t)
		}
		return intScalar(t, v), nil
	case core.OpFPExt:
		if !a.typ.IsFloat() || !t.IsFloat() || a.typ.Bits != 32 || t.Bits != 64 {
			return Value{}, fmt.Errorf("fpext only supports f32 -> f64")
		}
		return float64Value(t, float64(floatBitsToFloat32(a.lo))), nil
	case core.OpFPTrunc:
		if !a.typ.IsFloat() || !t.IsFloat() || a.typ.Bits != 64 || t.Bits != 32 {
			return Value{}, fmt.Errorf("fptrunc only supports f64 -> f32")
		}
		return float32Value(t, float32(floatBitsToFloat64(a.lo))), nil
	}
	return Value{}, fmt.Errorf("unsupported cast op %s", in.Op)
}

func (vm *VM) evalGEP(baseAddr uint64, baseType *core.Type, idx []Value) (uint64, error) {
	if baseType == nil || !baseType.IsPtr() || baseType.Elem == nil {
		return 0, fmt.Errorf("gep base must be a pointer")
	}
	cur := baseType.Elem
	var off uint64
	if len(idx) > 0 {
		sz, err := vm.ti.SizeOf(cur)
		if err != nil {
			return 0, err
		}
		off += uint64(gepIndexInt64(idx[0])) * uint64(sz)
		for i := 1; i < len(idx); i++ {
			switch cur.Kind {
			case core.ArrayKind:
				es, err := vm.ti.SizeOf(cur.Elem)
				if err != nil {
					return 0, err
				}
				off += uint64(gepIndexInt64(idx[i])) * uint64(es)
				cur = cur.Elem
			case core.StructKind:
				ni := gepIndexInt64(idx[i])
				if ni < 0 || ni >= int64(len(cur.Fields)) {
					return 0, fmt.Errorf("gep struct index %d out of range", ni)
				}
				fo, _, err := vm.ti.FieldOffset(cur, int(ni))
				if err != nil {
					return 0, err
				}
				off += uint64(fo)
				cur = cur.Fields[ni].Type
			default:
				return 0, fmt.Errorf("gep cannot index into %s", cur)
			}
		}
	}
	return (baseAddr + off) & maskBits(vm.ti.PointerBits), nil
}

func gepIndexInt64(v Value) int64 {
	if v.typ == nil || v.IsAggregate() {
		return int64(v.lo)
	}
	w := v.typ.Bits
	if v.typ.IsPtr() {
		w = 64 // callers mask the final pointer; pointer indices are already raw
	}
	if v.typ.IsInt() {
		if v.typ.Signed {
			return signExtend64(v.lo, w)
		}
		if w < 64 {
			return int64(v.lo & maskBits(w))
		}
		return int64(v.lo)
	}
	return int64(v.lo)
}
