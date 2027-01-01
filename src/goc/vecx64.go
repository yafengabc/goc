package compiler

import (
	"fmt"

	"goc/core"
)

// Targeted x64 SSE2 vectorization for simple counted i32 array loops.
//
// Recognized loop shape (after core LSR):
//
//	header: i = phi [0, pre], [i+1, body]
//	        p = phi [base, pre], [gep p, 1, body]
//	        [acc = phi [init, pre], [acc+delta, body]]   (optional reduction)
//	        c = icmp pred i, n                             (i32, slt/ult)
//	        condbr c, body, exit
//	body:   [store expr(i), p   OR   v=load p; accNext=acc+expr(v,i,...)]
//	        iNext = add i, 1; pNext = gep p, 1; br header
//
// A vector pre-loop is emitted once at the edge entering header: it processes
// 4 iterations per SSE2 beat while i <= n-4, updates the header phi result
// locations, then falls through to the original scalar header for the 0..3
// remainder (and for short/negative bounds). The scalar loop remains the
// semantic fallback. Only contiguous *i32 memory, i32 expressions built from
// add/sub/mul/and/or/xor/constant shifts, and i32 index/bound are accepted.

type vecEdge struct {
	pre, header *core.Block
}

type vecLoopPlan struct {
	header, pre, body *core.Block
	where             map[*core.Instr]*core.Block
	iPhi, ptrPhi      *core.Instr
	accPhi            *core.Instr
	bound             *core.Value
	pred              core.CmpPred
	isReduction       bool
	store             *core.Instr
	storeVal          *core.Value
	load              *core.Instr
	loadVal           *core.Value
	delta             *core.Value
}

func vecFlipCmp(p core.CmpPred) core.CmpPred {
	switch p {
	case core.CmpSlt:
		return core.CmpSgt
	case core.CmpSle:
		return core.CmpSge
	case core.CmpSgt:
		return core.CmpSlt
	case core.CmpSge:
		return core.CmpSle
	case core.CmpUlt:
		return core.CmpUgt
	case core.CmpUle:
		return core.CmpUge
	case core.CmpUgt:
		return core.CmpUlt
	case core.CmpUge:
		return core.CmpUle
	}
	return p
}

func vecIsI32(t *core.Type) bool { return t != nil && t.IsInt() && t.Bits == 32 }

func vecIsI32Const(v *core.Value, n int64) bool {
	return v != nil && v.Kind == core.VConstInt && vecIsI32(v.Type) && v.Int == n
}

func vecI32Const(v *core.Value) bool {
	return v != nil && v.Kind == core.VConstInt && vecIsI32(v.Type)
}

func (g *x64Gen) vecExprUsable(v *core.Value, plan *vecLoopPlan, used map[*core.Instr]bool, depth int) bool {
	if v == nil || depth > 64 {
		return false
	}
	if v == plan.iPhi.Result {
		return true
	}
	if plan.isReduction && v == plan.loadVal {
		used[plan.load] = true
		return true
	}
	if vecI32Const(v) {
		return true
	}
	d := v.Def
	if d == nil || plan.where[d] != plan.body || used[d] {
		return d != nil && used[d]
	}
	switch d.Op {
	case core.OpAdd, core.OpSub, core.OpMul, core.OpAnd, core.OpOr, core.OpXor:
		if len(d.Args) != 2 || !vecIsI32(d.Result.Type) {
			return false
		}
		if !g.vecExprUsable(d.Args[0], plan, used, depth+1) ||
			!g.vecExprUsable(d.Args[1], plan, used, depth+1) {
			return false
		}
	case core.OpShl, core.OpLShr, core.OpAShr:
		if len(d.Args) != 2 || !vecIsI32(d.Result.Type) || !vecI32Const(d.Args[1]) ||
			d.Args[1].Int < 0 || d.Args[1].Int > 31 {
			return false
		}
		if !g.vecExprUsable(d.Args[0], plan, used, depth+1) {
			return false
		}
	default:
		return false
	}
	used[d] = true
	return true
}

// vecExprNeed returns how many scratch XMM registers beyond the destination
// are needed to evaluate v.
func (g *x64Gen) vecExprNeed(v *core.Value, plan *vecLoopPlan, depth int) (int, bool) {
	if v == nil || depth > 64 {
		return 0, false
	}
	if v == plan.iPhi.Result || (plan.isReduction && v == plan.loadVal) || vecI32Const(v) {
		return 0, true
	}
	d := v.Def
	if d == nil || plan.where[d] != plan.body {
		return 0, false
	}
	switch d.Op {
	case core.OpShl, core.OpLShr, core.OpAShr:
		return g.vecExprNeed(d.Args[0], plan, depth+1)
	case core.OpAdd, core.OpSub, core.OpMul, core.OpAnd, core.OpOr, core.OpXor:
		if len(d.Args) != 2 {
			return 0, false
		}
		ln, ok := g.vecExprNeed(d.Args[0], plan, depth+1)
		if !ok {
			return 0, false
		}
		rn, ok := g.vecExprNeed(d.Args[1], plan, depth+1)
		if !ok {
			return 0, false
		}
		need := 1 + rn
		if ln > need {
			need = ln
		}
		if d.Op == core.OpMul && need < 2 {
			need = 2
		}
		return need, true
	}
	return 0, false
}

func (g *x64Gen) matchVecLoop(fn *core.Function, h, body, pre *core.Block, uses map[*core.Value]int) *vecLoopPlan {
	if h == nil || body == nil || pre == nil || h == fn.Entry || body == h || pre == h || pre == body {
		return nil
	}
	where := map[*core.Instr]*core.Block{}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in != nil {
				where[in] = b
			}
		}
	}
	if len(h.Instrs) < 4 || len(body.Instrs) < 2 || len(pre.Instrs) == 0 {
		return nil
	}
	preTerm := pre.Instrs[len(pre.Instrs)-1]
	if preTerm == nil {
		return nil
	}
	switch preTerm.Op {
	case core.OpBr:
		if preTerm.Target != h {
			return nil
		}
	case core.OpCondBr:
		if (preTerm.True == h) == (preTerm.False == h) {
			return nil
		}
	default:
		return nil
	}
	term := h.Instrs[len(h.Instrs)-1]
	if term == nil || term.Op != core.OpCondBr || len(term.Args) != 1 || term.Args[0] == nil {
		return nil
	}
	if term.True != body || term.False == nil || term.False == body || term.False == h {
		return nil
	}
	lastBody := body.Instrs[len(body.Instrs)-1]
	if lastBody == nil || lastBody.Op != core.OpBr || lastBody.Target != h {
		return nil
	}
	nphi := 0
	for nphi < len(h.Instrs) && h.Instrs[nphi] != nil && h.Instrs[nphi].Op == core.OpPhi {
		nphi++
	}
	if nphi == 0 || len(h.Instrs) != nphi+2 {
		return nil
	}
	cmp := h.Instrs[nphi]
	if cmp == nil || cmp.Op != core.OpICmp || len(cmp.Args) != 2 || cmp.Result == nil ||
		cmp.Result != term.Args[0] || uses[cmp.Result] != 1 {
		return nil
	}

	plan := &vecLoopPlan{header: h, pre: pre, body: body, where: where}
	type phiInfo struct {
		phi      *core.Instr
		preVal   *core.Value
		bodyVal  *core.Value
		bodyNext *core.Instr
	}
	var infos []phiInfo
	for _, phi := range h.Instrs[:nphi] {
		if phi == nil || phi.Op != core.OpPhi || phi.Result == nil || len(phi.Incoming) != 2 {
			return nil
		}
		var pv, bv *core.Value
		for _, inc := range phi.Incoming {
			if inc.Block == pre {
				pv = inc.Value
			} else if inc.Block == body {
				bv = inc.Value
			} else {
				return nil
			}
		}
		if pv == nil || bv == nil {
			return nil
		}
		infos = append(infos, phiInfo{phi: phi, preVal: pv, bodyVal: bv, bodyNext: bv.Def})
	}
	for i := range infos {
		fi := &infos[i]
		phi := fi.phi
		if phi.Result.Type == nil {
			continue
		}
		// i = phi [..]; next = add i, 1
		if vecIsI32(phi.Result.Type) && fi.bodyNext != nil && where[fi.bodyNext] == body && fi.bodyNext.Op == core.OpAdd &&
			len(fi.bodyNext.Args) == 2 {
			a, b := fi.bodyNext.Args[0], fi.bodyNext.Args[1]
			if (a == phi.Result && vecIsI32Const(b, 1)) || (b == phi.Result && vecIsI32Const(a, 1)) {
				if plan.iPhi == nil {
					plan.iPhi = phi
					continue
				}
			}
		}
		// p = phi *i32; next = gep p, 1
		if phi.Result.Type.IsPtr() && phi.Result.Type.Elem != nil && vecIsI32(phi.Result.Type.Elem) &&
			fi.bodyNext != nil && where[fi.bodyNext] == body && fi.bodyNext.Op == core.OpGEP &&
			len(fi.bodyNext.Args) == 2 && fi.bodyNext.Args[0] == phi.Result &&
			fi.bodyNext.Args[1] != nil && fi.bodyNext.Args[1].Kind == core.VConstInt && fi.bodyNext.Args[1].Int == 1 {
			if plan.ptrPhi == nil {
				plan.ptrPhi = phi
				continue
			}
		}
	}
	if plan.iPhi == nil || plan.ptrPhi == nil {
		return nil
	}
	// Any remaining header phi can only be the optional reduction accumulator.
	for i := range infos {
		phi := infos[i].phi
		if phi == plan.iPhi || phi == plan.ptrPhi {
			continue
		}
		if plan.accPhi != nil || !vecIsI32(phi.Result.Type) {
			return nil
		}
		plan.accPhi = phi
	}

	// Normalize condition so i is on the left.
	x, y := cmp.Args[0], cmp.Args[1]
	if x == plan.iPhi.Result {
		plan.bound = y
		plan.pred = cmp.Pred
	} else if y == plan.iPhi.Result {
		plan.bound = x
		plan.pred = vecFlipCmp(cmp.Pred)
	} else {
		return nil
	}
	if !vecIsI32(plan.bound.Type) || !vecIsI32(plan.iPhi.Result.Type) {
		return nil
	}
	// Small constant trip counts rarely pay for the vector pre-loop's code
	// size; leave them scalar unless the bound is runtime-computed or large.
	if plan.bound.Kind == core.VConstInt && plan.bound.Int < 128 {
		return nil
	}
	if plan.pred != core.CmpSlt && plan.pred != core.CmpUlt {
		return nil
	}
	if plan.bound.Def != nil && where[plan.bound.Def] != nil &&
		(where[plan.bound.Def] == h || where[plan.bound.Def] == body) {
		return nil
	}
	if plan.bound == plan.ptrPhi.Result || plan.bound == plan.iPhi.Result ||
		(plan.accPhi != nil && plan.bound == plan.accPhi.Result) {
		return nil
	}

	// Classify body memory operations.
	var store *core.Instr
	var load *core.Instr
	for _, in := range body.Instrs[:len(body.Instrs)-1] {
		if in == nil || in.Result != nil && in.Op == core.OpPhi {
			return nil
		}
		switch in.Op {
		case core.OpStore:
			if in.Volatile || len(in.Args) != 2 || in.Args[0] != plan.ptrPhi.Result ||
				store != nil || load != nil || !vecIsI32(in.Args[1].Type) {
				return nil
			}
			store = in
		case core.OpLoad:
			if in.Volatile || len(in.Args) != 1 || in.Args[0] != plan.ptrPhi.Result ||
				load != nil || store != nil || in.Result == nil || !vecIsI32(in.Result.Type) {
				return nil
			}
			load = in
		case core.OpCall, core.OpInlineAsm, core.OpVaStart, core.OpAlloca,
			core.OpBr, core.OpCondBr, core.OpSwitch, core.OpRet, core.OpUnreachable:
			return nil
		}
	}
	used := map[*core.Instr]bool{}
	if plan.accPhi == nil {
		if store == nil || load != nil {
			return nil
		}
		plan.isReduction = false
		plan.store = store
		plan.storeVal = store.Args[1]
		if !vecI32Const(plan.storeVal) && plan.storeVal.Def == nil && plan.storeVal != plan.iPhi.Result {
			return nil
		}
		if !g.vecExprUsable(plan.storeVal, plan, used, 0) {
			return nil
		}
		need, ok := g.vecExprNeed(plan.storeVal, plan, 0)
		if !ok || need > 3 {
			return nil
		}
	} else {
		if load == nil || store != nil {
			return nil
		}
		plan.isReduction = true
		plan.load = load
		plan.loadVal = load.Result
		// Header acc's incoming value from body must be add(acc, delta).
		var accNext *core.Value
		for _, inc := range plan.accPhi.Incoming {
			if inc.Block == body {
				accNext = inc.Value
			}
		}
		if accNext == nil || accNext.Def == nil || where[accNext.Def] != body ||
			accNext.Def.Op != core.OpAdd || len(accNext.Def.Args) != 2 {
			return nil
		}
		a, b := accNext.Def.Args[0], accNext.Def.Args[1]
		if a == plan.accPhi.Result {
			plan.delta = b
		} else if b == plan.accPhi.Result {
			plan.delta = a
		} else {
			return nil
		}
		if plan.delta == nil || plan.delta == plan.accPhi.Result {
			return nil
		}
		if !g.vecExprUsable(plan.delta, plan, used, 0) || !used[load] {
			return nil
		}
		need, ok := g.vecExprNeed(plan.delta, plan, 0)
		if !ok || need > 3 {
			return nil
		}
		used[accNext.Def] = true
	}

	// Every body instruction must be part of the updates/memory/expression;
	// reject unexpected side effects or unvectorizable leftovers.
	isUpdate := func(in *core.Instr) bool {
		if in == nil || in.Result == nil {
			return false
		}
		for _, fi := range infos {
			if fi.bodyNext == in {
				if fi.phi == plan.iPhi || fi.phi == plan.ptrPhi || fi.phi == plan.accPhi {
					return true
				}
			}
		}
		return false
	}
	for _, in := range body.Instrs[:len(body.Instrs)-1] {
		if in == nil {
			return nil
		}
		if in == store || in == load || isUpdate(in) || used[in] {
			continue
		}
		return nil
	}
	return plan
}

func (g *x64Gen) storeScratchToValue(v *core.Value, reg string) error {
	loc, ok, err := g.valueLoc(v)
	if err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("vector loop value %s has no location", v)
	}
	switch loc.kind {
	case coreLocGPR:
		if loc.name != reg {
			fmt.Fprintf(&g.out, "\tmov %s, %s\n", loc.name, reg)
		}
	case coreLocSlot:
		fmt.Fprintf(&g.out, "\tmov [rbp%d], %s\n", loc.off, reg)
	default:
		return fmt.Errorf("vector loop value %s has unsupported location", v)
	}
	return nil
}

// loadVal32 loads the low 32-bit word of an i32 value. Under the core i32
// representation only the low word is meaningful, so 32-bit moves are enough
// and avoid the 64-bit movabs encoding for small immediates.
func (g *x64Gen) loadVal32(v *core.Value, reg string) error {
	if v == nil {
		return fmt.Errorf("nil operand")
	}
	r32 := gpr32Name(reg)
	switch v.Kind {
	case core.VReg, core.VParam:
		if c := g.regAlloc.colorOf(v); c != "" {
			c32 := gpr32Name(c)
			if c32 != r32 {
				fmt.Fprintf(&g.out, "\tmov %s, %s\n", r32, c32)
			}
			return nil
		}
		off, err := g.slotOf(v)
		if err != nil {
			return err
		}
		fmt.Fprintf(&g.out, "\tmov %s, [rbp%d]\n", r32, off)
		return nil
	case core.VConstInt:
		fmt.Fprintf(&g.out, "\tmov %s, %d\n", r32, int64(int32(v.Int)))
		return nil
	default:
		return g.loadVal(v, reg)
	}
}

type vecConstEntry struct {
	label string
	words [4]uint32
}

type fConstEntry struct {
	label string
	bits  uint64
	is32  bool
}

func (g *x64Gen) internF64Const(bits uint64) string {
	if g.f64Consts == nil {
		g.f64Consts = map[uint64]string{}
	}
	if label, ok := g.f64Consts[bits]; ok {
		return label
	}
	label := fmt.Sprintf("__goc_f64_%s_%d", g.fnPrefix, len(g.fConstList))
	g.f64Consts[bits] = label
	g.fConstList = append(g.fConstList, fConstEntry{label: label, bits: bits})
	return label
}

func (g *x64Gen) internF32Const(bits uint32) string {
	if g.f32Consts == nil {
		g.f32Consts = map[uint32]string{}
	}
	if label, ok := g.f32Consts[bits]; ok {
		return label
	}
	label := fmt.Sprintf("__goc_f32_%s_%d", g.fnPrefix, len(g.fConstList))
	g.f32Consts[bits] = label
	g.fConstList = append(g.fConstList, fConstEntry{label: label, bits: uint64(bits), is32: true})
	return label
}

func (g *x64Gen) internVecConst(words [4]uint32) string {
	if g.vecConsts == nil {
		g.vecConsts = map[[4]uint32]string{}
	}
	if label, ok := g.vecConsts[words]; ok {
		return label
	}
	label := fmt.Sprintf("__goc_vec_%s_%d", g.fnPrefix, len(g.vecConstList))
	g.vecConsts[words] = label
	g.vecConstList = append(g.vecConstList, vecConstEntry{label: label, words: words})
	return label
}

func (g *x64Gen) emitVecConsts() {
	if len(g.vecConstList) == 0 && len(g.fConstList) == 0 {
		return
	}
	g.out.WriteString("\nsection .rdata\n")
	for _, ent := range g.vecConstList {
		fmt.Fprintf(&g.out, "%s:\n", ent.label)
		var bs [16]byte
		for j, w := range ent.words {
			bs[4*j] = byte(w)
			bs[4*j+1] = byte(w >> 8)
			bs[4*j+2] = byte(w >> 16)
			bs[4*j+3] = byte(w >> 24)
		}
		g.out.WriteString("\tdb ")
		for j, b := range bs {
			if j > 0 {
				g.out.WriteString(", ")
			}
			fmt.Fprintf(&g.out, "%d", b)
		}
		g.out.WriteString("\n")
	}
	for _, ent := range g.fConstList {
		fmt.Fprintf(&g.out, "%s:\n", ent.label)
		n := 8
		if ent.is32 {
			n = 4
		}
		g.out.WriteString("\tdb ")
		for j := 0; j < n; j++ {
			if j > 0 {
				g.out.WriteString(", ")
			}
			fmt.Fprintf(&g.out, "%d", byte(ent.bits>>(8*j)))
		}
		g.out.WriteString("\n")
	}
	g.out.WriteString("\n")
}

type vecCtx struct {
	plan         *vecLoopPlan
	iReg, ptrReg string
}

func vecExprUsesI(v *core.Value, plan *vecLoopPlan, depth int) bool {
	if v == nil || depth > 64 {
		return false
	}
	if v == plan.iPhi.Result {
		return true
	}
	if plan.isReduction && v == plan.loadVal {
		return false
	}
	if vecI32Const(v) {
		return false
	}
	d := v.Def
	if d == nil || plan.where[d] != plan.body {
		return false
	}
	switch d.Op {
	case core.OpShl, core.OpLShr, core.OpAShr:
		return len(d.Args) == 2 && vecExprUsesI(d.Args[0], plan, depth+1)
	case core.OpAdd, core.OpSub, core.OpMul, core.OpAnd, core.OpOr, core.OpXor:
		return len(d.Args) == 2 &&
			(vecExprUsesI(d.Args[0], plan, depth+1) || vecExprUsesI(d.Args[1], plan, depth+1))
	}
	return false
}

func (g *x64Gen) emitVecExpr(ctx *vecCtx, v *core.Value, dst string, scratch []string) error {
	plan := ctx.plan
	if v == nil {
		return fmt.Errorf("nil vector expression operand")
	}
	if v == plan.iPhi.Result {
		fmt.Fprintf(&g.out, "\tmovd %s, %s\n\tpshufd %s, %s, 0\n\tpaddd %s, xmm5\n",
			dst, gpr32Name(ctx.iReg), dst, dst, dst)
		return nil
	}
	if plan.isReduction && v == plan.loadVal {
		fmt.Fprintf(&g.out, "\tmovdqu %s, [%s]\n", dst, ctx.ptrReg)
		return nil
	}
	if vecI32Const(v) {
		word := uint32(int32(v.Int))
		if word == 0 {
			fmt.Fprintf(&g.out, "\tpxor %s, %s\n", dst, dst)
			return nil
		}
		label := g.internVecConst([4]uint32{word, word, word, word})
		fmt.Fprintf(&g.out, "\tmovdqu %s, [rip+%s]\n", dst, label)
		return nil
	}
	d := v.Def
	if d == nil {
		return fmt.Errorf("vector expression value %s has no definition", v)
	}
	switch d.Op {
	case core.OpShl, core.OpLShr, core.OpAShr:
		if len(d.Args) != 2 || !vecI32Const(d.Args[1]) {
			return fmt.Errorf("bad vector shift")
		}
		if err := g.emitVecExpr(ctx, d.Args[0], dst, scratch); err != nil {
			return err
		}
		op := "pslld"
		if d.Op == core.OpLShr {
			op = "psrld"
		} else if d.Op == core.OpAShr {
			op = "psrad"
		}
		fmt.Fprintf(&g.out, "\t%s %s, %d\n", op, dst, d.Args[1].Int)
		return nil
	case core.OpAdd, core.OpSub, core.OpMul, core.OpAnd, core.OpOr, core.OpXor:
		if len(d.Args) != 2 || len(scratch) == 0 {
			return fmt.Errorf("vector binary expression needs scratch register")
		}
		if err := g.emitVecExpr(ctx, d.Args[0], dst, scratch); err != nil {
			return err
		}
		if err := g.emitVecExpr(ctx, d.Args[1], scratch[0], scratch[1:]); err != nil {
			return err
		}
		switch d.Op {
		case core.OpAdd:
			fmt.Fprintf(&g.out, "\tpaddd %s, %s\n", dst, scratch[0])
		case core.OpSub:
			fmt.Fprintf(&g.out, "\tpsubd %s, %s\n", dst, scratch[0])
		case core.OpAnd:
			fmt.Fprintf(&g.out, "\tpand %s, %s\n", dst, scratch[0])
		case core.OpOr:
			fmt.Fprintf(&g.out, "\tpor %s, %s\n", dst, scratch[0])
		case core.OpXor:
			fmt.Fprintf(&g.out, "\tpxor %s, %s\n", dst, scratch[0])
		case core.OpMul:
			if len(scratch) < 2 {
				return fmt.Errorf("vector multiply needs two scratch registers")
			}
			tmp, extra := scratch[0], scratch[1]
			// SSE2 lacks pmulld: multiply even/odd dwords with pmuludq and
			// pack the low 32 bits of the four lanes.
			fmt.Fprintf(&g.out, "\tmovdqa %s, %s\n\tpmuludq %s, %s\n", extra, dst, extra, tmp)
			fmt.Fprintf(&g.out, "\tpsrlq %s, 32\n\tpsrlq %s, 32\n\tpmuludq %s, %s\n", dst, tmp, dst, tmp)
			fmt.Fprintf(&g.out, "\tshufps %s, %s, 136\n\tpshufd %s, %s, 216\n", extra, dst, dst, extra)
		}
		return nil
	}
	return fmt.Errorf("unsupported vector expression op %s", d.Op)
}

func (g *x64Gen) emitVectorPreloop(plan *vecLoopPlan) error {
	if plan == nil || plan.header == nil || plan.iPhi == nil || plan.ptrPhi == nil || plan.bound == nil {
		return fmt.Errorf("invalid vector loop plan")
	}
	// Resolve a loop value to the register the register allocator already
	// assigned, or load it into the fixed scratch register. Operating on
	// assigned registers directly avoids copying the phi values in and out.
	loadReg := func(v *core.Value, fallback string, wide bool) (string, bool, error) {
		if c := g.regAlloc.colorOf(v); c != "" {
			return c, false, nil
		}
		var err error
		if wide {
			err = g.loadVal(v, fallback)
		} else {
			err = g.loadVal32(v, fallback)
		}
		return fallback, true, err
	}
	iReg, iLoaded, err := loadReg(plan.iPhi.Result, "rax", false)
	if err != nil {
		return err
	}
	ptrReg, ptrLoaded, err := loadReg(plan.ptrPhi.Result, "rcx", true)
	if err != nil {
		return err
	}
	boundColored := false
	boundReg := ""
	if c := g.regAlloc.colorOf(plan.bound); c != "" {
		boundReg = c
		boundColored = true
	} else {
		boundReg = "rdx"
		if err := g.loadVal32(plan.bound, boundReg); err != nil {
			return err
		}
	}
	limitReg := boundReg
	if boundColored {
		// rdx is free whenever i/ptr used the rax/rcx fallbacks and bound is
		// in an allocated register, so no save/restore is needed.
		limitReg = "rdx"
		fmt.Fprintf(&g.out, "\tmov %s, %s\n", gpr32Name(limitReg), gpr32Name(boundReg))
	}
	expr := plan.storeVal
	if plan.isReduction {
		expr = plan.delta
	}
	// xmm5 = {0,1,2,3} lane offsets when the body uses the loop index;
	// xmm0 = vector accumulator (reduction).
	if vecExprUsesI(expr, plan, 0) {
		laneLabel := g.internVecConst([4]uint32{0, 1, 2, 3})
		fmt.Fprintf(&g.out, "\tmovdqu xmm5, [rip+%s]\n", laneLabel)
	}
	if plan.isReduction {
		g.out.WriteString("\tpxor xmm0, xmm0\n")
	}
	top := g.nextLabel("vec")
	end := g.nextLabel("vece")
	i32 := gpr32Name(iReg)
	b32 := gpr32Name(boundReg)
	l32 := gpr32Name(limitReg)
	if plan.pred == core.CmpUlt {
		fmt.Fprintf(&g.out, "\tcmp %s, 4\n\tjb %s\n", b32, end)
	} else {
		fmt.Fprintf(&g.out, "\tcmp %s, 4\n\tjl %s\n", b32, end)
	}
	if boundColored {
		fmt.Fprintf(&g.out, "\tsub %s, 4\n", l32)
	} else {
		fmt.Fprintf(&g.out, "\tsub %s, 4\n", b32)
	}
	if plan.pred == core.CmpUlt {
		fmt.Fprintf(&g.out, "%s:\n\tcmp %s, %s\n\tja %s\n", top, i32, l32, end)
	} else {
		fmt.Fprintf(&g.out, "%s:\n\tcmp %s, %s\n\tjg %s\n", top, i32, l32, end)
	}
	ctx := &vecCtx{plan: plan, iReg: iReg, ptrReg: ptrReg}
	scratch := []string{"xmm2", "xmm3", "xmm4"}
	if plan.isReduction {
		if err := g.emitVecExpr(ctx, plan.delta, "xmm1", scratch); err != nil {
			return err
		}
		g.out.WriteString("\tpaddd xmm0, xmm1\n")
	} else {
		if err := g.emitVecExpr(ctx, plan.storeVal, "xmm1", scratch); err != nil {
			return err
		}
		fmt.Fprintf(&g.out, "\tmovdqu [%s], xmm1\n", ptrReg)
	}
	fmt.Fprintf(&g.out, "\tadd %s, 4\n\tadd %s, 16\n", i32, ptrReg)
	fmt.Fprintf(&g.out, "\tjmp %s\n%s:\n", top, end)
	if iLoaded {
		if err := g.storeScratchToValue(plan.iPhi.Result, iReg); err != nil {
			return err
		}
	}
	if ptrLoaded {
		if err := g.storeScratchToValue(plan.ptrPhi.Result, ptrReg); err != nil {
			return err
		}
	}
	if plan.isReduction && plan.accPhi != nil {
		// Horizontal add four i32 lanes of xmm0 into eax.
		g.out.WriteString("\tmovdqa xmm1, xmm0\n")
		g.out.WriteString("\tpshufd xmm1, xmm1, 78\n")
		g.out.WriteString("\tpaddd xmm0, xmm1\n")
		g.out.WriteString("\tpshufd xmm1, xmm0, 177\n")
		g.out.WriteString("\tpaddd xmm0, xmm1\n")
		g.out.WriteString("\tmovd eax, xmm0\n")
		if c := g.regAlloc.colorOf(plan.accPhi.Result); c != "" {
			fmt.Fprintf(&g.out, "\tadd %s, eax\n", gpr32Name(c))
		} else {
			if err := g.loadVal32(plan.accPhi.Result, "rdx"); err != nil {
				return err
			}
			g.out.WriteString("\tadd eax, edx\n")
			if err := g.storeScratchToValue(plan.accPhi.Result, "rax"); err != nil {
				return err
			}
		}
	}
	return nil
}
