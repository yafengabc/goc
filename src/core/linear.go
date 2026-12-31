package core

import "sort"

// Affine linearization over fixed-width integer types: expressions built from
// add, sub, multiply-by-constant and shift-left-by-constant are normalized to
//
//	const + sum(coeff_i * atom_i)  (mod 2^bits)
//
// where atoms are parameters, loads, calls, phis, or non-linear values. This
// ports toscc's linearizeFunc to typed core IR; long expressions such as
// ((n+1)*3 + (n+2)*5 + ...) collapse to a single multiply and add.
const linMaxTerms = 48

type linForm struct {
	coef map[*Value]uint64
	imm  uint64
}

func (f linForm) clone() linForm {
	c := make(map[*Value]uint64, len(f.coef))
	for k, v := range f.coef {
		c[k] = v
	}
	return linForm{coef: c, imm: f.imm}
}

func wrapBits(v uint64, mask uint64) uint64 {
	if mask == ^uint64(0) {
		return v
	}
	return v & mask
}

func linAdd(a, b linForm, subtract bool, mask uint64) (linForm, bool) {
	out := linForm{coef: make(map[*Value]uint64, len(a.coef)+len(b.coef))}
	for k, v := range a.coef {
		out.coef[k] = v
	}
	if subtract {
		out.imm = wrapBits(a.imm-b.imm, mask)
	} else {
		out.imm = wrapBits(a.imm+b.imm, mask)
	}
	for k, c := range b.coef {
		var nc uint64
		if subtract {
			nc = wrapBits(out.coef[k]-c, mask)
		} else {
			nc = wrapBits(out.coef[k]+c, mask)
		}
		if nc == 0 {
			delete(out.coef, k)
		} else {
			out.coef[k] = nc
		}
	}
	if len(out.coef) > linMaxTerms {
		return linForm{}, false
	}
	return out, true
}

func linScale(a linForm, s, mask uint64) (linForm, bool) {
	out := linForm{coef: make(map[*Value]uint64, len(a.coef)), imm: wrapBits(a.imm*s, mask)}
	if wrapBits(s, mask) == 0 {
		return out, true
	}
	for k, c := range a.coef {
		nc := wrapBits(c*s, mask)
		if nc != 0 {
			out.coef[k] = nc
		}
	}
	if len(out.coef) > linMaxTerms {
		return linForm{}, false
	}
	return out, true
}

func (f linForm) isConst() bool { return len(f.coef) == 0 }

// linearFormCost estimates the number of instructions appendLinearForm emits
// for a canonical form.
func linearFormCost(form linForm, mask uint64) int {
	n := len(form.coef)
	if n == 0 {
		return 0
	}
	imm := wrapBits(form.imm, mask)
	if n == 1 {
		for _, c := range form.coef {
			c = wrapBits(c, mask)
			if c == 1 && imm == 0 {
				return 0
			}
			if imm == 0 || c == 1 {
				return 1
			}
			return 2
		}
	}
	if n == 2 && imm == 0 {
		var cs [2]uint64
		i := 0
		for _, c := range form.coef {
			cs[i] = wrapBits(c, mask)
			i++
		}
		if (cs[0] == 1 && cs[1] == mask) || (cs[0] == mask && cs[1] == 1) {
			return 1
		}
	}
	cost := 0
	for _, c := range form.coef {
		if wrapBits(c, mask) != 1 {
			cost++
		}
	}
	if imm == 0 {
		cost += n - 1
	} else {
		cost += n
	}
	return cost
}

type linFormState struct {
	useCount   map[*Value]int
	localElim  map[*Value]bool
	localForms map[*Value]linForm
	localCost  map[*Value]int
	mask       uint64
}

func (st *linFormState) operandForm(v *Value) (linForm, bool) {
	if v == nil || v.Type == nil || !v.Type.IsInt() {
		return linForm{}, false
	}
	if v.Kind == VConstInt {
		return linForm{coef: map[*Value]uint64{}, imm: uint64(v.Int) & st.mask}, true
	}
	if st.useCount[v] == 1 && st.localElim[v] {
		if child, ok := st.localForms[v]; ok {
			return child.clone(), true
		}
	}
	return linForm{coef: map[*Value]uint64{v: 1}}, true
}

func countValueUses(fn *Function) map[*Value]int {
	uc := map[*Value]int{}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			for _, a := range in.Args {
				if a != nil {
					uc[a]++
				}
			}
			if in.Indirect != nil {
				uc[in.Indirect]++
			}
			for _, inc := range in.Incoming {
				if inc.Value != nil {
					uc[inc.Value]++
				}
			}
		}
	}
	return uc
}

// appendLinearForm materializes form at the current point in out, producing
// dst. If the form collapses to an existing atom, repl[dst] is set instead and
// no instruction is emitted.
func appendLinearForm(fn *Function, blk *Block, out []*Instr, dst *Value, form linForm, typ *Type, line int, repl map[*Value]*Value, dropped map[*Value]bool) []*Instr {
	mask := intWidthMask(typ.Bits)
	atoms := make([]*Value, 0, len(form.coef))
	for a := range form.coef {
		atoms = append(atoms, a)
	}
	sort.Slice(atoms, func(i, j int) bool { return atoms[i].ID < atoms[j].ID })
	imm := wrapBits(form.imm, mask)

	if len(atoms) == 0 {
		c := intConstValue(fn, typ, int64(imm))
		repl[dst] = c
		dropped[dst] = true
		return out
	}
	emitTemp := func(op Opcode, args ...*Value) *Value {
		v := fn.newValue(VReg, typ, "")
		ni := &Instr{Op: op, Args: args, Result: v, Line: line}
		v.Def = ni
		v.Block = blk
		out = append(out, ni)
		return v
	}
	emitDst := func(op Opcode, args ...*Value) {
		ni := &Instr{Op: op, Args: args, Result: dst, Line: line}
		dst.Def = ni
		dst.Block = blk
		out = append(out, ni)
	}
	if len(atoms) == 2 && imm == 0 {
		c0 := wrapBits(form.coef[atoms[0]], mask)
		c1 := wrapBits(form.coef[atoms[1]], mask)
		if c0 == 1 && c1 == mask {
			emitDst(OpSub, atoms[0], atoms[1])
			return out
		}
		if c0 == mask && c1 == 1 {
			emitDst(OpSub, atoms[1], atoms[0])
			return out
		}
	}
	emitScaled := func(op func(Opcode, ...*Value), a *Value, c uint64) *Value {
		switch {
		case c == 1:
			if op == nil {
				return a
			}
			// Handled by callers when a direct destination is wanted.
		case c == mask:
			if op != nil {
				op(OpSub, intConstValue(fn, typ, 0), a)
				return nil
			}
			return emitTemp(OpSub, intConstValue(fn, typ, 0), a)
		default:
			if c != 0 && c&(c-1) == 0 {
				k := uint(0)
				for v := c; v > 1; v >>= 1 {
					k++
				}
				if int(k) < typ.Bits {
					if op != nil {
						op(OpShl, a, intConstValue(fn, typ, int64(k)))
						return nil
					}
					return emitTemp(OpShl, a, intConstValue(fn, typ, int64(k)))
				}
			}
			if op != nil {
				op(OpMul, a, intConstValue(fn, typ, int64(c)))
				return nil
			}
			return emitTemp(OpMul, a, intConstValue(fn, typ, int64(c)))
		}
		if op != nil {
			// c == 1: copy through a harmless add zero so the destination is
			// defined by an instruction; callers avoid this when possible.
			op(OpAdd, a, intConstValue(fn, typ, 0))
			return nil
		}
		return a
	}
	term := func(a *Value) *Value {
		c := wrapBits(form.coef[a], mask)
		if c == 1 {
			return a
		}
		return emitScaled(nil, a, c)
	}

	if len(atoms) == 1 {
		a := atoms[0]
		c := wrapBits(form.coef[a], mask)
		if c == 1 && imm == 0 {
			repl[dst] = a
			dropped[dst] = true
			return out
		}
		if imm == 0 {
			emitScaled(emitDst, a, c)
			return out
		}
		if c == 1 {
			emitDst(OpAdd, a, intConstValue(fn, typ, int64(imm)))
			return out
		}
		t := emitScaled(nil, a, c)
		emitDst(OpAdd, t, intConstValue(fn, typ, int64(imm)))
		return out
	}

	terms := make([]*Value, len(atoms))
	for i, a := range atoms {
		terms[i] = term(a)
	}
	if imm == 0 {
		if len(terms) == 2 {
			emitDst(OpAdd, terms[0], terms[1])
			return out
		}
		acc := terms[0]
		for i := 1; i < len(terms)-1; i++ {
			acc = emitTemp(OpAdd, acc, terms[i])
		}
		emitDst(OpAdd, acc, terms[len(terms)-1])
		return out
	}
	acc := terms[0]
	for i := 1; i < len(terms); i++ {
		acc = emitTemp(OpAdd, acc, terms[i])
	}
	emitDst(OpAdd, acc, intConstValue(fn, typ, int64(imm)))
	return out
}

// runLinearize normalizes local affine integer expressions in each block and
// records replacements in repl for results that collapse to an atom or a
// constant. It returns true when it rewrote anything.
func runLinearize(fn *Function, repl map[*Value]*Value) bool {
	if fn == nil {
		return false
	}
	useCount := countValueUses(fn)
	elim := map[*Value]bool{}
	forms := map[*Value]linForm{}
	treeCosts := map[*Value]int{}
	elimInstr := map[*Value]*Instr{}

	// Pass 1: discover linear definitions block by block. Expansion across
	// blocks is deliberately avoided; values from other blocks are atoms.
	for _, blk := range fn.Blocks {
		if blk == nil {
			continue
		}
		st := &linFormState{
			useCount:   useCount,
			localElim:  map[*Value]bool{},
			localForms: map[*Value]linForm{},
			localCost:  map[*Value]int{},
		}
		for _, in := range blk.Instrs {
			if in == nil || in.Result == nil || in.Result.Type == nil || !in.Result.Type.IsInt() {
				continue
			}
			if repl[in.Result] != nil {
				continue
			}
			t := in.Result.Type
			if t.Bits <= 0 || t.Bits > 64 {
				continue
			}
			mask := intWidthMask(t.Bits)
			st.mask = mask
			var form linForm
			ok := false
			switch in.Op {
			case OpAdd, OpSub:
				if len(in.Args) != 2 {
					continue
				}
				fx, okx := st.operandForm(in.Args[0])
				fy, oky := st.operandForm(in.Args[1])
				if !okx || !oky {
					continue
				}
				form, ok = linAdd(fx, fy, in.Op == OpSub, mask)
			case OpMul:
				if len(in.Args) != 2 {
					continue
				}
				fx, okx := st.operandForm(in.Args[0])
				fy, oky := st.operandForm(in.Args[1])
				if !okx || !oky {
					continue
				}
				if fx.isConst() {
					form, ok = linScale(fy, fx.imm, mask)
				} else if fy.isConst() {
					form, ok = linScale(fx, fy.imm, mask)
				}
			case OpShl:
				if len(in.Args) != 2 || in.Args[1] == nil || in.Args[1].Kind != VConstInt {
					continue
				}
				k := in.Args[1].Int
				if k < 1 || k >= int64(t.Bits) {
					continue
				}
				fx, okx := st.operandForm(in.Args[0])
				if !okx {
					continue
				}
				form, ok = linScale(fx, uint64(1)<<uint(k), mask)
			}
			if !ok || len(form.coef) == 0 {
				continue
			}
			cost := 1
			if in.Op == OpShl {
				if a := in.Args[0]; a != nil && a.Kind != VConstInt && st.useCount[a] == 1 && st.localElim[a] {
					cost += st.localCost[a]
				}
			} else {
				for _, a := range in.Args {
					if a != nil && a.Kind != VConstInt && st.useCount[a] == 1 && st.localElim[a] {
						cost += st.localCost[a]
					}
				}
			}
			st.localElim[in.Result] = true
			st.localForms[in.Result] = form
			st.localCost[in.Result] = cost
			elim[in.Result] = true
			forms[in.Result] = form
			treeCosts[in.Result] = cost
			elimInstr[in.Result] = in
		}
	}
	if len(elim) == 0 {
		return false
	}

	rebuild := func(v *Value) bool {
		if v == nil || !elim[v] || v.Type == nil {
			return false
		}
		return linearFormCost(forms[v], intWidthMask(v.Type.Bits)) < treeCosts[v]
	}
	// Pass 2: find eliminated definitions whose values must survive as
	// materialized results because a non-eliminated instruction uses them.
	needed := map[*Value]bool{}
	var work []*Value
	markNeeded := func(v *Value) {
		if v != nil && elim[v] && !needed[v] {
			needed[v] = true
			work = append(work, v)
		}
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			if in.Result != nil && elim[in.Result] {
				continue
			}
			for _, a := range in.Args {
				markNeeded(a)
			}
			markNeeded(in.Indirect)
			for _, inc := range in.Incoming {
				markNeeded(inc.Value)
			}
		}
	}
	for len(work) > 0 {
		v := work[len(work)-1]
		work = work[:len(work)-1]
		if rebuild(v) {
			for atom := range forms[v].coef {
				markNeeded(atom)
			}
		} else if orig := elimInstr[v]; orig != nil {
			for _, a := range orig.Args {
				markNeeded(a)
			}
			markNeeded(orig.Indirect)
			for _, inc := range orig.Incoming {
				markNeeded(inc.Value)
			}
		}
	}

	// Pass 3: rebuild blocks with canonical affine sequences, replacing old
	// definitions in place and dropping definitions that became dead.
	dropped := map[*Value]bool{}
	changed := false
	for _, blk := range fn.Blocks {
		if blk == nil {
			continue
		}
		out := make([]*Instr, 0, len(blk.Instrs))
		for _, in := range blk.Instrs {
			if in == nil {
				continue
			}
			if in.Result != nil && elim[in.Result] {
				if !needed[in.Result] {
					changed = true
					dropped[in.Result] = true
					continue
				}
				if !rebuild(in.Result) {
					out = append(out, in)
					continue
				}
				changed = true
				out = appendLinearForm(fn, blk, out, in.Result, forms[in.Result], in.Result.Type, in.Line, repl, dropped)
				continue
			}
			out = append(out, in)
		}
		blk.Instrs = out
	}
	if !changed {
		return false
	}
	if len(dropped) > 0 {
		kept := fn.Values[:0]
		for _, v := range fn.Values {
			if v != nil && !dropped[v] {
				kept = append(kept, v)
			}
		}
		fn.Values = kept
	}
	return true
}
