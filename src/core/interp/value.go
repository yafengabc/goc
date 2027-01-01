// Package interp implements a target-independent reference interpreter for
// Core SSA IR. It executes the IR directly, without going through target
// lowering, register allocation or machine code, and is intended to serve as
// the semantic oracle for cross-target and pass-level differential tests.
package interp

import (
	"fmt"
	"math"

	"goc/core"
)

// Value is a typed run-time value: a scalar held in lo, or an aggregate held
// as raw bytes in data. Scalar values are stored as raw bits; signedness is
// carried by typ and only interpreted by signed operations/accessors.
type Value struct {
	typ  *core.Type
	lo   uint64
	hi   uint64 // reserved for widths above 64 bits; currently unused
	data []byte
}

// Type returns the Core IR type of v.
func (v Value) Type() *core.Type { return v.typ }

// IsAggregate reports whether v is an array or struct value.
func (v Value) IsAggregate() bool { return v.typ != nil && v.typ.IsAggregate() }

// IsVoid reports whether v is the void result of a call.
func (v Value) IsVoid() bool { return v.typ != nil && v.typ.IsVoid() }

// Uint64 returns the raw low 64 bits of a scalar value (float values are
// returned as their IEEE bit pattern).
func (v Value) Uint64() uint64 { return v.lo }

// Int64 returns the value of an integer/pointer scalar. Signed integer types
// are sign-extended from their width; unsigned types are zero-extended.
func (v Value) Int64() int64 {
	t := v.typ
	if t == nil || v.IsAggregate() {
		return int64(v.lo)
	}
	if t.IsInt() && t.Bits > 0 && t.Bits < 64 {
		if t.Signed {
			shift := uint(64 - t.Bits)
			return int64(v.lo<<shift) >> shift
		}
		return int64(v.lo & maskBits(t.Bits))
	}
	if t.IsPtr() {
		return int64(v.lo)
	}
	return int64(v.lo)
}

// Bool returns the low bit of a boolean/i1 value.
func (v Value) Bool() bool { return v.lo&1 != 0 }

// Float64 returns a float32/float64 value as a host float64.
func (v Value) Float64() float64 {
	if v.typ == nil || !v.typ.IsFloat() {
		return math.NaN()
	}
	switch v.typ.Bits {
	case 32:
		return float64(math.Float32frombits(uint32(v.lo)))
	case 64:
		return math.Float64frombits(v.lo)
	}
	return math.NaN()
}

// Bytes returns a copy of an aggregate value's raw bytes.
func (v Value) Bytes() []byte {
	if v.data == nil {
		return nil
	}
	out := make([]byte, len(v.data))
	copy(out, v.data)
	return out
}

func maskBits(bits int) uint64 {
	if bits <= 0 {
		return 0
	}
	if bits >= 64 {
		return ^uint64(0)
	}
	return (uint64(1) << uint(bits)) - 1
}

func signExtend64(raw uint64, bits int) int64 {
	if bits <= 0 {
		return int64(raw)
	}
	if bits >= 64 {
		return int64(raw)
	}
	shift := uint(64 - bits)
	return int64(raw<<shift) >> shift
}

func intScalar(t *core.Type, raw uint64) Value {
	return Value{typ: t, lo: raw & maskBits(t.Bits)}
}

func ptrScalar(t *core.Type, raw uint64, ptrBits int) Value {
	return Value{typ: t, lo: raw & maskBits(ptrBits)}
}

func floatScalarBits(t *core.Type, bits uint64) Value {
	return Value{typ: t, lo: bits & maskBits(t.Bits)}
}

func float32Value(t *core.Type, f float32) Value {
	return Value{typ: t, lo: uint64(math.Float32bits(f))}
}

func float64Value(t *core.Type, f float64) Value {
	return Value{typ: t, lo: math.Float64bits(f)}
}

func boolValue(b bool) Value {
	if b {
		return Value{typ: core.I1, lo: 1}
	}
	return Value{typ: core.I1, lo: 0}
}

func aggregateValue(t *core.Type, data []byte) Value {
	out := make([]byte, len(data))
	copy(out, data)
	return Value{typ: t, data: out}
}

// fromGo converts a host Go argument or host return value to a Core IR value
// of type t. Target-dependent pointer widths come from ti.
func fromGo(x any, t *core.Type, ti *core.TargetInfo) (Value, error) {
	if t == nil {
		return Value{}, fmt.Errorf("nil destination type")
	}
	if x == nil {
		if t.IsAggregate() {
			n, err := ti.SizeOf(t)
			if err != nil {
				return Value{}, err
			}
			return Value{typ: t, data: make([]byte, n)}, nil
		}
		if t.IsVoid() {
			return Value{typ: t}, nil
		}
		if t.IsInt() || t.IsPtr() || t.IsFloat() {
			return Value{typ: t}, nil
		}
		return Value{}, fmt.Errorf("cannot make null value of type %s", t)
	}
	if v, ok := x.(Value); ok {
		return coerceValue(v, t, ti)
	}
	ptrBits := ti.PointerBits
	if ptrBits <= 0 {
		ptrBits = 64
	}
	if t.IsAggregate() {
		switch b := x.(type) {
		case []byte:
			sz, err := ti.SizeOf(t)
			if err != nil {
				return Value{}, err
			}
			if int64(len(b)) != sz {
				return Value{}, fmt.Errorf("aggregate %s needs %d bytes, got %d", t, sz, len(b))
			}
			return aggregateValue(t, b), nil
		default:
			return Value{}, fmt.Errorf("cannot use %T as aggregate %s", x, t)
		}
	}
	if t.IsFloat() {
		var f float64
		switch n := x.(type) {
		case float32:
			f = float64(n)
		case float64:
			f = n
		default:
			return Value{}, fmt.Errorf("cannot use %T as float %s", x, t)
		}
		switch t.Bits {
		case 32:
			return float32Value(t, float32(f)), nil
		case 64:
			return float64Value(t, f), nil
		}
		return Value{}, fmt.Errorf("float type %s is not supported by interpreter", t)
	}
	if !t.IsInt() && !t.IsPtr() && !t.IsVoid() {
		return Value{}, fmt.Errorf("cannot use %T as type %s", x, t)
	}
	if t.IsVoid() {
		return Value{typ: t}, nil
	}
	var raw uint64
	switch n := x.(type) {
	case bool:
		if n {
			raw = 1
		}
	case int:
		raw = uint64(int64(n))
	case int8:
		raw = uint64(int64(n))
	case int16:
		raw = uint64(int64(n))
	case int32:
		raw = uint64(int64(n))
	case int64:
		raw = uint64(n)
	case uint:
		raw = uint64(n)
	case uint8:
		raw = uint64(n)
	case uint16:
		raw = uint64(n)
	case uint32:
		raw = uint64(n)
	case uint64:
		raw = n
	case uintptr:
		raw = uint64(n)
	case float32:
		return Value{}, fmt.Errorf("cannot use float32 as integer type %s", t)
	case float64:
		return Value{}, fmt.Errorf("cannot use float64 as integer type %s", t)
	default:
		return Value{}, fmt.Errorf("cannot use %T as integer/pointer type %s", x, t)
	}
	if t.IsPtr() {
		return ptrScalar(t, raw, ptrBits), nil
	}
	return intScalar(t, raw), nil
}

func coerceValue(v Value, t *core.Type, ti *core.TargetInfo) (Value, error) {
	if t == nil {
		return Value{}, fmt.Errorf("nil destination type")
	}
	if v.typ == nil {
		return Value{}, fmt.Errorf("value has no type")
	}
	if t.IsVoid() {
		return Value{typ: t}, nil
	}
	ptrBits := ti.PointerBits
	if ptrBits <= 0 {
		ptrBits = 64
	}
	if t.IsAggregate() {
		if !v.IsAggregate() {
			return Value{}, fmt.Errorf("cannot coerce %s to aggregate %s", v.typ, t)
		}
		sz, err := ti.SizeOf(t)
		if err != nil {
			return Value{}, err
		}
		if int64(len(v.data)) != sz {
			return Value{}, fmt.Errorf("aggregate byte size mismatch: %s has %d bytes, want %d", t, len(v.data), sz)
		}
		return aggregateValue(t, v.data), nil
	}
	if v.IsAggregate() {
		return Value{}, fmt.Errorf("cannot coerce aggregate %s to scalar %s", v.typ, t)
	}
	if t.IsFloat() {
		if !v.typ.IsFloat() {
			return Value{}, fmt.Errorf("cannot coerce %s to %s", v.typ, t)
		}
		if t.Bits == v.typ.Bits {
			return Value{typ: t, lo: v.lo & maskBits(t.Bits)}, nil
		}
		f := v.Float64()
		switch t.Bits {
		case 32:
			return float32Value(t, float32(f)), nil
		case 64:
			return float64Value(t, f), nil
		}
		return Value{}, fmt.Errorf("float type %s is not supported by interpreter", t)
	}
	if v.typ.IsFloat() {
		return Value{}, fmt.Errorf("cannot coerce float %s to %s", v.typ, t)
	}
	if !t.IsInt() && !t.IsPtr() {
		return Value{}, fmt.Errorf("unsupported destination type %s", t)
	}
	if !v.typ.IsInt() && !v.typ.IsPtr() {
		return Value{}, fmt.Errorf("cannot coerce %s to %s", v.typ, t)
	}
	// Integer/pointer values carry raw bits. Sign-extend a signed source when
	// widening; otherwise zero-extend, then truncate to the destination width.
	raw := v.lo
	srcBits := v.typ.BitWidthOf(ptrBits)
	dstBits := t.BitWidthOf(ptrBits)
	if v.typ.IsInt() && v.typ.Signed && srcBits > 0 && dstBits > srcBits {
		raw = uint64(signExtend64(v.lo, srcBits))
	}
	if t.IsPtr() {
		return ptrScalar(t, raw, ptrBits), nil
	}
	return intScalar(t, raw), nil
}
