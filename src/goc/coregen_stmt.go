package compiler

import (
	"fmt"

	"goc/core"
	"goc/frontend"
)

func (fg *funcGen) emitBlockStmts(stmts []frontend.Stmt, newScope bool) error {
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
	return nil
}

func (fg *funcGen) emitStmt(st frontend.Stmt) error {
	if st == nil {
		return nil
	}
	if fg.terminated() {
		// No labels/goto are supported in M1, so code after a terminator in a
		// block is unreachable and can be skipped without creating dead blocks.
		return nil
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
		fg.b.Br(fg.loops[len(fg.loops)-1].breakBlk)
		return nil
	case *frontend.ContinueStmt:
		target := fg.continueTarget()
		if target == nil {
			return fmt.Errorf("continue outside loop")
		}
		fg.b.Br(target)
		return nil
	case *frontend.SwitchStmt:
		return fg.emitSwitch(x)
	case *frontend.CaseStmt, *frontend.DefaultStmt:
		return fmt.Errorf("case/default label outside switch")
	case *frontend.GotoStmt, *frontend.LabelStmt:
		return fmt.Errorf("goto/label lowering is not implemented in M1")
	case *frontend.AsmStmt:
		return fmt.Errorf("inline assembly is not implemented in the core IR")
	}
	return fmt.Errorf("unsupported statement %T", st)
}

func (fg *funcGen) emitLocalDecl(d *frontend.DeclStmt) error {
	if d == nil {
		return nil
	}
	if d.Storage == "extern" {
		return nil // refers to a file-scope object; no local storage
	}
	// C99 implicitly injects `static const char __func__[]` at the start of
	// every function body. M1 has no string-literal support, so skip the
	// implicit declaration unless a program actually references it (then the
	// identifier lookup reports it clearly).
	if d.Name == "__func__" && d.Storage == "static" {
		return nil
	}
	if old := fg.lookupVar(d.Name); old != nil {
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
	addr := fg.b.Alloca(ct, 0)
	v := &coreVar{typ: d.Typ, ct: ct, addr: addr, isArray: d.Typ.Kind == frontend.KArr}
	fg.bindVar(d.Name, v)
	if d.Init == nil {
		return nil
	}
	if v.isArray {
		return fmt.Errorf("local array initializer for %s is not implemented in M1", d.Name)
	}
	if _, braced := d.Init.(*frontend.BraceInit); braced {
		return fmt.Errorf("brace initializer for local %s is not implemented in M1", d.Name)
	}
	iv, it, err := fg.evalExpr(d.Init)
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

// emitStaticLocal lowers a function-local static variable to a module-level
// core Global. Static storage has static lifetime, so the initializer is folded
// at compile time; zero-initialized objects (including arrays) need no Init.
func (fg *funcGen) emitStaticLocal(d *frontend.DeclStmt, ct *core.Type) error {
	isArray := d.Typ.Kind == frontend.KArr
	g := fg.cg.newStaticGlobal(d.Name, ct)
	if d.Init != nil {
		if isArray {
			// An empty brace initializer is still a zero initializer. Non-empty
			// aggregate initializers remain unsupported in M1.
			if bi, ok := d.Init.(*frontend.BraceInit); !ok || len(bi.Elems) != 0 {
				return fmt.Errorf("static local array %q initializer is not implemented in M1", d.Name)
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
	cond, _, err := fg.evalExpr(x.Cond)
	if err != nil {
		return err
	}
	cb, err := fg.toBool(cond)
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
	cv, _, err := fg.evalExpr(x.Cond)
	if err != nil {
		return err
	}
	cb, err := fg.toBool(cv)
	if err != nil {
		return err
	}
	fg.b.CondBr(cb, bodyBlk, exitBlk)

	fg.loops = append(fg.loops, coreLoop{breakBlk: exitBlk, contBlk: condBlk})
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
		cv, _, err := fg.evalExpr(x.Cond)
		if err != nil {
			return err
		}
		cb, err := fg.toBool(cv)
		if err != nil {
			return err
		}
		fg.b.CondBr(cb, bodyBlk, exitBlk)
	} else {
		fg.b.Br(bodyBlk)
	}

	fg.loops = append(fg.loops, coreLoop{breakBlk: exitBlk, contBlk: postBlk})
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
	fg.loops = append(fg.loops, coreLoop{breakBlk: exitBlk, contBlk: fg.continueTarget()})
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

	fg.loops = append(fg.loops, coreLoop{breakBlk: exitBlk, contBlk: condBlk})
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
	cv, _, err := fg.evalExpr(x.Cond)
	if err != nil {
		return err
	}
	cb, err := fg.toBool(cv)
	if err != nil {
		return err
	}
	fg.b.CondBr(cb, bodyBlk, exitBlk)
	fg.useBlock(exitBlk)
	return nil
}
