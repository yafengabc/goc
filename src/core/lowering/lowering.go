// Package lowering holds shared core-to-MachineIR lowering helpers used by all
// target backends. Target packages keep instruction selection and frame
// conventions local while reusing data/global encoding and external symbol
// signature lowering through core.TargetLowering.
package lowering

import (
	"encoding/binary"
	"fmt"
	"math"

	"goc/core"
	"goc/core/machine"
)

// LowerExternalFunction lowers the signature and parameter virtual registers
// of an external declaration. The target lowering supplies legalized words and
// ABI locations; class selects the target's native register class (GPR32 or
// GPR64).
func LowerExternalFunction(fn *core.Function, tl core.TargetLowering, class machine.RegClass) (*machine.Function, error) {
	if fn == nil {
		return nil, fmt.Errorf("nil function")
	}
	if tl == nil {
		return nil, fmt.Errorf("nil target lowering")
	}
	sig, err := tl.LowerFunctionSignature(fn)
	if err != nil {
		return nil, err
	}
	mf := &machine.Function{
		Name: fn.Name, External: true, Internal: fn.Internal,
		Variadic: fn.Type.Variadic, ImportLibrary: fn.ImportLibrary,
	}
	if sig.Result.Kind != core.LegalVoid {
		mf.RetBits = sig.Result.Bits
		mf.RetPtr = sig.Result.Ptr
		if sig.Result.Kind == core.LegalPair {
			mf.RetWords = sig.Result.WordCount()
		}
	}
	wordIndex := 0
	for _, p := range sig.Params {
		lt := p.Legal
		if lt.Kind == core.LegalPair {
			if wordIndex%2 != 0 {
				// Skipped odd register/stack word for two-word alignment; the
				// slot is padded in the machine parameter word stream.
				pv := mf.NewVReg(class, 32, false, false, "")
				mf.Params = append(mf.Params, pv.ID)
				mf.ParamBits = append(mf.ParamBits, 32)
				mf.ParamPtr = append(mf.ParamPtr, false)
				wordIndex++
			}
			for _, w := range lt.WordWidths() {
				v := mf.NewVReg(class, w, false, false, "")
				mf.Params = append(mf.Params, v.ID)
				mf.ParamBits = append(mf.ParamBits, w)
				mf.ParamPtr = append(mf.ParamPtr, false)
				wordIndex++
			}
			continue
		}
		v := mf.NewVReg(class, lt.Bits, lt.Signed, lt.Ptr, "")
		mf.Params = append(mf.Params, v.ID)
		mf.ParamBits = append(mf.ParamBits, lt.Bits)
		mf.ParamPtr = append(mf.ParamPtr, lt.Ptr)
		wordIndex++
	}
	return mf, nil
}

func lowerGlobalReloc(off int64, v *core.Value) (machine.Reloc, error) {
	if v == nil {
		return machine.Reloc{}, fmt.Errorf("nil reloc value")
	}
	switch v.Kind {
	case core.VGlobal:
		if v.Global == nil {
			return machine.Reloc{}, fmt.Errorf("reloc global value has nil global")
		}
		return machine.Reloc{Offset: off, Symbol: v.Global.Name, Addend: v.Offset}, nil
	case core.VFunc:
		if v.Func == nil {
			return machine.Reloc{}, fmt.Errorf("reloc func value has nil function")
		}
		return machine.Reloc{Offset: off, Symbol: v.Func.Name}, nil
	}
	return machine.Reloc{}, fmt.Errorf("unsupported reloc value %s", v)
}

func encodeGlobalValue(ti *core.TargetInfo, t *core.Type, off int64, v *core.Value, data []byte, relocs *[]machine.Reloc) error {
	if v == nil {
		return nil
	}
	if t == nil {
		t = v.Type
	}
	if t == nil {
		return fmt.Errorf("initializer value has no type")
	}
	size, err := ti.SizeOf(t)
	if err != nil {
		return err
	}
	put := func(val uint64, n int) error {
		if n < 1 || n > 8 {
			return fmt.Errorf("cannot encode %d-byte scalar initializer for %s", n, t)
		}
		if off < 0 || off+int64(n) > int64(len(data)) {
			return fmt.Errorf("initializer at offset %d (+%d) exceeds global size %d", off, n, len(data))
		}
		var buf [8]byte
		binary.LittleEndian.PutUint64(buf[:], val)
		copy(data[off:], buf[:n])
		return nil
	}
	switch v.Kind {
	case core.VConstNull:
		return nil
	case core.VConstInt:
		n := int(size)
		if n > 8 {
			n = 8
		}
		return put(uint64(v.Int), n)
	case core.VConstFloat:
		if t.Kind != core.FloatKind {
			if t.IsInt() {
				return put(uint64(int64(v.Float)), int(size))
			}
			return fmt.Errorf("float initializer for non-float type %s", t)
		}
		switch t.Bits {
		case 32:
			return put(uint64(math.Float32bits(float32(v.Float))), 4)
		case 64:
			return put(math.Float64bits(v.Float), 8)
		default:
			return fmt.Errorf("float initializer of type %s is not supported yet", t)
		}
	case core.VGlobal, core.VFunc:
		r, err := lowerGlobalReloc(off, v)
		if err != nil {
			return err
		}
		*relocs = append(*relocs, r)
		return nil
	}
	return fmt.Errorf("unsupported global initializer value %s", v)
}

func encodeGlobalElems(ti *core.TargetInfo, t *core.Type, off int64, elems []*core.Value, idx *int, data []byte, relocs *[]machine.Reloc) error {
	if t == nil {
		return fmt.Errorf("nil element type")
	}
	switch t.Kind {
	case core.ArrayKind:
		if t.Elem == nil {
			return fmt.Errorf("array type missing element type")
		}
		es, err := ti.SizeOf(t.Elem)
		if err != nil {
			return err
		}
		for i := int64(0); i < t.ArrayLen; i++ {
			if err := encodeGlobalElems(ti, t.Elem, off+i*es, elems, idx, data, relocs); err != nil {
				return err
			}
		}
		return nil
	case core.StructKind:
		if t.Union {
			return fmt.Errorf("union element initializer is not supported yet")
		}
		for fi := range t.Fields {
			foff, ft, err := ti.FieldOffset(t, fi)
			if err != nil {
				return err
			}
			if err := encodeGlobalElems(ti, ft, off+foff, elems, idx, data, relocs); err != nil {
				return err
			}
		}
		return nil
	}
	if *idx >= len(elems) {
		return fmt.Errorf("too few initializer elements (expected more for %s)", t)
	}
	v := elems[*idx]
	*idx++
	return encodeGlobalValue(ti, t, off, v, data, relocs)
}

// LowerGlobals converts core globals and their initializers to MachineIR
// globals using the target data layout for sizes, alignments and field offsets.
func LowerGlobals(m *core.Module, ti *core.TargetInfo) ([]*machine.Global, error) {
	if m == nil {
		return nil, nil
	}
	if ti == nil {
		ti = m.Target
	}
	if ti == nil {
		return nil, fmt.Errorf("nil target data layout")
	}
	var out []*machine.Global
	for _, g := range m.Globals {
		if g == nil {
			continue
		}
		mg := &machine.Global{Name: g.Name, Internal: g.Internal, External: g.External}
		if g.Type != nil {
			sz, err := ti.SizeOf(g.Type)
			if err != nil {
				return nil, fmt.Errorf("global @%s: %w", g.Name, err)
			}
			mg.Size = sz
			al := g.Align
			if al <= 0 {
				a, err := ti.AlignOf(g.Type)
				if err != nil {
					return nil, fmt.Errorf("global @%s: %w", g.Name, err)
				}
				al = a
			}
			mg.Align = int64(al)
		} else if g.Align > 0 {
			mg.Align = int64(g.Align)
		}
		if g.External {
			out = append(out, mg)
			continue
		}
		if g.Type == nil {
			return nil, fmt.Errorf("global @%s: definition has no type", g.Name)
		}
		if mg.Size < 0 {
			return nil, fmt.Errorf("global @%s: negative size", g.Name)
		}
		data := make([]byte, mg.Size)
		var relocs []machine.Reloc
		switch {
		case len(g.InitBytes) > 0:
			if int64(len(g.InitBytes)) != mg.Size {
				return nil, fmt.Errorf("global @%s: InitBytes length %d != size %d", g.Name, len(g.InitBytes), mg.Size)
			}
			copy(data, g.InitBytes)
			for _, gr := range g.InitPtrs {
				r, err := lowerGlobalReloc(gr.Offset, gr.Value)
				if err != nil {
					return nil, fmt.Errorf("global @%s: %w", g.Name, err)
				}
				relocs = append(relocs, r)
			}
		case len(g.InitElems) > 0:
			idx := 0
			if err := encodeGlobalElems(ti, g.Type, 0, g.InitElems, &idx, data, &relocs); err != nil {
				return nil, fmt.Errorf("global @%s: %w", g.Name, err)
			}
			if idx != len(g.InitElems) {
				return nil, fmt.Errorf("global @%s: %d initializer elements, consumed %d", g.Name, len(g.InitElems), idx)
			}
		case g.Init != nil:
			if err := encodeGlobalValue(ti, g.Type, 0, g.Init, data, &relocs); err != nil {
				return nil, fmt.Errorf("global @%s: %w", g.Name, err)
			}
		}
		for _, b := range data {
			if b != 0 {
				mg.Init = data
				break
			}
		}
		mg.Relocs = relocs
		out = append(out, mg)
	}
	return out, nil
}
