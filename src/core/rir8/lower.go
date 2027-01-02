package rir8

import (
	"fmt"

	"goc/core"
)

// LowerModule lowers a Core SSA module to structured RIR8/V2 bytecode IR.
// The supported subset is the integer/pointer scalar ISA: arithmetic, casts,
// comparisons, branches/switch, direct calls, allocas, pointer GEPs, scalar
// loads/stores, globals and internal aggregate pointer/sret ABI. Floating
// point, varargs, indirect calls, function pointers and inline asm are
// rejected explicitly.
func LowerModule(mod *core.Module) (*Module, error) {
	if mod == nil {
		return nil, fmt.Errorf("nil core module")
	}
	ti := mod.Target
	if ti == nil {
		ti = core.X86_64Windows()
	}
	out := NewModule(mod.Name)
	fidx := map[*core.Function]int{}
	for _, fn := range mod.Functions {
		if fn == nil {
			continue
		}
		rf := &Function{Name: fn.Name, External: fn.External, Internal: fn.Internal}
		if fn.Type != nil && fn.Type.Variadic {
			return nil, fmt.Errorf("func @%s: variadic functions are not supported by RIR8/V2 lowering yet", fn.Name)
		}
		if err := validateFunctionTypes(fn); err != nil {
			return nil, err
		}
		params := 0
		if fn.External {
			if fn.Type != nil {
				params = len(fn.Type.Params)
			}
		} else {
			params = len(fn.Params)
		}
		if params > MaxCallArgs {
			return nil, fmt.Errorf("func @%s: %d parameters exceed RIR8 call staging limit %d", fn.Name, params, MaxCallArgs)
		}
		rf.ParamCount = params
		fidx[fn] = len(out.Functions)
		if len(out.Functions) > MaxFunctionIdx {
			return nil, fmt.Errorf("module has more than %d functions; RIR8 call indices are 8-bit", MaxFunctionIdx+1)
		}
		out.Functions = append(out.Functions, rf)
	}
	for _, g := range mod.Globals {
		if g == nil {
			continue
		}
		rg, err := lowerGlobal(g, ti)
		if err != nil {
			return nil, err
		}
		out.Globals = append(out.Globals, rg)
	}
	for _, fn := range mod.Functions {
		if fn == nil || fn.External {
			continue
		}
		fl := &fnLowerer{
			mod:      mod,
			ti:       ti,
			cfn:      fn,
			out:      out,
			rfn:      out.Functions[fidx[fn]],
			fidx:     fidx,
			slots:    map[*core.Value]int{},
			alloca:   map[*core.Value]int64{},
			cpool:    map[constKey]uint8{},
			coreBlk:  map[*core.Block]int{},
			nextSlot: 0,
		}
		if err := fl.lower(); err != nil {
			return nil, fmt.Errorf("func @%s: %w", fn.Name, err)
		}
	}
	if main := out.Function("main"); main != nil && !main.External {
		for i, f := range out.Functions {
			if f == main {
				out.Entry = i
				break
			}
		}
	}
	if err := out.Verify(); err != nil {
		return nil, err
	}
	return out, nil
}

func validateScalarType(name string, t *core.Type) error {
	if t == nil {
		return nil
	}
	if t.IsFloat() {
		return fmt.Errorf("%s: floating-point type %s is not supported by RIR8/V2 lowering yet", name, t)
	}
	if t.IsInt() && t.Bits > 64 {
		return fmt.Errorf("%s: integer width %d exceeds the 64-bit RIR8/V2 slot model", name, t.Bits)
	}
	return nil
}

func validateFunctionTypes(fn *core.Function) error {
	if fn.Type != nil {
		if err := validateScalarType(fmt.Sprintf("func @%s return", fn.Name), fn.Type.Ret); err != nil {
			return err
		}
		for i, p := range fn.Type.Params {
			if err := validateScalarType(fmt.Sprintf("func @%s param %d", fn.Name, i), p); err != nil {
				return err
			}
		}
	}
	for i, p := range fn.Params {
		if p != nil {
			if err := validateScalarType(fmt.Sprintf("func @%s param %d", fn.Name, i), p.Type); err != nil {
				return err
			}
		}
	}
	for _, v := range fn.Values {
		if v == nil {
			continue
		}
		if v.Kind == core.VFunc {
			continue
		}
		if err := validateScalarType(fmt.Sprintf("func @%s value %s", fn.Name, v), v.Type); err != nil {
			return err
		}
	}
	return nil
}

func lowerGlobal(g *core.Global, ti *core.TargetInfo) (*Global, error) {
	if g.Type == nil {
		return nil, fmt.Errorf("global @%s: nil type", g.Name)
	}
	size, err := ti.SizeOf(g.Type)
	if err != nil {
		return nil, fmt.Errorf("global @%s: %w", g.Name, err)
	}
	if size < 0 {
		return nil, fmt.Errorf("global @%s: negative size %d", g.Name, size)
	}
	align := g.Align
	if align <= 0 {
		align, err = ti.AlignOf(g.Type)
		if err != nil {
			return nil, fmt.Errorf("global @%s: %w", g.Name, err)
		}
	}
	if align <= 0 {
		align = 1
	}
	if align&(align-1) != 0 {
		return nil, fmt.Errorf("global @%s: alignment %d is not a power of two", g.Name, align)
	}
	rg := &Global{
		Name:     g.Name,
		External: g.External,
		Internal: g.Internal,
		Size:     size,
		Align:    align,
		Data:     make([]byte, size),
	}
	if g.External {
		return rg, nil
	}
	switch {
	case len(g.InitBytes) > 0:
		if int64(len(g.InitBytes)) != size {
			return nil, fmt.Errorf("global @%s: InitBytes has %d bytes, want %d", g.Name, len(g.InitBytes), size)
		}
		copy(rg.Data, g.InitBytes)
		for i, rel := range g.InitPtrs {
			if rel.Value == nil {
				return nil, fmt.Errorf("global @%s: relocation %d has nil value", g.Name, i)
			}
			sym, addend, err := symbolValue(rel.Value)
			if err != nil {
				return nil, fmt.Errorf("global @%s: relocation %d: %w", g.Name, i, err)
			}
			rg.Relocs = append(rg.Relocs, Reloc{Offset: rel.Offset, Symbol: sym, Addend: addend})
		}
	case len(g.InitElems) > 0:
		leaves, err := core.ArrayLeafTypes(g.Type)
		if err != nil {
			return nil, fmt.Errorf("global @%s: initializer: %w", g.Name, err)
		}
		if len(leaves) != len(g.InitElems) {
			return nil, fmt.Errorf("global @%s: array initializer has %d leaves, want %d", g.Name, len(g.InitElems), len(leaves))
		}
		off := int64(0)
		for i, elem := range g.InitElems {
			lt := leaves[i]
			lsz, err := ti.SizeOf(lt)
			if err != nil {
				return nil, fmt.Errorf("global @%s: leaf %d: %w", g.Name, i, err)
			}
			if elem != nil {
				if err := writeStaticValue(rg, off, lt, elem, ti); err != nil {
					return nil, fmt.Errorf("global @%s: element %d: %w", g.Name, i, err)
				}
			}
			off += lsz
		}
	case g.Init != nil:
		if err := writeStaticValue(rg, 0, g.Type, g.Init, ti); err != nil {
			return nil, fmt.Errorf("global @%s: initializer: %w", g.Name, err)
		}
	}
	return rg, nil
}

func symbolValue(v *core.Value) (string, int64, error) {
	switch v.Kind {
	case core.VGlobal:
		if v.Global == nil {
			return "", 0, fmt.Errorf("global address has nil symbol")
		}
		return v.Global.Name, v.Offset, nil
	case core.VFunc:
		if v.Func == nil {
			return "", 0, fmt.Errorf("function address has nil symbol")
		}
		return v.Func.Name, v.Offset, nil
	}
	return "", 0, fmt.Errorf("value %s is not a symbol address", v)
}

func writeStaticValue(rg *Global, off int64, t *core.Type, v *core.Value, ti *core.TargetInfo) error {
	if v.Kind == core.VGlobal || v.Kind == core.VFunc {
		sym, addend, err := symbolValue(v)
		if err != nil {
			return err
		}
		rg.Relocs = append(rg.Relocs, Reloc{Offset: off, Symbol: sym, Addend: addend})
		return nil
	}
	if t == nil {
		return fmt.Errorf("nil type")
	}
	if t.IsFloat() {
		return fmt.Errorf("floating-point global initializer is not supported by RIR8/V2 yet")
	}
	if !(t.IsInt() || t.IsPtr()) {
		return fmt.Errorf("global initializer type %s is not supported", t)
	}
	size, err := ti.SizeOf(t)
	if err != nil {
		return err
	}
	var raw uint64
	switch v.Kind {
	case core.VConstInt:
		raw = uint64(v.Int)
		if t.IsInt() {
			raw = normBits(raw, t.Bits, t.Signed)
		}
	case core.VConstNull:
		raw = 0
	case core.VConstFloat:
		return fmt.Errorf("floating-point global initializer is not supported by RIR8/V2 yet")
	default:
		return fmt.Errorf("unsupported global initializer value %s", v)
	}
	if off < 0 || off+size > int64(len(rg.Data)) {
		return fmt.Errorf("initializer offset %d size %d out of range", off, size)
	}
	if size > 8 {
		return fmt.Errorf("initializer width %d > 8 bytes", size)
	}
	for i := int64(0); i < size; i++ {
		rg.Data[off+i] = byte(raw >> (8 * uint(i)))
	}
	return nil
}

type constKey struct {
	kind   ConstKind
	int    uint64
	symbol string
	addend int64
}

type fnLowerer struct {
	mod      *core.Module
	ti       *core.TargetInfo
	cfn      *core.Function
	out      *Module
	rfn      *Function
	fidx     map[*core.Function]int
	slots    map[*core.Value]int
	alloca   map[*core.Value]int64
	cpool    map[constKey]uint8
	coreBlk  map[*core.Block]int
	nextSlot int
	cur      *Block
	seq      int
}

func (fl *fnLowerer) emit(op Op, args ...uint8) {
	fl.cur.Instrs = append(fl.cur.Instrs, &Instr{Op: op, Args: append([]uint8(nil), args...), Target: -1})
}

func (fl *fnLowerer) newBlock(name string) int {
	idx := len(fl.rfn.Blocks)
	fl.rfn.Blocks = append(fl.rfn.Blocks, &Block{Name: name})
	return idx
}

func (fl *fnLowerer) lower() error {
	cfn, rfn := fl.cfn, fl.rfn
	if cfn.Type == nil || cfn.Type.Kind != core.FuncKind {
		return fmt.Errorf("function has no function type")
	}
	for i, p := range cfn.Params {
		fl.slots[p] = i
		fl.nextSlot = i + 1
	}
	for _, v := range cfn.Values {
		if v == nil || (v.Kind != core.VReg && v.Kind != core.VParam) {
			continue
		}
		if _, ok := fl.slots[v]; ok {
			continue
		}
		if fl.nextSlot >= StagingBase {
			return fmt.Errorf("requires more than %d virtual slots; RIR8/V2 slot compaction is not implemented yet", StagingBase)
		}
		fl.slots[v] = fl.nextSlot
		fl.nextSlot++
	}
	// Frame allocas get fixed byte offsets in the per-call frame.
	var frame int64
	for _, b := range cfn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != core.OpAlloca {
				continue
			}
			if in.AllocType == nil {
				return fmt.Errorf("alloca with nil type")
			}
			sz, err := fl.ti.SizeOf(in.AllocType)
			if err != nil {
				return fmt.Errorf("alloca: %w", err)
			}
			al, err := fl.ti.AlignOf(in.AllocType)
			if err != nil {
				return fmt.Errorf("alloca: %w", err)
			}
			if in.Align > al {
				al = in.Align
			}
			if sz < 1 {
				sz = 1
			}
			if al < 1 {
				al = 1
			}
			al64 := int64(al)
			frame = (frame + al64 - 1) / al64 * al64
			if frame+sz > 65535 {
				return fmt.Errorf("local frame size exceeds 16-bit LDA offset limit (64 KiB)")
			}
			fl.alloca[in.Result] = frame
			frame += sz
		}
	}
	frame = (frame + 15) / 16 * 16
	rfn.FrameSize = frame

	// Order the entry block first: the VM starts at block 0 / code offset 0.
	var order []*core.Block
	if cfn.Entry != nil {
		order = append(order, cfn.Entry)
	}
	for _, b := range cfn.Blocks {
		if b != nil && b != cfn.Entry {
			order = append(order, b)
		}
	}
	for bi, b := range order {
		name := b.Name
		if name == "" {
			name = fmt.Sprintf("block%d", bi)
		}
		idx := len(fl.rfn.Blocks)
		fl.rfn.Blocks = append(fl.rfn.Blocks, &Block{Name: name})
		fl.coreBlk[b] = idx
	}
	for _, b := range order {
		blk := fl.rfn.Blocks[fl.coreBlk[b]]
		fl.cur = blk
		for _, in := range b.Instrs {
			if in == nil || in.Op == core.OpPhi {
				continue
			}
			if err := fl.lowerInstr(b, in); err != nil {
				return err
			}
		}
		fl.cur = blk
	}
	return nil
}

func (fl *fnLowerer) constIndex(c Const) (uint8, error) {
	k := constKey{kind: c.Kind, int: c.Int, symbol: c.Symbol, addend: c.Addend}
	if idx, ok := fl.cpool[k]; ok {
		return idx, nil
	}
	if len(fl.rfn.Consts) >= MaxConsts {
		return 0, fmt.Errorf("constant pool exceeds 8-bit limit %d", MaxConsts)
	}
	idx := uint8(len(fl.rfn.Consts))
	fl.rfn.Consts = append(fl.rfn.Consts, c)
	fl.cpool[k] = idx
	return idx, nil
}

func (fl *fnLowerer) ldc(dst int, c Const) error {
	idx, err := fl.constIndex(c)
	if err != nil {
		return err
	}
	fl.cur.Instrs = append(fl.cur.Instrs, &Instr{Op: OpLdc, Args: []uint8{uint8(dst), idx}, Target: -1})
	return nil
}

func constIntForValue(v *core.Value) (uint64, error) {
	if v.Kind == core.VConstNull {
		return 0, nil
	}
	if v.Kind != core.VConstInt {
		return 0, fmt.Errorf("expected integer constant, got %s", v)
	}
	if v.Type != nil && v.Type.IsInt() {
		if err := validateScalarType("constant", v.Type); err != nil {
			return 0, err
		}
		return normBits(uint64(v.Int), v.Type.Bits, v.Type.Signed), nil
	}
	return uint64(v.Int), nil
}

func (fl *fnLowerer) loadValueTo(dst int, v *core.Value) error {
	if v == nil {
		return fmt.Errorf("nil value")
	}
	switch v.Kind {
	case core.VReg, core.VParam:
		src, ok := fl.slots[v]
		if !ok {
			return fmt.Errorf("value %s has no slot", v)
		}
		if src != dst {
			fl.cur.Instrs = append(fl.cur.Instrs, &Instr{Op: OpMov, Args: []uint8{uint8(dst), uint8(src)}, Target: -1})
		}
		return nil
	case core.VConstInt, core.VConstNull:
		raw, err := constIntForValue(v)
		if err != nil {
			return err
		}
		return fl.ldc(dst, Const{Kind: ConstInt, Int: raw})
	case core.VGlobal:
		if v.Global == nil {
			return fmt.Errorf("global address has nil symbol")
		}
		return fl.ldc(dst, Const{Kind: ConstAddr, Symbol: v.Global.Name, Addend: v.Offset})
	case core.VConstFloat:
		return fmt.Errorf("floating-point values are not supported by RIR8/V2 lowering yet")
	case core.VFunc:
		return fmt.Errorf("function addresses are not supported by RIR8/V2 lowering yet")
	}
	return fmt.Errorf("unsupported value kind %d", v.Kind)
}

func (fl *fnLowerer) opSlot(v *core.Value, temp int) (int, error) {
	if v == nil {
		return 0, fmt.Errorf("nil operand")
	}
	if v.Kind == core.VReg || v.Kind == core.VParam {
		s, ok := fl.slots[v]
		if !ok {
			return 0, fmt.Errorf("value %s has no slot", v)
		}
		return s, nil
	}
	if err := fl.loadValueTo(temp, v); err != nil {
		return 0, err
	}
	return temp, nil
}

func (fl *fnLowerer) lowerInstr(b *core.Block, in *core.Instr) error {
	switch in.Op {
	case core.OpAdd, core.OpSub, core.OpMul, core.OpUDiv, core.OpSDiv,
		core.OpURem, core.OpSRem, core.OpAnd, core.OpOr, core.OpXor,
		core.OpShl, core.OpLShr, core.OpAShr:
		return fl.lowerBinary(in)
	case core.OpICmp:
		return fl.lowerICmp(in)
	case core.OpSelect:
		return fl.lowerSelect(in)
	case core.OpTrunc, core.OpZExt, core.OpSExt, core.OpPtrToInt, core.OpIntToPtr, core.OpBitCast:
		return fl.lowerCast(in)
	case core.OpAlloca:
		dst, ok := fl.slots[in.Result]
		if !ok {
			return fmt.Errorf("alloca result has no slot")
		}
		off := fl.alloca[in.Result]
		if off <= 255 {
			fl.emit(OpLda, uint8(dst), uint8(off))
		} else {
			fl.emit(OpLda16, uint8(dst), uint8(off), uint8(off>>8))
		}
		return nil
	case core.OpLoad:
		return fl.lowerLoad(in)
	case core.OpStore:
		return fl.lowerStore(in)
	case core.OpGEP:
		return fl.lowerGEP(in)
	case core.OpCall:
		return fl.lowerCall(in)
	case core.OpBr:
		if in.Target == nil {
			return fmt.Errorf("br without target")
		}
		if err := fl.emitEdgeCopies(b, in.Target); err != nil {
			return err
		}
		fl.cur.Instrs = append(fl.cur.Instrs, &Instr{Op: OpJmp, Target: fl.coreBlk[in.Target]})
		return nil
	case core.OpCondBr:
		return fl.lowerCondBr(b, in)
	case core.OpSwitch:
		return fl.lowerSwitch(b, in)
	case core.OpRet:
		if len(in.Args) == 0 {
			fl.emit(OpRetv)
			return nil
		}
		s, err := fl.opSlot(in.Args[0], 253)
		if err != nil {
			return err
		}
		fl.emit(OpRet, uint8(s))
		return nil
	case core.OpUnreachable:
		fl.emit(OpTrap)
		return nil
	case core.OpFAdd, core.OpFSub, core.OpFMul, core.OpFDiv, core.OpFCmp,
		core.OpSIToFP, core.OpUIToFP, core.OpFPToSI, core.OpFPToUI,
		core.OpFPExt, core.OpFPTrunc:
		return fmt.Errorf("floating-point op %s is not supported by RIR8/V2 lowering yet", in.Op)
	case core.OpVaStart:
		return fmt.Errorf("variadic argument access is not supported by RIR8/V2 lowering yet")
	case core.OpInlineAsm:
		return fmt.Errorf("inline assembly is not supported by RIR8/V2 lowering yet")
	}
	return fmt.Errorf("unsupported core op %s", in.Op)
}

func (fl *fnLowerer) lowerBinary(in *core.Instr) error {
	dst, ok := fl.slots[in.Result]
	if !ok {
		return fmt.Errorf("binary result has no slot")
	}
	a, err := fl.opSlot(in.Args[0], 253)
	if err != nil {
		return err
	}
	bb, err := fl.opSlot(in.Args[1], 254)
	if err != nil {
		return err
	}
	var op Op
	switch in.Op {
	case core.OpAdd:
		op = OpAdd
	case core.OpSub:
		op = OpSub
	case core.OpMul:
		op = OpMul
	case core.OpUDiv:
		op = OpUDiv
	case core.OpSDiv:
		op = OpSDiv
	case core.OpURem:
		op = OpURem
	case core.OpSRem:
		op = OpSRem
	case core.OpAnd:
		op = OpAnd
	case core.OpOr:
		op = OpOr
	case core.OpXor:
		op = OpXor
	case core.OpShl:
		op = OpShl
	case core.OpLShr:
		op = OpShr
	case core.OpAShr:
		op = OpSar
	}
	fl.emit(op, uint8(dst), uint8(a), uint8(bb))
	if in.Result.Type != nil && in.Result.Type.IsInt() && in.Result.Type.Bits < 64 {
		fl.emit(OpNorm, uint8(dst), uint8(dst), uint8(in.Result.Type.Bits), boolByte(in.Result.Type.Signed))
	}
	return nil
}

func boolByte(b bool) uint8 {
	if b {
		return 1
	}
	return 0
}

func (fl *fnLowerer) lowerICmp(in *core.Instr) error {
	if in.Pred > core.CmpUge {
		return fmt.Errorf("floating-point compare is not supported by RIR8/V2 lowering yet")
	}
	dst, ok := fl.slots[in.Result]
	if !ok {
		return fmt.Errorf("icmp result has no slot")
	}
	a, err := fl.opSlot(in.Args[0], 253)
	if err != nil {
		return err
	}
	bb, err := fl.opSlot(in.Args[1], 254)
	if err != nil {
		return err
	}
	fl.cur.Instrs = append(fl.cur.Instrs, &Instr{
		Op: OpCmp, Args: []uint8{uint8(dst), uint8(a), uint8(bb)}, Cond: Cond(in.Pred), Target: -1,
	})
	return nil
}

func (fl *fnLowerer) lowerSelect(in *core.Instr) error {
	dst, ok := fl.slots[in.Result]
	if !ok {
		return fmt.Errorf("select result has no slot")
	}
	cond, err := fl.opSlot(in.Args[0], 255)
	if err != nil {
		return err
	}
	tv, err := fl.opSlot(in.Args[1], 254)
	if err != nil {
		return err
	}
	fv, err := fl.opSlot(in.Args[2], 253)
	if err != nil {
		return err
	}
	fl.emit(OpSelect, uint8(dst), uint8(cond), uint8(tv), uint8(fv))
	return nil
}

func (fl *fnLowerer) lowerCast(in *core.Instr) error {
	dst, ok := fl.slots[in.Result]
	if !ok {
		return fmt.Errorf("cast result has no slot")
	}
	srcVal := in.Args[0]
	if srcVal == nil || srcVal.Type == nil {
		return fmt.Errorf("cast source has no type")
	}
	if srcVal.Type.IsFloat() || (in.Result.Type != nil && in.Result.Type.IsFloat()) {
		return fmt.Errorf("floating-point cast is not supported by RIR8/V2 lowering yet")
	}
	s, err := fl.opSlot(srcVal, 253)
	if err != nil {
		return err
	}
	switch in.Op {
	case core.OpTrunc:
		t := in.Result.Type
		if t == nil || !t.IsInt() {
			return fmt.Errorf("trunc destination must be an integer")
		}
		fl.emit(OpNorm, uint8(dst), uint8(s), uint8(t.Bits), boolByte(t.Signed))
	case core.OpZExt, core.OpSExt:
		t := srcVal.Type
		if t == nil || !t.IsInt() {
			return fmt.Errorf("extend source must be an integer")
		}
		signed := in.Op == core.OpSExt
		fl.emit(OpNorm, uint8(dst), uint8(s), uint8(t.Bits), boolByte(signed))
	case core.OpPtrToInt:
		t := in.Result.Type
		if t == nil || !t.IsInt() {
			return fmt.Errorf("ptrtoint destination must be an integer")
		}
		if t.Bits >= 64 {
			fl.loadValueTo(dst, srcVal)
		} else {
			fl.emit(OpNorm, uint8(dst), uint8(s), uint8(t.Bits), boolByte(t.Signed))
		}
	case core.OpIntToPtr:
		t := srcVal.Type
		if t != nil && t.IsInt() && t.Bits < 64 {
			fl.emit(OpNorm, uint8(dst), uint8(s), uint8(t.Bits), boolByte(t.Signed))
		} else {
			fl.loadValueTo(dst, srcVal)
		}
	case core.OpBitCast:
		t := in.Result.Type
		if t == nil {
			return fmt.Errorf("bitcast result has no type")
		}
		if t.IsPtr() || t.Bits >= 64 {
			fl.loadValueTo(dst, srcVal)
		} else if t.IsInt() {
			fl.emit(OpNorm, uint8(dst), uint8(s), uint8(t.Bits), boolByte(t.Signed))
		} else {
			return fmt.Errorf("bitcast result type %s is not supported", t)
		}
	}
	return nil
}

func memAccessInfo(t *core.Type) (bits int, signed bool, err error) {
	if t == nil {
		return 0, false, fmt.Errorf("nil memory type")
	}
	if t.IsPtr() {
		return 64, false, nil
	}
	if t.IsFloat() {
		return 0, false, fmt.Errorf("floating-point memory access is not supported by RIR8/V2 yet")
	}
	if !t.IsInt() {
		return 0, false, fmt.Errorf("aggregate memory access type %s is not supported", t)
	}
	switch {
	case t.Bits <= 8:
		return 8, t.Signed, nil
	case t.Bits <= 16:
		return 16, t.Signed, nil
	case t.Bits <= 32:
		return 32, t.Signed, nil
	case t.Bits <= 64:
		return 64, t.Signed, nil
	}
	return 0, false, fmt.Errorf("memory width %d is not supported", t.Bits)
}

func (fl *fnLowerer) lowerLoad(in *core.Instr) error {
	dst, ok := fl.slots[in.Result]
	if !ok {
		return fmt.Errorf("load result has no slot")
	}
	bits, signed, err := memAccessInfo(in.Result.Type)
	if err != nil {
		return err
	}
	addr, err := fl.opSlot(in.Args[0], 253)
	if err != nil {
		return err
	}
	var op Op
	switch bits {
	case 8:
		if signed {
			op = OpLd8S
		} else {
			op = OpLd8U
		}
	case 16:
		if signed {
			op = OpLd16S
		} else {
			op = OpLd16U
		}
	case 32:
		if signed {
			op = OpLd32S
		} else {
			op = OpLd32U
		}
	default:
		op = OpLd64
	}
	fl.emit(op, uint8(dst), uint8(addr))
	return nil
}

func (fl *fnLowerer) lowerStore(in *core.Instr) error {
	if len(in.Args) != 2 || in.Args[1] == nil || in.Args[1].Type == nil {
		return fmt.Errorf("store needs address and typed value")
	}
	bits, _, err := memAccessInfo(in.Args[1].Type)
	if err != nil {
		return err
	}
	addr, err := fl.opSlot(in.Args[0], 253)
	if err != nil {
		return err
	}
	val, err := fl.opSlot(in.Args[1], 254)
	if err != nil {
		return err
	}
	var op Op
	switch bits {
	case 8:
		op = OpSt8
	case 16:
		op = OpSt16
	case 32:
		op = OpSt32
	default:
		op = OpSt64
	}
	fl.emit(op, uint8(addr), uint8(val))
	return nil
}

func (fl *fnLowerer) lowerGEP(in *core.Instr) error {
	dst, ok := fl.slots[in.Result]
	if !ok {
		return fmt.Errorf("gep result has no slot")
	}
	base := in.Args[0]
	if base == nil || base.Type == nil || !base.Type.IsPtr() || base.Type.Elem == nil {
		return fmt.Errorf("gep base is not a pointer")
	}
	// Enter the base pointer directly into dst.
	baseSlot, err := fl.opSlot(base, 253)
	if err != nil {
		return err
	}
	if baseSlot != dst {
		fl.emit(OpMov, uint8(dst), uint8(baseSlot))
	}
	flushConst := func(off int64) error {
		if off == 0 {
			return nil
		}
		if err := fl.ldc(253, Const{Kind: ConstInt, Int: uint64(off)}); err != nil {
			return err
		}
		fl.emit(OpAdd, uint8(dst), uint8(dst), 253)
		return nil
	}
	curType := base.Type.Elem
	constOff := int64(0)
	for i, idx := range in.Args[1:] {
		if idx == nil || idx.Type == nil || !idx.Type.IsInt() {
			return fmt.Errorf("gep index %d is not an integer", i)
		}
		var scale int64
		if i == 0 {
			sz, err := fl.ti.SizeOf(curType)
			if err != nil {
				return err
			}
			scale = sz
		} else {
			switch curType.Kind {
			case core.ArrayKind:
				sz, err := fl.ti.SizeOf(curType.Elem)
				if err != nil {
					return err
				}
				scale = sz
				curType = curType.Elem
			case core.StructKind:
				if idx.Kind != core.VConstInt {
					return fmt.Errorf("gep struct index %d is not constant", i)
				}
				off, ft, err := fl.ti.FieldOffset(curType, int(idx.Int))
				if err != nil {
					return err
				}
				constOff += off
				curType = ft
				continue
			default:
				return fmt.Errorf("gep cannot index into %s", curType)
			}
		}
		if idx.Kind == core.VConstInt {
			raw, err := constIntForValue(idx)
			if err != nil {
				return err
			}
			constOff += int64(raw) * scale
			continue
		}
		if err := flushConst(constOff); err != nil {
			return err
		}
		constOff = 0
		idxSlot, err := fl.opSlot(idx, 254)
		if err != nil {
			return err
		}
		if scale != 1 {
			if err := fl.ldc(253, Const{Kind: ConstInt, Int: uint64(scale)}); err != nil {
				return err
			}
			fl.emit(OpMul, 253, uint8(idxSlot), 253)
			fl.emit(OpAdd, uint8(dst), uint8(dst), 253)
		} else {
			fl.emit(OpAdd, uint8(dst), uint8(dst), uint8(idxSlot))
		}
	}
	return flushConst(constOff)
}

func (fl *fnLowerer) lowerCall(in *core.Instr) error {
	if in.Indirect != nil || in.Callee == nil {
		return fmt.Errorf("indirect calls are not supported by RIR8/V2 lowering yet")
	}
	if in.Callee.Type != nil && in.Callee.Type.Variadic {
		return fmt.Errorf("variadic calls are not supported by RIR8/V2 lowering yet")
	}
	fi, ok := fl.fidx[in.Callee]
	if !ok {
		return fmt.Errorf("call target @%s not in module", in.Callee.Name)
	}
	callee := fl.out.Functions[fi]
	if len(in.Args) != callee.ParamCount {
		return fmt.Errorf("call @%s: got %d args, want %d", in.Callee.Name, len(in.Args), callee.ParamCount)
	}
	if callee.ParamCount > MaxCallArgs {
		return fmt.Errorf("call @%s: %d args exceed staging limit %d", in.Callee.Name, callee.ParamCount, MaxCallArgs)
	}
	for i, a := range in.Args {
		if err := fl.loadValueTo(StagingBase+i, a); err != nil {
			return fmt.Errorf("call @%s arg %d: %w", in.Callee.Name, i, err)
		}
	}
	dst := NoDstSlot
	if in.Result != nil {
		s, ok := fl.slots[in.Result]
		if !ok {
			return fmt.Errorf("call result has no slot")
		}
		dst = s
	}
	fl.emit(OpCall, uint8(fi), uint8(StagingBase), uint8(dst))
	return nil
}

type pendingCopy struct {
	dst   int
	slot  int // >=0 when source is a VM slot
	value *core.Value
}

func (fl *fnLowerer) emitEdgeCopies(fromCore, toCore *core.Block) error {
	if toCore == nil {
		return fmt.Errorf("edge has nil target block")
	}
	var pending []pendingCopy
	for _, in := range toCore.Instrs {
		if in == nil || in.Op != core.OpPhi {
			break
		}
		dst, ok := fl.slots[in.Result]
		if !ok {
			return fmt.Errorf("phi result %s has no slot", in.Result)
		}
		var val *core.Value
		found := false
		for _, inc := range in.Incoming {
			if inc.Block == fromCore {
				val = inc.Value
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("phi %s has no incoming edge from block %s", in.Result, fromCore.Name)
		}
		pc := pendingCopy{dst: dst, value: val}
		if val != nil && (val.Kind == core.VReg || val.Kind == core.VParam) {
			s, ok := fl.slots[val]
			if !ok {
				return fmt.Errorf("phi incoming %s has no slot", val)
			}
			pc.slot = s
		} else {
			pc.slot = -1
		}
		pending = append(pending, pc)
	}
	for len(pending) > 0 {
		progress := false
		for i := 0; i < len(pending); i++ {
			m := pending[i]
			used := false
			for j, other := range pending {
				if j != i && other.slot >= 0 && other.slot == m.dst {
					used = true
					break
				}
			}
			if used {
				continue
			}
			if m.slot >= 0 {
				if m.slot != m.dst {
					fl.emit(OpMov, uint8(m.dst), uint8(m.slot))
				}
			} else {
				if err := fl.loadValueTo(m.dst, m.value); err != nil {
					return err
				}
			}
			pending = append(pending[:i], pending[i+1:]...)
			progress = true
			i--
		}
		if !progress {
			// Break a permutation cycle with the reserved scratch slot.
			m := pending[0]
			fl.emit(OpMov, ScratchSlot, uint8(m.dst))
			for i := range pending {
				if pending[i].slot == m.dst {
					pending[i].slot = ScratchSlot
				}
			}
		}
	}
	return nil
}

func (fl *fnLowerer) newEdgeBlock(name string, fromCore, toCore *core.Block) (int, error) {
	idx := fl.newBlock(name)
	saved := fl.cur
	fl.cur = fl.rfn.Blocks[idx]
	err := fl.emitEdgeCopies(fromCore, toCore)
	fl.cur = saved
	if err != nil {
		return 0, err
	}
	return idx, nil
}

func (fl *fnLowerer) lowerCondBr(b *core.Block, in *core.Instr) error {
	if len(in.Args) != 1 || in.True == nil || in.False == nil {
		return fmt.Errorf("malformed condbr")
	}
	cond, err := fl.opSlot(in.Args[0], 253)
	if err != nil {
		return err
	}
	trueIdx, falseIdx := fl.coreBlk[in.True], fl.coreBlk[in.False]
	if in.True == in.False {
		if err := fl.emitEdgeCopies(b, in.True); err != nil {
			return err
		}
		fl.cur.Instrs = append(fl.cur.Instrs, &Instr{Op: OpJmp, Target: trueIdx})
		return nil
	}
	fl.seq++
	edgeIdx, err := fl.newEdgeBlock(fmt.Sprintf("%s_true_edge_%d", fl.cur.Name, fl.seq), b, in.True)
	if err != nil {
		return err
	}
	fl.cur.Instrs = append(fl.cur.Instrs, &Instr{Op: OpJnz, Args: []uint8{uint8(cond)}, Target: edgeIdx})
	if err := fl.emitEdgeCopies(b, in.False); err != nil {
		return err
	}
	fl.cur.Instrs = append(fl.cur.Instrs, &Instr{Op: OpJmp, Target: falseIdx})
	fl.rfn.Blocks[edgeIdx].Instrs = append(fl.rfn.Blocks[edgeIdx].Instrs, &Instr{Op: OpJmp, Target: trueIdx})
	return nil
}

func (fl *fnLowerer) lowerSwitch(b *core.Block, in *core.Instr) error {
	if len(in.Args) != 1 || in.Args[0] == nil {
		return fmt.Errorf("malformed switch")
	}
	if in.Default == nil {
		return fmt.Errorf("switch without default target")
	}
	swType := in.Args[0].Type
	valSlot, err := fl.opSlot(in.Args[0], 253)
	if err != nil {
		return err
	}
	for ci, c := range in.Cases {
		if c.Dest == nil {
			return fmt.Errorf("switch case %d has nil target", ci)
		}
		raw := uint64(c.Value)
		if swType != nil && swType.IsInt() {
			raw = normBits(raw, swType.Bits, swType.Signed)
		}
		if err := fl.ldc(254, Const{Kind: ConstInt, Int: raw}); err != nil {
			return err
		}
		fl.cur.Instrs = append(fl.cur.Instrs, &Instr{
			Op: OpCmp, Args: []uint8{255, uint8(valSlot), 254}, Cond: CondEq, Target: -1,
		})
		fl.seq++
		edgeIdx, err := fl.newEdgeBlock(fmt.Sprintf("%s_case_edge_%d", fl.cur.Name, fl.seq), b, c.Dest)
		if err != nil {
			return err
		}
		fl.cur.Instrs = append(fl.cur.Instrs, &Instr{Op: OpJnz, Args: []uint8{255}, Target: edgeIdx})
		fl.rfn.Blocks[edgeIdx].Instrs = append(fl.rfn.Blocks[edgeIdx].Instrs, &Instr{Op: OpJmp, Target: fl.coreBlk[c.Dest]})
	}
	if err := fl.emitEdgeCopies(b, in.Default); err != nil {
		return err
	}
	fl.cur.Instrs = append(fl.cur.Instrs, &Instr{Op: OpJmp, Target: fl.coreBlk[in.Default]})
	return nil
}
