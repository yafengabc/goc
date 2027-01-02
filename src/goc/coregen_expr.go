package compiler

import (
	"fmt"

	"goc/common"
	"goc/core"
	"goc/frontend"
)

func decayType(t *frontend.Type) *frontend.Type {
	if t == nil {
		return nil
	}
	if t.Kind == frontend.KArr {
		return frontend.PtrType(t.Elem)
	}
	if t.Kind == frontend.KFunc {
		return frontend.PtrType(t)
	}
	return t
}

func integerPromote(t *frontend.Type) *frontend.Type {
	if t == nil {
		return nil
	}
	if t.Kind == frontend.KBool || (t.Kind == frontend.KInt && t.Width < 4) {
		return frontend.IntType()
	}
	return t
}

func isFrontendFloat(t *frontend.Type) bool {
	return t != nil && (t.Kind == frontend.KFloat || t.Kind == frontend.KDouble || t.Kind == frontend.KLongDouble)
}

// commonFrontendArith implements the usual arithmetic conversions for the
// scalar types coregen supports: any float operand makes the result float,
// with double dominating float; integer-only operands use integer promotion.
func commonFrontendArith(a, b *frontend.Type) (*frontend.Type, error) {
	a, b = decayType(a), decayType(b)
	if a == nil || b == nil || !a.IsArith() || !b.IsArith() {
		return nil, fmt.Errorf("arithmetic needs arithmetic operands")
	}
	if isFrontendFloat(a) || isFrontendFloat(b) {
		if a.Kind == frontend.KLongDouble || b.Kind == frontend.KLongDouble {
			// On Windows/MSVC this lowers to F64; on Linux convertType reports
			// that x87 long double is not implemented yet.
			return frontend.LongDoubleType(), nil
		}
		if a.Kind == frontend.KDouble || b.Kind == frontend.KDouble {
			return frontend.DoubleType(), nil
		}
		return frontend.FloatType(), nil
	}
	return commonFrontendInt(a, b)
}

func commonFrontendInt(a, b *frontend.Type) (*frontend.Type, error) {
	a = integerPromote(decayType(a))
	b = integerPromote(decayType(b))
	if a == nil || b == nil || a.Kind != frontend.KInt || b.Kind != frontend.KInt {
		return nil, fmt.Errorf("arithmetic needs integer operands")
	}
	w := a.Width
	if b.Width > w {
		w = b.Width
	}
	signed := a.Signed && b.Signed
	if a.Width == w && b.Width == w {
		signed = a.Signed && b.Signed
	} else if a.Width == w {
		signed = a.Signed
	} else {
		signed = b.Signed
	}
	return &frontend.Type{Kind: frontend.KInt, Width: w, Signed: signed}, nil
}

func (fg *funcGen) typeOf(e frontend.Expr) (*frontend.Type, error) {
	switch x := e.(type) {
	case *frontend.NumLit:
		return numLitType(x), nil
	case *frontend.StrLit:
		if x.Wide {
			return frontend.PtrType(frontend.WCharType()), nil
		}
		return frontend.PtrType(frontend.CharType()), nil
	case *frontend.Ident:
		if v := fg.lookupVar(x.Name); v != nil {
			return v.typ, nil
		}
		if t, ok := fg.cg.globalTyp[x.Name]; ok {
			return t, nil
		}
		if fd := fg.cg.funcDeclFor(x.Name); fd != nil {
			return frontend.PtrType(funcDeclFrontendType(fd)), nil
		}
		if _, ok := frontend.EnumConsts[x.Name]; ok {
			return frontend.IntType(), nil
		}
		return nil, fmt.Errorf("unknown identifier %q", x.Name)
	case *frontend.Unary:
		t, err := fg.typeOf(x.E)
		if err != nil {
			return nil, err
		}
		switch x.Op {
		case "&":
			return frontend.PtrType(t), nil
		case "*":
			d := decayType(t)
			if d == nil || d.Kind != frontend.KPtr || d.Elem == nil {
				return nil, fmt.Errorf("cannot dereference non-pointer")
			}
			return d.Elem, nil
		case "!":
			return frontend.IntType(), nil
		case "+", "-", "~":
			return integerPromote(decayType(t)), nil
		}
		return nil, fmt.Errorf("unsupported unary operator %q", x.Op)
	case *frontend.Binary:
		lt, err := fg.typeOf(x.L)
		if err != nil {
			return nil, err
		}
		rt, err := fg.typeOf(x.R)
		if err != nil {
			return nil, err
		}
		switch x.Op {
		case "==", "!=", "<", ">", "<=", ">=", "&&", "||":
			return frontend.IntType(), nil
		}
		if frontend.IsBig(decayType(lt)) || frontend.IsBig(decayType(rt)) {
			return frontend.BigArithResult(x.Op, decayType(lt), decayType(rt)), nil
		}
		switch x.Op {
		case "+", "-":
			ld, rd := decayType(lt), decayType(rt)
			if ld.Kind == frontend.KPtr && rd.Kind == frontend.KInt {
				return ld, nil
			}
			if ld.Kind == frontend.KInt && rd.Kind == frontend.KPtr && x.Op == "+" {
				return rd, nil
			}
			if ld.Kind == frontend.KPtr && rd.Kind == frontend.KPtr && x.Op == "-" {
				return &frontend.Type{Kind: frontend.KInt, Width: 8, Signed: true}, nil
			}
			return commonFrontendArith(ld, rd)
		case "*", "/":
			return commonFrontendArith(lt, rt)
		case "<<", ">>":
			// The shift result type comes from the promoted left operand
			// only; the right operand does not take part in the usual
			// arithmetic conversions.
			return integerPromote(decayType(lt)), nil
		case "%", "&", "|", "^":
			return commonFrontendInt(decayType(lt), decayType(rt))
		}
		return nil, fmt.Errorf("unsupported binary operator %q", x.Op)
	case *frontend.AssignExpr:
		return fg.typeOf(x.Lhs)
	case *frontend.AssignStmt:
		return fg.typeOf(x.Lhs)
	case *frontend.CommaExpr:
		return fg.typeOf(x.Right)
	case *frontend.CondExpr:
		tt, err := fg.typeOf(x.Then)
		if err != nil {
			return nil, err
		}
		et, err := fg.typeOf(x.Else)
		if err != nil {
			return nil, err
		}
		if decayType(tt).Kind == frontend.KPtr || decayType(et).Kind == frontend.KPtr {
			return decayType(tt), nil
		}
		return commonFrontendArith(tt, et)
	case *frontend.CastExpr:
		return x.Typ, nil
	case *frontend.Call:
		if v := fg.lookupVar(x.Name); v != nil {
			if ft := frontend.FuncTypeOf(v.typ); ft != nil {
				return ft.Ret, nil
			}
			return nil, fmt.Errorf("called object %q is not a function pointer", x.Name)
		}
		if t, ok := fg.cg.globalTyp[x.Name]; ok {
			if ft := frontend.FuncTypeOf(t); ft != nil {
				return ft.Ret, nil
			}
			return nil, fmt.Errorf("called object %q is not a function pointer", x.Name)
		}
		switch x.Name {
		case "va_start", "va_end", "va_copy":
			return frontend.IntType(), nil
		}
		return fg.lookupFuncReturnType(x.Name)
	case *frontend.IndirectCall:
		if x.UFCS != nil {
			return fg.lookupFuncReturnType(x.UFCS.Name)
		}
		t, err := fg.typeOf(x.Fn)
		if err != nil {
			return nil, err
		}
		ft := decayType(t)
		if ft.Kind != frontend.KPtr || ft.Elem == nil || ft.Elem.Kind != frontend.KFunc {
			return nil, fmt.Errorf("indirect call target is not a function pointer")
		}
		return ft.Elem.Ret, nil
	case *frontend.Index:
		bt, err := fg.typeOf(x.Base)
		if err != nil {
			return nil, err
		}
		bt = decayType(bt)
		if bt.Kind != frontend.KPtr || bt.Elem == nil {
			return nil, fmt.Errorf("subscripted value is not an array or pointer")
		}
		return bt.Elem, nil
	case *frontend.MemberExpr:
		bt, err := fg.typeOf(x.Base)
		if err != nil {
			return nil, err
		}
		bt = decayType(bt)
		if x.Arrow {
			if bt.Kind != frontend.KPtr || bt.Elem == nil {
				return nil, fmt.Errorf("'->' base is not a pointer")
			}
			bt = bt.Elem
		}
		if bt.Kind != frontend.KStruct && bt.Kind != frontend.KUnion {
			return nil, fmt.Errorf("member access on non-struct/union type")
		}
		idx := frontend.MemberIndex(bt, x.Name)
		if idx < 0 {
			return nil, fmt.Errorf("struct has no member %q", x.Name)
		}
		return bt.Members[idx].Type, nil
	case *frontend.IncDecExpr:
		return fg.typeOf(x.E)
	case *frontend.SizeofExpr:
		return &frontend.Type{Kind: frontend.KInt, Width: 8, Signed: false}, nil
	case *frontend.GenericExpr:
		return fg.typeOf(x.Chosen)
	case *frontend.CompoundLit:
		return x.Typ, nil
	case *frontend.TmpLoad:
		return x.Typ, nil
	case *frontend.VaArgExpr:
		return x.Typ, nil
	}
	return nil, fmt.Errorf("unsupported expression %T", e)
}

func numLitType(x *frontend.NumLit) *frontend.Type {
	if x.IsLongDouble {
		return frontend.LongDoubleType()
	}
	if x.IsFloat || x.Kind == frontend.TDouble {
		if x.IsFloat {
			return frontend.FloatType()
		}
		return frontend.DoubleType()
	}
	if x.BigWords != nil {
		return &frontend.Type{Kind: frontend.KBitInt, Bits: x.BigBits, Signed: x.BigSigned}
	}
	w := 4
	if x.Long || x.LongLong || x.Val > 0x7fffffff || x.Val < -0x80000000 {
		w = 8
	}
	return &frontend.Type{Kind: frontend.KInt, Width: w, Signed: !x.Unsig}
}

func (fg *funcGen) lookupFuncReturnType(name string) (*frontend.Type, error) {
	for _, fd := range fg.cg.prog.Funcs {
		if fd != nil && fd.Name == name && fd.Body != nil {
			return fd.Ret, nil
		}
	}
	if p, ok := fg.cg.cfgPrototype(name); ok {
		return p.Ret, nil
	}
	return nil, fmt.Errorf("call to undefined function %q", name)
}

func (cg *coreGen) cfgPrototype(name string) (*frontend.FuncDecl, bool) {
	if p, ok := cg.protos[name]; ok {
		return p, true
	}
	return nil, false
}

func (cg *coreGen) funcDeclFor(name string) *frontend.FuncDecl {
	for _, fd := range cg.prog.Funcs {
		if fd != nil && fd.Name == name && fd.Body != nil {
			return fd
		}
	}
	if p, ok := cg.protos[name]; ok {
		return p
	}
	return nil
}

func funcDeclFrontendType(fd *frontend.FuncDecl) *frontend.Type {
	ft := frontend.FuncType(fd.Ret, fd.ParamTypes)
	ft.Variadic = fd.Variadic
	return ft
}

func (fg *funcGen) constZero(ct *core.Type) (*core.Value, error) {
	switch {
	case ct == nil:
		return nil, fmt.Errorf("nil zero type")
	case ct.IsInt():
		return fg.b.ConstInt(0, ct), nil
	case ct.IsPtr():
		return fg.b.ConstNull(ct), nil
	case ct.IsFloat():
		return fg.b.ConstFloat(0, ct), nil
	default:
		return nil, fmt.Errorf("no zero constant for type %s in M1", ct)
	}
}

func (fg *funcGen) convertValue(v *core.Value, dst *core.Type) (*core.Value, error) {
	if v == nil || dst == nil {
		return nil, fmt.Errorf("nil conversion operand")
	}
	if v.Type.Equal(dst) {
		return v, nil
	}
	if v.Type == nil {
		return nil, fmt.Errorf("value %s has no type", v)
	}
	if dst.IsInt() && dst.Bits == 1 && (v.Type.IsInt() || v.Type.IsPtr() || v.Type.IsFloat()) {
		return fg.toBool(v)
	}
	if v.Type.IsInt() && dst.IsInt() {
		if dst.Bits < v.Type.Bits {
			return fg.b.Trunc(v, dst), nil
		}
		if dst.Bits > v.Type.Bits {
			if v.Type.Signed {
				return fg.b.SExt(v, dst), nil
			}
			return fg.b.ZExt(v, dst), nil
		}
		return fg.b.BitCast(v, dst), nil
	}
	if v.Type.IsInt() && dst.IsFloat() {
		if v.Type.Signed {
			return fg.b.SIToFP(v, dst), nil
		}
		return fg.b.UIToFP(v, dst), nil
	}
	if v.Type.IsFloat() && dst.IsInt() {
		if dst.Signed {
			return fg.b.FPToSI(v, dst), nil
		}
		return fg.b.FPToUI(v, dst), nil
	}
	if v.Type.IsFloat() && dst.IsFloat() {
		if dst.Bits > v.Type.Bits {
			return fg.b.FPExt(v, dst), nil
		}
		if dst.Bits < v.Type.Bits {
			return fg.b.FPTrunc(v, dst), nil
		}
		return fg.b.BitCast(v, dst), nil
	}
	if v.Type.IsPtr() && dst.IsInt() {
		return fg.b.PtrToInt(v, dst), nil
	}
	if v.Type.IsInt() && dst.IsPtr() {
		return fg.b.IntToPtr(v, dst), nil
	}
	if v.Type.IsPtr() && dst.IsPtr() {
		return fg.b.BitCast(v, dst), nil
	}
	return nil, fmt.Errorf("cannot convert %s to %s", v.Type, dst)
}

func (fg *funcGen) convertForType(v *core.Value, from *frontend.Type, dst *core.Type) (*core.Value, error) {
	// C assignment/argument conversion to a pointer from a null integer is
	// represented as a null pointer constant.
	if dst.IsPtr() && v != nil && v.Type.IsInt() && v.Kind == core.VConstInt && v.Int == 0 {
		return fg.b.ConstNull(dst), nil
	}
	return fg.convertValue(v, dst)
}

func (fg *funcGen) toBool(v *core.Value) (*core.Value, error) {
	if v == nil {
		return nil, fmt.Errorf("nil condition")
	}
	if v.Type.Equal(core.I1) {
		return v, nil
	}
	if v.Type.IsInt() {
		return fg.b.ICmp(core.CmpNe, v, fg.b.ConstInt(0, v.Type)), nil
	}
	if v.Type.IsPtr() {
		return fg.b.ICmp(core.CmpNe, v, fg.b.ConstNull(v.Type)), nil
	}
	if v.Type.IsFloat() {
		return fg.b.FCmp(core.CmpOne, v, fg.b.ConstFloat(0, v.Type)), nil
	}
	return nil, fmt.Errorf("condition has unsupported type %s", v.Type)
}

// memberDecl resolves a member access without evaluating its base, returning
// the aggregate type, field index and member declaration.
func (fg *funcGen) memberDecl(x *frontend.MemberExpr) (*frontend.Type, int, *frontend.Member, error) {
	bt, err := fg.typeOf(x.Base)
	if err != nil {
		return nil, -1, nil, err
	}
	bt = decayType(bt)
	if x.Arrow {
		if bt.Kind != frontend.KPtr || bt.Elem == nil {
			return nil, -1, nil, fmt.Errorf("'->' base is not a pointer")
		}
		bt = bt.Elem
	}
	if bt.Kind != frontend.KStruct && bt.Kind != frontend.KUnion {
		return nil, -1, nil, fmt.Errorf("member access on non-struct/union type")
	}
	idx := frontend.MemberIndex(bt, x.Name)
	if idx < 0 {
		return nil, -1, nil, fmt.Errorf("struct has no member %q", x.Name)
	}
	return bt, idx, bt.Members[idx], nil
}

func (fg *funcGen) evalMemberBase(x *frontend.MemberExpr) (*core.Value, *frontend.Type, error) {
	if x.Arrow {
		p, pt, err := fg.evalExpr(x.Base)
		if err != nil {
			return nil, nil, err
		}
		pt = decayType(pt)
		if pt.Kind != frontend.KPtr || pt.Elem == nil || (pt.Elem.Kind != frontend.KStruct && pt.Elem.Kind != frontend.KUnion) {
			return nil, nil, fmt.Errorf("'->' base is not a pointer to struct/union")
		}
		if !p.Type.IsPtr() || p.Type.Elem == nil || p.Type.Elem.Kind != core.StructKind {
			return nil, nil, fmt.Errorf("'->' base has non-struct core pointer type %s", p.Type)
		}
		return p, pt.Elem, nil
	}
	if a, bt, err := fg.evalLValue(x.Base); err == nil {
		if bt.Kind != frontend.KStruct && bt.Kind != frontend.KUnion {
			return nil, nil, fmt.Errorf("member access on non-struct/union type")
		}
		return a, bt, nil
	}
	// Aggregate rvalues (function call results, assignment results) are
	// represented by the address of a temporary object.
	v, bt, err := fg.evalExpr(x.Base)
	if err != nil {
		return nil, nil, err
	}
	if bt.Kind != frontend.KStruct && bt.Kind != frontend.KUnion {
		return nil, nil, fmt.Errorf("member access on non-struct/union type")
	}
	return v, bt, nil
}

func bitfieldMask(w int) uint64 {
	if w >= 64 {
		return ^uint64(0)
	}
	if w <= 0 {
		return 0
	}
	return (uint64(1) << uint(w)) - 1
}

func typeBitMask(bits int) uint64 {
	if bits >= 64 {
		return ^uint64(0)
	}
	if bits <= 0 {
		return 0
	}
	return (uint64(1) << uint(bits)) - 1
}

func (fg *funcGen) readBitField(faddr *core.Value, m *frontend.Member) (*core.Value, *frontend.Type, error) {
	ct, err := fg.cg.convertType(m.Type)
	if err != nil {
		return nil, nil, err
	}
	unit, _, err := fg.loadLValue(faddr, m.Type)
	if err != nil {
		return nil, nil, err
	}
	if m.BitOff > 0 {
		unit = fg.b.LShr(unit, fg.b.ConstInt(int64(m.BitOff), ct))
	}
	mask := bitfieldMask(m.BitWidth)
	unit = fg.b.And(unit, fg.b.ConstInt(int64(mask), ct))
	if m.Type.Signed && m.BitWidth > 0 && m.BitWidth < ct.Bits {
		shift := ct.Bits - m.BitWidth
		unit = fg.b.Shl(unit, fg.b.ConstInt(int64(shift), ct))
		unit = fg.b.AShr(unit, fg.b.ConstInt(int64(shift), ct))
	}
	return unit, m.Type, nil
}

func (fg *funcGen) writeBitField(faddr *core.Value, m *frontend.Member, val *core.Value, vt *frontend.Type) (*core.Value, *frontend.Type, error) {
	ct, err := fg.cg.convertType(m.Type)
	if err != nil {
		return nil, nil, err
	}
	val, err = fg.convertForType(val, vt, ct)
	if err != nil {
		return nil, nil, err
	}
	mask := bitfieldMask(m.BitWidth)
	masked := fg.b.And(val, fg.b.ConstInt(int64(mask), ct))
	old, _, err := fg.loadLValue(faddr, m.Type)
	if err != nil {
		return nil, nil, err
	}
	shiftedMask := mask << uint(m.BitOff)
	clear := typeBitMask(ct.Bits) & ^shiftedMask
	old = fg.b.And(old, fg.b.ConstInt(int64(clear), ct))
	if m.BitOff > 0 {
		masked = fg.b.Shl(masked, fg.b.ConstInt(int64(m.BitOff), ct))
	}
	combined := fg.b.Or(old, masked)
	fg.b.Store(faddr, combined, 0, false)
	return fg.readBitField(faddr, m)
}

func (fg *funcGen) evalLValue(e frontend.Expr) (*core.Value, *frontend.Type, error) {
	switch x := e.(type) {
	case *frontend.Ident:
		if v := fg.lookupVar(x.Name); v != nil {
			return v.addr, v.typ, nil
		}
		if g, ok := fg.cg.globals[x.Name]; ok {
			return fg.b.GlobalAddr(g), fg.cg.globalTyp[x.Name], nil
		}
		return nil, nil, fmt.Errorf("unknown lvalue %q", x.Name)
	case *frontend.Unary:
		if x.Op != "*" {
			return nil, nil, fmt.Errorf("unsupported lvalue unary %q", x.Op)
		}
		p, pt, err := fg.evalExpr(x.E)
		if err != nil {
			return nil, nil, err
		}
		pt = decayType(pt)
		if pt == nil || pt.Kind != frontend.KPtr || pt.Elem == nil {
			return nil, nil, fmt.Errorf("dereference of non-pointer %v", pt)
		}
		if !p.Type.IsPtr() {
			return nil, nil, fmt.Errorf("dereference value is not a pointer")
		}
		return p, pt.Elem, nil
	case *frontend.Index:
		bt, err := fg.typeOf(x.Base)
		if err != nil {
			return nil, nil, err
		}
		idx, _, err := fg.evalExpr(x.Idx)
		if err != nil {
			return nil, nil, err
		}
		idxT := fg.cg.ptrIndexCoreType()
		idx, err = fg.convertValue(idx, idxT)
		if err != nil {
			return nil, nil, err
		}
		var basePtr *core.Value
		var elemType *frontend.Type
		switch bt.Kind {
		case frontend.KArr:
			addr, _, err := fg.evalLValue(x.Base)
			if err != nil {
				return nil, nil, err
			}
			zero := fg.b.ConstInt(0, idxT)
			basePtr = fg.b.GEP(addr, zero, idx)
			elemType = bt.Elem
		case frontend.KPtr:
			p, _, err := fg.evalExpr(x.Base)
			if err != nil {
				return nil, nil, err
			}
			basePtr = fg.b.GEP(p, idx)
			elemType = bt.Elem
		default:
			return nil, nil, fmt.Errorf("subscripted value is not array or pointer")
		}
		if basePtr == nil {
			return nil, nil, fg.b.Err()
		}
		return basePtr, elemType, nil
	case *frontend.MemberExpr:
		baseAddr, st, err := fg.evalMemberBase(x)
		if err != nil {
			return nil, nil, err
		}
		addr, m, err := fg.memberFieldAddr(baseAddr, st, x.Name)
		if err != nil {
			return nil, nil, err
		}
		if m.BitWidth > 0 {
			return nil, nil, fmt.Errorf("cannot take the address of bit-field %q", x.Name)
		}
		if addr == nil {
			return nil, nil, fg.b.Err()
		}
		return addr, m.Type, nil
	case *frontend.CommaExpr:
		// The right side must be an lvalue for (a, x) = v; evaluate left for side effects.
		if _, _, err := fg.evalExpr(x.Left); err != nil {
			return nil, nil, err
		}
		return fg.evalLValue(x.Right)
	}
	return nil, nil, fmt.Errorf("expression %T is not an lvalue in M1", e)
}

// loadLValue loads a scalar/pointer object; an array lvalue decays to a pointer
// to its first element.
func (fg *funcGen) loadLValue(addr *core.Value, typ *frontend.Type) (*core.Value, *frontend.Type, error) {
	if typ == nil {
		return nil, nil, fmt.Errorf("nil lvalue type")
	}
	if typ.Kind == frontend.KArr {
		zero := fg.b.ConstInt(0, fg.cg.ptrIndexCoreType())
		p := fg.b.GEP(addr, zero, zero)
		return p, frontend.PtrType(typ.Elem), nil
	}
	if frontend.IsBig(typ) {
		return addr, typ, nil
	}
	if typ.Kind == frontend.KStruct || typ.Kind == frontend.KUnion {
		return nil, nil, fmt.Errorf("struct/union values cannot be loaded as rvalues in M1; access members instead")
	}
	if _, err := fg.cg.convertType(typ); err != nil {
		return nil, nil, err
	}
	v := fg.b.Load(addr, 0, false)
	return v, typ, nil
}

func (fg *funcGen) evalExpr(e frontend.Expr) (*core.Value, *frontend.Type, error) {
	if e == nil {
		return nil, nil, fmt.Errorf("nil expression")
	}
	switch x := e.(type) {
	case *frontend.NumLit:
		if x.BigWords != nil {
			return fg.evalBigLiteral(x)
		}
		ft := fg.cg.numLitTypeTarget(x)
		ct, err := fg.cg.convertType(ft)
		if err != nil {
			return nil, ft, err
		}
		if ct.IsFloat() {
			f := x.Fval
			if !x.IsFloat && x.Kind != frontend.TDouble && !x.IsLongDouble {
				f = float64(x.Val)
			}
			return fg.b.ConstFloat(f, ct), ft, nil
		}
		if !ct.IsInt() {
			return nil, ft, fmt.Errorf("non-integer literal is not implemented in M1")
		}
		return fg.b.ConstInt(x.Val, ct), ft, nil
	case *frontend.StrLit:
		g, err := fg.cg.stringLiteralGlobal(x)
		if err != nil {
			return nil, nil, err
		}
		addr := fg.b.GlobalAddr(g)
		zero := fg.b.ConstInt(0, fg.cg.ptrIndexCoreType())
		p := fg.b.GEP(addr, zero, zero)
		if p == nil {
			return nil, nil, fg.b.Err()
		}
		if x.Wide {
			return p, frontend.PtrType(frontend.WCharType()), nil
		}
		return p, frontend.PtrType(frontend.CharType()), nil
	case *frontend.Ident:
		if v := fg.lookupVar(x.Name); v != nil {
			if v.typ != nil && (v.typ.Kind == frontend.KStruct || v.typ.Kind == frontend.KUnion || frontend.IsBig(v.typ)) {
				return v.addr, v.typ, nil
			}
			val, typ, err := fg.loadLValue(v.addr, v.typ)
			return val, typ, err
		}
		if g, ok := fg.cg.globals[x.Name]; ok {
			addr := fg.b.GlobalAddr(g)
			gt := fg.cg.globalTyp[x.Name]
			if gt != nil && (gt.Kind == frontend.KStruct || gt.Kind == frontend.KUnion || frontend.IsBig(gt)) {
				return addr, gt, nil
			}
			val, typ, err := fg.loadLValue(addr, gt)
			return val, typ, err
		}
		if fd := fg.cg.funcDeclFor(x.Name); fd != nil {
			fn, err := fg.lookupFunction(x.Name)
			if err != nil {
				return nil, nil, err
			}
			target := fn
			if fn.ImportLibrary != "" && funcDeclHasAggregateABI(fd) && !fd.Variadic {
				w, err := fg.cg.dllAggregateWrapper(fd, fn)
				if err != nil {
					return nil, nil, err
				}
				target = w
			}
			v := fg.b.FuncAddr(target)
			if v == nil {
				return nil, nil, fg.b.Err()
			}
			return v, frontend.PtrType(funcDeclFrontendType(fd)), nil
		}
		if v, ok := frontend.EnumConsts[x.Name]; ok {
			return fg.b.ConstInt(v, core.I32), frontend.IntType(), nil
		}
		return nil, nil, fmt.Errorf("unknown identifier %q", x.Name)
	case *frontend.Unary:
		switch x.Op {
		case "&":
			// &func is the same function pointer as the function designator;
			// &var still needs an addressable object.
			if id, ok := x.E.(*frontend.Ident); ok && fg.lookupVar(id.Name) == nil {
				if _, isGlobal := fg.cg.globals[id.Name]; !isGlobal {
					if fd := fg.cg.funcDeclFor(id.Name); fd != nil {
						return fg.evalExpr(id)
					}
				}
			}
			addr, typ, err := fg.evalLValue(x.E)
			if err != nil {
				return nil, nil, err
			}
			return addr, frontend.PtrType(typ), nil
		case "*":
			// Dereferencing a function pointer yields a function designator,
			// which immediately decays back to the same pointer in a value
			// context. Never load the function's first instruction bytes.
			if t, terr := fg.typeOf(x.E); terr == nil {
				d := decayType(t)
				if d != nil && d.Kind == frontend.KPtr && d.Elem != nil && d.Elem.Kind == frontend.KFunc {
					v, _, err := fg.evalExpr(x.E)
					if err != nil {
						return nil, nil, err
					}
					return v, frontend.PtrType(d.Elem), nil
				}
			}
			addr, typ, err := fg.evalLValue(x)
			if err != nil {
				return nil, nil, err
			}
			if typ != nil && (typ.Kind == frontend.KStruct || typ.Kind == frontend.KUnion || frontend.IsBig(typ)) {
				return addr, typ, nil
			}
			return fg.loadLValue(addr, typ)
		case "+":
			v, t, err := fg.evalExpr(x.E)
			if err != nil {
				return nil, nil, err
			}
			return v, t, nil
		case "-":
			v, t, err := fg.evalExpr(x.E)
			if err != nil {
				return nil, nil, err
			}
			if frontend.IsBig(decayType(t)) {
				return fg.evalBigUnary("-", v, decayType(t))
			}
			pt := integerPromote(decayType(t))
			ct, err := fg.cg.convertType(pt)
			if err != nil {
				return nil, nil, err
			}
			v, err = fg.convertValue(v, ct)
			if err != nil {
				return nil, nil, err
			}
			if ct.IsFloat() {
				return fg.b.FSub(fg.b.ConstFloat(0, ct), v), pt, nil
			}
			return fg.b.Sub(fg.b.ConstInt(0, ct), v), pt, nil
		case "!":
			bv, err := fg.evalTruth(x.E)
			if err != nil {
				return nil, nil, err
			}
			inv := fg.b.ICmp(core.CmpEq, bv, fg.b.ConstInt(0, core.I1))
			res := fg.b.ZExt(inv, core.I32)
			return res, frontend.IntType(), nil
		case "~":
			v, t, err := fg.evalExpr(x.E)
			if err != nil {
				return nil, nil, err
			}
			if frontend.IsBig(decayType(t)) {
				return fg.evalBigUnary("~", v, decayType(t))
			}
			t = integerPromote(decayType(t))
			ct, err := fg.cg.convertType(t)
			if err != nil {
				return nil, nil, err
			}
			if ct.IsFloat() {
				return nil, nil, fmt.Errorf("bitwise '~' on float is not supported")
			}
			v, err = fg.convertValue(v, ct)
			if err != nil {
				return nil, nil, err
			}
			return fg.b.Xor(v, fg.b.ConstInt(-1, ct)), t, nil
		}
		return nil, nil, fmt.Errorf("unsupported unary operator %q", x.Op)
	case *frontend.Binary:
		return fg.evalBinary(x)
	case *frontend.AssignStmt:
		return fg.evalAssign(x.Lhs, x.Rhs, "", true)
	case *frontend.AssignExpr:
		return fg.evalAssign(x.Lhs, x.Rhs, x.Op, true)
	case *frontend.CommaExpr:
		if _, _, err := fg.evalExpr(x.Left); err != nil {
			return nil, nil, err
		}
		return fg.evalExpr(x.Right)
	case *frontend.CastExpr:
		v, vt, err := fg.evalExpr(x.E)
		if err != nil {
			return nil, nil, err
		}
		if x.Typ != nil && x.Typ.IsVoid() {
			return nil, frontend.VoidType(), nil
		}
		if frontend.IsBig(x.Typ) {
			from := decayType(vt)
			if !frontend.IsBig(from) {
				if from == nil || (from.Kind != frontend.KInt && from.Kind != frontend.KBool) {
					return nil, nil, fmt.Errorf("conversion from %s to _BitInt is not implemented", typeName(vt))
				}
			}
			out, err := fg.bigConvertTo(v, from, x.Typ)
			if err != nil {
				return nil, nil, err
			}
			return out, x.Typ, nil
		}
		if frontend.IsBig(decayType(vt)) {
			from := decayType(vt)
			if x.Typ.Kind == frontend.KBool {
				out, err := fg.bigTruth(v, from)
				if err != nil {
					return nil, nil, err
				}
				return out, x.Typ, nil
			}
			if x.Typ.Kind != frontend.KInt && x.Typ.Kind != frontend.KPtr {
				return nil, nil, fmt.Errorf("conversion from _BitInt to %s is not implemented", typeName(x.Typ))
			}
			out, err := fg.bigToScalar(v, from, x.Typ)
			if err != nil {
				return nil, nil, err
			}
			return out, x.Typ, nil
		}
		ct, err := fg.cg.convertType(x.Typ)
		if err != nil {
			return nil, nil, err
		}
		out, err := fg.convertValue(v, ct)
		if err != nil {
			return nil, nil, err
		}
		return out, x.Typ, nil
	case *frontend.IncDecExpr:
		if me, ok := x.E.(*frontend.MemberExpr); ok {
			if _, _, m, merr := fg.memberDecl(me); merr == nil && m.BitWidth > 0 {
				baseAddr, st, err := fg.evalMemberBase(me)
				if err != nil {
					return nil, nil, err
				}
				faddr, _, err := fg.memberFieldAddr(baseAddr, st, me.Name)
				if err != nil {
					return nil, nil, err
				}
				old, ot, err := fg.readBitField(faddr, m)
				if err != nil {
					return nil, nil, err
				}
				op := "+"
				if x.Op == "--" {
					op = "-"
				}
				nv, nt, err := fg.applyCompound(op, old, ot, fg.b.ConstInt(1, core.I32), frontend.IntType())
				if err != nil {
					return nil, nil, err
				}
				newv, newt, err := fg.writeBitField(faddr, m, nv, nt)
				if err != nil {
					return nil, nil, err
				}
				if x.Prefix {
					return newv, newt, nil
				}
				return old, ot, nil
			}
		}
		addr, lt, err := fg.evalLValue(x.E)
		if err != nil {
			return nil, nil, err
		}
		if frontend.IsBig(lt) {
			op := "+"
			if x.Op == "--" {
				op = "-"
			}
			nv, nt, err := fg.evalBigBinary(op, addr, lt, fg.b.ConstInt(1, core.I32), frontend.IntType())
			if err != nil {
				return nil, nil, err
			}
			nv, err = fg.bigConvertTo(nv, decayType(nt), lt)
			if err != nil {
				return nil, nil, err
			}
			var oldTmp *core.Value
			if !x.Prefix {
				oldTmp, err = fg.bigAlloc(lt)
				if err != nil {
					return nil, nil, err
				}
				if err := fg.bigCopyWords(oldTmp, addr, bigWordCount(lt)); err != nil {
					return nil, nil, err
				}
			}
			if err := fg.bigCopyWords(addr, nv, bigWordCount(lt)); err != nil {
				return nil, nil, err
			}
			if x.Prefix {
				return addr, lt, nil
			}
			return oldTmp, lt, nil
		}
		old, typ, err := fg.loadLValue(addr, lt)
		if err != nil {
			return nil, nil, err
		}
		ct, err := fg.cg.convertType(typ)
		if err != nil {
			return nil, nil, err
		}
		if ct.IsFloat() {
			old, err = fg.convertValue(old, ct)
			if err != nil {
				return nil, nil, err
			}
			one := fg.b.ConstFloat(1, ct)
			var nv *core.Value
			if x.Op == "++" {
				nv = fg.b.FAdd(old, one)
			} else {
				nv = fg.b.FSub(old, one)
			}
			fg.b.Store(addr, nv, 0, false)
			if x.Prefix {
				return nv, typ, nil
			}
			return old, typ, nil
		}
		if ct.IsPtr() {
			if ct.Elem == nil {
				return nil, nil, fmt.Errorf("cannot increment/decrement pointer to %s", ct.Elem)
			}
			sz, err := fg.cg.ti.SizeOf(ct.Elem)
			if err != nil || sz == 0 {
				return nil, nil, fmt.Errorf("cannot increment/decrement pointer to %s", ct.Elem)
			}
			old, err = fg.convertValue(old, ct)
			if err != nil {
				return nil, nil, err
			}
			idxT := fg.cg.ptrIndexCoreType()
			idx := fg.b.ConstInt(1, idxT)
			var nv *core.Value
			if x.Op == "++" {
				nv = fg.b.GEP(old, idx)
			} else {
				nv = fg.b.GEP(old, fg.b.ConstInt(-1, idxT))
			}
			fg.b.Store(addr, nv, 0, false)
			if x.Prefix {
				return nv, typ, nil
			}
			return old, typ, nil
		}
		if ct.IsInt() && ct.Bits == 1 {
			// _Bool increments/decrements promote to int first, then
			// normalize back to 0/1 (1++ stays 1, not wrapping to 0).
			old32, err := fg.convertValue(old, core.I32)
			if err != nil {
				return nil, nil, err
			}
			one32 := fg.b.ConstInt(1, core.I32)
			var nv32 *core.Value
			if x.Op == "++" {
				nv32 = fg.b.Add(old32, one32)
			} else {
				nv32 = fg.b.Sub(old32, one32)
			}
			nv, err := fg.convertValue(nv32, ct)
			if err != nil {
				return nil, nil, err
			}
			fg.b.Store(addr, nv, 0, false)
			if x.Prefix {
				return nv, typ, nil
			}
			return old, typ, nil
		}
		one := fg.b.ConstInt(1, ct)
		old, err = fg.convertValue(old, ct)
		if err != nil {
			return nil, nil, err
		}
		var nv *core.Value
		if x.Op == "++" {
			nv = fg.b.Add(old, one)
		} else {
			nv = fg.b.Sub(old, one)
		}
		fg.b.Store(addr, nv, 0, false)
		if x.Prefix {
			return nv, typ, nil
		}
		return old, typ, nil
	case *frontend.Call:
		return fg.evalCall(x)
	case *frontend.IndirectCall:
		if x.UFCS != nil {
			return fg.evalCall(x.UFCS)
		}
		return fg.evalIndirectCall(x.Fn, x.Args)
	case *frontend.Index:
		addr, lt, err := fg.evalLValue(x)
		if err != nil {
			return nil, nil, err
		}
		if lt != nil && (lt.Kind == frontend.KStruct || lt.Kind == frontend.KUnion || frontend.IsBig(lt)) {
			return addr, lt, nil
		}
		return fg.loadLValue(addr, lt)
	case *frontend.MemberExpr:
		baseAddr, st, err := fg.evalMemberBase(x)
		if err != nil {
			return nil, nil, err
		}
		faddr, m, err := fg.memberFieldAddr(baseAddr, st, x.Name)
		if err != nil {
			return nil, nil, err
		}
		if m.BitWidth > 0 {
			return fg.readBitField(faddr, m)
		}
		if m.Type.Kind == frontend.KStruct || m.Type.Kind == frontend.KUnion || frontend.IsBig(m.Type) {
			return faddr, m.Type, nil
		}
		return fg.loadLValue(faddr, m.Type)
	case *frontend.CondExpr:
		return fg.evalCondExpr(x)
	case *frontend.SizeofExpr:
		t := x.Typ
		if t == nil {
			var err error
			t, err = fg.typeOf(x.E)
			if err != nil {
				return nil, nil, err
			}
		}
		n, err := fg.cg.sizeOfFrontendType(t)
		if err != nil {
			return nil, nil, err
		}
		ft := fg.cg.ptrWidthFrontendInt(false)
		return fg.b.ConstInt(n, fg.cg.ptrUIndexCoreType()), ft, nil
	case *frontend.GenericExpr:
		return fg.evalExpr(x.Chosen)
	case *frontend.VaArgExpr:
		return fg.evalVaArg(x)
	case *frontend.TmpLoad, *frontend.CompoundLit:
		return nil, nil, fmt.Errorf("expression %T is not implemented in M1", e)
	}
	return nil, nil, fmt.Errorf("unsupported expression %T", e)
}

func (fg *funcGen) evalAssign(lhs, rhs frontend.Expr, op string, wantValue bool) (*core.Value, *frontend.Type, error) {
	if me, ok := lhs.(*frontend.MemberExpr); ok {
		if _, _, m, merr := fg.memberDecl(me); merr == nil && m.BitWidth > 0 {
			baseAddr, st, err := fg.evalMemberBase(me)
			if err != nil {
				return nil, nil, err
			}
			faddr, _, err := fg.memberFieldAddr(baseAddr, st, me.Name)
			if err != nil {
				return nil, nil, err
			}
			if op == "" {
				rv, rt, err := fg.evalExpr(rhs)
				if err != nil {
					return nil, nil, err
				}
				return fg.writeBitField(faddr, m, rv, rt)
			}
			old, ot, err := fg.readBitField(faddr, m)
			if err != nil {
				return nil, nil, err
			}
			rv, rt, err := fg.evalExpr(rhs)
			if err != nil {
				return nil, nil, err
			}
			nv, nt, err := fg.applyCompound(op, old, ot, rv, rt)
			if err != nil {
				return nil, nil, err
			}
			return fg.writeBitField(faddr, m, nv, nt)
		}
	}
	addr, lt, err := fg.evalLValue(lhs)
	if err != nil {
		return nil, nil, err
	}
	if lt.Kind == frontend.KArr {
		return nil, nil, fmt.Errorf("assignment to array is not supported")
	}
	if frontend.IsBig(lt) {
		if op == "" {
			rv, rt, err := fg.evalExpr(rhs)
			if err != nil {
				return nil, nil, err
			}
			if err := fg.bigCopyConverted(addr, rv, decayType(rt), lt); err != nil {
				return nil, nil, err
			}
			return addr, lt, nil
		}
		rv, rt, err := fg.evalExpr(rhs)
		if err != nil {
			return nil, nil, err
		}
		nv, nt, err := fg.evalBigBinary(op, addr, lt, rv, rt)
		if err != nil {
			return nil, nil, err
		}
		if err := fg.bigCopyConverted(addr, nv, decayType(nt), lt); err != nil {
			return nil, nil, err
		}
		return addr, lt, nil
	}
	if lt.Kind == frontend.KStruct || lt.Kind == frontend.KUnion {
		if op != "" {
			return nil, nil, fmt.Errorf("compound assignment to aggregate is not supported")
		}
		if err := fg.emitAggregateAssign(addr, lt, rhs); err != nil {
			return nil, nil, err
		}
		return addr, lt, nil
	}
	dct, err := fg.cg.convertType(lt)
	if err != nil {
		return nil, nil, err
	}
	if op == "" {
		rv, rt, err := fg.evalExpr(rhs)
		if err != nil {
			return nil, nil, err
		}
		rv, err = fg.convertForType(rv, rt, dct)
		if err != nil {
			return nil, nil, err
		}
		fg.b.Store(addr, rv, 0, false)
		return rv, lt, nil
	}
	// Compound assignment evaluates the lvalue once.
	old, typ, err := fg.loadLValue(addr, lt)
	if err != nil {
		return nil, nil, err
	}
	old, _ = fg.convertValue(old, dct)
	rv, rt, err := fg.evalExpr(rhs)
	if err != nil {
		return nil, nil, err
	}
	nv, nt, err := fg.applyCompound(op, old, lt, rv, rt)
	if err != nil {
		return nil, nil, err
	}
	_ = typ
	nv, err = fg.convertForType(nv, nt, dct)
	if err != nil {
		return nil, nil, err
	}
	fg.b.Store(addr, nv, 0, false)
	return nv, lt, nil
}

func (fg *funcGen) applyCompound(op string, lv *core.Value, lt *frontend.Type, rv *core.Value, rt *frontend.Type) (*core.Value, *frontend.Type, error) {
	ld0, rd0 := decayType(lt), decayType(rt)
	if (isFrontendFloat(ld0) || isFrontendFloat(rd0)) && (op == "+" || op == "-" || op == "*" || op == "/") {
		return fg.evalBinaryValues(op, lv, lt, rv, rt)
	}
	switch op {
	case "+", "-":
		ld, rd := decayType(lt), decayType(rt)
		idxT := fg.cg.ptrIndexCoreType()
		if ld.Kind == frontend.KPtr && rd.Kind == frontend.KInt {
			idx, err := fg.convertValue(rv, idxT)
			if err != nil {
				return nil, nil, err
			}
			if op == "-" {
				idx = fg.b.Sub(fg.b.ConstInt(0, idxT), idx)
			}
			return fg.b.GEP(lv, idx), ld, nil
		}
		if ld.Kind == frontend.KInt && rd.Kind == frontend.KPtr && op == "+" {
			idx, err := fg.convertValue(lv, idxT)
			if err != nil {
				return nil, nil, err
			}
			return fg.b.GEP(rv, idx), rd, nil
		}
	}
	return fg.evalBinaryValues(op, lv, lt, rv, rt)
}

func (fg *funcGen) evalBinary(x *frontend.Binary) (*core.Value, *frontend.Type, error) {
	if x.Op == "&&" || x.Op == "||" {
		return fg.evalLogical(x)
	}
	lv, lt, err := fg.evalExpr(x.L)
	if err != nil {
		return nil, nil, err
	}
	rv, rt, err := fg.evalExpr(x.R)
	if err != nil {
		return nil, nil, err
	}
	return fg.evalBinaryValues(x.Op, lv, lt, rv, rt)
}

func (fg *funcGen) evalBinaryValues(op string, lv *core.Value, lt *frontend.Type, rv *core.Value, rt *frontend.Type) (*core.Value, *frontend.Type, error) {
	ldt, rdt := decayType(lt), decayType(rt)
	if frontend.IsBig(ldt) || frontend.IsBig(rdt) {
		return fg.evalBigBinary(op, lv, ldt, rv, rdt)
	}
	if (isFrontendFloat(ldt) || isFrontendFloat(rdt)) && ldt.IsArith() && rdt.IsArith() {
		switch op {
		case "+", "-", "*", "/":
			common, err := commonFrontendArith(ldt, rdt)
			if err != nil {
				return nil, nil, err
			}
			ct, err := fg.cg.convertType(common)
			if err != nil {
				return nil, nil, err
			}
			lv, err = fg.convertValue(lv, ct)
			if err != nil {
				return nil, nil, err
			}
			rv, err = fg.convertValue(rv, ct)
			if err != nil {
				return nil, nil, err
			}
			var out *core.Value
			switch op {
			case "+":
				out = fg.b.FAdd(lv, rv)
			case "-":
				out = fg.b.FSub(lv, rv)
			case "*":
				out = fg.b.FMul(lv, rv)
			case "/":
				out = fg.b.FDiv(lv, rv)
			}
			return out, common, nil
		}
	}
	switch op {
	case "==", "!=", "<", ">", "<=", ">=":
		return fg.evalCompare(op, lv, ldt, rv, rdt)
	case "+", "-":
		idxT := fg.cg.ptrIndexCoreType()
		if ldt.Kind == frontend.KPtr && rdt.Kind == frontend.KInt {
			idx, err := fg.convertValue(rv, idxT)
			if err != nil {
				return nil, nil, err
			}
			if op == "-" {
				idx = fg.b.Sub(fg.b.ConstInt(0, idxT), idx)
			}
			return fg.b.GEP(lv, idx), ldt, nil
		}
		if ldt.Kind == frontend.KInt && rdt.Kind == frontend.KPtr && op == "+" {
			idx, err := fg.convertValue(lv, idxT)
			if err != nil {
				return nil, nil, err
			}
			return fg.b.GEP(rv, idx), rdt, nil
		}
		if ldt.Kind == frontend.KPtr && rdt.Kind == frontend.KPtr && op == "-" {
			if ldt.Elem == nil {
				return nil, nil, fmt.Errorf("pointer subtraction needs a sized pointee")
			}
			ct, err := fg.cg.convertType(ldt)
			if err != nil {
				return nil, nil, err
			}
			sz, err := fg.cg.ti.SizeOf(ct.Elem)
			if err != nil || sz == 0 {
				return nil, nil, fmt.Errorf("pointer subtraction needs a sized pointee")
			}
			uT := fg.cg.ptrUIndexCoreType()
			iT := fg.cg.ptrIndexCoreType()
			lp, err := fg.convertValue(lv, uT)
			if err != nil {
				return nil, nil, err
			}
			rp, err := fg.convertValue(rv, uT)
			if err != nil {
				return nil, nil, err
			}
			diff := fg.b.Sub(lp, rp)
			res := fg.b.SDiv(fg.b.BitCast(diff, iT), fg.b.ConstInt(int64(sz), iT))
			return res, fg.cg.ptrWidthFrontendInt(true), nil
		}
	case "*", "/", "%", "&", "|", "^", "<<", ">>":
		// fall through to integer path below
	default:
		return nil, nil, fmt.Errorf("unsupported binary operator %q", op)
	}
	var common *frontend.Type
	var err error
	if op == "<<" || op == ">>" {
		// C 6.5.7: the result type is the promoted left operand; the right
		// operand only supplies the shift count.
		common = integerPromote(ldt)
		if common == nil || common.Kind != frontend.KInt {
			return nil, nil, fmt.Errorf("shift needs an integer left operand")
		}
	} else {
		common, err = commonFrontendInt(ldt, rdt)
		if err != nil {
			return nil, nil, err
		}
	}
	ct, err := fg.cg.convertType(common)
	if err != nil {
		return nil, nil, err
	}
	lv, err = fg.convertValue(lv, ct)
	if err != nil {
		return nil, nil, err
	}
	rv, err = fg.convertValue(rv, ct)
	if err != nil {
		return nil, nil, err
	}
	var out *core.Value
	switch op {
	case "+":
		out = fg.b.Add(lv, rv)
	case "-":
		out = fg.b.Sub(lv, rv)
	case "*":
		out = fg.b.Mul(lv, rv)
	case "/":
		if common.Signed {
			out = fg.b.SDiv(lv, rv)
		} else {
			out = fg.b.UDiv(lv, rv)
		}
	case "%":
		if common.Signed {
			out = fg.b.SRem(lv, rv)
		} else {
			out = fg.b.URem(lv, rv)
		}
	case "&":
		out = fg.b.And(lv, rv)
	case "|":
		out = fg.b.Or(lv, rv)
	case "^":
		out = fg.b.Xor(lv, rv)
	case "<<":
		out = fg.b.Shl(lv, rv)
	case ">>":
		if common.Signed {
			out = fg.b.AShr(lv, rv)
		} else {
			out = fg.b.LShr(lv, rv)
		}
	}
	return out, common, nil
}

func (fg *funcGen) evalCompare(op string, lv *core.Value, lt *frontend.Type, rv *core.Value, rt *frontend.Type) (*core.Value, *frontend.Type, error) {
	cmp, t, err := fg.evalCompareRaw(op, lv, lt, rv, rt)
	if err != nil {
		return nil, nil, err
	}
	return fg.b.ZExt(cmp, core.I32), t, nil
}

// evalCompareRaw emits only the i1 comparison. Control-flow consumers use this
// directly so a comparison never has to be widened to i32 and tested again.
func (fg *funcGen) evalCompareRaw(op string, lv *core.Value, lt *frontend.Type, rv *core.Value, rt *frontend.Type) (*core.Value, *frontend.Type, error) {
	var pred core.CmpPred
	var ct *core.Type
	if isFrontendFloat(lt) || isFrontendFloat(rt) {
		common, err := commonFrontendArith(lt, rt)
		if err != nil {
			return nil, nil, err
		}
		ct, err = fg.cg.convertType(common)
		if err != nil {
			return nil, nil, err
		}
		lv, err = fg.convertValue(lv, ct)
		if err != nil {
			return nil, nil, err
		}
		rv, err = fg.convertValue(rv, ct)
		if err != nil {
			return nil, nil, err
		}
		switch op {
		case "==":
			pred = core.CmpOeq
		case "!=":
			pred = core.CmpOne
		case "<":
			pred = core.CmpOlt
		case "<=":
			pred = core.CmpOle
		case ">":
			pred = core.CmpOgt
		case ">=":
			pred = core.CmpOge
		}
		cmp := fg.b.FCmp(pred, lv, rv)
		return cmp, frontend.IntType(), nil
	}
	if lt.Kind == frontend.KPtr || rt.Kind == frontend.KPtr {
		if lt.Kind != frontend.KPtr || rt.Kind != frontend.KPtr {
			// Allow comparing a pointer with a null integer constant.
			if lt.Kind == frontend.KPtr && rv.Kind == core.VConstInt && rv.Int == 0 {
				cct, err := fg.cg.convertType(lt)
				if err != nil {
					return nil, nil, err
				}
				rv = fg.b.ConstNull(cct)
				rt = lt
			} else if rt.Kind == frontend.KPtr && lv.Kind == core.VConstInt && lv.Int == 0 {
				cct, err := fg.cg.convertType(rt)
				if err != nil {
					return nil, nil, err
				}
				lv = fg.b.ConstNull(cct)
				lt = rt
			} else {
				return nil, nil, fmt.Errorf("comparison between pointer and incompatible operand")
			}
		}
		ldct, err := fg.cg.convertType(lt)
		if err != nil {
			return nil, nil, err
		}
		rdct, err := fg.cg.convertType(rt)
		if err != nil {
			return nil, nil, err
		}
		ct = ldct
		if !rdct.Equal(ldct) {
			rv, err = fg.convertValue(rv, ldct) // pointer bitcast
			if err != nil {
				return nil, nil, err
			}
		}
		lv, err = fg.convertValue(lv, ldct)
		if err != nil {
			return nil, nil, err
		}
		switch op {
		case "==":
			pred = core.CmpEq
		case "!=":
			pred = core.CmpNe
		case "<":
			pred = core.CmpUlt
		case "<=":
			pred = core.CmpUle
		case ">":
			pred = core.CmpUgt
		case ">=":
			pred = core.CmpUge
		}
	} else {
		common, err := commonFrontendInt(lt, rt)
		if err != nil {
			return nil, nil, err
		}
		ct, err = fg.cg.convertType(common)
		if err != nil {
			return nil, nil, err
		}
		lv, err = fg.convertValue(lv, ct)
		if err != nil {
			return nil, nil, err
		}
		rv, err = fg.convertValue(rv, ct)
		if err != nil {
			return nil, nil, err
		}
		unsigned := common.Kind == frontend.KInt && !common.Signed
		switch op {
		case "==":
			pred = core.CmpEq
		case "!=":
			pred = core.CmpNe
		case "<":
			if unsigned {
				pred = core.CmpUlt
			} else {
				pred = core.CmpSlt
			}
		case "<=":
			if unsigned {
				pred = core.CmpUle
			} else {
				pred = core.CmpSle
			}
		case ">":
			if unsigned {
				pred = core.CmpUgt
			} else {
				pred = core.CmpSgt
			}
		case ">=":
			if unsigned {
				pred = core.CmpUge
			} else {
				pred = core.CmpSge
			}
		}
	}
	cmp := fg.b.ICmp(pred, lv, rv)
	return cmp, frontend.IntType(), nil
}

func (fg *funcGen) evalTruth(e frontend.Expr) (*core.Value, error) {
	if b, ok := e.(*frontend.Binary); ok {
		switch b.Op {
		case "==", "!=", "<", "<=", ">", ">=":
			lv, lt, err := fg.evalExpr(b.L)
			if err != nil {
				return nil, err
			}
			rv, rt, err := fg.evalExpr(b.R)
			if err != nil {
				return nil, err
			}
			lt, rt = decayType(lt), decayType(rt)
			if frontend.IsBig(lt) || frontend.IsBig(rt) {
				v, _, err := fg.evalBigBinary(b.Op, lv, lt, rv, rt)
				if err != nil {
					return nil, err
				}
				return fg.b.ICmp(core.CmpNe, v, fg.b.ConstInt(0, core.I32)), nil
			}
			cmp, _, err := fg.evalCompareRaw(b.Op, lv, lt, rv, rt)
			return cmp, err
		case "&&", "||":
			return fg.evalLogicalRaw(b)
		}
	}
	if u, ok := e.(*frontend.Unary); ok && u.Op == "!" {
		bv, err := fg.evalTruth(u.E)
		if err != nil {
			return nil, err
		}
		return fg.b.ICmp(core.CmpEq, bv, fg.b.ConstInt(0, core.I1)), nil
	}
	v, t, err := fg.evalExpr(e)
	if err != nil {
		return nil, err
	}
	if frontend.IsBig(decayType(t)) {
		return fg.bigTruth(v, decayType(t))
	}
	return fg.toBool(v)
}

func (fg *funcGen) evalLogical(x *frontend.Binary) (*core.Value, *frontend.Type, error) {
	res, err := fg.evalLogicalRaw(x)
	if err != nil {
		return nil, nil, err
	}
	return fg.b.ZExt(res, core.I32), frontend.IntType(), nil
}

func (fg *funcGen) evalLogicalRaw(x *frontend.Binary) (*core.Value, error) {
	lb, err := fg.evalTruth(x.L)
	if err != nil {
		return nil, err
	}
	leftBlock := fg.cur
	rhsBlock := fg.newBlock("logic_rhs")
	merge := fg.newBlock("logic_merge")
	fg.b.SetBlock(leftBlock)
	if x.Op == "&&" {
		fg.b.CondBr(lb, rhsBlock, merge)
	} else {
		fg.b.CondBr(lb, merge, rhsBlock)
	}
	fg.useBlock(rhsBlock)
	rb, err := fg.evalTruth(x.R)
	if err != nil {
		return nil, err
	}
	rhsEnd := fg.cur
	fg.b.Br(merge)
	// Left-edge result is the short-circuit constant.
	leftVal := fg.b.ConstInt(0, core.I1)
	if x.Op == "||" {
		leftVal = fg.b.ConstInt(1, core.I1)
	}
	fg.useBlock(merge)
	phi := fg.b.Phi(core.I1)
	fg.b.AddIncoming(phi, leftBlock, leftVal)
	fg.b.AddIncoming(phi, rhsEnd, rb)
	return phi.Result, nil
}

func (fg *funcGen) evalCondExpr(x *frontend.CondExpr) (*core.Value, *frontend.Type, error) {
	cb, err := fg.evalTruth(x.Cond)
	if err != nil {
		return nil, nil, err
	}
	tt, err := fg.typeOf(x.Then)
	if err != nil {
		return nil, nil, err
	}
	et, err := fg.typeOf(x.Else)
	if err != nil {
		return nil, nil, err
	}
	if frontend.IsBig(decayType(tt)) || frontend.IsBig(decayType(et)) {
		ft := frontend.BigArithResult("+", decayType(tt), decayType(et))
		if !frontend.IsBig(ft) {
			ft = decayType(tt)
			if !frontend.IsBig(ft) {
				ft = decayType(et)
			}
		}
		dst, err := fg.bigAlloc(ft)
		if err != nil {
			return nil, nil, err
		}
		thenBlock := fg.newBlock("cond_then")
		elseBlock := fg.newBlock("cond_else")
		merge := fg.newBlock("cond_merge")
		fg.b.CondBr(cb, thenBlock, elseBlock)
		fg.useBlock(thenBlock)
		tv, rt, err := fg.evalExpr(x.Then)
		if err != nil {
			return nil, nil, err
		}
		if err := fg.bigCopyConverted(dst, tv, decayType(rt), ft); err != nil {
			return nil, nil, err
		}
		fg.b.Br(merge)
		fg.useBlock(elseBlock)
		ev, re, err := fg.evalExpr(x.Else)
		if err != nil {
			return nil, nil, err
		}
		if err := fg.bigCopyConverted(dst, ev, decayType(re), ft); err != nil {
			return nil, nil, err
		}
		fg.b.Br(merge)
		fg.useBlock(merge)
		return dst, ft, nil
	}
	var ft *frontend.Type
	if decayType(tt).Kind == frontend.KPtr || decayType(et).Kind == frontend.KPtr {
		ft = decayType(tt)
	} else {
		ft, err = commonFrontendArith(tt, et)
		if err != nil {
			return nil, nil, err
		}
	}
	ct, err := fg.cg.convertType(ft)
	if err != nil {
		return nil, nil, err
	}
	thenBlock := fg.newBlock("cond_then")
	elseBlock := fg.newBlock("cond_else")
	merge := fg.newBlock("cond_merge")
	fg.b.CondBr(cb, thenBlock, elseBlock)

	fg.useBlock(thenBlock)
	tv, rt, err := fg.evalExpr(x.Then)
	if err != nil {
		return nil, nil, err
	}
	tv, err = fg.convertForType(tv, rt, ct)
	if err != nil {
		return nil, nil, err
	}
	fg.b.Br(merge)
	thenEnd := fg.cur

	fg.useBlock(elseBlock)
	ev, re, err := fg.evalExpr(x.Else)
	if err != nil {
		return nil, nil, err
	}
	ev, err = fg.convertForType(ev, re, ct)
	if err != nil {
		return nil, nil, err
	}
	fg.b.Br(merge)
	elseEnd := fg.cur

	fg.useBlock(merge)
	phi := fg.b.Phi(ct)
	fg.b.AddIncoming(phi, thenEnd, tv)
	fg.b.AddIncoming(phi, elseEnd, ev)
	return phi.Result, ft, nil
}

func isAggregateFrontendType(t *frontend.Type) bool {
	return t != nil && (t.Kind == frontend.KStruct || t.Kind == frontend.KUnion)
}

// funcDeclHasAggregateABI reports whether fd passes or returns a struct/union
// by value. Imported DLL functions with such signatures use the Win64 lowered
// carrier ABI, which differs from the internal function-pointer ABI.
func funcDeclHasAggregateABI(fd *frontend.FuncDecl) bool {
	if fd == nil {
		return false
	}
	if isAggregateFrontendType(fd.Ret) {
		return true
	}
	for _, pt := range fd.ParamTypes {
		if isAggregateFrontendType(pt) {
			return true
		}
	}
	return false
}

// aggregateArgTemp evaluates an aggregate call argument and copies it into a
// fresh caller-side temporary for the internal by-value ABI.
func (fg *funcGen) aggregateArgTemp(ae frontend.Expr, paramCore *core.Type) (*core.Value, error) {
	if paramCore == nil || !paramCore.IsPtr() || paramCore.Elem == nil || paramCore.Elem.Kind != core.StructKind {
		return nil, fmt.Errorf("internal: aggregate parameter is not a struct pointer")
	}
	v, at, err := fg.evalExpr(ae)
	if err != nil {
		return nil, err
	}
	if !isAggregateFrontendType(at) {
		return nil, fmt.Errorf("aggregate argument has non-aggregate type")
	}
	if v == nil || v.Type == nil || !v.Type.IsPtr() || v.Type.Elem == nil || !v.Type.Elem.Equal(paramCore.Elem) {
		return nil, fmt.Errorf("aggregate argument type mismatch")
	}
	tmp := fg.b.Alloca(paramCore.Elem, 0)
	if err := fg.emitAggregateCopy(tmp, v, paramCore.Elem); err != nil {
		return nil, err
	}
	return tmp, nil
}

func (fg *funcGen) evalCall(x *frontend.Call) (*core.Value, *frontend.Type, error) {
	// A local/global function-pointer variable shadows a same-named function,
	// exactly as in C; "fp(args)" through such a variable is an indirect call.
	if v := fg.lookupVar(x.Name); v != nil {
		if frontend.FuncTypeOf(v.typ) != nil {
			return fg.evalIndirectCall(&frontend.Ident{Name: x.Name}, x.Args)
		}
		return nil, nil, fmt.Errorf("called object %q is not a function pointer", x.Name)
	}
	if t, ok := fg.cg.globalTyp[x.Name]; ok {
		if frontend.FuncTypeOf(t) != nil {
			return fg.evalIndirectCall(&frontend.Ident{Name: x.Name}, x.Args)
		}
		return nil, nil, fmt.Errorf("called object %q is not a function pointer", x.Name)
	}
	switch x.Name {
	case "va_start":
		return fg.evalVaStart(x)
	case "va_end":
		return fg.evalVaEnd(x)
	case "va_copy":
		return fg.evalVaCopy(x)
	}
	// printf/fprintf specialization targets the x64 goclib lite formatter; on
	// 32-bit targets (RV32) the module is freestanding, so keep the ordinary
	// external variadic call (resolved by the target runtime/QEMU stubs).
	canSpecializePrintf := fg.cg.ti == nil || fg.cg.ti.PointerBits != 32
	if canSpecializePrintf && (x.Name == "printf" || x.Name == "fprintf") && !fg.cg.userFuncs[x.Name] {
		repl := common.SpecializePrintfCall(x, common.PrintfQueries{
			UserDefines:   func(name string) bool { return fg.cg.userFuncs[name] },
			ShadowedByVar: func(name string) bool { return fg.cg.userVarNames[name] },
		})
		if repl != nil {
			return fg.evalCall(repl)
		}
	}
	fn, err := fg.lookupFunction(x.Name)
	if err != nil {
		return nil, nil, err
	}
	fd := fg.cg.funcDeclFor(x.Name)
	if fd == nil {
		return nil, nil, fmt.Errorf("call to undefined function %q", x.Name)
	}
	retType := fd.Ret
	ft := fn.Type
	dllABI := fn.External && fn.ImportLibrary != ""
	// All variadic functions (internal or imported DLL) use the Win64
	// aggregate lowering; non-variadic internal calls keep the pointer-copy
	// internal ABI.
	win64Agg := dllABI || ft.Variadic
	retAgg := isAggregateFrontendType(retType) || frontend.IsBig(retType)
	// Large-aggregate returns use a hidden first sret pointer and a void core
	// return; a small Win64 aggregate returns a raw integer in RAX and is
	// copied back into a caller temporary.
	hiddenSret := retAgg && ft.Ret != nil && ft.Ret.IsVoid()
	smallAggRet := retAgg && !hiddenSret
	if smallAggRet && (ft.Ret == nil || !ft.Ret.IsInt()) {
		return nil, nil, fmt.Errorf("call to %s: aggregate return has no raw integer carrier", x.Name)
	}
	paramCts := ft.Params
	if hiddenSret {
		if len(paramCts) == 0 {
			return nil, nil, fmt.Errorf("call to %s: missing sret core parameter", x.Name)
		}
		paramCts = paramCts[1:]
	}
	if len(x.Args) < len(paramCts) || (!ft.Variadic && len(x.Args) != len(paramCts)) {
		return nil, nil, fmt.Errorf("call to %s: got %d args, want %d", x.Name, len(x.Args), len(paramCts))
	}
	args := make([]*core.Value, 0, len(x.Args)+1)
	var sretTmp *core.Value
	if hiddenSret {
		rct, err := fg.cg.convertType(retType)
		if err != nil {
			return nil, nil, err
		}
		sretTmp = fg.b.Alloca(rct, 0)
		args = append(args, sretTmp)
	}
	for i, ae := range x.Args {
		if i < len(fd.ParamTypes) && frontend.IsBig(fd.ParamTypes[i]) {
			if i >= len(paramCts) {
				return nil, nil, fmt.Errorf("call to %s arg %d: _BitInt parameter has no core carrier", x.Name, i)
			}
			tmp, err := fg.bigArgTemp(ae, fd.ParamTypes[i])
			if err != nil {
				return nil, nil, fmt.Errorf("call to %s arg %d: %w", x.Name, i, err)
			}
			args = append(args, tmp)
			continue
		}
		if i < len(fd.ParamTypes) && isAggregateFrontendType(fd.ParamTypes[i]) {
			pc := paramCts[i]
			if win64Agg && pc.IsInt() {
				raw, err := fg.dllSmallAggregateArg(ae, fd.ParamTypes[i], pc)
				if err != nil {
					return nil, nil, fmt.Errorf("call to %s arg %d: %w", x.Name, i, err)
				}
				args = append(args, raw)
				continue
			}
			tmp, err := fg.aggregateArgTemp(ae, pc)
			if err != nil {
				return nil, nil, fmt.Errorf("call to %s arg %d: %w", x.Name, i, err)
			}
			args = append(args, tmp)
			continue
		}
		v, at, err := fg.evalExpr(ae)
		if err != nil {
			return nil, nil, err
		}
		if i < len(paramCts) {
			v, err = fg.convertForType(v, at, paramCts[i])
			if err != nil {
				return nil, nil, fmt.Errorf("call to %s arg %d: %w", x.Name, i, err)
			}
		} else if ft.Variadic {
			if frontend.IsBig(decayType(at)) {
				return nil, nil, fmt.Errorf("call to %s variadic arg %d: passing _BitInt through variadic arguments is not implemented", x.Name, i)
			}
			if isAggregateFrontendType(decayType(at)) {
				v, err = fg.aggregateVarArg(v, at, win64Agg)
				if err != nil {
					return nil, nil, fmt.Errorf("call to %s variadic arg %d: %w", x.Name, i, err)
				}
			} else {
				v, _, err = fg.promoteVarArg(v, at)
				if err != nil {
					return nil, nil, fmt.Errorf("call to %s variadic arg %d: %w", x.Name, i, err)
				}
			}
		}
		args = append(args, v)
	}
	res := fg.b.Call(fn, args...)
	if hiddenSret {
		return sretTmp, retType, nil
	}
	if smallAggRet {
		tmp, err := fg.aggregateFromRawInt(res, retType, ft.Ret)
		if err != nil {
			return nil, nil, fmt.Errorf("call to %s return: %w", x.Name, err)
		}
		return tmp, retType, nil
	}
	return res, retType, nil
}

// dllSmallAggregateArg evaluates an aggregate argument to an imported DLL
// function whose Win64 size is 1/2/4/8 bytes, loading the object's raw bytes
// into the integer carrier type (passed in a GP/stack slot).
func (fg *funcGen) dllSmallAggregateArg(ae frontend.Expr, paramFT *frontend.Type, rawType *core.Type) (*core.Value, error) {
	if rawType == nil || !rawType.IsInt() || rawType.Bits != 8 && rawType.Bits != 16 && rawType.Bits != 32 && rawType.Bits != 64 {
		return nil, fmt.Errorf("internal: bad DLL aggregate carrier %s", rawType)
	}
	wantCT, err := fg.cg.convertType(paramFT)
	if err != nil {
		return nil, err
	}
	sz, err := fg.cg.ti.SizeOf(wantCT)
	if err != nil {
		return nil, err
	}
	if sz*8 != int64(rawType.Bits) {
		return nil, fmt.Errorf("DLL aggregate carrier %s does not match size %d", rawType, sz)
	}
	v, at, err := fg.evalExpr(ae)
	if err != nil {
		return nil, err
	}
	if !isAggregateFrontendType(at) {
		return nil, fmt.Errorf("aggregate argument has non-aggregate type")
	}
	if v == nil || v.Type == nil || !v.Type.IsPtr() || v.Type.Elem == nil || !v.Type.Elem.Equal(wantCT) {
		return nil, fmt.Errorf("aggregate argument type mismatch")
	}
	rawPtr := fg.b.BitCast(v, core.PtrTo(rawType))
	raw := fg.b.Load(rawPtr, 0, false)
	if raw == nil {
		return nil, fg.b.Err()
	}
	return raw, nil
}

// aggregateFromRawInt receives a small aggregate returned in a raw integer
// register and copies its low bytes into a fresh aggregate temporary.
func (fg *funcGen) aggregateFromRawInt(raw *core.Value, retFT *frontend.Type, rawType *core.Type) (*core.Value, error) {
	if raw == nil || raw.Type == nil || !raw.Type.IsInt() {
		return nil, fmt.Errorf("aggregate return value is not a raw integer")
	}
	if !raw.Type.Equal(rawType) {
		return nil, fmt.Errorf("aggregate return carrier %s, want %s", raw.Type, rawType)
	}
	ct, err := fg.cg.convertType(retFT)
	if err != nil {
		return nil, err
	}
	sz, err := fg.cg.ti.SizeOf(ct)
	if err != nil {
		return nil, err
	}
	if sz*8 != int64(raw.Type.Bits) {
		return nil, fmt.Errorf("aggregate return carrier %s does not match size %d", raw.Type, sz)
	}
	tmp := fg.b.Alloca(ct, 0)
	rawPtr := fg.b.BitCast(tmp, core.PtrTo(raw.Type))
	fg.b.Store(rawPtr, raw, 0, false)
	return tmp, nil
}

// evalIndirectCall evaluates a call through a computed function-pointer value.
// The callee expression is evaluated once before the arguments, matching C.
func (fg *funcGen) evalIndirectCall(callee frontend.Expr, argExprs []frontend.Expr) (*core.Value, *frontend.Type, error) {
	fv, _, err := fg.evalExpr(callee)
	if err != nil {
		return nil, nil, err
	}
	if fv == nil || fv.Type == nil || !fv.Type.IsPtr() || fv.Type.Elem == nil || fv.Type.Elem.Kind != core.FuncKind {
		t := "nil"
		if fv != nil && fv.Type != nil {
			t = fv.Type.String()
		}
		return nil, nil, fmt.Errorf("indirect call target has type %s, want function pointer", t)
	}
	ftCore := fv.Type.Elem
	// Resolve the C-level signature from the callee expression's type.
	ct, err := fg.typeOf(callee)
	if err != nil {
		return nil, nil, err
	}
	ftFront := frontend.FuncTypeOf(decayType(ct))
	if ftFront == nil || ftFront.Ret == nil {
		return nil, nil, fmt.Errorf("cannot resolve indirect call signature")
	}
	retType := ftFront.Ret
	retAgg := isAggregateFrontendType(retType)
	win64Agg := ftCore.Variadic
	hiddenSret := retAgg && ftCore.Ret != nil && ftCore.Ret.IsVoid()
	smallAggRet := retAgg && !hiddenSret
	if smallAggRet && (!win64Agg || ftCore.Ret == nil || !ftCore.Ret.IsInt()) {
		return nil, nil, fmt.Errorf("indirect call: aggregate return has no raw integer carrier")
	}
	paramCts := ftCore.Params
	if hiddenSret {
		if len(paramCts) == 0 {
			return nil, nil, fmt.Errorf("indirect call: missing sret core parameter")
		}
		paramCts = paramCts[1:]
	}
	if len(argExprs) < len(paramCts) || (!ftCore.Variadic && len(argExprs) != len(paramCts)) {
		return nil, nil, fmt.Errorf("indirect call: got %d args, want %d", len(argExprs), len(paramCts))
	}
	args := make([]*core.Value, 0, len(argExprs)+1)
	var sretTmp *core.Value
	if hiddenSret {
		rct, err := fg.cg.convertType(retType)
		if err != nil {
			return nil, nil, err
		}
		sretTmp = fg.b.Alloca(rct, 0)
		args = append(args, sretTmp)
	}
	for i, ae := range argExprs {
		if i < len(ftFront.Params) && isAggregateFrontendType(ftFront.Params[i]) {
			pc := paramCts[i]
			if win64Agg && pc.IsInt() {
				raw, err := fg.dllSmallAggregateArg(ae, ftFront.Params[i], pc)
				if err != nil {
					return nil, nil, fmt.Errorf("indirect call arg %d: %w", i, err)
				}
				args = append(args, raw)
				continue
			}
			tmp, err := fg.aggregateArgTemp(ae, pc)
			if err != nil {
				return nil, nil, fmt.Errorf("indirect call arg %d: %w", i, err)
			}
			args = append(args, tmp)
			continue
		}
		v, at, err := fg.evalExpr(ae)
		if err != nil {
			return nil, nil, err
		}
		if i < len(paramCts) {
			v, err = fg.convertForType(v, at, paramCts[i])
			if err != nil {
				return nil, nil, fmt.Errorf("indirect call arg %d: %w", i, err)
			}
		} else if ftCore.Variadic {
			if isAggregateFrontendType(decayType(at)) {
				v, err = fg.aggregateVarArg(v, at, win64Agg)
				if err != nil {
					return nil, nil, fmt.Errorf("indirect call variadic arg %d: %w", i, err)
				}
			} else {
				v, _, err = fg.promoteVarArg(v, at)
				if err != nil {
					return nil, nil, fmt.Errorf("indirect call variadic arg %d: %w", i, err)
				}
			}
		}
		args = append(args, v)
	}
	res := fg.b.CallIndirect(fv, args...)
	if hiddenSret {
		return sretTmp, retType, nil
	}
	if smallAggRet {
		tmp, err := fg.aggregateFromRawInt(res, retType, ftCore.Ret)
		if err != nil {
			return nil, nil, fmt.Errorf("indirect call return: %w", err)
		}
		return tmp, retType, nil
	}
	return res, retType, nil
}

// aggregateVarArg lowers an aggregate argument in a variadic position under
// the Win64 variadic ABI: 1/2/4/8-byte aggregates travel as raw integer bits
// in the 8-byte slot, while larger aggregates pass a pointer to a caller copy.
func (fg *funcGen) aggregateVarArg(v *core.Value, at *frontend.Type, win64Agg bool) (*core.Value, error) {
	at = decayType(at)
	if !isAggregateFrontendType(at) {
		return nil, fmt.Errorf("variadic aggregate argument has non-aggregate type")
	}
	ct, err := fg.cg.convertType(at)
	if err != nil {
		return nil, err
	}
	if v == nil || v.Type == nil || !v.Type.IsPtr() || v.Type.Elem == nil || !v.Type.Elem.Equal(ct) {
		return nil, fmt.Errorf("aggregate variadic argument has unexpected address type")
	}
	if win64Agg {
		raw, small, err := fg.cg.dllRawAggType(ct)
		if err != nil {
			return nil, err
		}
		if small {
			ptr := fg.b.BitCast(v, core.PtrTo(raw))
			rawVal := fg.b.Load(ptr, 0, false)
			if rawVal == nil {
				return nil, fg.b.Err()
			}
			return rawVal, nil
		}
	}
	tmp := fg.b.Alloca(ct, 0)
	if err := fg.emitAggregateCopy(tmp, v, ct); err != nil {
		return nil, err
	}
	return tmp, nil
}

// promoteVarArg applies the C default argument promotions to an argument in a
// variadic position: float becomes double, and bool/char/short become int.
// Aggregates are handled separately by aggregateVarArg.
func (fg *funcGen) promoteVarArg(v *core.Value, at *frontend.Type) (*core.Value, *frontend.Type, error) {
	at = decayType(at)
	if at == nil {
		return nil, nil, fmt.Errorf("variadic argument has no type")
	}
	if isAggregateFrontendType(at) {
		return nil, nil, fmt.Errorf("passing aggregate type by value to variadic parameters is not implemented")
	}
	switch at.Kind {
	case frontend.KFloat:
		nv, err := fg.convertValue(v, core.F64)
		if err != nil {
			return nil, nil, err
		}
		return nv, frontend.DoubleType(), nil
	case frontend.KDouble, frontend.KLongDouble:
		ct, err := fg.cg.convertType(at)
		if err != nil {
			return nil, nil, err
		}
		nv, err := fg.convertValue(v, ct)
		if err != nil {
			return nil, nil, err
		}
		return nv, at, nil
	case frontend.KBool, frontend.KInt:
		if at.Kind == frontend.KBool || at.Width < 4 {
			nv, err := fg.convertValue(v, core.I32)
			if err != nil {
				return nil, nil, err
			}
			return nv, frontend.IntType(), nil
		}
		ct, err := fg.cg.convertType(at)
		if err != nil {
			return nil, nil, err
		}
		nv, err := fg.convertValue(v, ct)
		if err != nil {
			return nil, nil, err
		}
		return nv, at, nil
	case frontend.KPtr:
		ct, err := fg.cg.convertType(at)
		if err != nil {
			return nil, nil, err
		}
		nv, err := fg.convertValue(v, ct)
		if err != nil {
			return nil, nil, err
		}
		return nv, at, nil
	}
	return nil, nil, fmt.Errorf("unsupported variadic argument type %s", typeName(at))
}

func (fg *funcGen) vaListAddr(ap frontend.Expr, what string) (*core.Value, error) {
	addr, typ, err := fg.evalLValue(ap)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if typ == nil || typ.Kind != frontend.KPtr {
		return nil, fmt.Errorf("%s first argument must be a va_list lvalue", what)
	}
	ct, err := fg.cg.convertType(typ)
	if err != nil {
		return nil, err
	}
	if !ct.IsPtr() || ct.Elem == nil || !ct.Elem.Equal(core.I8) {
		return nil, fmt.Errorf("%s requires a char* va_list cursor, got %s", what, ct)
	}
	if addr == nil || !addr.Type.IsPtr() || !addr.Type.Elem.Equal(ct) {
		return nil, fmt.Errorf("%s va_list storage has unexpected type", what)
	}
	return addr, nil
}

func (fg *funcGen) evalVaStart(x *frontend.Call) (*core.Value, *frontend.Type, error) {
	if !fg.fd.Variadic {
		return nil, nil, fmt.Errorf("va_start used in a non-variadic function")
	}
	if len(x.Args) < 1 {
		return nil, nil, fmt.Errorf("va_start requires a va_list argument")
	}
	apAddr, err := fg.vaListAddr(x.Args[0], "va_start")
	if err != nil {
		return nil, nil, err
	}
	first := fg.b.VaStart()
	if first == nil {
		return nil, nil, fg.b.Err()
	}
	fg.b.Store(apAddr, first, 0, false)
	return fg.b.ConstInt(0, core.I32), frontend.IntType(), nil
}

func (fg *funcGen) evalVaEnd(x *frontend.Call) (*core.Value, *frontend.Type, error) {
	if len(x.Args) < 1 {
		return nil, nil, fmt.Errorf("va_end requires a va_list argument")
	}
	if _, err := fg.vaListAddr(x.Args[0], "va_end"); err != nil {
		return nil, nil, err
	}
	return fg.b.ConstInt(0, core.I32), frontend.IntType(), nil
}

// isSysV64VA reports whether the target uses the System V AMD64 va_list
// layout (a 24-byte struct holding gp_offset/fp_offset/overflow_arg_area/
// reg_save_area). Windows x64 and 32-bit targets keep the flat cursor form.
func (fg *funcGen) isSysV64VA() bool {
	ti := fg.cg.ti
	return ti != nil && ti.PointerBits == 64 && ti.Name == "x86_64-linux"
}

func (fg *funcGen) vaFieldPtr(base *core.Value, off int64, typ *core.Type) *core.Value {
	ip := fg.b.PtrToInt(base, core.I64)
	if off != 0 {
		ip = fg.b.Add(ip, fg.b.ConstInt(off, core.I64))
	}
	return fg.b.IntToPtr(ip, core.PtrTo(typ))
}

func (fg *funcGen) evalVaCopy(x *frontend.Call) (*core.Value, *frontend.Type, error) {
	if len(x.Args) < 2 {
		return nil, nil, fmt.Errorf("va_copy requires destination and source va_list arguments")
	}
	// Evaluate the source before the destination, matching the builtin's
	// read-then-write contract (and tolerating va_copy(a, a)).
	srcAddr, err := fg.vaListAddr(x.Args[1], "va_copy")
	if err != nil {
		return nil, nil, err
	}
	src, _, err := fg.loadLValue(srcAddr, frontend.PtrType(frontend.CharType()))
	if err != nil {
		return nil, nil, err
	}
	dstAddr, err := fg.vaListAddr(x.Args[0], "va_copy")
	if err != nil {
		return nil, nil, err
	}
	if fg.isSysV64VA() {
		// SysV va_list values are pointers to a 24-byte state struct. Copy the
		// three 8-byte words into fresh storage so the two cursors never alias.
		raw := fg.b.Alloca(core.ArrayOf(core.I8, 24), 8)
		dstPtr := fg.b.BitCast(raw, core.PtrTo(core.I8))
		if src == nil || raw == nil || dstPtr == nil {
			return nil, nil, fg.b.Err()
		}
		for _, off := range []int64{0, 8, 16} {
			sp := fg.b.BitCast(fg.b.GEP(src, fg.b.ConstInt(off, core.I64)), core.PtrTo(core.I64))
			dp := fg.b.BitCast(fg.b.GEP(dstPtr, fg.b.ConstInt(off, core.I64)), core.PtrTo(core.I64))
			word := fg.b.Load(sp, 0, false)
			if word == nil {
				return nil, nil, fg.b.Err()
			}
			fg.b.Store(dp, word, 0, false)
		}
		fg.b.Store(dstAddr, dstPtr, 0, false)
		return fg.b.ConstInt(0, core.I32), frontend.IntType(), nil
	}
	dstCt, err := fg.cg.convertType(frontend.PtrType(frontend.CharType()))
	if err != nil {
		return nil, nil, err
	}
	v, err := fg.convertValue(src, dstCt)
	if err != nil {
		return nil, nil, err
	}
	fg.b.Store(dstAddr, v, 0, false)
	return fg.b.ConstInt(0, core.I32), frontend.IntType(), nil
}

// evalVaArg32 lowers va_arg for 32-bit targets. The va_list cursor points
// directly at the callee's contiguous a0..a7 save area followed by incoming
// stack arguments, using 4-byte slots (8-byte for 64-bit integer values).
func (fg *funcGen) evalVaArg32(apAddr, cursor *core.Value, ct *core.Type, ft *frontend.Type) (*core.Value, *frontend.Type, error) {
	idxT := fg.cg.ptrIndexCoreType()
	align8 := func(v *core.Value) *core.Value {
		ip := fg.b.PtrToInt(v, idxT)
		ip = fg.b.Add(ip, fg.b.ConstInt(7, idxT))
		ip = fg.b.And(ip, fg.b.ConstInt(-8, idxT))
		return fg.b.IntToPtr(ip, v.Type)
	}
	if isAggregateFrontendType(ft) {
		// Variadic aggregates follow the same lowered convention as the
		// caller's aggregateVarArg: 1/2/4/8-byte aggregates are stored as raw
		// integer bits in a slot (8-byte aggregates are 8-byte aligned);
		// larger aggregates carry a pointer to a caller-made copy which is
		// copied into a fresh callee temporary.
		rawT, small, err := fg.cg.dllRawAggType(ct)
		if err != nil {
			return nil, nil, err
		}
		tmp := fg.b.Alloca(ct, 0)
		if small {
			step := int64(4)
			if rawT.Bits == 64 {
				step = 8
				cursor = align8(cursor)
			}
			slotPtr := fg.b.BitCast(cursor, core.PtrTo(rawT))
			raw := fg.b.Load(slotPtr, 0, false)
			next := fg.b.GEP(cursor, fg.b.ConstInt(step, idxT))
			if raw == nil || next == nil {
				return nil, nil, fg.b.Err()
			}
			fg.b.Store(apAddr, next, 0, false)
			ptr := fg.b.BitCast(tmp, core.PtrTo(rawT))
			fg.b.Store(ptr, raw, 0, false)
			return tmp, ft, nil
		}
		slotPtr := fg.b.BitCast(cursor, core.PtrTo(core.U32))
		raw := fg.b.Load(slotPtr, 0, false)
		next := fg.b.GEP(cursor, fg.b.ConstInt(4, idxT))
		if raw == nil || next == nil {
			return nil, nil, fg.b.Err()
		}
		fg.b.Store(apAddr, next, 0, false)
		src := fg.b.IntToPtr(raw, core.PtrTo(ct))
		if err := fg.emitAggregateCopy(tmp, src, ct); err != nil {
			return nil, nil, err
		}
		return tmp, ft, nil
	}
	var loadT *core.Type
	step := int64(4)
	twoWord := false
	switch {
	case ct.IsFloat() && ct.Bits == 64:
		loadT = core.I64
		step = 8
		twoWord = true
	case ct.IsFloat() && ct.Bits == 32:
		loadT = core.I32
	case ct.IsInt() && ct.Bits == 64:
		loadT = core.I64
		step = 8
		twoWord = true
	default:
		loadT = core.I32
	}
	if twoWord {
		// 64-bit va_arg values are 8-byte aligned; insert the same padding
		// word that call lowering inserts for an odd variadic argument word
		// index.
		cursor = align8(cursor)
	}
	slotPtr := fg.b.BitCast(cursor, core.PtrTo(loadT))
	raw := fg.b.Load(slotPtr, 0, false)
	next := fg.b.GEP(cursor, fg.b.ConstInt(step, idxT))
	if raw == nil || next == nil {
		return nil, nil, fg.b.Err()
	}
	fg.b.Store(apAddr, next, 0, false)
	var val *core.Value
	switch {
	case ct.IsPtr():
		val = fg.b.IntToPtr(raw, ct)
	case ct.IsFloat():
		val = fg.b.BitCast(raw, ct)
	case ct.IsInt():
		if ct.Bits == 64 {
			if raw.Type.Equal(ct) {
				val = raw
			} else {
				val = fg.b.BitCast(raw, ct)
			}
		} else if ct.Bits < 32 {
			val = fg.b.Trunc(raw, ct)
		} else if raw.Type.Equal(ct) {
			val = raw
		} else {
			val = fg.b.BitCast(raw, ct)
		}
	default:
		return nil, nil, fmt.Errorf("va_arg of core type %s is not implemented on 32-bit targets", ct)
	}
	if val == nil {
		return nil, nil, fg.b.Err()
	}
	return val, ft, nil
}

// evalVaArgSysV implements SysV64 va_arg over the standard 24-byte va_list
// state: gp_offset selects the next GP register save slot (<48), fp_offset the
// next SSE slot (<176), and overflow_arg_area the stack arguments after named
// parameters. Values fetched from the overflow area advance by one 8-byte slot.
func (fg *funcGen) evalVaArgSysV(state *core.Value, ct *core.Type, ft *frontend.Type) (*core.Value, *frontend.Type, error) {
	if isAggregateFrontendType(ft) {
		return nil, nil, fmt.Errorf("va_arg of aggregate type %s is not implemented on SysV64", typeName(ft))
	}
	ptrT := core.PtrTo(core.I8)
	loadField := func(off int64, typ *core.Type) *core.Value {
		return fg.b.Load(fg.vaFieldPtr(state, off, typ), 0, false)
	}
	overflowPtr := loadField(8, ptrT)
	regSavePtr := loadField(16, ptrT)
	if overflowPtr == nil || regSavePtr == nil {
		return nil, nil, fg.b.Err()
	}
	overflowI := fg.b.PtrToInt(overflowPtr, core.I64)
	regSaveI := fg.b.PtrToInt(regSavePtr, core.I64)
	nextOverflow := func(ok *core.Value) *core.Value {
		add := fg.b.Add(overflowI, fg.b.ConstInt(8, core.I64))
		return fg.b.Select(ok, overflowI, add)
	}
	storeState := func(fieldOff int64, typ *core.Type, val *core.Value) {
		if val != nil {
			fg.b.Store(fg.vaFieldPtr(state, fieldOff, typ), val, 0, false)
		}
	}

	if ct.IsFloat() && (ct.Bits == 32 || ct.Bits == 64) {
		fp := loadField(4, core.I32)
		if fp == nil {
			return nil, nil, fg.b.Err()
		}
		ok := fg.b.ICmp(core.CmpUlt, fp, fg.b.ConstInt(176, core.I32))
		regAddr := fg.b.Add(regSaveI, fg.b.ZExt(fp, core.I64))
		slot := fg.b.Select(ok, regAddr, overflowI)
		slotPtr := fg.b.IntToPtr(slot, core.PtrTo(ct))
		val := fg.b.Load(slotPtr, 0, false)
		nextFp := fg.b.Add(fp, fg.b.ConstInt(16, core.I32))
		newFp := fg.b.Select(ok, nextFp, fp)
		newOverflow := nextOverflow(ok)
		if val == nil || newFp == nil || newOverflow == nil || ok == nil {
			return nil, nil, fg.b.Err()
		}
		storeState(4, core.I32, newFp)
		storeState(8, ptrT, fg.b.IntToPtr(newOverflow, ptrT))
		return val, ft, nil
	}

	gp := loadField(0, core.I32)
	if gp == nil {
		return nil, nil, fg.b.Err()
	}
	ok := fg.b.ICmp(core.CmpUlt, gp, fg.b.ConstInt(48, core.I32))
	regAddr := fg.b.Add(regSaveI, fg.b.ZExt(gp, core.I64))
	slot := fg.b.Select(ok, regAddr, overflowI)
	slotPtr := fg.b.IntToPtr(slot, core.PtrTo(core.I64))
	raw := fg.b.Load(slotPtr, 0, false)
	nextGp := fg.b.Add(gp, fg.b.ConstInt(8, core.I32))
	newGp := fg.b.Select(ok, nextGp, gp)
	newOverflow := nextOverflow(ok)
	if raw == nil || newGp == nil || newOverflow == nil || ok == nil {
		return nil, nil, fg.b.Err()
	}
	storeState(0, core.I32, newGp)
	storeState(8, ptrT, fg.b.IntToPtr(newOverflow, ptrT))

	var val *core.Value
	switch {
	case ct.IsPtr():
		val = fg.b.IntToPtr(raw, ct)
	case ct.IsInt():
		if ct.Bits == 64 {
			if raw.Type.Equal(ct) {
				val = raw
			} else {
				val = fg.b.BitCast(raw, ct)
			}
		} else if ct.Bits < 64 {
			val = fg.b.Trunc(raw, ct)
		} else {
			return nil, nil, fmt.Errorf("va_arg of core type %s is not implemented on SysV64", ct)
		}
	default:
		return nil, nil, fmt.Errorf("va_arg of core type %s is not implemented on SysV64", ct)
	}
	if val == nil {
		return nil, nil, fg.b.Err()
	}
	return val, ft, nil
}

// evalVaArg lowers va_arg(ap, T) using the flat 8-byte argument-slot cursor:
// load the cursor from the va_list lvalue, read one 8-byte slot, advance the
// cursor by 8, store it back, and reinterpret the raw bits as T.
func (fg *funcGen) evalVaArg(x *frontend.VaArgExpr) (*core.Value, *frontend.Type, error) {
	if x == nil || x.Typ == nil {
		return nil, nil, fmt.Errorf("va_arg has no target type")
	}
	if x.Typ.Kind == frontend.KArr || x.Typ.Kind == frontend.KFunc || x.Typ.Kind == frontend.KVoid {
		return nil, nil, fmt.Errorf("va_arg of type %s is not implemented", typeName(x.Typ))
	}
	ct, err := fg.cg.convertType(x.Typ)
	if err != nil {
		return nil, nil, err
	}
	apAddr, err := fg.vaListAddr(x.Ap, "va_arg")
	if err != nil {
		return nil, nil, err
	}
	cursor := fg.b.Load(apAddr, 0, false)
	if cursor == nil {
		return nil, nil, fg.b.Err()
	}
	if fg.isSysV64VA() {
		return fg.evalVaArgSysV(cursor, ct, x.Typ)
	}
	if fg.cg.ti != nil && fg.cg.ti.PointerBits == 32 {
		return fg.evalVaArg32(apAddr, cursor, ct, x.Typ)
	}
	slotPtr := fg.b.BitCast(cursor, core.PtrTo(core.I64))
	raw := fg.b.Load(slotPtr, 0, false)
	next := fg.b.GEP(cursor, fg.b.ConstInt(8, core.I64))
	if raw == nil || next == nil {
		return nil, nil, fg.b.Err()
	}
	fg.b.Store(apAddr, next, 0, false)

	if isAggregateFrontendType(x.Typ) {
		// Win64 variadic aggregate representation: 1/2/4/8-byte aggregates
		// live as raw integer bits in the slot; larger aggregates occupy the
		// slot with a pointer to a caller copy (copy bytes into a fresh
		// callee temporary and return its address).
		rawT, small, err := fg.cg.dllRawAggType(ct)
		if err != nil {
			return nil, nil, err
		}
		tmp := fg.b.Alloca(ct, 0)
		if small {
			var bits *core.Value
			switch {
			case raw.Type.Equal(rawT):
				bits = raw
			case rawT.Bits == 64:
				bits = fg.b.BitCast(raw, rawT)
			default:
				bits = fg.b.Trunc(raw, rawT)
			}
			ptr := fg.b.BitCast(tmp, core.PtrTo(rawT))
			fg.b.Store(ptr, bits, 0, false)
			return tmp, x.Typ, nil
		}
		src := fg.b.IntToPtr(raw, core.PtrTo(ct))
		if err := fg.emitAggregateCopy(tmp, src, ct); err != nil {
			return nil, nil, err
		}
		return tmp, x.Typ, nil
	}

	var val *core.Value
	switch {
	case ct.IsPtr():
		val = fg.b.IntToPtr(raw, ct)
	case ct.IsInt():
		if ct.Bits == 64 {
			if raw.Type.Equal(ct) {
				val = raw
			} else {
				val = fg.b.BitCast(raw, ct)
			}
		} else {
			val = fg.b.Trunc(raw, ct)
		}
	case ct.IsFloat():
		if ct.Bits == 64 {
			val = fg.b.BitCast(raw, ct)
		} else {
			low := fg.b.Trunc(raw, core.I32)
			val = fg.b.BitCast(low, ct)
		}
	default:
		return nil, nil, fmt.Errorf("va_arg of core type %s is not implemented", ct)
	}
	if val == nil {
		return nil, nil, fg.b.Err()
	}
	return val, x.Typ, nil
}
