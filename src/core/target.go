package core

import (
	"fmt"
	"math"
)

// Endian describes target byte order.
type Endian uint8

const (
	LittleEndian Endian = iota
	BigEndian
)

// TargetInfo describes the target-dependent facts the core needs: pointer
// width, alignments, C scalar widths and the legal machine integer widths.
// The IR itself never assumes 32 or 64 bit.
type TargetInfo struct {
	Name         string
	PointerBits  int // pointer width in bits
	PointerAlign int // pointer alignment in bytes
	Endian       Endian

	// C scalar widths used by front ends and ABI lowering.
	BoolBits       int
	CharBits       int
	ShortBits      int
	IntBits        int
	LongBits       int
	LongLongBits   int
	FloatBits      int
	DoubleBits     int
	LongDoubleBits int

	MaxAlign   int   // largest natural alignment in bytes
	StackAlign int   // stack alignment in bytes
	LegalInts  []int // native GPR integer widths, e.g. {8,16,32,64} or {32}
}

// X86_64Windows describes x86-64 Windows (LLP64: long is 32-bit).
func X86_64Windows() *TargetInfo {
	return &TargetInfo{
		Name: "x86_64-windows", PointerBits: 64, PointerAlign: 8, Endian: LittleEndian,
		BoolBits: 8, CharBits: 8, ShortBits: 16, IntBits: 32, LongBits: 32,
		LongLongBits: 64, FloatBits: 32, DoubleBits: 64, LongDoubleBits: 128,
		MaxAlign: 16, StackAlign: 16, LegalInts: []int{8, 16, 32, 64},
	}
}

// X86_64Linux describes x86-64 SysV (LP64: long is 64-bit).
func X86_64Linux() *TargetInfo {
	return &TargetInfo{
		Name: "x86_64-linux", PointerBits: 64, PointerAlign: 8, Endian: LittleEndian,
		BoolBits: 8, CharBits: 8, ShortBits: 16, IntBits: 32, LongBits: 64,
		LongLongBits: 64, FloatBits: 32, DoubleBits: 64, LongDoubleBits: 128,
		MaxAlign: 16, StackAlign: 16, LegalInts: []int{8, 16, 32, 64},
	}
}

// RV32 describes a 32-bit RISC-V soft-float TinyOS target.
func RV32() *TargetInfo {
	return &TargetInfo{
		Name: "rv32", PointerBits: 32, PointerAlign: 4, Endian: LittleEndian,
		BoolBits: 8, CharBits: 8, ShortBits: 16, IntBits: 32, LongBits: 32,
		LongLongBits: 64, FloatBits: 32, DoubleBits: 64, LongDoubleBits: 128,
		MaxAlign: 8, StackAlign: 16, LegalInts: []int{32},
	}
}

// RIR8 describes the RIR8/V2 bytecode VM target: an LP64 memory model with
// 8-bit opcode/operand encoding (64-bit VM slots hold widened values).
func RIR8() *TargetInfo {
	return &TargetInfo{
		Name: "rir8", PointerBits: 64, PointerAlign: 8, Endian: LittleEndian,
		BoolBits: 8, CharBits: 8, ShortBits: 16, IntBits: 32, LongBits: 64,
		LongLongBits: 64, FloatBits: 32, DoubleBits: 64, LongDoubleBits: 128,
		MaxAlign: 16, StackAlign: 16, LegalInts: []int{8, 16, 32, 64},
	}
}

// ARM32 describes a 32-bit ARM/Thumb soft-float TinyOS target.
func ARM32() *TargetInfo {
	return &TargetInfo{
		Name: "arm32", PointerBits: 32, PointerAlign: 4, Endian: LittleEndian,
		BoolBits: 8, CharBits: 8, ShortBits: 16, IntBits: 32, LongBits: 32,
		LongLongBits: 64, FloatBits: 32, DoubleBits: 64, LongDoubleBits: 128,
		MaxAlign: 8, StackAlign: 8, LegalInts: []int{32},
	}
}

func (ti *TargetInfo) ptrBytes() int {
	if ti == nil || ti.PointerBits <= 0 {
		return 4
	}
	return (ti.PointerBits + 7) / 8
}

func roundUp(n, align int64) int64 {
	if align <= 1 {
		return n
	}
	return (n + align - 1) / align * align
}

func nextPowerOfTwo(v int) int {
	if v <= 1 {
		return 1
	}
	if v > 1<<30 {
		return v
	}
	return 1 << uint(math.Ceil(math.Log2(float64(v))))
}

// SizeOf returns the target byte size of t. Void has size 0. Aggregates follow
// the natural C layout (array elements contiguous, struct fields padded to
// their alignment, struct size rounded to struct alignment).
func (ti *TargetInfo) SizeOf(t *Type) (int64, error) {
	if t == nil {
		return 0, fmt.Errorf("nil type")
	}
	switch t.Kind {
	case VoidKind:
		return 0, nil
	case IntKind:
		return int64((t.Bits + 7) / 8), nil
	case FloatKind:
		return int64((t.Bits + 7) / 8), nil
	case PtrKind:
		return int64(ti.ptrBytes()), nil
	case ArrayKind:
		es, err := ti.SizeOf(t.Elem)
		if err != nil {
			return 0, err
		}
		return es * t.ArrayLen, nil
	case StructKind:
		lay, err := ti.LayoutStruct(t)
		if err != nil {
			return 0, err
		}
		return lay.Size, nil
	case FuncKind:
		return 0, fmt.Errorf("function type has no size")
	}
	return 0, fmt.Errorf("unknown type kind %d", t.Kind)
}

// AlignOf returns the natural alignment of t in bytes.
func (ti *TargetInfo) AlignOf(t *Type) (int, error) {
	if t == nil {
		return 0, fmt.Errorf("nil type")
	}
	switch t.Kind {
	case VoidKind:
		return 1, nil
	case IntKind, FloatKind:
		n := (t.Bits + 7) / 8
		if n < 1 {
			n = 1
		}
		a := nextPowerOfTwo(n)
		if ti != nil && ti.MaxAlign > 0 && a > ti.MaxAlign {
			a = ti.MaxAlign
		}
		return a, nil
	case PtrKind:
		a := ti.PointerAlign
		if a < 1 {
			a = ti.ptrBytes()
		}
		return a, nil
	case ArrayKind:
		return ti.AlignOf(t.Elem)
	case StructKind:
		lay, err := ti.LayoutStruct(t)
		if err != nil {
			return 0, err
		}
		return lay.Align, nil
	case FuncKind:
		return 0, fmt.Errorf("function type has no alignment")
	}
	return 0, fmt.Errorf("unknown type kind %d", t.Kind)
}

// StructLayout is the computed byte layout of a struct.
type StructLayout struct {
	Size    int64
	Align   int
	Offsets []int64
}

// LayoutStruct computes field offsets and total size using natural alignment.
func (ti *TargetInfo) LayoutStruct(t *Type) (StructLayout, error) {
	if t == nil || t.Kind != StructKind {
		return StructLayout{}, fmt.Errorf("not a struct type")
	}
	var lay StructLayout
	lay.Align = 1
	lay.Offsets = make([]int64, len(t.Fields))
	if t.Union {
		var maxSize int64
		for i, f := range t.Fields {
			if f.Type == nil || f.Type.Kind == VoidKind || f.Type.Kind == FuncKind {
				return StructLayout{}, fmt.Errorf("field %d (%s) has invalid type", i, f.Name)
			}
			a, err := ti.AlignOf(f.Type)
			if err != nil {
				return lay, err
			}
			s, err := ti.SizeOf(f.Type)
			if err != nil {
				return lay, err
			}
			if a > lay.Align {
				lay.Align = a
			}
			if s > maxSize {
				maxSize = s
			}
			lay.Offsets[i] = 0
		}
		lay.Size = roundUp(maxSize, int64(lay.Align))
		return lay, nil
	}
	var off, end int64
	bitOff := 0
	var unitSize int64
	for i, f := range t.Fields {
		if f.Type == nil || f.Type.Kind == VoidKind || f.Type.Kind == FuncKind {
			return StructLayout{}, fmt.Errorf("field %d (%s) has invalid type", i, f.Name)
		}
		a, err := ti.AlignOf(f.Type)
		if err != nil {
			return lay, err
		}
		if a > lay.Align {
			lay.Align = a
		}
		s, err := ti.SizeOf(f.Type)
		if err != nil {
			return lay, err
		}
		if f.BitWidth > 0 {
			ub := int(s * 8)
			if bitOff != 0 && (bitOff+f.BitWidth > ub || s != unitSize) {
				off += unitSize
				bitOff = 0
			}
			if bitOff == 0 {
				off = roundUp(off, int64(a))
				unitSize = s
			}
			lay.Offsets[i] = off
			bitOff += f.BitWidth
			if off+s > end {
				end = off + s
			}
			continue
		}
		if f.BitWidth == 0 && f.Name == "" && f.Type.Kind != StructKind {
			// Zero-width unnamed bit-field: close the current unit and align the
			// next member to this base type's allocation unit.
			if bitOff != 0 {
				off += unitSize
				bitOff = 0
			}
			off = roundUp(off, s)
			unitSize = 0
			lay.Offsets[i] = off
			continue
		}
		if bitOff != 0 {
			off += unitSize
			bitOff = 0
			unitSize = 0
		}
		off = roundUp(off, int64(a))
		lay.Offsets[i] = off
		off += s
		if off > end {
			end = off
		}
	}
	lay.Size = roundUp(end, int64(lay.Align))
	return lay, nil
}

// FieldOffset returns the byte offset and type of field index i.
func (ti *TargetInfo) FieldOffset(t *Type, i int) (int64, *Type, error) {
	lay, err := ti.LayoutStruct(t)
	if err != nil {
		return 0, nil, err
	}
	if i < 0 || i >= len(t.Fields) {
		return 0, nil, fmt.Errorf("struct field index %d out of range", i)
	}
	return lay.Offsets[i], t.Fields[i].Type, nil
}

// LegalWidth reports whether bits is a native integer width on this target.
func (ti *TargetInfo) LegalWidth(bits int) bool {
	if ti == nil {
		return bits == 32 || bits == 64
	}
	for _, w := range ti.LegalInts {
		if w == bits {
			return true
		}
	}
	return false
}

// NeedsSplit64 reports whether i64 values must be split into two i32 values
// before register allocation on this target.
func (ti *TargetInfo) NeedsSplit64() bool {
	if ti == nil {
		return false
	}
	return ti.PointerBits == 32 && !ti.LegalWidth(64)
}

// WordBits returns the width in bits of a native integer/address register.
// All currently supported targets use pointer-width general registers; keeping
// this derived from TargetInfo gives machine-level consumers one source of
// truth instead of a second copy of the word width.
func (ti *TargetInfo) WordBits() int {
	if ti == nil || ti.PointerBits <= 0 {
		return 32
	}
	return ti.PointerBits
}
