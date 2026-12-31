package core

import "fmt"

// Builder creates typed SSA instructions in one function. Builder methods do
// not panic; invalid construction is recorded in Err and/or rejected by
// Module.Verify.
type Builder struct {
	Fn    *Function
	Block *Block
	err   error
}

// NewBuilder returns a builder positioned at fn.Entry.
func NewBuilder(fn *Function) *Builder {
	return &Builder{Fn: fn, Block: fn.Entry}
}

// Err returns the first builder construction error, if any.
func (b *Builder) Err() error { return b.err }

func (b *Builder) fail(format string, args ...interface{}) {
	if b.err == nil {
		b.err = fmt.Errorf(format, args...)
	}
}

// SetBlock moves the insertion point.
func (b *Builder) SetBlock(block *Block) {
	b.Block = block
}

func (b *Builder) append(in *Instr) *Instr {
	if in == nil {
		b.fail("nil instruction")
		return nil
	}
	if b.Fn == nil || b.Block == nil {
		b.fail("builder has no function/block")
		return in
	}
	if in.Result != nil {
		in.Result.Owner = b.Fn
		in.Result.Def = in
		in.Result.Block = b.Block
	}
	if len(b.Block.Instrs) > 0 && b.Block.Instrs[len(b.Block.Instrs)-1].IsTerminator() {
		b.fail("block %s already has a terminator", b.Block.Name)
		return in
	}
	b.Block.Instrs = append(b.Block.Instrs, in)
	return in
}

func (b *Builder) result(typ *Type, name string) *Value {
	if b.Fn == nil {
		b.fail("builder has no function")
		return &Value{Type: typ, Name: name}
	}
	if name == "" {
		name = b.Fn.NewTempName()
	}
	return b.Fn.newResult(typ, name)
}

// Constants and global addresses.
func (b *Builder) ConstInt(v int64, typ *Type) *Value {
	if typ == nil || !typ.IsInt() {
		b.fail("integer constant needs an integer type")
	}
	if b.Fn == nil {
		return &Value{Kind: VConstInt, Int: v, Type: typ}
	}
	val := b.Fn.newValue(VConstInt, typ, "")
	val.Int = v
	return val
}

func (b *Builder) ConstBool(v bool) *Value {
	var n int64
	if v {
		n = 1
	}
	return b.ConstInt(n, I1)
}

func (b *Builder) ConstFloat(f float64, typ *Type) *Value {
	if typ == nil || !typ.IsFloat() {
		b.fail("float constant needs a float type")
	}
	if b.Fn == nil {
		return &Value{Kind: VConstFloat, Float: f, Type: typ}
	}
	val := b.Fn.newValue(VConstFloat, typ, "")
	val.Float = f
	return val
}

func (b *Builder) ConstNull(typ *Type) *Value {
	if typ == nil || !typ.IsPtr() {
		b.fail("null constant needs a pointer type")
	}
	if b.Fn == nil {
		return &Value{Kind: VConstNull, Type: typ}
	}
	val := b.Fn.newValue(VConstNull, typ, "")
	return val
}

func (b *Builder) GlobalAddr(g *Global) *Value {
	if g == nil {
		b.fail("nil global")
		return nil
	}
	if b.Fn == nil {
		return &Value{Kind: VGlobal, Type: PtrTo(g.Type), Global: g}
	}
	val := b.Fn.newValue(VGlobal, PtrTo(g.Type), "")
	val.Global = g
	return val
}

// FuncAddr returns a pointer-to-function value naming fn. It is usable as an
// operand, stored/loaded through function-pointer objects, or passed as the
// indirect callee of CallIndirect.
func (b *Builder) FuncAddr(fn *Function) *Value {
	if fn == nil || fn.Type == nil || fn.Type.Kind != FuncKind {
		b.fail("function address needs a function")
		return nil
	}
	typ := PtrTo(fn.Type)
	if b.Fn == nil {
		return &Value{Kind: VFunc, Type: typ, Func: fn}
	}
	val := b.Fn.newValue(VFunc, typ, "")
	val.Func = fn
	return val
}

// Binary operations. Both operands must have the same type; the result type
// equals the operand type.
func (b *Builder) binary(op Opcode, x, y *Value) *Value {
	if x == nil || y == nil {
		b.fail("%s has nil operand", op)
		return nil
	}
	typ := x.Type
	if typ == nil || typ.IsVoid() {
		b.fail("%s has void operand type", op)
	}
	in := &Instr{Op: op, Args: []*Value{x, y}}
	in.Result = b.result(typ, "")
	b.append(in)
	return in.Result
}

func (b *Builder) Add(x, y *Value) *Value  { return b.binary(OpAdd, x, y) }
func (b *Builder) Sub(x, y *Value) *Value  { return b.binary(OpSub, x, y) }
func (b *Builder) Mul(x, y *Value) *Value  { return b.binary(OpMul, x, y) }
func (b *Builder) UDiv(x, y *Value) *Value { return b.binary(OpUDiv, x, y) }
func (b *Builder) SDiv(x, y *Value) *Value { return b.binary(OpSDiv, x, y) }
func (b *Builder) URem(x, y *Value) *Value { return b.binary(OpURem, x, y) }
func (b *Builder) SRem(x, y *Value) *Value { return b.binary(OpSRem, x, y) }
func (b *Builder) Shl(x, y *Value) *Value  { return b.binary(OpShl, x, y) }
func (b *Builder) LShr(x, y *Value) *Value { return b.binary(OpLShr, x, y) }
func (b *Builder) AShr(x, y *Value) *Value { return b.binary(OpAShr, x, y) }
func (b *Builder) And(x, y *Value) *Value  { return b.binary(OpAnd, x, y) }
func (b *Builder) Or(x, y *Value) *Value   { return b.binary(OpOr, x, y) }
func (b *Builder) Xor(x, y *Value) *Value  { return b.binary(OpXor, x, y) }
func (b *Builder) FAdd(x, y *Value) *Value { return b.binary(OpFAdd, x, y) }
func (b *Builder) FSub(x, y *Value) *Value { return b.binary(OpFSub, x, y) }
func (b *Builder) FMul(x, y *Value) *Value { return b.binary(OpFMul, x, y) }
func (b *Builder) FDiv(x, y *Value) *Value { return b.binary(OpFDiv, x, y) }

func (b *Builder) cmp(op Opcode, pred CmpPred, x, y *Value, resultType *Type) *Value {
	if x == nil || y == nil {
		b.fail("%s has nil operand", op)
		return nil
	}
	in := &Instr{Op: op, Args: []*Value{x, y}, Pred: pred}
	in.Result = b.result(resultType, "")
	b.append(in)
	return in.Result
}

func (b *Builder) ICmp(pred CmpPred, x, y *Value) *Value {
	return b.cmp(OpICmp, pred, x, y, I1)
}

func (b *Builder) FCmp(pred CmpPred, x, y *Value) *Value {
	return b.cmp(OpFCmp, pred, x, y, I1)
}

// Conversions.
func (b *Builder) cast(op Opcode, v *Value, dst *Type) *Value {
	if v == nil {
		b.fail("%s has nil operand", op)
		return nil
	}
	if dst == nil {
		b.fail("%s has nil destination type", op)
		return nil
	}
	in := &Instr{Op: op, Args: []*Value{v}}
	in.Result = b.result(dst, "")
	b.append(in)
	return in.Result
}

func (b *Builder) Trunc(v *Value, dst *Type) *Value    { return b.cast(OpTrunc, v, dst) }
func (b *Builder) ZExt(v *Value, dst *Type) *Value     { return b.cast(OpZExt, v, dst) }
func (b *Builder) SExt(v *Value, dst *Type) *Value     { return b.cast(OpSExt, v, dst) }
func (b *Builder) PtrToInt(v *Value, dst *Type) *Value { return b.cast(OpPtrToInt, v, dst) }
func (b *Builder) IntToPtr(v *Value, dst *Type) *Value { return b.cast(OpIntToPtr, v, dst) }
func (b *Builder) BitCast(v *Value, dst *Type) *Value  { return b.cast(OpBitCast, v, dst) }
func (b *Builder) SIToFP(v *Value, dst *Type) *Value   { return b.cast(OpSIToFP, v, dst) }
func (b *Builder) UIToFP(v *Value, dst *Type) *Value   { return b.cast(OpUIToFP, v, dst) }
func (b *Builder) FPToSI(v *Value, dst *Type) *Value   { return b.cast(OpFPToSI, v, dst) }
func (b *Builder) FPToUI(v *Value, dst *Type) *Value   { return b.cast(OpFPToUI, v, dst) }
func (b *Builder) FPExt(v *Value, dst *Type) *Value    { return b.cast(OpFPExt, v, dst) }
func (b *Builder) FPTrunc(v *Value, dst *Type) *Value  { return b.cast(OpFPTrunc, v, dst) }

// Memory operations.
func (b *Builder) Alloca(allocType *Type, align int) *Value {
	if allocType == nil || allocType.IsVoid() || allocType.IsFunc() {
		b.fail("alloca needs a value type")
	}
	in := &Instr{Op: OpAlloca, AllocType: allocType, Align: align}
	in.Result = b.result(PtrTo(allocType), "")
	b.append(in)
	return in.Result
}

// VaStart yields the address of the first variadic argument slot in a
// variadic function. The front end stores this pointer into its va_list
// cursor; va_arg then loads 8-byte argument slots through it.
func (b *Builder) VaStart() *Value {
	in := &Instr{Op: OpVaStart}
	in.Result = b.result(PtrTo(I8), "")
	b.append(in)
	return in.Result
}

// InlineAsm appends an opaque inline assembly block. names and ptrs are
// parallel slices: for each name the back end binds references to that C
// variable to the storage addressed by the corresponding pointer value.
func (b *Builder) InlineAsm(text string, names []string, ptrs []*Value) *Instr {
	if len(names) != len(ptrs) {
		b.fail("inline asm needs one pointer per binding name")
		return &Instr{Op: OpInlineAsm}
	}
	for i, p := range ptrs {
		if p == nil || p.Type == nil || !p.Type.IsPtr() {
			b.fail("inline asm binding %q is not a pointer", names[i])
			return &Instr{Op: OpInlineAsm}
		}
	}
	in := &Instr{
		Op:       OpInlineAsm,
		Asm:      text,
		AsmNames: append([]string(nil), names...),
		Args:     append([]*Value(nil), ptrs...),
	}
	b.append(in)
	return in
}

// AllocaAt inserts an alloca at the beginning of block (before any existing
// terminator, so it dominates the whole function when block is the entry).
// Coregen uses this to hoist local objects to entry so goto/label control flow
// can jump past declarations without violating SSA dominance.
func (b *Builder) AllocaAt(block *Block, allocType *Type, align int) *Value {
	if block == nil {
		b.fail("alloca block is nil")
		return nil
	}
	if allocType == nil || allocType.IsVoid() || allocType.IsFunc() {
		b.fail("alloca needs a value type")
		return nil
	}
	in := &Instr{Op: OpAlloca, AllocType: allocType, Align: align}
	in.Result = b.result(PtrTo(allocType), "")
	if in.Result != nil {
		in.Result.Owner = b.Fn
		in.Result.Def = in
		in.Result.Block = block
	}
	if len(block.Instrs) > 0 && block.Instrs[len(block.Instrs)-1].IsTerminator() {
		term := block.Instrs[len(block.Instrs)-1]
		block.Instrs = append(block.Instrs[:len(block.Instrs)-1], in, term)
	} else {
		block.Instrs = append(block.Instrs, in)
	}
	return in.Result
}

func (b *Builder) Load(ptr *Value, align int, volatile bool) *Value {
	if ptr == nil || ptr.Type == nil || !ptr.Type.IsPtr() {
		b.fail("load needs a pointer operand")
		return nil
	}
	in := &Instr{Op: OpLoad, Args: []*Value{ptr}, Align: align, Volatile: volatile}
	in.Result = b.result(ptr.Type.Elem, "")
	b.append(in)
	return in.Result
}

func (b *Builder) Store(ptr, val *Value, align int, volatile bool) *Instr {
	if ptr == nil || val == nil {
		b.fail("store needs pointer and value")
		return nil
	}
	in := &Instr{Op: OpStore, Args: []*Value{ptr, val}, Align: align, Volatile: volatile}
	b.append(in)
	return in
}

func (b *Builder) GEP(base *Value, indices ...*Value) *Value {
	if base == nil || base.Type == nil {
		b.fail("gep has nil base")
		return nil
	}
	rt, err := GEPResultType(b.Fn.Module.Target, base.Type, indices)
	if err != nil {
		b.fail("%v", err)
		return nil
	}
	args := make([]*Value, 0, 1+len(indices))
	args = append(args, base)
	args = append(args, indices...)
	in := &Instr{Op: OpGEP, Args: args}
	in.Result = b.result(rt, "")
	b.append(in)
	return in.Result
}

// Phi creates a phi instruction; its result is in.Result. Use AddIncoming to
// populate incoming edges.
func (b *Builder) Phi(typ *Type) *Instr {
	if typ == nil || typ.IsVoid() {
		b.fail("phi needs a value type")
	}
	in := &Instr{Op: OpPhi}
	in.Result = b.result(typ, "")
	b.append(in)
	return in
}

// AddIncoming appends one incoming (block, value) edge to a phi.
func (b *Builder) AddIncoming(phi *Instr, block *Block, val *Value) {
	if phi == nil || phi.Op != OpPhi {
		b.fail("AddIncoming needs a phi instruction")
		return
	}
	phi.Incoming = append(phi.Incoming, PhiIncoming{Value: val, Block: block})
}

func (b *Builder) Select(cond, x, y *Value) *Value {
	if cond == nil || x == nil || y == nil {
		b.fail("select has nil operand")
		return nil
	}
	in := &Instr{Op: OpSelect, Args: []*Value{cond, x, y}}
	in.Result = b.result(x.Type, "")
	b.append(in)
	return in.Result
}

// Call emits a direct call. The result is nil for a void return.
func (b *Builder) Call(fn *Function, args ...*Value) *Value {
	if fn == nil || fn.Type == nil || fn.Type.Kind != FuncKind {
		b.fail("call needs a function")
		return nil
	}
	in := &Instr{Op: OpCall, Callee: fn, Args: append([]*Value(nil), args...)}
	if !fn.Type.Ret.IsVoid() {
		in.Result = b.result(fn.Type.Ret, "")
	}
	b.append(in)
	return in.Result
}

// CallIndirect emits a call through a function pointer.
func (b *Builder) CallIndirect(callee *Value, args ...*Value) *Value {
	if callee == nil || callee.Type == nil || !callee.Type.IsPtr() ||
		callee.Type.Elem == nil || callee.Type.Elem.Kind != FuncKind {
		b.fail("indirect call needs a function pointer")
		return nil
	}
	ft := callee.Type.Elem
	in := &Instr{Op: OpCall, Indirect: callee, Args: append([]*Value(nil), args...)}
	if !ft.Ret.IsVoid() {
		in.Result = b.result(ft.Ret, "")
	}
	b.append(in)
	return in.Result
}

// Terminators.
func (b *Builder) Br(target *Block) *Instr {
	return b.append(&Instr{Op: OpBr, Target: target})
}

func (b *Builder) CondBr(cond *Value, trueBlock, falseBlock *Block) *Instr {
	return b.append(&Instr{Op: OpCondBr, Args: []*Value{cond}, True: trueBlock, False: falseBlock})
}

func (b *Builder) Switch(x *Value, def *Block, cases ...SwitchCase) *Instr {
	return b.append(&Instr{Op: OpSwitch, Args: []*Value{x}, Default: def, Cases: append([]SwitchCase(nil), cases...)})
}

func (b *Builder) Ret(val *Value) *Instr {
	in := &Instr{Op: OpRet}
	if val != nil {
		in.Args = []*Value{val}
	}
	return b.append(in)
}

func (b *Builder) Unreachable() *Instr {
	return b.append(&Instr{Op: OpUnreachable})
}
