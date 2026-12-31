package core

import (
	"fmt"
	"strings"
)

// TypeKind is the top-level kind of a core IR type.
type TypeKind uint8

const (
	VoidKind TypeKind = iota
	IntKind
	PtrKind
	FloatKind
	ArrayKind
	StructKind
	FuncKind
)

// Field is one named member of a struct type. Offsets are computed by the
// target layout, never stored in the type. BitWidth > 0 marks a C bit-field
// packed low-bit-first inside a storage unit of Type's size; BitWidth == 0
// with an empty Name and non-aggregate Type is a zero-width alignment marker.
type Field struct {
	Name     string
	Type     *Type
	BitWidth int
}

// Type is a core IR type. Types are value descriptions, not target-specific
// layouts; Size/Align/Offset live in TargetInfo.
type Type struct {
	Kind     TypeKind
	Bits     int   // integer or float width
	Signed   bool  // integer signedness
	Elem     *Type // pointer pointee or array element
	ArrayLen int64 // array length
	Fields   []Field
	Params   []*Type
	Ret      *Type
	Variadic bool
	Name     string // optional nominal name (structs/functions), never required for equality
	Union    bool   // StructKind: fields overlap at offset 0 (C union)
}

var (
	VoidType = &Type{Kind: VoidKind}
	I1       = &Type{Kind: IntKind, Bits: 1}
	I8       = &Type{Kind: IntKind, Bits: 8, Signed: true}
	U8       = &Type{Kind: IntKind, Bits: 8}
	I16      = &Type{Kind: IntKind, Bits: 16, Signed: true}
	U16      = &Type{Kind: IntKind, Bits: 16}
	I32      = &Type{Kind: IntKind, Bits: 32, Signed: true}
	U32      = &Type{Kind: IntKind, Bits: 32}
	I64      = &Type{Kind: IntKind, Bits: 64, Signed: true}
	U64      = &Type{Kind: IntKind, Bits: 64}
	F32      = &Type{Kind: FloatKind, Bits: 32}
	F64      = &Type{Kind: FloatKind, Bits: 64}
	F128     = &Type{Kind: FloatKind, Bits: 128}
)

// IntType returns a canonical signed/unsigned integer type for common widths,
// or a fresh Type for other widths.
func IntType(bits int, signed bool) *Type {
	switch {
	case bits == 1:
		return I1
	case bits == 8 && signed:
		return I8
	case bits == 8:
		return U8
	case bits == 16 && signed:
		return I16
	case bits == 16:
		return U16
	case bits == 32 && signed:
		return I32
	case bits == 32:
		return U32
	case bits == 64 && signed:
		return I64
	case bits == 64:
		return U64
	}
	return &Type{Kind: IntKind, Bits: bits, Signed: signed}
}

// PtrTo returns a typed pointer to elem.
func PtrTo(elem *Type) *Type { return &Type{Kind: PtrKind, Elem: elem} }

// ArrayOf returns [n x elem].
func ArrayOf(elem *Type, n int64) *Type { return &Type{Kind: ArrayKind, Elem: elem, ArrayLen: n} }

// StructOf returns a structural struct type.
func StructOf(name string, fields ...Field) *Type {
	return &Type{Kind: StructKind, Name: name, Fields: fields}
}

// UnionOf is a StructKind type whose fields all start at offset 0 and whose
// size is the maximum field size rounded to the maximum alignment.
func UnionOf(name string, fields ...Field) *Type {
	return &Type{Kind: StructKind, Name: name, Fields: fields, Union: true}
}

// FuncOf returns a function type.
func FuncOf(ret *Type, params []*Type, variadic bool) *Type {
	return &Type{Kind: FuncKind, Ret: ret, Params: params, Variadic: variadic}
}

func (t *Type) IsVoid() bool   { return t != nil && t.Kind == VoidKind }
func (t *Type) IsInt() bool    { return t != nil && t.Kind == IntKind }
func (t *Type) IsPtr() bool    { return t != nil && t.Kind == PtrKind }
func (t *Type) IsFloat() bool  { return t != nil && t.Kind == FloatKind }
func (t *Type) IsArray() bool  { return t != nil && t.Kind == ArrayKind }
func (t *Type) IsStruct() bool { return t != nil && t.Kind == StructKind }
func (t *Type) IsFunc() bool   { return t != nil && t.Kind == FuncKind }

func (t *Type) IsAggregate() bool {
	return t != nil && (t.Kind == ArrayKind || t.Kind == StructKind)
}

// BitWidthOf returns the width of a scalar (or pointer) type, or 0 for
// aggregates/void. Pointer width is target-dependent and supplied by the
// caller.
func (t *Type) BitWidthOf(ptrBits int) int {
	if t == nil {
		return 0
	}
	switch t.Kind {
	case IntKind, FloatKind:
		return t.Bits
	case PtrKind:
		return ptrBits
	}
	return 0
}

// Equal reports structural type equality. Type names are documentation only.
func (t *Type) Equal(u *Type) bool {
	if t == u {
		return true
	}
	if t == nil || u == nil || t.Kind != u.Kind {
		return false
	}
	switch t.Kind {
	case VoidKind:
		return true
	case IntKind:
		return t.Bits == u.Bits && t.Signed == u.Signed
	case FloatKind:
		return t.Bits == u.Bits
	case PtrKind:
		return t.Elem.Equal(u.Elem)
	case ArrayKind:
		return t.ArrayLen == u.ArrayLen && t.Elem.Equal(u.Elem)
	case StructKind:
		if t.Union != u.Union || len(t.Fields) != len(u.Fields) {
			return false
		}
		for i := range t.Fields {
			if t.Fields[i].Name != u.Fields[i].Name || t.Fields[i].BitWidth != u.Fields[i].BitWidth ||
				!t.Fields[i].Type.Equal(u.Fields[i].Type) {
				return false
			}
		}
		return true
	case FuncKind:
		if !t.Ret.Equal(u.Ret) || len(t.Params) != len(u.Params) || t.Variadic != u.Variadic {
			return false
		}
		for i := range t.Params {
			if !t.Params[i].Equal(u.Params[i]) {
				return false
			}
		}
		return true
	}
	return false
}

func (t *Type) String() string {
	if t == nil {
		return "<nil>"
	}
	switch t.Kind {
	case VoidKind:
		return "void"
	case IntKind:
		if t.Bits == 1 {
			return "i1"
		}
		p := "i"
		if !t.Signed {
			p = "u"
		}
		return fmt.Sprintf("%s%d", p, t.Bits)
	case FloatKind:
		return fmt.Sprintf("f%d", t.Bits)
	case PtrKind:
		return "*" + t.Elem.String()
	case ArrayKind:
		return fmt.Sprintf("[%d x %s]", t.ArrayLen, t.Elem)
	case StructKind:
		parts := make([]string, len(t.Fields))
		for i, f := range t.Fields {
			if f.Name != "" {
				parts[i] = fmt.Sprintf("%s: %s", f.Name, f.Type)
			} else {
				parts[i] = f.Type.String()
			}
		}
		name := ""
		if t.Name != "" {
			name = "@" + t.Name + " "
		}
		if t.Union {
			return name + "union{" + strings.Join(parts, ", ") + "}"
		}
		return name + "{" + strings.Join(parts, ", ") + "}"
	case FuncKind:
		parts := make([]string, len(t.Params))
		for i, p := range t.Params {
			parts[i] = p.String()
		}
		if t.Variadic {
			parts = append(parts, "...")
		}
		return fmt.Sprintf("(%s) -> %s", strings.Join(parts, ", "), t.Ret)
	}
	return "<unknown-type>"
}

// ArrayLeafTypes returns the scalar leaf types of an array type in row-major
// order. For example [2 x [3 x i32]] yields six i32 types. It rejects
// non-array types and arrays whose leaves are aggregates/functions/void.
func ArrayLeafTypes(t *Type) ([]*Type, error) {
	if t == nil || t.Kind != ArrayKind || t.Elem == nil {
		return nil, fmt.Errorf("array leaf types need an array type")
	}
	if err := t.Validate(); err != nil {
		return nil, err
	}
	if t.Elem.Kind == ArrayKind {
		sub, err := ArrayLeafTypes(t.Elem)
		if err != nil {
			return nil, err
		}
		out := make([]*Type, 0, int(t.ArrayLen)*len(sub))
		for i := int64(0); i < t.ArrayLen; i++ {
			out = append(out, sub...)
		}
		return out, nil
	}
	switch t.Elem.Kind {
	case StructKind:
		return nil, fmt.Errorf("array leaf type %s is an aggregate", t.Elem)
	case FuncKind, VoidKind:
		return nil, fmt.Errorf("array leaf type %s is not a value type", t.Elem)
	}
	out := make([]*Type, 0, int(t.ArrayLen))
	for i := int64(0); i < t.ArrayLen; i++ {
		out = append(out, t.Elem)
	}
	return out, nil
}

// Validate performs a local structural check of a type.
func (t *Type) Validate() error {
	if t == nil {
		return fmt.Errorf("nil type")
	}
	switch t.Kind {
	case VoidKind:
		return nil
	case IntKind:
		if t.Bits <= 0 || t.Bits > 128 {
			return fmt.Errorf("invalid integer width %d", t.Bits)
		}
		return nil
	case FloatKind:
		if t.Bits != 32 && t.Bits != 64 && t.Bits != 128 {
			return fmt.Errorf("invalid float width %d", t.Bits)
		}
		return nil
	case PtrKind:
		if t.Elem == nil {
			return fmt.Errorf("pointer has no element type")
		}
		return t.Elem.Validate()
	case ArrayKind:
		if t.ArrayLen < 0 {
			return fmt.Errorf("array has negative length %d", t.ArrayLen)
		}
		if t.Elem == nil {
			return fmt.Errorf("array has no element type")
		}
		return t.Elem.Validate()
	case StructKind:
		if len(t.Fields) == 0 {
			return fmt.Errorf("empty struct type")
		}
		for i, f := range t.Fields {
			if f.Type == nil || f.Type.Validate() != nil {
				return fmt.Errorf("struct field %d has invalid type", i)
			}
			if f.Type.IsVoid() || f.Type.IsFunc() {
				return fmt.Errorf("struct field %d has non-value type %s", i, f.Type)
			}
			if f.BitWidth < 0 || (f.BitWidth > 0 && (!f.Type.IsInt() || f.BitWidth > f.Type.Bits)) {
				return fmt.Errorf("struct field %d has invalid bit-field width %d", i, f.BitWidth)
			}
		}
		return nil
	case FuncKind:
		if t.Ret == nil || t.Ret.Validate() != nil {
			return fmt.Errorf("function has invalid return type")
		}
		if t.Ret.Kind == FuncKind {
			return fmt.Errorf("function cannot return a function type")
		}
		for i, p := range t.Params {
			if p == nil || p.Validate() != nil {
				return fmt.Errorf("function parameter %d has invalid type", i)
			}
			if p.IsVoid() || p.IsFunc() {
				return fmt.Errorf("function parameter %d has non-value type %s", i, p)
			}
		}
		return nil
	}
	return fmt.Errorf("unknown type kind %d", t.Kind)
}
