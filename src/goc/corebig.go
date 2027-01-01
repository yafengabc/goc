package compiler

import (
	"fmt"

	"goc/core"
	"goc/frontend"
)

// _BitInt(N) support for the core x64 front end. A value is a little-endian
// array of ceil(N/64) i64 words in memory; expressions yield the value's
// address plus its frontend KBitInt type, and arithmetic calls the goclib
// __goclib_bi_* helpers.

func bigWordCount(t *frontend.Type) int {
	if t == nil || t.Bits <= 0 {
		return 1
	}
	return (t.Bits + 63) / 64
}

func bigSignedFlag(t *frontend.Type) int64 {
	if t != nil && t.Signed {
		return 1
	}
	return 0
}

func (fg *funcGen) bigAsWordPtr(v *core.Value) (*core.Value, error) {
	if v == nil || v.Type == nil || !v.Type.IsPtr() {
		return nil, fmt.Errorf("_BitInt value is not addressable")
	}
	dst := core.PtrTo(core.U64)
	if v.Type.Equal(dst) {
		return v, nil
	}
	out := fg.b.BitCast(v, dst)
	if err := fg.b.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (fg *funcGen) bigAlloc(t *frontend.Type) (*core.Value, error) {
	ct, err := fg.cg.convertType(t)
	if err != nil {
		return nil, err
	}
	addr := fg.b.Alloca(ct, 0)
	if err := fg.b.Err(); err != nil {
		return nil, err
	}
	return addr, nil
}

func (fg *funcGen) bigCopyWords(dst, src *core.Value, words int) error {
	dp, err := fg.bigAsWordPtr(dst)
	if err != nil {
		return err
	}
	sp, err := fg.bigAsWordPtr(src)
	if err != nil {
		return err
	}
	for i := 0; i < words; i++ {
		idx := fg.b.ConstInt(int64(i), core.I64)
		spi := fg.b.GEP(sp, idx)
		dpi := fg.b.GEP(dp, idx)
		val := fg.b.Load(spi, 0, false)
		fg.b.Store(dpi, val, 0, false)
	}
	return fg.b.Err()
}

func (fg *funcGen) emitBigLocalInit(addr *core.Value, typ *frontend.Type, init frontend.Expr) error {
	expr := init
	if bi, ok := expr.(*frontend.BraceInit); ok {
		if len(bi.Elems) == 0 {
			return fg.bigZero(addr, typ)
		}
		if len(bi.Elems) != 1 || bi.Elems[0].Desig != "" || bi.Elems[0].DesigIdx >= 0 {
			return fmt.Errorf("invalid braced initializer for _BitInt")
		}
		expr = bi.Elems[0].E
	}
	if expr == nil {
		return nil
	}
	v, vt, err := fg.evalExpr(expr)
	if err != nil {
		return err
	}
	d := decayType(vt)
	if !frontend.IsBig(d) && (d == nil || (d.Kind != frontend.KInt && d.Kind != frontend.KBool)) {
		return fmt.Errorf("cannot initialize _BitInt from %s", typeName(vt))
	}
	return fg.bigCopyConverted(addr, v, d, typ)
}

func (fg *funcGen) bigZero(addr *core.Value, t *frontend.Type) error {
	dp, err := fg.bigAsWordPtr(addr)
	if err != nil {
		return err
	}
	z := fg.b.ConstInt(0, core.U64)
	for i := 0; i < bigWordCount(t); i++ {
		idx := fg.b.ConstInt(int64(i), core.I64)
		fg.b.Store(fg.b.GEP(dp, idx), z, 0, false)
	}
	return fg.b.Err()
}

func (fg *funcGen) bigCopyConverted(dstAddr, v *core.Value, from, to *frontend.Type) error {
	src, err := fg.bigConvertTo(v, from, to)
	if err != nil {
		return err
	}
	return fg.bigCopyWords(dstAddr, src, bigWordCount(to))
}

func (fg *funcGen) bigArgTemp(ae frontend.Expr, paramFT *frontend.Type) (*core.Value, error) {
	v, at, err := fg.evalExpr(ae)
	if err != nil {
		return nil, err
	}
	if !frontend.IsBig(decayType(at)) {
		d := decayType(at)
		if d == nil || (d.Kind != frontend.KInt && d.Kind != frontend.KBool) {
			return nil, fmt.Errorf("argument of type %s cannot be passed to _BitInt parameter", typeName(at))
		}
	}
	tmp, err := fg.bigAlloc(paramFT)
	if err != nil {
		return nil, err
	}
	if err := fg.bigCopyConverted(tmp, v, decayType(at), paramFT); err != nil {
		return nil, err
	}
	return tmp, nil
}

func (fg *funcGen) bigCallHelper(name string, args ...*core.Value) (*core.Value, error) {
	fn, err := fg.lookupFunction(name)
	if err != nil {
		return nil, err
	}
	if fn.Type == nil || len(fn.Type.Params) != len(args) {
		return nil, fmt.Errorf("_BitInt helper %s: argument shape mismatch", name)
	}
	cargs := make([]*core.Value, len(args))
	for i, a := range args {
		cv, err := fg.convertValue(a, fn.Type.Params[i])
		if err != nil {
			return nil, fmt.Errorf("%s arg %d: %w", name, i, err)
		}
		cargs[i] = cv
	}
	res := fg.b.Call(fn, cargs...)
	if err := fg.b.Err(); err != nil {
		return nil, err
	}
	if fn.Type.Ret == nil || fn.Type.Ret.IsVoid() {
		return nil, nil
	}
	if res == nil {
		return nil, fmt.Errorf("_BitInt helper %s produced no result", name)
	}
	return res, nil
}

// bigScalarToI64 converts a scalar integer value to an i64 value and reports
// whether the source type was signed.
func (fg *funcGen) bigScalarToI64(v *core.Value, ft *frontend.Type) (*core.Value, bool, error) {
	if v == nil || v.Type == nil || !v.Type.IsInt() {
		return nil, false, fmt.Errorf("_BitInt conversion requires an integer operand")
	}
	if ft != nil && (ft.Kind == frontend.KFloat || ft.Kind == frontend.KDouble || ft.Kind == frontend.KLongDouble) {
		return nil, false, fmt.Errorf("floating operands with _BitInt are not supported")
	}
	signed := v.Type.Signed
	if ft != nil {
		switch ft.Kind {
		case frontend.KInt:
			signed = ft.Signed
		case frontend.KBool:
			signed = false
		}
	}
	if v.Type.Bits == 64 {
		if v.Type.Equal(core.I64) {
			return v, signed, nil
		}
		return fg.b.BitCast(v, core.I64), signed, nil
	}
	var out *core.Value
	if signed {
		out = fg.b.SExt(v, core.I64)
	} else {
		out = fg.b.ZExt(v, core.I64)
	}
	if err := fg.b.Err(); err != nil {
		return nil, false, err
	}
	return out, signed, nil
}

// bigConvertTo materialises v (of frontend type from) as a _BitInt of target
// type to, returning a pointer to the converted words.
func (fg *funcGen) bigConvertTo(v *core.Value, from, to *frontend.Type) (*core.Value, error) {
	if to == nil || to.Kind != frontend.KBitInt {
		return nil, fmt.Errorf("_BitInt conversion target is not a _BitInt type")
	}
	if frontend.IsBig(from) {
		if from.Bits == to.Bits {
			return v, nil
		}
		dst, err := fg.bigAlloc(to)
		if err != nil {
			return nil, err
		}
		dp, err := fg.bigAsWordPtr(dst)
		if err != nil {
			return nil, err
		}
		sp, err := fg.bigAsWordPtr(v)
		if err != nil {
			return nil, err
		}
		_, err = fg.bigCallHelper("__goclib_bi_conv", dp, sp,
			fg.b.ConstInt(int64(to.Bits), core.I64),
			fg.b.ConstInt(bigSignedFlag(to), core.I64),
			fg.b.ConstInt(int64(from.Bits), core.I64),
			fg.b.ConstInt(bigSignedFlag(from), core.I64))
		if err != nil {
			return nil, err
		}
		return dst, nil
	}
	v64, srcSigned, err := fg.bigScalarToI64(v, from)
	if err != nil {
		return nil, err
	}
	tmp := fg.b.Alloca(core.I64, 0)
	fg.b.Store(tmp, v64, 0, false)
	tmpP := fg.b.BitCast(tmp, core.PtrTo(core.U64))
	dst, err := fg.bigAlloc(to)
	if err != nil {
		return nil, err
	}
	dp, err := fg.bigAsWordPtr(dst)
	if err != nil {
		return nil, err
	}
	var srcSG int64
	if srcSigned {
		srcSG = 1
	}
	if _, err := fg.bigCallHelper("__goclib_bi_conv", dp, tmpP,
		fg.b.ConstInt(int64(to.Bits), core.I64),
		fg.b.ConstInt(bigSignedFlag(to), core.I64),
		fg.b.ConstInt(64, core.I64),
		fg.b.ConstInt(srcSG, core.I64)); err != nil {
		return nil, err
	}
	return dst, nil
}

func (fg *funcGen) bigToScalar(v *core.Value, from, to *frontend.Type) (*core.Value, error) {
	sp, err := fg.bigAsWordPtr(v)
	if err != nil {
		return nil, err
	}
	raw, err := fg.bigCallHelper("__goclib_bi_to_i64", sp,
		fg.b.ConstInt(int64(bigWordCount(from)), core.I64))
	if err != nil {
		return nil, err
	}
	if raw == nil || !raw.Type.IsInt() {
		return nil, fmt.Errorf("_BitInt to_i64 returned a non-integer")
	}
	ct, err := fg.cg.convertType(to)
	if err != nil {
		return nil, err
	}
	out, err := fg.convertValue(raw, ct)
	if err != nil {
		return nil, err
	}
	return out, nil
}

func (fg *funcGen) bigTruth(v *core.Value, t *frontend.Type) (*core.Value, error) {
	sp, err := fg.bigAsWordPtr(v)
	if err != nil {
		return nil, err
	}
	zero, err := fg.bigCallHelper("__goclib_bi_is_zero", sp,
		fg.b.ConstInt(int64(bigWordCount(t)), core.I64))
	if err != nil {
		return nil, err
	}
	if zero == nil || !zero.Type.IsInt() {
		return nil, fmt.Errorf("_BitInt is_zero returned a non-integer")
	}
	res := fg.b.ICmp(core.CmpEq, zero, fg.b.ConstInt(0, zero.Type))
	if err := fg.b.Err(); err != nil {
		return nil, err
	}
	return res, nil
}

func (fg *funcGen) evalBigUnary(op string, v *core.Value, t *frontend.Type) (*core.Value, *frontend.Type, error) {
	if op == "!" {
		sp, err := fg.bigAsWordPtr(v)
		if err != nil {
			return nil, nil, err
		}
		zero, err := fg.bigCallHelper("__goclib_bi_is_zero", sp,
			fg.b.ConstInt(int64(bigWordCount(t)), core.I64))
		if err != nil {
			return nil, nil, err
		}
		b := fg.b.ICmp(core.CmpNe, zero, fg.b.ConstInt(0, zero.Type))
		res := fg.b.ZExt(b, core.I32)
		if err := fg.b.Err(); err != nil {
			return nil, nil, err
		}
		return res, frontend.IntType(), nil
	}
	if op == "+" {
		return v, t, nil
	}
	if op != "-" && op != "~" {
		return nil, nil, fmt.Errorf("unsupported unary %q on _BitInt", op)
	}
	src, err := fg.bigConvertTo(v, t, t)
	if err != nil {
		return nil, nil, err
	}
	dst, err := fg.bigAlloc(t)
	if err != nil {
		return nil, nil, err
	}
	dp, err := fg.bigAsWordPtr(dst)
	if err != nil {
		return nil, nil, err
	}
	sp, err := fg.bigAsWordPtr(src)
	if err != nil {
		return nil, nil, err
	}
	name := "__goclib_bi_neg"
	if op == "~" {
		name = "__goclib_bi_not"
	}
	if _, err := fg.bigCallHelper(name, dp, sp,
		fg.b.ConstInt(int64(bigWordCount(t)), core.I64)); err != nil {
		return nil, nil, err
	}
	return dst, t, nil
}

func (fg *funcGen) evalBigBinary(op string, lv *core.Value, lt *frontend.Type, rv *core.Value, rt *frontend.Type) (*core.Value, *frontend.Type, error) {
	switch op {
	case "==", "!=", "<", "<=", ">", ">=":
		w := 1
		if frontend.IsBig(lt) && bigWordCount(lt) > w {
			w = bigWordCount(lt)
		}
		if frontend.IsBig(rt) && bigWordCount(rt) > w {
			w = bigWordCount(rt)
		}
		var bothSigned bool
		switch {
		case frontend.IsBig(lt) && frontend.IsBig(rt):
			bothSigned = lt.Signed && rt.Signed
		case frontend.IsBig(lt):
			bothSigned = lt.Signed
		case frontend.IsBig(rt):
			bothSigned = rt.Signed
		}
		commonT := &frontend.Type{Kind: frontend.KBitInt, Bits: w * 64, Signed: bothSigned}
		lp, err := fg.bigConvertTo(lv, lt, commonT)
		if err != nil {
			return nil, nil, err
		}
		rp, err := fg.bigConvertTo(rv, rt, commonT)
		if err != nil {
			return nil, nil, err
		}
		lw, err := fg.bigAsWordPtr(lp)
		if err != nil {
			return nil, nil, err
		}
		rw, err := fg.bigAsWordPtr(rp)
		if err != nil {
			return nil, nil, err
		}
		cmpv, err := fg.bigCallHelper("__goclib_bi_cmp", lw, rw,
			fg.b.ConstInt(int64(bigWordCount(commonT)), core.I64),
			fg.b.ConstInt(bigSignedFlag(commonT), core.I64))
		if err != nil {
			return nil, nil, err
		}
		var pred core.CmpPred
		switch op {
		case "==":
			pred = core.CmpEq
		case "!=":
			pred = core.CmpNe
		case "<":
			pred = core.CmpSlt
		case "<=":
			pred = core.CmpSle
		case ">":
			pred = core.CmpSgt
		case ">=":
			pred = core.CmpSge
		}
		b := fg.b.ICmp(pred, cmpv, fg.b.ConstInt(0, cmpv.Type))
		res := fg.b.ZExt(b, core.I32)
		if err := fg.b.Err(); err != nil {
			return nil, nil, err
		}
		return res, frontend.IntType(), nil
	case "<<", ">>":
		if !frontend.IsBig(lt) {
			return nil, nil, fmt.Errorf("left operand of %q must be a _BitInt", op)
		}
		if frontend.IsBig(rt) {
			return nil, nil, fmt.Errorf("_BitInt shift counts are not supported")
		}
		resT := lt
		lp, err := fg.bigConvertTo(lv, lt, resT)
		if err != nil {
			return nil, nil, err
		}
		lw, err := fg.bigAsWordPtr(lp)
		if err != nil {
			return nil, nil, err
		}
		cnt, _, err := fg.bigScalarToI64(rv, rt)
		if err != nil {
			return nil, nil, err
		}
		cnt = fg.b.BitCast(cnt, core.U64)
		dst, err := fg.bigAlloc(resT)
		if err != nil {
			return nil, nil, err
		}
		dp, err := fg.bigAsWordPtr(dst)
		if err != nil {
			return nil, nil, err
		}
		name := "__goclib_bi_shl"
		if op == ">>" {
			name = "__goclib_bi_shr_u"
			if resT.Signed {
				name = "__goclib_bi_shr_s"
			}
		}
		if _, err := fg.bigCallHelper(name, dp, lw, cnt,
			fg.b.ConstInt(int64(bigWordCount(resT)), core.I64)); err != nil {
			return nil, nil, err
		}
		return dst, resT, nil
	}
	resT := frontend.BigArithResult(op, lt, rt)
	if !frontend.IsBig(resT) {
		return nil, nil, fmt.Errorf("unsupported _BitInt operator %q", op)
	}
	lp, err := fg.bigConvertTo(lv, lt, resT)
	if err != nil {
		return nil, nil, err
	}
	rp, err := fg.bigConvertTo(rv, rt, resT)
	if err != nil {
		return nil, nil, err
	}
	lw, err := fg.bigAsWordPtr(lp)
	if err != nil {
		return nil, nil, err
	}
	rw, err := fg.bigAsWordPtr(rp)
	if err != nil {
		return nil, nil, err
	}
	dst, err := fg.bigAlloc(resT)
	if err != nil {
		return nil, nil, err
	}
	dp, err := fg.bigAsWordPtr(dst)
	if err != nil {
		return nil, nil, err
	}
	var name string
	switch op {
	case "+":
		name = "__goclib_bi_add"
	case "-":
		name = "__goclib_bi_sub"
	case "*":
		name = "__goclib_bi_mul"
	case "&":
		name = "__goclib_bi_and"
	case "|":
		name = "__goclib_bi_or"
	case "^":
		name = "__goclib_bi_xor"
	case "/":
		name = "__goclib_bi_div_u"
		if resT.Signed {
			name = "__goclib_bi_div_s"
		}
	case "%":
		name = "__goclib_bi_mod_u"
		if resT.Signed {
			name = "__goclib_bi_mod_s"
		}
	default:
		return nil, nil, fmt.Errorf("unsupported _BitInt operator %q", op)
	}
	if _, err := fg.bigCallHelper(name, dp, lw, rw,
		fg.b.ConstInt(int64(bigWordCount(resT)), core.I64)); err != nil {
		return nil, nil, err
	}
	if resT.Bits < 64 {
		if _, err := fg.bigCallHelper("__goclib_bi_conv", dp, dp,
			fg.b.ConstInt(int64(resT.Bits), core.I64),
			fg.b.ConstInt(bigSignedFlag(resT), core.I64),
			fg.b.ConstInt(64, core.I64),
			fg.b.ConstInt(bigSignedFlag(resT), core.I64)); err != nil {
			return nil, nil, err
		}
	}
	return dst, resT, nil
}

func (fg *funcGen) evalBigLiteral(x *frontend.NumLit) (*core.Value, *frontend.Type, error) {
	t := numLitType(x)
	if !frontend.IsBig(t) {
		return nil, nil, fmt.Errorf("invalid big literal type")
	}
	dst, err := fg.bigAlloc(t)
	if err != nil {
		return nil, nil, err
	}
	dp, err := fg.bigAsWordPtr(dst)
	if err != nil {
		return nil, nil, err
	}
	words := bigWordCount(t)
	for i := 0; i < words; i++ {
		var w uint64
		if i < len(x.BigWords) {
			w = x.BigWords[i]
		}
		idx := fg.b.ConstInt(int64(i), core.I64)
		p := fg.b.GEP(dp, idx)
		fg.b.Store(p, fg.b.ConstInt(int64(w), core.U64), 0, false)
	}
	if err := fg.b.Err(); err != nil {
		return nil, nil, err
	}
	return dst, t, nil
}
