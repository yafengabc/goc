package compiler

import (
	"fmt"
	"sort"
	"strings"

	"goc/core"
	"goc/frontend"
)

func (fg *funcGen) emitBlockStmts(stmts []frontend.Stmt, newScope bool) error {
	mark := len(fg.vla)
	if newScope {
		fg.pushScope()
		defer fg.popScope()
	}
	for _, st := range stmts {
		if st == nil {
			continue
		}
		if err := fg.emitStmt(st); err != nil {
			return err
		}
	}
	if !fg.terminated() && len(fg.vla) > mark {
		if err := fg.emitVLAFrees(mark); err != nil {
			return err
		}
	}
	fg.vla = fg.vla[:mark]
	return nil
}

// emitVLAFrees emits free() calls for active VLA allocations at indices >= mark
// (most recent first). It is called before leaving a block or looping branch.
func (fg *funcGen) emitVLAFrees(mark int) error {
	if mark >= len(fg.vla) {
		return nil
	}
	freeFn, err := fg.lookupFunction("free")
	if err != nil {
		return err
	}
	if freeFn.Type == nil || len(freeFn.Type.Params) != 1 || freeFn.Type.Ret == nil || !freeFn.Type.Ret.IsVoid() {
		return fmt.Errorf("VLA lowering requires a void free(void*) function")
	}
	for i := len(fg.vla) - 1; i >= mark; i-- {
		e := fg.vla[i]
		ptr, pt, err := fg.loadLValue(e.slot, e.typ)
		if err != nil {
			return err
		}
		arg, err := fg.convertForType(ptr, pt, freeFn.Type.Params[0])
		if err != nil {
			return err
		}
		fg.b.Call(freeFn, arg)
		if err := fg.b.Err(); err != nil {
			return err
		}
	}
	return nil
}

func (fg *funcGen) emitStmt(st frontend.Stmt) error {
	if st == nil {
		return nil
	}
	if fg.terminated() {
		// A label after a terminator still starts a new (possibly goto-targeted)
		// block; declarations before such a label must still bind their storage
		// (C allows jumping past a non-VLA declaration, and the initializer
		// runs only if control falls through). Any other statement starts an
		// unreachable block and is emitted structurally so labels nested inside
		// blocks/ifs/loops/switch remain valid goto targets.
		switch x := st.(type) {
		case *frontend.LabelStmt:
			return fg.emitLabel(x)
		case *frontend.DeclStmt:
			return fg.bindSkippedLocalDecl(x)
		case *frontend.DeclList:
			for _, d := range x.Decls {
				if err := fg.bindSkippedLocalDecl(d); err != nil {
					return err
				}
			}
			return nil
		}
		fg.startDeadBlock()
	}
	switch x := st.(type) {
	case *frontend.Block:
		return fg.emitBlockStmts(x.Stmts, true)
	case *frontend.DeclList:
		for _, d := range x.Decls {
			if err := fg.emitStmt(d); err != nil {
				return err
			}
		}
		return nil
	case *frontend.DeclStmt:
		return fg.emitLocalDecl(x)
	case *frontend.AssignStmt:
		_, _, err := fg.evalAssign(x.Lhs, x.Rhs, "", false)
		return err
	case *frontend.ExprStmt:
		_, _, err := fg.evalExpr(x.E)
		return err
	case *frontend.ReturnStmt:
		return fg.emitReturn(x)
	case *frontend.IfStmt:
		return fg.emitIf(x)
	case *frontend.WhileStmt:
		return fg.emitWhile(x)
	case *frontend.ForStmt:
		return fg.emitFor(x)
	case *frontend.DoWhileStmt:
		return fg.emitDoWhile(x)
	case *frontend.BreakStmt:
		if len(fg.loops) == 0 {
			return fmt.Errorf("break outside loop or switch")
		}
		loop := fg.loops[len(fg.loops)-1]
		if err := fg.emitVLAFrees(loop.vlaMark); err != nil {
			return err
		}
		fg.b.Br(loop.breakBlk)
		return nil
	case *frontend.ContinueStmt:
		target := fg.continueTarget()
		if target == nil {
			return fmt.Errorf("continue outside loop")
		}
		for i := len(fg.loops) - 1; i >= 0; i-- {
			if fg.loops[i].contBlk == target {
				if err := fg.emitVLAFrees(fg.loops[i].vlaMark); err != nil {
					return err
				}
				break
			}
		}
		fg.b.Br(target)
		return nil
	case *frontend.SwitchStmt:
		return fg.emitSwitch(x)
	case *frontend.CaseStmt, *frontend.DefaultStmt:
		return fmt.Errorf("case/default label outside switch")
	case *frontend.LabelStmt:
		return fg.emitLabel(x)
	case *frontend.GotoStmt:
		blk := fg.labels[x.Label]
		if blk == nil {
			return fmt.Errorf("goto %q: no such label", x.Label)
		}
		if fg.cur == nil {
			return fmt.Errorf("goto %q in unreachable block", x.Label)
		}
		fg.b.SetBlock(fg.cur)
		fg.b.Br(blk)
		return nil
	case *frontend.AsmStmt:
		return fg.emitInlineAsm(x)
	}
	return fmt.Errorf("unsupported statement %T", st)
}

// asmReferencedIdents scans an inline assembly block and returns the candidate
// C identifiers it mentions, skipping strings, comments, label definitions,
// array-style references and reserved assembler words. The result is sorted
// for deterministic core IR bindings.
func asmReferencedIdents(text string) []string {
	seen := map[string]bool{}
	for _, ln := range strings.Split(text, "\n") {
		t := strings.TrimLeft(ln, " \t")
		if strings.HasPrefix(t, "#") {
			continue
		}
		for i := 0; i < len(ln); {
			ch := ln[i]
			if ch == '"' || ch == '\'' {
				j := i + 1
				for j < len(ln) {
					if ln[j] == '\\' && j+1 < len(ln) {
						j += 2
						continue
					}
					if ln[j] == ch {
						j++
						break
					}
					j++
				}
				i = j
				continue
			}
			if ch == ';' || (ch == '/' && i+1 < len(ln) && ln[i+1] == '/') {
				break
			}
			if isAsmIdentStart(ch) || (ch >= '0' && ch <= '9') {
				j := i + 1
				for j < len(ln) && isAsmIdentByte(ln[j]) {
					j++
				}
				word := ln[i:j]
				if ch >= '0' && ch <= '9' {
					i = j
					continue
				}
				if j < len(ln) && (ln[j] == ':' || ln[j] == '[') {
					i = j
					continue
				}
				if i > 0 && (ln[i-1] == '.' || ln[i-1] == '$' || ln[i-1] == '@') {
					i = j
					continue
				}
				if !asmReserved[word] {
					seen[word] = true
				}
				i = j
				continue
			}
			i++
		}
	}
	out := make([]string, 0, len(seen))
	for w := range seen {
		out = append(out, w)
	}
	sort.Strings(out)
	return out
}

// emitInlineAsm lowers __asm { ... } to OpInlineAsm, binding visible C
// variables mentioned in the block to their storage pointers. Unbound words
// are left for the assembler (registers, mnemonics, labels, symbols).
func (fg *funcGen) emitInlineAsm(x *frontend.AsmStmt) error {
	if x == nil {
		return nil
	}
	var names []string
	var vals []*core.Value
	for _, w := range asmReferencedIdents(x.Text) {
		if v := fg.lookupVar(w); v != nil {
			if v.addr == nil {
				return fmt.Errorf("inline asm variable %q has no storage", w)
			}
			ok := v.addr.Kind == core.VGlobal || (v.addr.Def != nil && v.addr.Def.Op == core.OpAlloca)
			if !ok {
				return fmt.Errorf("inline asm variable %q is not a stack-addressable object", w)
			}
			names = append(names, w)
			vals = append(vals, v.addr)
			continue
		}
		if g, ok := fg.cg.globals[w]; ok {
			names = append(names, w)
			vals = append(vals, fg.b.GlobalAddr(g))
		}
	}
	fg.b.InlineAsm(x.Text, names, vals)
	if err := fg.b.Err(); err != nil {
		return err
	}
	return nil
}

func (fg *funcGen) emitLabel(x *frontend.LabelStmt) error {
	blk := fg.labels[x.Name]
	if blk == nil {
		return fmt.Errorf("internal: label %q was not pre-created", x.Name)
	}
	if fg.cur != nil && fg.cur != blk && !fg.terminated() {
		fg.b.SetBlock(fg.cur)
		fg.b.Br(blk)
	}
	fg.useBlock(blk)
	if x.Stmt != nil {
		return fg.emitStmt(x.Stmt)
	}
	return nil
}

// bindSkippedLocalDecl reserves compile-time storage/binding for a declaration
// that appears in unreachable code before a goto label. Runtime initialization
// is skipped (control jumped over it), except for static locals whose storage
// and constant initializer have static lifetime.
func (fg *funcGen) bindSkippedLocalDecl(d *frontend.DeclStmt) error {
	if d == nil || d.Storage == "extern" || (d.Name == "__func__" && d.Storage == "static") ||
		(d.Typ != nil && d.Typ.IsVLA()) {
		return nil
	}
	if old := fg.scopes[len(fg.scopes)-1][d.Name]; old != nil {
		return fmt.Errorf("duplicate local declaration %q", d.Name)
	}
	ct, err := fg.cg.convertType(d.Typ)
	if err != nil {
		return fmt.Errorf("local %s: %w", d.Name, err)
	}
	if ct.IsVoid() || ct.Kind == core.FuncKind {
		return fmt.Errorf("local %s has invalid type %s", d.Name, ct)
	}
	if d.Storage == "static" {
		return fg.emitStaticLocal(d, ct)
	}
	addr := fg.b.AllocaAt(fg.fn.Entry, ct, 0)
	v := &coreVar{typ: d.Typ, ct: ct, addr: addr, isArray: d.Typ.Kind == frontend.KArr}
	fg.bindVar(d.Name, v)
	return nil
}

// emitVLADecl lowers a block-scope variable-length array to a heap allocation
// stored in a pointer slot; reads/indexing see the decayed pointer type. frees
// are emitted on block exit and on continue/break out of enclosing scopes.
func (fg *funcGen) emitVLADecl(d *frontend.DeclStmt) error {
	if d == nil || d.Typ == nil || d.Typ.Elem == nil || d.Typ.VLALen == nil {
		return fmt.Errorf("invalid VLA declaration")
	}
	if d.Storage == "static" {
		return fmt.Errorf("static VLA %q is not supported", d.Name)
	}
	if d.Name == "__func__" {
		return nil
	}
	if old := fg.scopes[len(fg.scopes)-1][d.Name]; old != nil {
		return fmt.Errorf("duplicate local declaration %q", d.Name)
	}
	elemCt, err := fg.cg.convertType(d.Typ.Elem)
	if err != nil {
		return fmt.Errorf("local VLA %s: %w", d.Name, err)
	}
	elemSize, err := fg.cg.ti.SizeOf(elemCt)
	if err != nil {
		return fmt.Errorf("local VLA %s: %w", d.Name, err)
	}
	if elemSize <= 0 {
		elemSize = 1
	}
	cnt, _, err := fg.evalExpr(d.Typ.VLALen)
	if err != nil {
		return fmt.Errorf("local VLA %s length: %w", d.Name, err)
	}
	idxT := fg.cg.ptrIndexCoreType()
	cnt, err = fg.convertValue(cnt, idxT)
	if err != nil {
		return fmt.Errorf("local VLA %s length: %w", d.Name, err)
	}
	bytes := fg.b.Mul(cnt, fg.b.ConstInt(elemSize, idxT))
	if err := fg.b.Err(); err != nil {
		return err
	}
	mallocFn, err := fg.lookupFunction("malloc")
	if err != nil {
		return fmt.Errorf("local VLA %s: %w", d.Name, err)
	}
	if mallocFn.Type == nil || len(mallocFn.Type.Params) != 1 || mallocFn.Type.Ret == nil || !mallocFn.Type.Ret.IsPtr() {
		return fmt.Errorf("local VLA %s requires malloc(size_t) returning a pointer", d.Name)
	}
	arg, err := fg.convertValue(bytes, mallocFn.Type.Params[0])
	if err != nil {
		return fmt.Errorf("local VLA %s size: %w", d.Name, err)
	}
	call := fg.b.Call(mallocFn, arg)
	if call == nil {
		return fg.b.Err()
	}
	ptrFt := frontend.PtrType(d.Typ.Elem)
	ptrCt, err := fg.cg.convertType(ptrFt)
	if err != nil {
		return err
	}
	ptr, err := fg.convertValue(call, ptrCt)
	if err != nil {
		return err
	}
	slot := fg.b.Alloca(ptrCt, 0)
	fg.b.Store(slot, ptr, 0, false)
	fg.bindVar(d.Name, &coreVar{typ: ptrFt, ct: ptrCt, addr: slot})
	fg.vla = append(fg.vla, vlaCleanup{slot: slot, typ: ptrFt})
	return nil
}

func (fg *funcGen) emitLocalDecl(d *frontend.DeclStmt) error {
	if d == nil {
		return nil
	}
	if d.Storage == "extern" {
		return nil // refers to a file-scope object; no local storage
	}
	if d.Typ != nil && d.Typ.IsVLA() {
		return fg.emitVLADecl(d)
	}
	// C99 implicitly injects `static const char __func__[]` at the start of
	// every function body. M1 has no string-literal support, so skip the
	// implicit declaration unless a program actually references it (then the
	// identifier lookup reports it clearly).
	if d.Name == "__func__" && d.Storage == "static" {
		return nil
	}
	if old := fg.scopes[len(fg.scopes)-1][d.Name]; old != nil {
		return fmt.Errorf("duplicate local declaration %q", d.Name)
	}
	ct, err := fg.cg.convertType(d.Typ)
	if err != nil {
		return fmt.Errorf("local %s: %w", d.Name, err)
	}
	if ct.IsVoid() || ct.Kind == core.FuncKind {
		return fmt.Errorf("local %s has invalid type %s", d.Name, ct)
	}
	if d.Storage == "static" {
		return fg.emitStaticLocal(d, ct)
	}
	addr := fg.b.AllocaAt(fg.fn.Entry, ct, 0)
	v := &coreVar{typ: d.Typ, ct: ct, addr: addr, isArray: d.Typ.Kind == frontend.KArr}
	fg.bindVar(d.Name, v)
	if d.Init == nil {
		return nil
	}
	if frontend.IsBig(d.Typ) {
		if err := fg.emitBigLocalInit(addr, d.Typ, d.Init); err != nil {
			return fmt.Errorf("local _BitInt %s initializer: %w", d.Name, err)
		}
		return nil
	}
	if v.isArray {
		if sl, ok := d.Init.(*frontend.StrLit); ok {
			if err := fg.emitLocalStringArrayInit(addr, d.Typ, sl); err != nil {
				return fmt.Errorf("local array %s initializer: %w", d.Name, err)
			}
			return nil
		}
		bi, ok := d.Init.(*frontend.BraceInit)
		if !ok {
			return fmt.Errorf("local array initializer for %s is not implemented in M1", d.Name)
		}
		if err := fg.emitArrayBraceInit(addr, d.Typ, bi); err != nil {
			return fmt.Errorf("local array %s initializer: %w", d.Name, err)
		}
		return nil
	}
	if d.Typ.Kind == frontend.KStruct || d.Typ.Kind == frontend.KUnion {
		if d.Init == nil {
			return nil
		}
		if bi, ok := d.Init.(*frontend.BraceInit); ok {
			if err := fg.emitStructBraceInit(addr, d.Typ, bi); err != nil {
				return fmt.Errorf("local aggregate %s initializer: %w", d.Name, err)
			}
			return nil
		}
		if err := fg.emitAggregateAssign(addr, d.Typ, d.Init); err != nil {
			return fmt.Errorf("local aggregate %s initializer: %w", d.Name, err)
		}
		return nil
	}
	initExpr := d.Init
	if bi, braced := initExpr.(*frontend.BraceInit); braced {
		// C23 {} zero-initialises a scalar; the single-element braced form is
		// a normal scalar initializer.
		if len(bi.Elems) == 0 {
			z, err := fg.zeroValueForType(ct)
			if err != nil {
				return fmt.Errorf("local %s initializer: %w", d.Name, err)
			}
			fg.b.Store(addr, z, 0, false)
			return nil
		}
		if len(bi.Elems) != 1 || bi.Elems[0].Desig != "" || bi.Elems[0].DesigIdx >= 0 {
			return fmt.Errorf("invalid braced initializer for local %s", d.Name)
		}
		initExpr = bi.Elems[0].E
	}
	iv, it, err := fg.evalExpr(initExpr)
	if err != nil {
		return fmt.Errorf("local %s initializer: %w", d.Name, err)
	}
	iv, err = fg.convertForType(iv, it, ct)
	if err != nil {
		return fmt.Errorf("local %s initializer: %w", d.Name, err)
	}
	fg.b.Store(addr, iv, 0, false)
	return nil
}

func (fg *funcGen) zeroValueForType(t *core.Type) (*core.Value, error) {
	switch {
	case t == nil:
		return nil, fmt.Errorf("nil zero-initializer type")
	case t.IsPtr():
		return fg.b.ConstNull(t), nil
	case t.IsInt():
		return fg.b.ConstInt(0, t), nil
	case t.IsFloat():
		return fg.b.ConstFloat(0, t), nil
	default:
		return nil, fmt.Errorf("zero initializer for type %s is not implemented in M1", t)
	}
}

func (fg *funcGen) arrayElemAddr(addr *core.Value, idx int) *core.Value {
	idxT := fg.cg.ptrIndexCoreType()
	zero := fg.b.ConstInt(0, idxT)
	i := fg.b.ConstInt(int64(idx), idxT)
	return fg.b.GEP(addr, zero, i)
}

// zeroArray stores zero into every scalar leaf of a local array object. This
// is the C rule that unspecified elements/bytes in a braced initializer are
// zero even for partial or designated initializers.
func (fg *funcGen) zeroArray(addr *core.Value, typ *frontend.Type) error {
	if typ == nil || typ.Kind != frontend.KArr {
		return fmt.Errorf("zeroArray needs an array type")
	}
	for i := 0; i < typ.Len; i++ {
		elemAddr := fg.arrayElemAddr(addr, i)
		if frontend.IsBig(typ.Elem) {
			if err := fg.bigZero(elemAddr, typ.Elem); err != nil {
				return err
			}
			continue
		}
		if typ.Elem.Kind == frontend.KArr || typ.Elem.Kind == frontend.KStruct || typ.Elem.Kind == frontend.KUnion {
			if err := fg.zeroTypedObject(elemAddr, typ.Elem); err != nil {
				return err
			}
			continue
		}
		ct, err := fg.cg.convertType(typ.Elem)
		if err != nil {
			return err
		}
		z, err := fg.zeroValueForType(ct)
		if err != nil {
			return err
		}
		fg.b.Store(elemAddr, z, 0, false)
	}
	return nil
}

func (fg *funcGen) structFieldAddr(addr *core.Value, idx int) *core.Value {
	idxT := fg.cg.ptrIndexCoreType()
	zero := fg.b.ConstInt(0, idxT)
	fi := fg.b.ConstInt(int64(idx), idxT)
	return fg.b.GEP(addr, zero, fi)
}

// coreMemberIndex maps a frontend member-list index to its compressed core
// field index (coregen omits promoted AnonBase aliases, while the frontend
// interleaves them after each anonymous shell).
func coreMemberIndex(st *frontend.Type, frontendIdx int) int {
	n := 0
	for i := 0; i < frontendIdx && i < len(st.Members); i++ {
		if st.Members[i] != nil && st.Members[i].AnonBase == nil {
			n++
		}
	}
	return n
}

// memberPath resolves a member name to the sequence of actual core field
// indices, descending through anonymous struct/union shells for promoted
// members. Direct members produce a one-element path.
func memberPath(st *frontend.Type, name string) ([]int, *frontend.Member, error) {
	if st == nil || (st.Kind != frontend.KStruct && st.Kind != frontend.KUnion) {
		return nil, nil, fmt.Errorf("member lookup on non-struct/union")
	}
	for i, m := range st.Members {
		if m != nil && m.AnonBase == nil && m.Name == name {
			return []int{coreMemberIndex(st, i)}, m, nil
		}
	}
	idx := frontend.MemberIndex(st, name)
	if idx < 0 {
		return nil, nil, fmt.Errorf("struct/union has no member %q", name)
	}
	target := st.Members[idx]
	if target.AnonBase == nil {
		return []int{coreMemberIndex(st, idx)}, target, nil
	}
	// Promoted member: find the anonymous shell member it belongs to, then
	// resolve the same name inside that shell type.
	for i, shell := range st.Members {
		if shell == target.AnonBase {
			sub, subM, err := memberPath(shell.Type, name)
			if err != nil {
				return nil, nil, err
			}
			return append([]int{coreMemberIndex(st, i)}, sub...), subM, nil
		}
	}
	return nil, nil, fmt.Errorf("internal: promoted member %q has no shell", name)
}

func (fg *funcGen) structFieldAddrPath(addr *core.Value, path []int) *core.Value {
	cur := addr
	for _, idx := range path {
		cur = fg.structFieldAddr(cur, idx)
	}
	return cur
}

func (fg *funcGen) memberFieldAddr(base *core.Value, st *frontend.Type, name string) (*core.Value, *frontend.Member, error) {
	path, m, err := memberPath(st, name)
	if err != nil {
		return nil, nil, err
	}
	return fg.structFieldAddrPath(base, path), m, nil
}

// zeroTypedObject zeroes a local object of scalar, array, or struct type by
// issuing stores to every scalar leaf.
// emitAggregateCopy copies ct's object bytes from srcAddr to dstAddr. The
// backend has no aggregate SSA values, so this is an explicit byte copy via
// bitcast *i8 pointers; it also copies padding (harmless and deterministic).
// Small objects stay inline (8-byte chunks plus a byte tail); larger objects
// call a shared byte-copy loop helper so a 5 KB struct assignment does not
// unroll into thousands of IR instructions.
func (fg *funcGen) emitAggregateCopy(dstAddr, srcAddr *core.Value, ct *core.Type) error {
	sz, err := fg.cg.ti.SizeOf(ct)
	if err != nil {
		return err
	}
	if sz <= 0 {
		return nil
	}
	dstP := fg.b.BitCast(dstAddr, core.PtrTo(core.I8))
	srcP := fg.b.BitCast(srcAddr, core.PtrTo(core.I8))
	idxT := fg.cg.ptrIndexCoreType()
	if sz > 32 {
		helper, err := fg.cg.aggCopyHelper()
		if err != nil {
			return err
		}
		fg.b.Call(helper, dstP, srcP, fg.b.ConstInt(sz, idxT))
		return nil
	}
	off := int64(0)
	chunk := int64(8)
	chunkT := core.I64
	if fg.cg.ti != nil && fg.cg.ti.PointerBits == 32 {
		chunk = 4
		chunkT = core.I32
	}
	if sz >= chunk {
		dstQ := fg.b.BitCast(dstAddr, core.PtrTo(chunkT))
		srcQ := fg.b.BitCast(srcAddr, core.PtrTo(chunkT))
		for ; off+chunk <= sz; off += chunk {
			idx := fg.b.ConstInt(off/chunk, idxT)
			v := fg.b.Load(fg.b.GEP(srcQ, idx), 1, false)
			fg.b.Store(fg.b.GEP(dstQ, idx), v, 1, false)
		}
	}
	for ; off < sz; off++ {
		idx := fg.b.ConstInt(off, idxT)
		sa := fg.b.GEP(srcP, idx)
		v := fg.b.Load(sa, 1, false)
		da := fg.b.GEP(dstP, idx)
		fg.b.Store(da, v, 1, false)
	}
	return nil
}

// emitAggregateAssign copies a same-typed aggregate lvalue expression into
// dstAddr (struct/union assignment or initialization from another object).
func (fg *funcGen) emitAggregateAssign(dstAddr *core.Value, dstType *frontend.Type, rhs frontend.Expr) error {
	if dstType == nil || (dstType.Kind != frontend.KStruct && dstType.Kind != frontend.KUnion) {
		return fmt.Errorf("aggregate assignment target is not struct/union")
	}
	rhsType, err := fg.typeOf(rhs)
	if err != nil {
		return err
	}
	if rhsType.Kind != frontend.KStruct && rhsType.Kind != frontend.KUnion {
		return fmt.Errorf("cannot assign %s to aggregate type", rhsType)
	}
	dct, err := fg.cg.convertType(dstType)
	if err != nil {
		return err
	}
	rct, err := fg.cg.convertType(rhsType)
	if err != nil {
		return err
	}
	if !dct.Equal(rct) {
		return fmt.Errorf("aggregate assignment between incompatible types")
	}
	srcAddr, _, lerr := fg.evalLValue(rhs)
	if lerr != nil {
		v, rt, err := fg.evalExpr(rhs)
		if err != nil {
			return fmt.Errorf("aggregate copy source: %w", err)
		}
		if rt == nil || (rt.Kind != frontend.KStruct && rt.Kind != frontend.KUnion) {
			return fmt.Errorf("aggregate copy source is not an aggregate value")
		}
		srcAddr = v
	}
	return fg.emitAggregateCopy(dstAddr, srcAddr, dct)
}

func (fg *funcGen) zeroTypedObject(addr *core.Value, typ *frontend.Type) error {
	if typ == nil {
		return fmt.Errorf("nil zero-initializer type")
	}
	switch typ.Kind {
	case frontend.KBitInt:
		return fg.bigZero(addr, typ)
	case frontend.KArr:
		return fg.zeroArray(addr, typ)
	case frontend.KStruct, frontend.KUnion:
		coreIdx := 0
		for _, m := range typ.Members {
			if m == nil {
				return fmt.Errorf("nil aggregate member")
			}
			if m.AnonBase != nil {
				continue // promoted alias: storage is the anonymous shell
			}
			// Zero-width unnamed bit-field is only an alignment marker and has
			// no storage of its own (but still occupies a core Field slot).
			if m.BitWidth == 0 && m.Name == "" && m.Type != nil && m.Type.Kind != frontend.KStruct && m.Type.Kind != frontend.KUnion {
				coreIdx++
				continue
			}
			if err := fg.zeroTypedObject(fg.structFieldAddr(addr, coreIdx), m.Type); err != nil {
				return err
			}
			coreIdx++
		}
		return nil
	default:
		ct, err := fg.cg.convertType(typ)
		if err != nil {
			return err
		}
		z, err := fg.zeroValueForType(ct)
		if err != nil {
			return err
		}
		fg.b.Store(addr, z, 0, false)
		return nil
	}
}

func (fg *funcGen) emitStructBraceInit(addr *core.Value, typ *frontend.Type, bi *frontend.BraceInit) error {
	if typ == nil || (typ.Kind != frontend.KStruct && typ.Kind != frontend.KUnion) {
		return fmt.Errorf("brace initializer target is not a struct/union")
	}
	if err := fg.zeroTypedObject(addr, typ); err != nil {
		return err
	}
	return fg.writeStructBraceElems(addr, typ, bi)
}

// visibleMembers lists the members that consume positional brace initializers:
// anonymous aggregate shells are skipped, while their promoted members remain.
func visibleMembers(t *frontend.Type) []*frontend.Member {
	out := make([]*frontend.Member, 0, len(t.Members))
	for _, m := range t.Members {
		if m == nil {
			continue
		}
		if m.Name == "" && m.Type != nil && (m.Type.Kind == frontend.KStruct || m.Type.Kind == frontend.KUnion) {
			continue
		}
		out = append(out, m)
	}
	return out
}

func memberPathForDecl(st *frontend.Type, m *frontend.Member) ([]int, error) {
	if m == nil {
		return nil, fmt.Errorf("nil member")
	}
	if m.AnonBase == nil {
		for i, x := range st.Members {
			if x == m {
				return []int{coreMemberIndex(st, i)}, nil
			}
		}
		return nil, fmt.Errorf("member %q not found in aggregate", m.Name)
	}
	path, _, err := memberPath(st, m.Name)
	return path, err
}

func (fg *funcGen) writeStructBraceElems(addr *core.Value, typ *frontend.Type, bi *frontend.BraceInit) error {
	if bi == nil {
		return nil
	}
	visible := visibleMembers(typ)
	if typ.Kind == frontend.KUnion {
		if len(bi.Elems) == 0 {
			return nil
		}
		if len(bi.Elems) > 1 {
			return fmt.Errorf("too many initializers for union (at most one member)")
		}
		el := bi.Elems[0]
		if el.DesigIdx >= 0 {
			return fmt.Errorf("array designator \"[%d] =\" is only valid in an array initializer", el.DesigIdx)
		}
		var m *frontend.Member
		var path []int
		var err error
		if el.Desig != "" {
			path, m, err = memberPath(typ, el.Desig)
			if err != nil {
				return fmt.Errorf("union has no member %q", el.Desig)
			}
		} else {
			if len(visible) == 0 {
				return nil
			}
			m = visible[0]
			path, err = memberPathForDecl(typ, m)
			if err != nil {
				return err
			}
		}
		if m.BitWidth > 0 {
			return fmt.Errorf("bit-field aggregate members are not implemented in M1")
		}
		return fg.writeAggregateFieldInit(fg.structFieldAddrPath(addr, path), m.Type, el.E)
	}
	for i, el := range bi.Elems {
		if el.DesigIdx >= 0 {
			return fmt.Errorf("array designator \"[%d] =\" is only valid in an array initializer", el.DesigIdx)
		}
		var m *frontend.Member
		var path []int
		var err error
		if el.Desig != "" {
			path, m, err = memberPath(typ, el.Desig)
			if err != nil {
				return fmt.Errorf("struct has no member %q", el.Desig)
			}
		} else {
			if i >= len(visible) {
				continue
			}
			m = visible[i]
			path, err = memberPathForDecl(typ, m)
			if err != nil {
				return err
			}
		}
		if m.BitWidth > 0 {
			return fmt.Errorf("bit-field aggregate members are not implemented in M1")
		}
		if err := fg.writeAggregateFieldInit(fg.structFieldAddrPath(addr, path), m.Type, el.E); err != nil {
			return err
		}
	}
	return nil
}

func (fg *funcGen) writeAggregateFieldInit(faddr *core.Value, mt *frontend.Type, e frontend.Expr) error {
	if nbi, ok := e.(*frontend.BraceInit); ok {
		switch mt.Kind {
		case frontend.KStruct, frontend.KUnion:
			return fg.writeStructBraceElems(faddr, mt, nbi)
		case frontend.KArr:
			return fg.writeArrayBraceElems(faddr, mt, nbi)
		case frontend.KBitInt:
			if len(nbi.Elems) == 0 {
				return fg.bigZero(faddr, mt)
			}
			if len(nbi.Elems) == 1 && nbi.Elems[0].Desig == "" && nbi.Elems[0].DesigIdx < 0 {
				return fg.writeAggregateFieldInit(faddr, mt, nbi.Elems[0].E)
			}
			return fmt.Errorf("invalid braced initializer for _BitInt member")
		default:
			return fmt.Errorf("braced initializer for scalar aggregate member type %s", mt)
		}
	}
	if frontend.IsBig(mt) {
		iv, it, err := fg.evalExpr(e)
		if err != nil {
			return err
		}
		d := decayType(it)
		if !frontend.IsBig(d) && (d == nil || (d.Kind != frontend.KInt && d.Kind != frontend.KBool)) {
			return fmt.Errorf("cannot initialize _BitInt member from %s", typeName(it))
		}
		return fg.bigCopyConverted(faddr, iv, d, mt)
	}
	if mt.Kind == frontend.KStruct || mt.Kind == frontend.KUnion {
		return fmt.Errorf("aggregate-valued member initializer requires nested braces in M1")
	}
	if mt.Kind == frontend.KArr {
		if sl, ok := e.(*frontend.StrLit); ok && mt.Elem != nil &&
			((sl.Wide && mt.Elem.Kind == frontend.KInt && mt.Elem.Width == 2) || (!sl.Wide && mt.Elem.IsChar())) {
			return fg.writeLocalStringArrayBytes(faddr, mt, sl)
		}
		return fmt.Errorf("array aggregate member initializer requires braces or a string literal in M1")
	}
	ect, err := fg.cg.convertType(mt)
	if err != nil {
		return err
	}
	iv, it, err := fg.evalExpr(e)
	if err != nil {
		return err
	}
	iv, err = fg.convertForType(iv, it, ect)
	if err != nil {
		return err
	}
	fg.b.Store(faddr, iv, 0, false)
	return nil
}

// emitArrayBraceInit zeroes the whole local array, then stores each explicit
// element from the braced initializer in source order. Nested arrays require
// nested braces (matching the frontend checker).
func (fg *funcGen) emitArrayBraceInit(addr *core.Value, typ *frontend.Type, bi *frontend.BraceInit) error {
	if typ == nil || typ.Kind != frontend.KArr {
		return fmt.Errorf("brace initializer target is not an array")
	}
	if bi == nil {
		return nil
	}
	if err := fg.zeroArray(addr, typ); err != nil {
		return err
	}
	return fg.writeArrayBraceElems(addr, typ, bi)
}

func (fg *funcGen) writeArrayBraceElems(addr *core.Value, typ *frontend.Type, bi *frontend.BraceInit) error {
	if bi == nil {
		return nil
	}
	hasDesig, hasPos := false, false
	for _, el := range bi.Elems {
		if el.Desig != "" {
			return fmt.Errorf("member designator %q is only valid in a struct/union initializer", el.Desig)
		}
		if el.DesigIdx >= 0 {
			hasDesig = true
		} else {
			hasPos = true
		}
	}
	if hasDesig && hasPos {
		return fmt.Errorf("cannot mix positional and designated (\"[i] =\") initializers")
	}
	for i, el := range bi.Elems {
		idx := i
		if el.DesigIdx >= 0 {
			idx = el.DesigIdx
		}
		if idx < 0 || idx >= typ.Len {
			if hasDesig {
				return fmt.Errorf("designator index %d out of range for array of %d element(s)", idx, typ.Len)
			}
			continue // excess positional elements are ignored, as in old goc
		}
		elemAddr := fg.arrayElemAddr(addr, idx)
		if nbi, ok := el.E.(*frontend.BraceInit); ok {
			switch typ.Elem.Kind {
			case frontend.KArr:
				if err := fg.writeArrayBraceElems(elemAddr, typ.Elem, nbi); err != nil {
					return err
				}
			case frontend.KStruct, frontend.KUnion:
				if err := fg.writeStructBraceElems(elemAddr, typ.Elem, nbi); err != nil {
					return err
				}
			case frontend.KBitInt:
				if len(nbi.Elems) == 0 {
					if err := fg.bigZero(elemAddr, typ.Elem); err != nil {
						return err
					}
				} else if len(nbi.Elems) == 1 && nbi.Elems[0].Desig == "" && nbi.Elems[0].DesigIdx < 0 {
					if err := fg.writeAggregateFieldInit(elemAddr, typ.Elem, nbi.Elems[0].E); err != nil {
						return err
					}
				} else {
					return fmt.Errorf("invalid braced initializer for _BitInt array element")
				}
			default:
				return fmt.Errorf("braced initializer for scalar array element type %s", typ.Elem)
			}
			continue
		}
		if frontend.IsBig(typ.Elem) {
			iv, it, err := fg.evalExpr(el.E)
			if err != nil {
				return err
			}
			d := decayType(it)
			if !frontend.IsBig(d) && (d == nil || (d.Kind != frontend.KInt && d.Kind != frontend.KBool)) {
				return fmt.Errorf("cannot initialize _BitInt array element from %s", typeName(it))
			}
			if err := fg.bigCopyConverted(elemAddr, iv, d, typ.Elem); err != nil {
				return err
			}
			continue
		}
		if typ.Elem.Kind == frontend.KStruct || typ.Elem.Kind == frontend.KUnion {
			return fmt.Errorf("aggregate array element requires a nested braced initializer in M1")
		}
		if typ.Elem.Kind == frontend.KArr {
			if sl, ok := el.E.(*frontend.StrLit); ok && typ.Elem.Elem != nil &&
				((sl.Wide && typ.Elem.Elem.Kind == frontend.KInt && typ.Elem.Elem.Width == 2) || (!sl.Wide && typ.Elem.Elem.IsChar())) {
				if err := fg.writeLocalStringArrayBytes(elemAddr, typ.Elem, sl); err != nil {
					return err
				}
				continue
			}
			return fmt.Errorf("nested array element requires a braced initializer or string literal in M1")
		}
		ect, err := fg.cg.convertType(typ.Elem)
		if err != nil {
			return err
		}
		iv, it, err := fg.evalExpr(el.E)
		if err != nil {
			return err
		}
		iv, err = fg.convertForType(iv, it, ect)
		if err != nil {
			return err
		}
		fg.b.Store(elemAddr, iv, 0, false)
	}
	return nil
}

// emitLocalStringArrayInit initializes a local char array from a narrow string
// literal: zero the whole array, then store the literal bytes (the terminating
// NUL is already part of the zeroed tail).
func (fg *funcGen) writeLocalStringArrayBytes(addr *core.Value, typ *frontend.Type, sl *frontend.StrLit) error {
	if sl == nil {
		return fmt.Errorf("nil string initializer")
	}
	if typ == nil || typ.Kind != frontend.KArr || typ.Elem == nil {
		return fmt.Errorf("string literal initializer requires an array")
	}
	if sl.Wide {
		if typ.Elem.Kind != frontend.KInt || typ.Elem.Width != 2 || len(sl.Bytes)%2 != 0 {
			return fmt.Errorf("wide string literal initializer requires a 2-byte wchar array")
		}
		units := len(sl.Bytes) / 2
		if units+1 > typ.Len {
			return fmt.Errorf("wide string literal of %d units does not fit in array of %d elements", units, typ.Len)
		}
		ect, err := fg.cg.convertType(typ.Elem)
		if err != nil {
			return err
		}
		for i := 0; i < units; i++ {
			u := uint16(sl.Bytes[2*i]) | uint16(sl.Bytes[2*i+1])<<8
			if u == 0 {
				continue // already zeroed
			}
			elemAddr := fg.arrayElemAddr(addr, i)
			v := fg.b.ConstInt(int64(u), ect)
			fg.b.Store(elemAddr, v, 0, false)
		}
		return nil
	}
	if !typ.Elem.IsChar() {
		return fmt.Errorf("string literal initializer requires a char array")
	}
	if len(sl.Bytes)+1 > typ.Len {
		return fmt.Errorf("string literal of %d bytes does not fit in char array of %d bytes", len(sl.Bytes), typ.Len)
	}
	ect, err := fg.cg.convertType(typ.Elem)
	if err != nil {
		return err
	}
	for i, b := range sl.Bytes {
		if b == 0 {
			continue // already zeroed
		}
		elemAddr := fg.arrayElemAddr(addr, i)
		v := fg.b.ConstInt(int64(b), ect)
		fg.b.Store(elemAddr, v, 0, false)
	}
	return nil
}

func (fg *funcGen) emitLocalStringArrayInit(addr *core.Value, typ *frontend.Type, sl *frontend.StrLit) error {
	if err := fg.zeroArray(addr, typ); err != nil {
		return err
	}
	return fg.writeLocalStringArrayBytes(addr, typ, sl)
}

// emitStaticLocal lowers a function-local static variable to a module-level
// core Global. Static storage has static lifetime, so the initializer is folded
// at compile time; zero-initialized objects (including arrays) need no Init.
func (fg *funcGen) emitStaticLocal(d *frontend.DeclStmt, ct *core.Type) error {
	isArray := d.Typ.Kind == frontend.KArr
	g := fg.cg.newStaticGlobal(d.Name, ct)
	if d.Init != nil {
		if d.Typ.Kind == frontend.KStruct || d.Typ.Kind == frontend.KUnion {
			bi, ok := d.Init.(*frontend.BraceInit)
			if !ok {
				return fmt.Errorf("static local aggregate %q initializer must use braces in M1", d.Name)
			}
			raw, relocs, err := fg.cg.constAggregateInit(d.Typ, bi)
			if err != nil {
				return fmt.Errorf("static local %q initializer: %w", d.Name, err)
			}
			g.InitBytes = raw
			g.InitPtrs = relocs
		} else if isArray {
			if sl, ok := d.Init.(*frontend.StrLit); ok {
				raw, err := fg.cg.stringArrayInitBytes(d.Typ, sl)
				if err != nil {
					return fmt.Errorf("static local %q initializer: %w", d.Name, err)
				}
				g.InitBytes = raw
			} else {
				bi, ok := d.Init.(*frontend.BraceInit)
				if !ok {
					return fmt.Errorf("static local array %q initializer is not implemented in M1", d.Name)
				}
				vals, err := fg.cg.constArrayBraceInit(d.Typ, bi)
				if err != nil {
					return fmt.Errorf("static local %q initializer: %w", d.Name, err)
				}
				if arrayInitHasValue(vals) {
					g.InitElems = vals
				}
			}
		} else {
			initExpr := d.Init
			if bi, ok := initExpr.(*frontend.BraceInit); ok {
				if len(bi.Elems) != 1 || bi.Elems[0].Desig != "" || bi.Elems[0].DesigIdx >= 0 {
					return fmt.Errorf("invalid braced initializer for static local %q", d.Name)
				}
				initExpr = bi.Elems[0].E
			}
			v, err := fg.cg.constInit(initExpr, ct)
			if err != nil {
				return fmt.Errorf("static local %q initializer: %w", d.Name, err)
			}
			g.Init = v
		}
	}
	addr := fg.b.GlobalAddr(g)
	fg.bindVar(d.Name, &coreVar{typ: d.Typ, ct: ct, addr: addr, isArray: isArray})
	return nil
}

func (fg *funcGen) emitReturn(x *frontend.ReturnStmt) error {
	ret := fg.fd.Ret
	if ret == nil || ret.Kind == frontend.KVoid {
		if x.E != nil {
			return fmt.Errorf("void function returns a value")
		}
		fg.b.Ret(nil)
		return nil
	}
	if x.E == nil {
		return fmt.Errorf("non-void function returns no value")
	}
	if frontend.IsBig(ret) {
		rt, err := fg.cg.convertType(ret)
		if err != nil {
			return err
		}
		src, st, err := fg.evalExpr(x.E)
		if err != nil {
			return err
		}
		d := decayType(st)
		if !frontend.IsBig(d) && (d == nil || (d.Kind != frontend.KInt && d.Kind != frontend.KBool)) {
			return fmt.Errorf("returning %s from a _BitInt function is not implemented", typeName(st))
		}
		if fg.sret == nil {
			return fmt.Errorf("missing sret pointer for _BitInt return")
		}
		if fg.sret.Type == nil || !fg.sret.Type.IsPtr() || fg.sret.Type.Elem == nil || !fg.sret.Type.Elem.Equal(rt) {
			return fmt.Errorf("_BitInt sret pointer has unexpected type %s", fg.sret.Type)
		}
		if err := fg.bigCopyConverted(fg.sret, src, d, ret); err != nil {
			return err
		}
		fg.b.Ret(nil)
		return nil
	}
	if ret.Kind == frontend.KStruct || ret.Kind == frontend.KUnion {
		rt, err := fg.cg.convertType(ret)
		if err != nil {
			return err
		}
		src, st, err := fg.evalExpr(x.E)
		if err != nil {
			return err
		}
		if st == nil || (st.Kind != frontend.KStruct && st.Kind != frontend.KUnion) {
			return fmt.Errorf("aggregate return expression has non-aggregate type")
		}
		sct, err := fg.cg.convertType(st)
		if err != nil {
			return err
		}
		if !rt.Equal(sct) {
			return fmt.Errorf("returning incompatible aggregate type")
		}
		if fg.sret != nil {
			if err := fg.emitAggregateCopy(fg.sret, src, rt); err != nil {
				return err
			}
			fg.b.Ret(nil)
			return nil
		}
		// Small Win64 variadic aggregate return: load the raw object bytes
		// into the integer return register.
		raw, small, err := fg.cg.dllRawAggType(rt)
		if err != nil {
			return err
		}
		if !small {
			return fmt.Errorf("internal: missing sret pointer for aggregate return")
		}
		if src == nil || src.Type == nil || !src.Type.IsPtr() || src.Type.Elem == nil || !src.Type.Elem.Equal(rt) {
			return fmt.Errorf("aggregate return expression has unexpected type")
		}
		ptr := fg.b.BitCast(src, core.PtrTo(raw))
		rawVal := fg.b.Load(ptr, 0, false)
		if rawVal == nil {
			return fg.b.Err()
		}
		fg.b.Ret(rawVal)
		return nil
	}
	v, vt, err := fg.evalExpr(x.E)
	if err != nil {
		return err
	}
	rt, err := fg.cg.convertType(ret)
	if err != nil {
		return err
	}
	v, err = fg.convertForType(v, vt, rt)
	if err != nil {
		return err
	}
	fg.b.Ret(v)
	return nil
}

func (fg *funcGen) emitIf(x *frontend.IfStmt) error {
	cb, err := fg.evalTruth(x.Cond)
	if err != nil {
		return err
	}
	thenBlk := fg.newBlock("if_then")
	elseBlk := fg.newBlock("if_else")
	fg.b.CondBr(cb, thenBlk, elseBlk)

	var merge *core.Block
	fg.useBlock(thenBlk)
	if err := fg.emitStmt(x.Then); err != nil {
		return err
	}
	if !fg.terminated() {
		merge = fg.newBlock("if_merge")
		fg.b.SetBlock(fg.cur)
		fg.b.Br(merge)
	}
	fg.useBlock(elseBlk)
	if x.Else != nil {
		if err := fg.emitStmt(x.Else); err != nil {
			return err
		}
	}
	if !fg.terminated() {
		if merge == nil {
			merge = fg.newBlock("if_merge")
		}
		fg.b.SetBlock(fg.cur)
		fg.b.Br(merge)
	}
	if merge != nil {
		fg.useBlock(merge)
	} else {
		fg.cur = nil
	}
	return nil
}

func (fg *funcGen) emitWhile(x *frontend.WhileStmt) error {
	condBlk := fg.newBlock("while_cond")
	bodyBlk := fg.newBlock("while_body")
	exitBlk := fg.newBlock("while_exit")
	fg.b.Br(condBlk)

	fg.useBlock(condBlk)
	cb, err := fg.evalTruth(x.Cond)
	if err != nil {
		return err
	}
	fg.b.CondBr(cb, bodyBlk, exitBlk)

	fg.loops = append(fg.loops, coreLoop{breakBlk: exitBlk, contBlk: condBlk, vlaMark: len(fg.vla)})
	fg.useBlock(bodyBlk)
	if err := fg.emitStmt(x.Body); err != nil {
		fg.loops = fg.loops[:len(fg.loops)-1]
		return err
	}
	if !fg.terminated() {
		fg.b.SetBlock(fg.cur)
		fg.b.Br(condBlk)
	}
	fg.loops = fg.loops[:len(fg.loops)-1]
	fg.useBlock(exitBlk)
	return nil
}

func (fg *funcGen) emitFor(x *frontend.ForStmt) error {
	fg.pushScope()
	defer fg.popScope()
	if x.Init != nil {
		if err := fg.emitStmt(x.Init); err != nil {
			return err
		}
	}
	condBlk := fg.newBlock("for_cond")
	bodyBlk := fg.newBlock("for_body")
	postBlk := fg.newBlock("for_post")
	exitBlk := fg.newBlock("for_exit")
	if !fg.terminated() {
		fg.b.SetBlock(fg.cur)
		fg.b.Br(condBlk)
	} else {
		fg.cur = condBlk
		fg.b.SetBlock(condBlk)
	}

	fg.useBlock(condBlk)
	if x.Cond != nil {
		cb, err := fg.evalTruth(x.Cond)
		if err != nil {
			return err
		}
		fg.b.CondBr(cb, bodyBlk, exitBlk)
	} else {
		fg.b.Br(bodyBlk)
	}

	fg.loops = append(fg.loops, coreLoop{breakBlk: exitBlk, contBlk: postBlk, vlaMark: len(fg.vla)})
	fg.useBlock(bodyBlk)
	if err := fg.emitStmt(x.Body); err != nil {
		fg.loops = fg.loops[:len(fg.loops)-1]
		return err
	}
	if !fg.terminated() {
		fg.b.SetBlock(fg.cur)
		fg.b.Br(postBlk)
	}
	fg.loops = fg.loops[:len(fg.loops)-1]

	fg.useBlock(postBlk)
	if x.Post != nil {
		if _, _, err := fg.evalExpr(x.Post); err != nil {
			return err
		}
	}
	fg.b.Br(condBlk)
	fg.useBlock(exitBlk)
	return nil
}

func (fg *funcGen) continueTarget() *core.Block {
	for i := len(fg.loops) - 1; i >= 0; i-- {
		if fg.loops[i].contBlk != nil {
			return fg.loops[i].contBlk
		}
	}
	return nil
}

// switchCaseConst truncates/sign-extends a C case constant to the core switch
// operand type, matching the canonical integer representation used by the IR
// and x64 backend.
func switchCaseConst(val int, t *core.Type) int64 {
	v := int64(val)
	if t == nil || !t.IsInt() || t.Bits <= 0 || t.Bits >= 64 {
		return v
	}
	mask := uint64(1)<<uint(t.Bits) - 1
	u := uint64(v) & mask
	if t.Signed && u&(uint64(1)<<uint(t.Bits-1)) != 0 {
		u |= ^mask
	}
	return int64(u)
}

// emitSwitch lowers a C switch to a core OpSwitch dispatch plus one block per
// case/default label in source order. Blocks fall through to the next label
// block (preserving C semantics), `break` targets the exit block, and
// `continue` still targets the nearest enclosing loop.
func (fg *funcGen) emitSwitch(x *frontend.SwitchStmt) error {
	if x == nil || x.Body == nil {
		return nil
	}
	if st, terr := fg.typeOf(x.Src); terr == nil && frontend.IsBig(decayType(st)) {
		return fmt.Errorf("switch on _BitInt is not implemented")
	}
	swVal, _, err := fg.evalExpr(x.Src)
	if err != nil {
		return err
	}
	if swVal == nil || swVal.Type == nil || !swVal.Type.IsInt() {
		if swVal != nil && swVal.Type != nil && swVal.Type.IsPtr() {
			return fmt.Errorf("pointer switch quantity is not implemented in core IR M1")
		}
		return fmt.Errorf("switch quantity has unsupported type")
	}
	// C integer promotions: bool/char/short become int (i32).
	if swVal.Type.Bits < 32 {
		if swVal.Type.Signed {
			swVal = fg.b.SExt(swVal, core.I32)
		} else {
			swVal = fg.b.ZExt(swVal, core.I32)
		}
	}
	swType := swVal.Type

	type switchGroup struct {
		block     *core.Block
		val       int64
		isDefault bool
		stmts     []frontend.Stmt
	}
	var groups []switchGroup
	for _, st := range x.Body.Stmts {
		switch cs := st.(type) {
		case *frontend.CaseStmt:
			groups = append(groups, switchGroup{val: switchCaseConst(cs.Val, swType)})
		case *frontend.DefaultStmt:
			groups = append(groups, switchGroup{isDefault: true})
		default:
			// Statements before the first label are unreachable in C.
			if len(groups) == 0 {
				continue
			}
			groups[len(groups)-1].stmts = append(groups[len(groups)-1].stmts, st)
		}
	}
	defaultIdx := -1
	seenVals := map[int64]bool{}
	for i := range groups {
		if groups[i].isDefault {
			if defaultIdx >= 0 {
				return fmt.Errorf("multiple default labels in switch")
			}
			defaultIdx = i
			groups[i].block = fg.newBlock("switch_default")
			continue
		}
		if seenVals[groups[i].val] {
			return fmt.Errorf("duplicate case value %d after conversion to %s", groups[i].val, swType)
		}
		seenVals[groups[i].val] = true
		groups[i].block = fg.newBlock("switch_case")
	}
	exitBlk := fg.newBlock("switch_exit")

	defaultBlk := exitBlk
	if defaultIdx >= 0 {
		defaultBlk = groups[defaultIdx].block
	}
	var cases []core.SwitchCase
	for i := range groups {
		if groups[i].isDefault {
			continue
		}
		cases = append(cases, core.SwitchCase{Value: groups[i].val, Dest: groups[i].block})
	}
	fg.b.SetBlock(fg.cur)
	fg.b.Switch(swVal, defaultBlk, cases...)

	// The switch body is its own block scope. `break` targets the switch
	// exit; `continue` skips the switch frame and finds the enclosing loop.
	fg.pushScope()
	defer fg.popScope()
	fg.loops = append(fg.loops, coreLoop{breakBlk: exitBlk, contBlk: fg.continueTarget(), vlaMark: len(fg.vla)})
	for i := range groups {
		fg.useBlock(groups[i].block)
		if err := fg.emitBlockStmts(groups[i].stmts, false); err != nil {
			fg.loops = fg.loops[:len(fg.loops)-1]
			return err
		}
		if !fg.terminated() {
			next := exitBlk
			if i+1 < len(groups) {
				next = groups[i+1].block
			}
			fg.b.SetBlock(fg.cur)
			fg.b.Br(next)
		}
	}
	fg.loops = fg.loops[:len(fg.loops)-1]

	// Drop the exit block when every case/default path terminates and nothing
	// breaks to it; the verifier rejects unreachable blocks.
	exitReachable := false
	for _, b := range fg.fn.Blocks {
		if len(b.Instrs) == 0 {
			continue
		}
		for _, s := range b.Instrs[len(b.Instrs)-1].Successors() {
			if s == exitBlk {
				exitReachable = true
				break
			}
		}
		if exitReachable {
			break
		}
	}
	if exitReachable {
		fg.useBlock(exitBlk)
	} else {
		fg.dropBlock(exitBlk)
		fg.cur = nil
	}
	return nil
}

func (fg *funcGen) dropBlock(blk *core.Block) {
	for i, b := range fg.fn.Blocks {
		if b == blk {
			fg.fn.Blocks = append(fg.fn.Blocks[:i], fg.fn.Blocks[i+1:]...)
			break
		}
	}
	for i, b := range fg.fn.Blocks {
		b.Index = i
	}
}

func (fg *funcGen) emitDoWhile(x *frontend.DoWhileStmt) error {
	bodyBlk := fg.newBlock("do_body")
	condBlk := fg.newBlock("do_cond")
	exitBlk := fg.newBlock("do_exit")
	fg.b.Br(bodyBlk)

	fg.loops = append(fg.loops, coreLoop{breakBlk: exitBlk, contBlk: condBlk, vlaMark: len(fg.vla)})
	fg.useBlock(bodyBlk)
	if err := fg.emitStmt(x.Body); err != nil {
		fg.loops = fg.loops[:len(fg.loops)-1]
		return err
	}
	if !fg.terminated() {
		fg.b.SetBlock(fg.cur)
		fg.b.Br(condBlk)
	}
	fg.loops = fg.loops[:len(fg.loops)-1]

	fg.useBlock(condBlk)
	cb, err := fg.evalTruth(x.Cond)
	if err != nil {
		return err
	}
	fg.b.CondBr(cb, bodyBlk, exitBlk)
	fg.useBlock(exitBlk)
	return nil
}
