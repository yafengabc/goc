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
			return fmt.Errorf("break outside loop")
		}
		fg.b.Br(fg.loops[len(fg.loops)-1].breakBlk)
		return nil
	case *frontend.ContinueStmt:
		if len(fg.loops) == 0 {
			return fmt.Errorf("continue outside loop")
		}
		fg.b.Br(fg.loops[len(fg.loops)-1].contBlk)
		return nil
	case *frontend.SwitchStmt, *frontend.CaseStmt, *frontend.DefaultStmt:
		return fmt.Errorf("switch lowering is not implemented in M1")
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
	if d.Storage == "static" {
		return fmt.Errorf("static local %q is not implemented in M1", d.Name)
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
