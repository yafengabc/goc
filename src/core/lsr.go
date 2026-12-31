package core

import (
	"fmt"
	"sort"
)

// Loop strength reduction for array/pointer GEPs driven by a simple counted
// induction variable:
//
//	header: i = phi [init, pre], [next, latch]
//	        addr = gep base, ..., i        (base/leading indices loop-invariant)
//	          or addr = gep base, ..., i+C
//	latch:  next = add i, step           (step loop-invariant)
//
// The in-loop address computation is replaced by a pointer phi
// p = phi [gep base,...,init, pre], [gep p, step, latch]; GEPs with constant
// index offsets become `gep p, C`. This mirrors toscc's strengthReduceLoops in
// a smaller form for core IR.
type lsrInduction struct {
	phi  *Instr
	init *Value
	step *Value
}

type lsrLoop struct {
	header    *Block
	blocks    map[*Block]bool
	preheader *Block
	latch     *Block
}

func lsrFindLoops(fn *Function, cfg *CFG, dt *DominatorTree) []lsrLoop {
	loopsByHeader := map[*Block]map[*Block]bool{}
	for _, b := range fn.Blocks {
		for _, s := range cfg.Succs[b] {
			if dt == nil || !dt.Dominates(s, b) {
				continue
			}
			loop := loopsByHeader[s]
			if loop == nil {
				loop = map[*Block]bool{s: true}
				loopsByHeader[s] = loop
			}
			stack := []*Block{b}
			for len(stack) > 0 {
				x := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				if loop[x] {
					continue
				}
				loop[x] = true
				if x == s {
					continue
				}
				for _, p := range cfg.Preds[x] {
					stack = append(stack, p)
				}
			}
		}
	}
	var out []lsrLoop
	for h, blocks := range loopsByHeader {
		preds := cfg.Preds[h]
		if len(preds) != 2 {
			continue
		}
		var pre, latch *Block
		for _, p := range preds {
			if blocks[p] {
				latch = p
			} else {
				pre = p
			}
		}
		if pre == nil || latch == nil || pre == latch {
			continue
		}
		if len(pre.Instrs) == 0 || len(latch.Instrs) == 0 {
			continue
		}
		pt := pre.Instrs[len(pre.Instrs)-1]
		lt := latch.Instrs[len(latch.Instrs)-1]
		preOK := false
		if pt != nil {
			switch pt.Op {
			case OpBr:
				preOK = pt.Target == h
			case OpCondBr:
				preOK = pt.True == h || pt.False == h
			}
		}
		if !preOK {
			continue
		}
		if lt == nil || lt.Op != OpBr || lt.Target != h {
			continue
		}
		out = append(out, lsrLoop{header: h, blocks: blocks, preheader: pre, latch: latch})
	}
	sort.Slice(out, func(i, j int) bool {
		if len(out[i].blocks) != len(out[j].blocks) {
			return len(out[i].blocks) < len(out[j].blocks)
		}
		return out[i].header.Name < out[j].header.Name
	})
	return out
}

func insertBeforeTerminator(b *Block, in *Instr) {
	if b == nil || in == nil {
		return
	}
	if len(b.Instrs) > 0 && b.Instrs[len(b.Instrs)-1] != nil && b.Instrs[len(b.Instrs)-1].IsTerminator() {
		term := b.Instrs[len(b.Instrs)-1]
		b.Instrs = append(b.Instrs[:len(b.Instrs)-1], in, term)
		return
	}
	b.Instrs = append(b.Instrs, in)
}

func insertPhiAfterPhis(b *Block, in *Instr) {
	if b == nil || in == nil {
		return
	}
	pos := 0
	for pos < len(b.Instrs) && b.Instrs[pos] != nil && b.Instrs[pos].Op == OpPhi {
		pos++
	}
	b.Instrs = append(b.Instrs, nil)
	copy(b.Instrs[pos+1:], b.Instrs[pos:])
	b.Instrs[pos] = in
}

func matchInductionIndex(idx, iv *Value) (int64, bool) {
	if idx == nil || iv == nil {
		return 0, false
	}
	if idx == iv {
		return 0, true
	}
	if idx.Def == nil || len(idx.Def.Args) != 2 {
		return 0, false
	}
	d := idx.Def
	switch d.Op {
	case OpAdd:
		if d.Args[0] == iv && d.Args[1] != nil && d.Args[1].Kind == VConstInt {
			return d.Args[1].Int, true
		}
		if d.Args[1] == iv && d.Args[0] != nil && d.Args[0].Kind == VConstInt {
			return d.Args[0].Int, true
		}
	case OpSub:
		if d.Args[0] == iv && d.Args[1] != nil && d.Args[1].Kind == VConstInt {
			return -d.Args[1].Int, true
		}
	}
	return 0, false
}

// lsrAffine describes a loop index expression that is affine in one
// induction variable: coeff*iv + base + off, where base is a loop-invariant
// integer value (or nil) and coeff/off are constants.
type lsrAffine struct {
	coeff int64
	base  *Value
	off   int64
}

func lsrParseAffine(v, iv *Value, blocks map[*Block]bool, depth int) (lsrAffine, bool) {
	if v == nil || iv == nil || depth > 8 {
		return lsrAffine{}, false
	}
	if v == iv {
		return lsrAffine{coeff: 1}, true
	}
	if v.Kind == VConstInt {
		return lsrAffine{off: v.Int}, true
	}
	if !valueDefinedInLoop(v, blocks) {
		return lsrAffine{base: v}, true
	}
	if v.Def == nil || len(v.Def.Args) != 2 {
		return lsrAffine{}, false
	}
	d := v.Def
	switch d.Op {
	case OpAdd, OpSub:
		a, oka := lsrParseAffine(d.Args[0], iv, blocks, depth+1)
		b, okb := lsrParseAffine(d.Args[1], iv, blocks, depth+1)
		if !oka || !okb {
			return lsrAffine{}, false
		}
		if d.Op == OpSub {
			// Only constant/invariant offsets may be subtracted; subtracting
			// another dynamic base or the induction itself is left alone.
			if b.coeff != 0 || b.base != nil {
				return lsrAffine{}, false
			}
			return lsrAffine{coeff: a.coeff, base: a.base, off: a.off - b.off}, true
		}
		base := a.base
		if b.base != nil {
			if base != nil && base != b.base {
				return lsrAffine{}, false
			}
			base = b.base
		}
		return lsrAffine{coeff: a.coeff + b.coeff, base: base, off: a.off + b.off}, true
	case OpMul:
		a, oka := lsrParseAffine(d.Args[0], iv, blocks, depth+1)
		b, okb := lsrParseAffine(d.Args[1], iv, blocks, depth+1)
		if !oka || !okb {
			return lsrAffine{}, false
		}
		var form lsrAffine
		var k int64
		switch {
		case a.base == nil && b.base == nil && b.coeff == 0:
			form, k = a, b.off
		case a.base == nil && b.base == nil && a.coeff == 0:
			form, k = b, a.off
		default:
			return lsrAffine{}, false
		}
		if form.base != nil {
			return lsrAffine{}, false
		}
		return lsrAffine{coeff: form.coeff * k, off: form.off * k}, true
	case OpShl:
		a, oka := lsrParseAffine(d.Args[0], iv, blocks, depth+1)
		if !oka || a.base != nil || d.Args[1] == nil || d.Args[1].Kind != VConstInt {
			return lsrAffine{}, false
		}
		k := d.Args[1].Int
		if k < 0 || k >= 32 {
			return lsrAffine{}, false
		}
		return lsrAffine{coeff: a.coeff << uint(k), off: a.off << uint(k)}, true
	}
	return lsrAffine{}, false
}

func lsrValueKey(b *Value) string {
	if b == nil {
		return "<nil>"
	}
	typ := "<nil>"
	if b.Type != nil {
		typ = b.Type.String()
	}
	switch b.Kind {
	case VConstInt:
		return fmt.Sprintf("ci:%s:%d", typ, b.Int)
	case VConstFloat:
		return fmt.Sprintf("cf:%s:%x", typ, b.Float)
	case VConstNull:
		return "cn:" + typ
	case VGlobal:
		name := ""
		if b.Global != nil {
			name = b.Global.Name
		}
		return fmt.Sprintf("g:%s:%s:%d", name, typ, b.Offset)
	case VFunc:
		name := ""
		if b.Func != nil {
			name = b.Func.Name
		}
		return fmt.Sprintf("f:%s:%s", name, typ)
	default:
		return fmt.Sprintf("v:%d:%s", b.ID, typ)
	}
}

// lsrIndexSafe reports whether the pointer recurrence is bit-exact with the
// original GEP index arithmetic. For pointer-width integer types, scaling and
// pointer addition wrap modulo 2^64 just like the index add, so associative
// strength reduction is exact. Narrower signed indices rely on C signed
// overflow being undefined; narrower unsigned indices can wrap at their own
// width and are therefore not reduced.
func lsrIndexSafe(t *Type, ti *TargetInfo) bool {
	if t == nil || !t.IsInt() || t.Bits <= 0 || t.Bits > 64 {
		return false
	}
	ptrBits := 64
	if ti != nil && ti.PointerBits > 0 {
		ptrBits = ti.PointerBits
	}
	return t.Signed || t.Bits >= ptrBits
}

func runLSR(fn *Function) bool {
	if fn == nil {
		return false
	}
	changed := false
	cfg := BuildCFG(fn)
	dt := Dominators(fn, cfg)
	loops := lsrFindLoops(fn, cfg, dt)
	repl := map[*Value]*Value{}
	var ti *TargetInfo
	if fn.Module != nil {
		ti = fn.Module.Target
	}
	if ti == nil {
		ti = X86_64Windows()
	}
	for _, lp := range loops {
		// Collect induction phis in the loop header.
		var inds []lsrInduction
		for _, in := range lp.header.Instrs {
			if in == nil || in.Op != OpPhi {
				break
			}
			if in.Result == nil || in.Result.Type == nil || !in.Result.Type.IsInt() || len(in.Incoming) != 2 {
				continue
			}
			if !lsrIndexSafe(in.Result.Type, ti) {
				continue
			}
			var init, upd *Value
			for _, inc := range in.Incoming {
				if inc.Block == lp.preheader {
					init = inc.Value
				} else if inc.Block == lp.latch {
					upd = inc.Value
				}
			}
			if init == nil || upd == nil || upd.Def == nil || len(upd.Def.Args) != 2 {
				continue
			}
			ud := upd.Def
			if (ud.Op != OpAdd && ud.Op != OpSub) || upd.Block == nil || !lp.blocks[upd.Block] {
				continue
			}
			var step *Value
			if ud.Op == OpAdd {
				if ud.Args[0] == in.Result {
					step = ud.Args[1]
				} else if ud.Args[1] == in.Result {
					step = ud.Args[0]
				}
			} else if ud.Args[0] == in.Result && ud.Args[1] != nil && ud.Args[1].Kind == VConstInt {
				// Decrementing induction: replace `iv - C` with step -C.
				nc := fn.newValue(VConstInt, in.Result.Type, "")
				nc.Int = canonicalInt64(-ud.Args[1].Int, in.Result.Type)
				step = nc
			}
			if step == nil || step.Type == nil || !step.Type.IsInt() || valueDefinedInLoop(step, lp.blocks) {
				continue
			}
			inds = append(inds, lsrInduction{phi: in, init: init, step: step})
		}
		if len(inds) == 0 {
			continue
		}
		// Pointer phis shared by identical (base, leading indices, induction).
		preCond := len(lp.preheader.Instrs) > 0 &&
			lp.preheader.Instrs[len(lp.preheader.Instrs)-1].Op == OpCondBr
		ptrPhis := map[string]*Value{}
		for _, b := range fn.Blocks {
			if !lp.blocks[b] {
				continue
			}
			for _, in := range b.Instrs {
				if in == nil || in.Op != OpGEP || len(in.Args) < 2 || in.Result == nil || in.Result.Type == nil {
					continue
				}
				base := in.Args[0]
				if valueDefinedInLoop(base, lp.blocks) {
					continue
				}
				leadingOK := true
				for _, a := range in.Args[1 : len(in.Args)-1] {
					if valueDefinedInLoop(a, lp.blocks) {
						leadingOK = false
						break
					}
				}
				if !leadingOK {
					continue
				}
				last := in.Args[len(in.Args)-1]
				for _, ind := range inds {
					aff, aok := lsrParseAffine(last, ind.phi.Result, lp.blocks, 0)
					if !aok || aff.coeff <= 0 {
						continue
					}
					ivType := ind.phi.Result.Type
					if aff.base != nil {
						if aff.base.Type == nil || !aff.base.Type.IsInt() || !aff.base.Type.Equal(ivType) {
							continue
						}
					}
					if ivType.Bits < 64 {
						maxCoeff := (int64(1) << uint(ivType.Bits-1)) - 1
						if aff.coeff > maxCoeff {
							continue
						}
					}
					// A conditional condition-block preheader often serves as
					// the loop guard; only take the new affine-dynamic/scaled
					// forms there. Plain induction addresses are handled when
					// the preheader is an unconditional branch, avoiding extra
					// live pointer registers in small guarded loops.
					if preCond && aff.base == nil && aff.coeff == 1 {
						continue
					}
					var keyB []byte
					keyB = append(keyB, lsrValueKey(base)...)
					for _, a := range in.Args[1 : len(in.Args)-1] {
						keyB = append(keyB, '|')
						keyB = append(keyB, lsrValueKey(a)...)
					}
					keyB = append(keyB, '|')
					keyB = append(keyB, lsrValueKey(ind.phi.Result)...)
					keyB = append(keyB, '|')
					keyB = append(keyB, fmt.Sprintf("c%x", aff.coeff)...)
					keyB = append(keyB, '|')
					keyB = append(keyB, lsrValueKey(aff.base)...)
					keyB = append(keyB, '|')
					keyB = append(keyB, in.Result.Type.String()...)
					key := string(keyB)
					ptrPhi := ptrPhis[key]
					if ptrPhi == nil {
						ptrType := in.Result.Type
						ptrPhi = fn.newValue(VReg, ptrType, "")
						// Initial pointer in the preheader: base + coeff*init.
						var initExpr *Value
						if aff.coeff == 1 {
							if aff.base == nil {
								initExpr = ind.init
							} else if ind.init.Kind == VConstInt && ind.init.Int == 0 {
								initExpr = aff.base
							} else {
								r := fn.newValue(VReg, ivType, "")
								add := &Instr{Op: OpAdd, Args: []*Value{aff.base, ind.init}, Result: r, Line: in.Line}
								r.Def = add
								r.Block = lp.preheader
								insertBeforeTerminator(lp.preheader, add)
								initExpr = r
							}
						} else {
							var scaled *Value
							if ind.init.Kind == VConstInt {
								if v := ind.init.Int * aff.coeff; v != 0 {
									scaled = intConstValue(fn, ivType, v)
								}
							} else {
								coeffVal := intConstValue(fn, ivType, aff.coeff)
								r := fn.newValue(VReg, ivType, "")
								mul := &Instr{Op: OpMul, Args: []*Value{ind.init, coeffVal}, Result: r, Line: in.Line}
								r.Def = mul
								r.Block = lp.preheader
								insertBeforeTerminator(lp.preheader, mul)
								scaled = r
							}
							if aff.base == nil {
								if scaled != nil {
									initExpr = scaled
								} else {
									initExpr = intConstValue(fn, ivType, 0)
								}
							} else if scaled == nil {
								initExpr = aff.base
							} else {
								r := fn.newValue(VReg, ivType, "")
								add := &Instr{Op: OpAdd, Args: []*Value{aff.base, scaled}, Result: r, Line: in.Line}
								r.Def = add
								r.Block = lp.preheader
								insertBeforeTerminator(lp.preheader, add)
								initExpr = r
							}
						}
						initArgs := make([]*Value, len(in.Args))
						copy(initArgs[:len(in.Args)-1], in.Args[:len(in.Args)-1])
						initArgs[len(in.Args)-1] = initExpr
						initRes := fn.newValue(VReg, ptrType, "")
						initIn := &Instr{Op: OpGEP, Args: initArgs, Result: initRes, Line: in.Line}
						initRes.Def = initIn
						initRes.Block = lp.preheader
						insertBeforeTerminator(lp.preheader, initIn)

						// Pointer increment in the latch: gep ptrPhi, step*coeff.
						advance := ind.step
						if aff.coeff != 1 {
							if ind.step.Kind == VConstInt {
								advance = intConstValue(fn, ind.step.Type, ind.step.Int*aff.coeff)
							} else {
								stepType := ind.step.Type
								coeffVal := intConstValue(fn, stepType, aff.coeff)
								r := fn.newValue(VReg, stepType, "")
								mul := &Instr{Op: OpMul, Args: []*Value{ind.step, coeffVal}, Result: r, Line: in.Line}
								r.Def = mul
								r.Block = lp.preheader
								insertBeforeTerminator(lp.preheader, mul)
								advance = r
							}
						}
						updRes := fn.newValue(VReg, ptrType, "")
						updIn := &Instr{Op: OpGEP, Args: []*Value{ptrPhi, advance}, Result: updRes, Line: in.Line}
						updRes.Def = updIn
						updRes.Block = lp.latch
						insertBeforeTerminator(lp.latch, updIn)

						phiIn := &Instr{
							Op:     OpPhi,
							Result: ptrPhi,
							Incoming: []PhiIncoming{
								{Value: initRes, Block: lp.preheader},
								{Value: updRes, Block: lp.latch},
							},
						}
						ptrPhi.Def = phiIn
						ptrPhi.Block = lp.header
						insertPhiAfterPhis(lp.header, phiIn)
						ptrPhis[key] = ptrPhi
					}
					if !ptrPhi.Type.Equal(in.Result.Type) {
						continue
					}
					changed = true
					if aff.off == 0 {
						repl[in.Result] = ptrPhi
					} else {
						offVal := fn.newValue(VConstInt, I64, "")
						offVal.Int = aff.off
						in.Args = []*Value{ptrPhi, offVal}
					}
					break
				}
			}
		}
	}
	if len(repl) > 0 {
		for _, b := range fn.Blocks {
			for _, in := range b.Instrs {
				if in == nil {
					continue
				}
				for i, a := range in.Args {
					if a != nil {
						if r := repl[a]; r != nil {
							in.Args[i] = r
						}
					}
				}
				if in.Indirect != nil {
					if r := repl[in.Indirect]; r != nil {
						in.Indirect = r
					}
				}
				for i := range in.Incoming {
					if in.Incoming[i].Value != nil {
						if r := repl[in.Incoming[i].Value]; r != nil {
							in.Incoming[i].Value = r
						}
					}
				}
			}
		}
	}
	return changed
}
