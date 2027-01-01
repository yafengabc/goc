package compiler

import (
	"fmt"
	"sort"
	"strings"

	"goc/common"
	"goc/frontend"
)

// collectCoreVarNames returns every user-visible variable name (globals,
// parameters and locals). It is used as a conservative shadow test for the
// shared printf-call specialisation, matching the old backend's rule that a
// variable of the target name disables the rewrite.
func collectCoreVarNames(prog *frontend.Program) map[string]bool {
	names := map[string]bool{}
	var walk func(frontend.Stmt)
	walk = func(s frontend.Stmt) {
		switch n := s.(type) {
		case nil:
			return
		case *frontend.Block:
			for _, st := range n.Stmts {
				walk(st)
			}
		case *frontend.DeclList:
			for _, d := range n.Decls {
				walk(d)
			}
		case *frontend.DeclStmt:
			if n != nil && n.Name != "" {
				names[n.Name] = true
			}
		case *frontend.IfStmt:
			walk(n.Then)
			walk(n.Else)
		case *frontend.WhileStmt:
			walk(n.Body)
		case *frontend.ForStmt:
			walk(n.Init)
			walk(n.Body)
		case *frontend.DoWhileStmt:
			walk(n.Body)
		case *frontend.SwitchStmt:
			walk(n.Body)
		case *frontend.LabelStmt:
			walk(n.Stmt)
		}
	}
	for _, g := range prog.Globals {
		if g != nil && g.Name != "" {
			names[g.Name] = true
		}
	}
	for _, f := range prog.Funcs {
		if f == nil {
			continue
		}
		for _, p := range f.Params {
			names[p] = true
		}
		walk(f.Body)
	}
	return names
}

// attachCoreLibrary merges the goclib C library functions, global objects and
// prototypes reachable from prog into a shallow copy of prog. The old native
// backend pulls library functions on demand while generating calls; the core
// front end is whole-module, so discover the same reachable subset up front by
// walking the AST. Only needed library definitions enter the core module, so
// unsupported constructs in unrelated goclib files do not block a program.
func attachCoreLibrary(prog *frontend.Program, linux bool) (*frontend.Program, error) {
	merged, _, err := attachCoreLibrarySyms(prog, linux)
	return merged, err
}

// CoreLibrarySymbols reports the goclib function/global symbols that
// attachCoreLibrary would define for prog, for COFF library-symbol metadata.
func CoreLibrarySymbols(prog *frontend.Program, linux bool) (map[string]bool, error) {
	_, syms, err := attachCoreLibrarySyms(prog, linux)
	return syms, err
}

func attachCoreLibrarySyms(prog *frontend.Program, linux bool) (*frontend.Program, map[string]bool, error) {
	if prog == nil {
		return nil, nil, fmt.Errorf("nil program")
	}
	common.Ensure()
	if common.Err != nil {
		return nil, nil, fmt.Errorf("goclib: %w", common.Err)
	}
	lib := common.Store(linux)
	if lib == nil {
		return prog, nil, nil
	}

	userFuncs := map[string]bool{}
	for _, f := range prog.Funcs {
		if f != nil {
			userFuncs[f.Name] = true
		}
	}
	userGlobals := map[string]bool{}
	for _, g := range prog.Globals {
		if g != nil {
			userGlobals[g.Name] = true
		}
	}
	userVarNames := collectCoreVarNames(prog)
	libGlobals := map[string]*frontend.DeclStmt{}
	for _, g := range lib.Globals {
		if g == nil || g.Storage == "extern" || userGlobals[g.Name] {
			continue
		}
		if _, exists := libGlobals[g.Name]; !exists {
			libGlobals[g.Name] = g
		}
	}

	wantFuncs := map[string]bool{}
	wantGlobals := map[string]bool{}
	needVLA := false
	needBitInt := false
	var typeHasBig func(*frontend.Type) bool
	typeHasBig = func(root *frontend.Type) bool {
		// Struct/union types can refer back to themselves through pointer
		// members (linked lists, trees); track the current DFS path so type
		// scanning terminates instead of recursing forever.
		seen := map[*frontend.Type]bool{}
		var has func(*frontend.Type) bool
		has = func(t *frontend.Type) bool {
			if t == nil || seen[t] {
				return false
			}
			seen[t] = true
			switch t.Kind {
			case frontend.KBitInt:
				return true
			case frontend.KArr, frontend.KPtr:
				return has(t.Elem)
			case frontend.KStruct, frontend.KUnion:
				for _, m := range t.Members {
					if m != nil && has(m.Type) {
						return true
					}
				}
			case frontend.KFunc:
				if has(t.Ret) {
					return true
				}
				for _, pt := range t.Params {
					if has(pt) {
						return true
					}
				}
			}
			return false
		}
		return has(root)
	}
	for _, f := range prog.Funcs {
		if f == nil {
			continue
		}
		if typeHasBig(f.Ret) {
			needBitInt = true
		}
		for _, pt := range f.ParamTypes {
			if typeHasBig(pt) {
				needBitInt = true
			}
		}
	}
	for _, g := range prog.Globals {
		if g != nil && typeHasBig(g.Typ) {
			needBitInt = true
		}
	}
	var scanExpr func(frontend.Expr)
	var scanStmt func(frontend.Stmt)
	noteName := func(name string) {
		if name == "" {
			return
		}
		if _, ok := lib.Funcs[name]; ok && !userFuncs[name] {
			wantFuncs[name] = true
		}
		if _, ok := libGlobals[name]; ok {
			wantGlobals[name] = true
		}
	}
	scanExpr = func(e frontend.Expr) {
		switch n := e.(type) {
		case nil:
			return
		case *frontend.Ident:
			noteName(n.Name)
		case *frontend.NumLit:
			if n.BigWords != nil {
				needBitInt = true
			}
		case *frontend.Unary:
			scanExpr(n.E)
		case *frontend.Binary:
			scanExpr(n.L)
			scanExpr(n.R)
		case *frontend.Call:
			if (n.Name == "printf" || n.Name == "fprintf") && !userFuncs[n.Name] {
				repl := common.SpecializePrintfCall(n, common.PrintfQueries{
					UserDefines:   func(name string) bool { return userFuncs[name] },
					ShadowedByVar: func(name string) bool { return userVarNames[name] },
				})
				if repl != nil {
					scanExpr(repl)
					return
				}
			}
			noteName(n.Name)
			for _, a := range n.Args {
				scanExpr(a)
			}
		case *frontend.IndirectCall:
			if n.UFCS != nil {
				scanExpr(n.UFCS)
			} else {
				scanExpr(n.Fn)
				for _, a := range n.Args {
					scanExpr(a)
				}
			}
		case *frontend.Index:
			scanExpr(n.Base)
			scanExpr(n.Idx)
		case *frontend.CondExpr:
			scanExpr(n.Cond)
			scanExpr(n.Then)
			scanExpr(n.Else)
		case *frontend.CommaExpr:
			scanExpr(n.Left)
			scanExpr(n.Right)
		case *frontend.CastExpr:
			scanExpr(n.E)
		case *frontend.IncDecExpr:
			scanExpr(n.E)
		case *frontend.MemberExpr:
			scanExpr(n.Base)
		case *frontend.SizeofExpr:
			if n.E != nil {
				scanExpr(n.E)
			}
		case *frontend.AssignExpr:
			scanExpr(n.Lhs)
			scanExpr(n.Rhs)
		case *frontend.VaArgExpr:
			scanExpr(n.Ap)
		case *frontend.GenericExpr:
			if n.Chosen != nil {
				scanExpr(n.Chosen)
			}
		case *frontend.BraceInit:
			for _, el := range n.Elems {
				scanExpr(el.E)
			}
		case *frontend.CompoundLit:
			if n.Init != nil {
				scanExpr(n.Init)
			}
		}
	}
	scanStmt = func(s frontend.Stmt) {
		switch n := s.(type) {
		case nil:
			return
		case *frontend.Block:
			for _, st := range n.Stmts {
				scanStmt(st)
			}
		case *frontend.DeclList:
			for _, d := range n.Decls {
				scanStmt(d)
			}
		case *frontend.DeclStmt:
			if n.Typ != nil && n.Typ.HasVLA() {
				needVLA = true
			}
			if typeHasBig(n.Typ) {
				needBitInt = true
			}
			scanExpr(n.Init)
		case *frontend.AssignStmt:
			scanExpr(n.Lhs)
			scanExpr(n.Rhs)
		case *frontend.ExprStmt:
			scanExpr(n.E)
		case *frontend.ReturnStmt:
			scanExpr(n.E)
		case *frontend.IfStmt:
			scanExpr(n.Cond)
			scanStmt(n.Then)
			scanStmt(n.Else)
		case *frontend.WhileStmt:
			scanExpr(n.Cond)
			scanStmt(n.Body)
		case *frontend.ForStmt:
			scanStmt(n.Init)
			scanExpr(n.Cond)
			scanExpr(n.Post)
			scanStmt(n.Body)
		case *frontend.DoWhileStmt:
			scanStmt(n.Body)
			scanExpr(n.Cond)
		case *frontend.SwitchStmt:
			scanExpr(n.Src)
			scanStmt(n.Body)
		case *frontend.LabelStmt:
			scanStmt(n.Stmt)
		case *frontend.AsmStmt:
			for _, name := range asmReferencedIdents(n.Text) {
				noteName(name)
			}
		}
	}

	// Seed reachability from the user translation unit.
	for _, f := range prog.Funcs {
		if f != nil && f.Body != nil {
			scanStmt(f.Body)
		}
	}
	for _, g := range prog.Globals {
		if g != nil {
			scanExpr(g.Init)
		}
	}
	if needVLA {
		for _, name := range []string{"malloc", "free"} {
			if fd := lib.Funcs[name]; fd != nil && fd.Body != nil && !userFuncs[name] {
				wantFuncs[name] = true
			}
		}
	}
	if needBitInt {
		for _, name := range lib.Order {
			if strings.HasPrefix(name, "__goclib_bi_") {
				if fd := lib.Funcs[name]; fd != nil && fd.Body != nil && !userFuncs[name] {
					wantFuncs[name] = true
				}
			}
		}
	}
	// Transitive closure through the needed library functions and globals.
	for {
		changed := false
		// The core x64 entry stub terminates through goclib's exit() when the
		// program can observe exit-time effects (atexit handlers or buffered
		// FILE streams). Pull it into the closure in that case.
		if !wantFuncs["exit"] {
			if wantFuncs["atexit"] || wantFuncs["exit"] ||
				wantGlobals["stdout"] || wantGlobals["stderr"] {
				if fd := lib.Funcs["exit"]; fd != nil && fd.Body != nil && !userFuncs["exit"] {
					wantFuncs["exit"] = true
					changed = true
				}
			}
		}
		fnNames := make([]string, 0, len(wantFuncs))
		for name := range wantFuncs {
			fnNames = append(fnNames, name)
		}
		sort.Strings(fnNames)
		for _, name := range fnNames {
			fd := lib.Funcs[name]
			if fd == nil || fd.Body == nil {
				continue
			}
			beforeF, beforeG := len(wantFuncs), len(wantGlobals)
			scanStmt(fd.Body)
			if len(wantFuncs) != beforeF || len(wantGlobals) != beforeG {
				changed = true
			}
		}
		globNames := make([]string, 0, len(wantGlobals))
		for name := range wantGlobals {
			globNames = append(globNames, name)
		}
		sort.Strings(globNames)
		for _, name := range globNames {
			g := libGlobals[name]
			if g == nil {
				continue
			}
			beforeF, beforeG := len(wantFuncs), len(wantGlobals)
			scanExpr(g.Init)
			if len(wantFuncs) != beforeF || len(wantGlobals) != beforeG {
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	out := *prog
	out.Funcs = append([]*frontend.FuncDecl(nil), prog.Funcs...)
	out.Globals = append([]*frontend.DeclStmt(nil), prog.Globals...)
	fnNames := make([]string, 0, len(wantFuncs))
	for name := range wantFuncs {
		fnNames = append(fnNames, name)
	}
	sort.Strings(fnNames)
	for _, name := range fnNames {
		if fd := lib.Funcs[name]; fd != nil && fd.Body != nil {
			out.Funcs = append(out.Funcs, fd)
		}
	}
	globNames := make([]string, 0, len(wantGlobals))
	for name := range wantGlobals {
		globNames = append(globNames, name)
	}
	sort.Strings(globNames)
	for _, name := range globNames {
		if g := libGlobals[name]; g != nil {
			out.Globals = append(out.Globals, g)
		}
	}

	// Merge prototypes: library prototypes supply goclib declarations and the
	// DLL names of Win32 imports; user prototypes win only when they add
	// information (or the library has no prototype of that name).
	protoMap := map[string]*frontend.FuncDecl{}
	var protoOrder []string
	addProto := func(p *frontend.FuncDecl, user bool) {
		if p == nil || p.Name == "" {
			return
		}
		old, exists := protoMap[p.Name]
		if !exists {
			protoMap[p.Name] = p
			protoOrder = append(protoOrder, p.Name)
			return
		}
		if p.DLL != "" || old.DLL == "" || (!user && old.DLL == "") {
			protoMap[p.Name] = p
		}
	}
	for _, p := range lib.Protos {
		addProto(p, false)
	}
	for _, p := range prog.Prototypes {
		addProto(p, true)
	}
	out.Prototypes = make([]*frontend.FuncDecl, 0, len(protoOrder))
	for _, name := range protoOrder {
		out.Prototypes = append(out.Prototypes, protoMap[name])
	}
	libSyms := map[string]bool{}
	for name := range wantFuncs {
		if _, ok := lib.Funcs[name]; ok && !userFuncs[name] {
			libSyms[name] = true
		}
	}
	for name := range wantGlobals {
		libSyms["G_"+asmIdent(name)] = true
	}
	return &out, libSyms, nil
}
