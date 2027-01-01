package interp

import (
	"fmt"
	"math"

	"goc/core"
)

func alignUpU64(n uint64, align uint64) uint64 {
	if align <= 1 {
		return n
	}
	return (n + align - 1) / align * align
}

func (vm *VM) layoutGlobals() error {
	addr := vm.dataBase
	for _, g := range vm.mod.Globals {
		if g == nil {
			continue
		}
		if g.Type == nil {
			return fmt.Errorf("global @%s has nil type", g.Name)
		}
		size, err := vm.ti.SizeOf(g.Type)
		if err != nil {
			return fmt.Errorf("global @%s: %v", g.Name, err)
		}
		align := g.Align
		if align <= 0 {
			align, err = vm.ti.AlignOf(g.Type)
			if err != nil {
				return fmt.Errorf("global @%s: %v", g.Name, err)
			}
		}
		if align <= 0 {
			align = 1
		}
		addr = alignUpU64(addr, uint64(align))
		if addr >= funcAddrBase {
			return fmt.Errorf("global @%s at 0x%x overlaps function address space", g.Name, addr)
		}
		vm.globals[g] = addr
		if g.Name != "" {
			vm.globalByName[g.Name] = g
		}
		alloc := size
		if alloc <= 0 {
			alloc = 1
		}
		if uint64(alloc) > funcAddrBase-addr {
			return fmt.Errorf("global @%s is too large", g.Name)
		}
		addr += uint64(alloc)
	}
	vm.dataEnd = addr
	return nil
}

func (vm *VM) staticValue(v *core.Value) (Value, error) {
	if v == nil {
		return Value{}, fmt.Errorf("nil constant")
	}
	if v.Type == nil {
		return Value{}, fmt.Errorf("constant %s has nil type", v)
	}
	switch v.Kind {
	case core.VConstInt:
		if !v.Type.IsInt() {
			return Value{}, fmt.Errorf("integer constant has type %s", v.Type)
		}
		return intScalar(v.Type, uint64(v.Int)), nil
	case core.VConstFloat:
		if !v.Type.IsFloat() {
			return Value{}, fmt.Errorf("float constant has type %s", v.Type)
		}
		switch v.Type.Bits {
		case 32:
			return float32Value(v.Type, float32(v.Float)), nil
		case 64:
			return float64Value(v.Type, v.Float), nil
		default:
			return Value{}, fmt.Errorf("float type %s is not supported by interpreter", v.Type)
		}
	case core.VConstNull:
		if !v.Type.IsPtr() {
			return Value{}, fmt.Errorf("null constant has type %s", v.Type)
		}
		return ptrScalar(v.Type, 0, vm.ti.PointerBits), nil
	case core.VGlobal:
		if v.Global == nil {
			return Value{}, fmt.Errorf("global value has nil global")
		}
		base, ok := vm.globals[v.Global]
		if !ok {
			return Value{}, fmt.Errorf("global @%s is not laid out", v.Global.Name)
		}
		addr := base + uint64(v.Offset)
		return ptrScalar(v.Type, addr, vm.ti.PointerBits), nil
	case core.VFunc:
		if v.Func == nil {
			return Value{}, fmt.Errorf("function value has nil function")
		}
		addr, ok := vm.funcAddr[v.Func]
		if !ok {
			return Value{}, fmt.Errorf("function @%s has no address", v.Func.Name)
		}
		return ptrScalar(v.Type, addr, vm.ti.PointerBits), nil
	default:
		return Value{}, fmt.Errorf("%s is not a constant", v)
	}
}

func (vm *VM) initGlobals() error {
	usedExtern := make(map[string]bool, len(vm.externGlobals))
	for _, g := range vm.mod.Globals {
		if g == nil {
			continue
		}
		base, ok := vm.globals[g]
		if !ok {
			continue
		}
		size, err := vm.ti.SizeOf(g.Type)
		if err != nil {
			return fmt.Errorf("global @%s: %v", g.Name, err)
		}
		if g.External {
			if data, ok := vm.externGlobals[g.Name]; ok {
				if int64(len(data)) != size {
					return fmt.Errorf("global @%s: ExternGlobals has %d bytes, want %d", g.Name, len(data), size)
				}
				if size > 0 {
					copy(vm.mem[base:base+uint64(size)], data)
				}
				usedExtern[g.Name] = true
				continue
			}
		}
		if size <= 0 {
			continue
		}
		switch {
		case len(g.InitBytes) > 0:
			if int64(len(g.InitBytes)) != size {
				return fmt.Errorf("global @%s: InitBytes has %d bytes, want %d", g.Name, len(g.InitBytes), size)
			}
			copy(vm.mem[base:base+uint64(size)], g.InitBytes)
			for i, rel := range g.InitPtrs {
				if rel.Offset < 0 || rel.Offset+int64(vm.ptrBytes) > size {
					return fmt.Errorf("global @%s: relocation %d offset %d out of range", g.Name, i, rel.Offset)
				}
				if rel.Value == nil || (rel.Value.Kind != core.VGlobal && rel.Value.Kind != core.VFunc) {
					return fmt.Errorf("global @%s: relocation %d is not a symbol address", g.Name, i)
				}
				val, err := vm.staticValue(rel.Value)
				if err != nil {
					return fmt.Errorf("global @%s: relocation %d: %v", g.Name, i, err)
				}
				if err := vm.checkMem(base+uint64(rel.Offset), vm.ptrBytes); err != nil {
					return fmt.Errorf("global @%s: relocation %d: %v", g.Name, i, err)
				}
				vm.writeUint(base+uint64(rel.Offset), vm.ptrBytes, val.lo)
			}
		case len(g.InitElems) > 0:
			leaves, err := core.ArrayLeafTypes(g.Type)
			if err != nil {
				return fmt.Errorf("global @%s: initializer: %v", g.Name, err)
			}
			if len(leaves) != len(g.InitElems) {
				return fmt.Errorf("global @%s: array initializer has %d leaves, want %d", g.Name, len(g.InitElems), len(leaves))
			}
			off := int64(0)
			for i, elem := range g.InitElems {
				lt := leaves[i]
				lsz, err := vm.ti.SizeOf(lt)
				if err != nil {
					return fmt.Errorf("global @%s: leaf %d: %v", g.Name, i, err)
				}
				if elem != nil {
					val, err := vm.staticValue(elem)
					if err != nil {
						return fmt.Errorf("global @%s: element %d: %v", g.Name, i, err)
					}
					val, err = coerceValue(val, lt, vm.ti)
					if err != nil {
						return fmt.Errorf("global @%s: element %d: %v", g.Name, i, err)
					}
					if err := vm.writeValue(base+uint64(off), lt, val); err != nil {
						return fmt.Errorf("global @%s: element %d: %v", g.Name, i, err)
					}
				}
				off += lsz
			}
		case g.Init != nil:
			val, err := vm.staticValue(g.Init)
			if err != nil {
				return fmt.Errorf("global @%s: initializer: %v", g.Name, err)
			}
			if err := vm.writeValue(base, g.Type, val); err != nil {
				return fmt.Errorf("global @%s: initializer: %v", g.Name, err)
			}
		}
	}
	for name := range vm.externGlobals {
		if usedExtern[name] {
			continue
		}
		g, ok := vm.globalByName[name]
		if !ok {
			return fmt.Errorf("ExternGlobals names unknown global @%s", name)
		}
		if !g.External {
			return fmt.Errorf("ExternGlobals entry @%s is not an external declaration", name)
		}
	}
	return nil
}

func (vm *VM) checkMem(addr uint64, size int) error {
	if size < 0 {
		return fmt.Errorf("negative memory access size %d", size)
	}
	memLen := uint64(len(vm.mem))
	if addr < vm.dataBase {
		return fmt.Errorf("memory address 0x%x out of bounds (below data region 0x%x)", addr, vm.dataBase)
	}
	if addr > memLen {
		return fmt.Errorf("memory address 0x%x out of bounds (limit 0x%x)", addr, memLen)
	}
	if uint64(size) > memLen-addr {
		return fmt.Errorf("memory access at 0x%x size %d out of bounds (limit 0x%x)", addr, size, memLen)
	}
	return nil
}

func (vm *VM) readUint(addr uint64, n int) uint64 {
	off := int(addr)
	if vm.ti.Endian == core.BigEndian {
		var v uint64
		for i := 0; i < n; i++ {
			v = v<<8 | uint64(vm.mem[off+i])
		}
		return v
	}
	var v uint64
	for i := n - 1; i >= 0; i-- {
		v = v<<8 | uint64(vm.mem[off+i])
	}
	return v
}

func (vm *VM) writeUint(addr uint64, n int, v uint64) {
	off := int(addr)
	if vm.ti.Endian == core.BigEndian {
		for i := n - 1; i >= 0; i-- {
			vm.mem[off+i] = byte(v)
			v >>= 8
		}
		return
	}
	for i := 0; i < n; i++ {
		vm.mem[off+i] = byte(v)
		v >>= 8
	}
}

func (vm *VM) readValue(addr uint64, t *core.Type) (Value, error) {
	if t == nil {
		return Value{}, fmt.Errorf("load has nil type")
	}
	size, err := vm.ti.SizeOf(t)
	if err != nil {
		return Value{}, err
	}
	if err := vm.checkMem(addr, int(size)); err != nil {
		return Value{}, err
	}
	switch t.Kind {
	case core.IntKind:
		if t.Bits <= 0 || t.Bits > 64 {
			return Value{}, fmt.Errorf("integer width %d is not supported by interpreter", t.Bits)
		}
		n := (t.Bits + 7) / 8
		raw := vm.readUint(addr, n)
		if t.Bits < 64 {
			raw &= maskBits(t.Bits)
		}
		return Value{typ: t, lo: raw}, nil
	case core.PtrKind:
		raw := vm.readUint(addr, vm.ptrBytes)
		return Value{typ: t, lo: raw & maskBits(vm.ti.PointerBits)}, nil
	case core.FloatKind:
		if t.Bits != 32 && t.Bits != 64 {
			return Value{}, fmt.Errorf("float type %s is not supported by interpreter", t)
		}
		raw := vm.readUint(addr, t.Bits/8)
		return Value{typ: t, lo: raw}, nil
	case core.ArrayKind, core.StructKind:
		data := make([]byte, int(size))
		copy(data, vm.mem[int(addr):int(addr)+int(size)])
		return Value{typ: t, data: data}, nil
	default:
		return Value{}, fmt.Errorf("cannot load value of type %s", t)
	}
}

func (vm *VM) writeValue(addr uint64, t *core.Type, v Value) error {
	if t == nil {
		return fmt.Errorf("store has nil type")
	}
	size, err := vm.ti.SizeOf(t)
	if err != nil {
		return err
	}
	if err := vm.checkMem(addr, int(size)); err != nil {
		return err
	}
	switch t.Kind {
	case core.IntKind:
		if t.Bits <= 0 || t.Bits > 64 {
			return fmt.Errorf("integer width %d is not supported by interpreter", t.Bits)
		}
		if v.IsAggregate() {
			return fmt.Errorf("cannot store aggregate as %s", t)
		}
		n := (t.Bits + 7) / 8
		raw := v.lo
		if t.Bits < 64 {
			raw &= maskBits(t.Bits)
		}
		vm.writeUint(addr, n, raw)
		return nil
	case core.PtrKind:
		if v.IsAggregate() {
			return fmt.Errorf("cannot store aggregate as pointer")
		}
		vm.writeUint(addr, vm.ptrBytes, v.lo&maskBits(vm.ti.PointerBits))
		return nil
	case core.FloatKind:
		if t.Bits != 32 && t.Bits != 64 {
			return fmt.Errorf("float type %s is not supported by interpreter", t)
		}
		if v.IsAggregate() {
			return fmt.Errorf("cannot store aggregate as %s", t)
		}
		vm.writeUint(addr, t.Bits/8, v.lo&maskBits(t.Bits))
		return nil
	case core.ArrayKind, core.StructKind:
		if !v.IsAggregate() {
			return fmt.Errorf("cannot store %s as aggregate %s", v.typ, t)
		}
		if int64(len(v.data)) != size {
			return fmt.Errorf("aggregate byte size mismatch: %s wants %d bytes, got %d", t, size, len(v.data))
		}
		copy(vm.mem[int(addr):int(addr)+int(size)], v.data)
		return nil
	default:
		return fmt.Errorf("cannot store value of type %s", t)
	}
}

func (vm *VM) allocStack(size uint64, align uint64) (uint64, error) {
	if align < 1 {
		align = 1
	}
	if size < 1 {
		size = 1
	}
	aligned := alignUpU64(vm.stackCur, align)
	if aligned < vm.stackCur || size > uint64(len(vm.mem)) || aligned > uint64(len(vm.mem))-size {
		return 0, fmt.Errorf("stack overflow (limit 0x%x)", vm.stackLimit)
	}
	end := aligned + size
	if end > vm.stackLimit {
		return 0, fmt.Errorf("stack overflow (limit 0x%x)", vm.stackLimit)
	}
	// Zero fresh stack storage so repeated calls and loop allocas are
	// deterministic and do not expose stale bytes.
	clear(vm.mem[int(aligned):int(end)])
	vm.stackCur = end
	return aligned, nil
}

func floatBitsToFloat32(bits uint64) float32 { return math.Float32frombits(uint32(bits)) }
func floatBitsToFloat64(bits uint64) float64 { return math.Float64frombits(bits) }
