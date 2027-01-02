package compiler

import (
	"fmt"
	"math"
	"strings"

	"goc/core"
	"goc/frontend"
)

// CoreGen lowers the goc frontend AST to the new typed SSA core IR. M1 covers
// the integer/pointer subset: locals, arrays, globals, arithmetic, comparisons,
// casts, assignments, control flow, direct/extern calls and returns. Floats,
// structs/unions, varargs, inline asm and goto are reported as unsupported
// rather than miscompiled.

type coreVar struct {
	typ     *frontend.Type
	ct      *core.Type
	addr    *core.Value
	isArray bool
}

type coreLoop struct {
	breakBlk *core.Block
	contBlk  *core.Block
	vlaMark  int
}

type vlaCleanup struct {
	slot *core.Value
	typ  *frontend.Type
}

type coreGen struct {
	prog          *frontend.Program
	mod           *core.Module
	ti            *core.TargetInfo
	funcs         map[string]*core.Function
	protos        map[string]*frontend.FuncDecl
	globals       map[string]*core.Global
	globalTyp     map[string]*frontend.Type
	staticSeq     int
	stringSeq     int
	stringLits    map[string]*core.Global
	unitPrefix    string
	linux         bool
	dllWrappers   map[*core.Function]*core.Function
	dllWrapperSeq int
	userFuncs     map[string]bool
	userVarNames  map[string]bool
	aggCopyFn     *core.Function
}

type funcGen struct {
	cg          *coreGen
	fn          *core.Function
	fd          *frontend.FuncDecl
	b           *core.Builder
	cur         *core.Block
	scopes      []map[string]*coreVar
	loops       []coreLoop
	blockCounts map[string]int
	sret        *core.Value
	labels      map[string]*core.Block
	vla         []vlaCleanup
}

// GenCoreModule lowers a checked frontend.Program to a core module.
func GenCoreModule(prog *frontend.Program, linux bool) (*core.Module, error) {
	return GenCoreModuleUnit(prog, linux, "")
}

// GenCoreModuleUnit is GenCoreModule with a translation-unit label used to
// give file-local/static symbols link-unique names when objects from several
// units are linked together. An empty unit keeps source-level names.
func GenCoreModuleUnit(prog *frontend.Program, linux bool, unit string) (*core.Module, error) {
	return genCoreModuleUnit(prog, linux, unit, false)
}

// GenCoreModuleUnitWithLibrary is GenCoreModuleUnit plus the reachable subset
// of the goclib C library (used by the -core-x64 driver).
func GenCoreModuleUnitWithLibrary(prog *frontend.Program, linux bool, unit string) (*core.Module, error) {
	return genCoreModuleUnit(prog, linux, unit, true)
}

func genCoreModuleUnit(prog *frontend.Program, linux bool, unit string, withLibrary bool) (*core.Module, error) {
	ti := core.X86_64Windows()
	if linux {
		ti = core.X86_64Linux()
	}
	return genCoreModuleUnitTarget(prog, linux, unit, withLibrary, ti)
}

// GenCoreModuleTarget lowers a program for an explicit target triple (used by
// MachineIR targets such as rv32 that are not the x64 default).
func GenCoreModuleTarget(prog *frontend.Program, ti *core.TargetInfo, unit string) (*core.Module, error) {
	if ti == nil {
		return nil, fmt.Errorf("nil target")
	}
	return genCoreModuleUnitTarget(prog, false, unit, false, ti)
}

func genCoreModuleUnitTarget(prog *frontend.Program, linux bool, unit string, withLibrary bool, ti *core.TargetInfo) (*core.Module, error) {
	if prog == nil {
		return nil, fmt.Errorf("nil program")
	}
	userFuncs := map[string]bool{}
	for _, f := range prog.Funcs {
		if f != nil {
			userFuncs[f.Name] = true
		}
	}
	userVarNames := collectCoreVarNames(prog)
	if withLibrary {
		merged, err := attachCoreLibrary(prog, linux)
		if err != nil {
			return nil, err
		}
		prog = merged
	}
	if ti == nil {
		ti = core.X86_64Windows()
		if linux {
			ti = core.X86_64Linux()
		}
	}
	unitPrefix := ""
	if unit != "" {
		unitPrefix = asmIdent(unit)
	}
	cg := &coreGen{
		prog:         prog,
		mod:          core.NewModule("goc", ti),
		ti:           ti,
		funcs:        map[string]*core.Function{},
		protos:       map[string]*frontend.FuncDecl{},
		globals:      map[string]*core.Global{},
		globalTyp:    map[string]*frontend.Type{},
		stringLits:   map[string]*core.Global{},
		unitPrefix:   unitPrefix,
		linux:        linux,
		dllWrappers:  map[*core.Function]*core.Function{},
		userFuncs:    userFuncs,
		userVarNames: userVarNames,
	}
	for _, p := range prog.Prototypes {
		if p != nil && p.Name != "" {
			cg.protos[p.Name] = p
		}
	}
	// Register all defined functions first so forward/recursive calls work.
	for _, fd := range prog.Funcs {
		if fd == nil || fd.Body == nil {
			continue
		}
		if _, dup := cg.funcs[fd.Name]; dup {
			return nil, fmt.Errorf("duplicate function @%s", fd.Name)
		}
		ft, err := cg.convertFuncType(fd)
		if err != nil {
			return nil, fmt.Errorf("function @%s: %w", fd.Name, err)
		}
		linkName := fd.Name
		if fd.Storage == "static" && unitPrefix != "" {
			linkName = "__goc_static_fn_" + unitPrefix + "_" + fd.Name
		}
		paramNames := append([]string(nil), fd.Params...)
		if fd.Ret != nil && (fd.Ret.Kind == frontend.KStruct || fd.Ret.Kind == frontend.KUnion) {
			paramNames = append([]string{"__sret"}, paramNames...)
		}
		cf, err := cg.mod.NewFunction(linkName, ft, paramNames)
		if err != nil {
			return nil, err
		}
		if fd.Storage == "static" {
			cf.Internal = true
		}
		cf.Line = fd.Line
		cg.funcs[fd.Name] = cf
	}
	// Globals. An extern declaration that has a sibling definition in the
	// same program is represented by that definition; an unresolved extern
	// becomes a declaration-only module global that the x64 emitter references
	// as an external symbol (resolved by gocld when object files are linked).
	definedGlobals := map[string]bool{}
	for _, g := range prog.Globals {
		if g != nil && g.Storage != "extern" {
			definedGlobals[g.Name] = true
		}
	}
	for _, g := range prog.Globals {
		if g == nil {
			continue
		}
		if g.Storage == "extern" {
			if definedGlobals[g.Name] {
				continue
			}
			if _, exists := cg.globals[g.Name]; exists {
				continue // repeated extern declaration of the same object
			}
			if err := cg.addExternGlobal(g); err != nil {
				return nil, err
			}
			continue
		}
		if err := cg.addGlobal(g); err != nil {
			return nil, err
		}
	}
	// Function bodies.
	for _, fd := range prog.Funcs {
		if fd == nil || fd.Body == nil {
			continue
		}
		fg := &funcGen{
			cg:  cg,
			fn:  cg.funcs[fd.Name],
			fd:  fd,
			b:   core.NewBuilder(cg.funcs[fd.Name]),
			cur: cg.funcs[fd.Name].Entry,
		}
		fg.pushScope()
		// Hidden sret pointer for aggregate-returning functions whose core
		// signature returns void (all internal non-variadic aggregates and
		// large Win64 variadic aggregates). A small Win64 variadic aggregate
		// return uses the raw integer return register instead.
		paramOffset := 0
		cf := cg.funcs[fd.Name]
		retAgg := fd.Ret != nil && (fd.Ret.Kind == frontend.KStruct || fd.Ret.Kind == frontend.KUnion || frontend.IsBig(fd.Ret))
		hasSret := retAgg && cf.Type != nil && cf.Type.Ret != nil && cf.Type.Ret.IsVoid()
		if hasSret {
			if len(cf.Params) == 0 {
				return nil, fmt.Errorf("function @%s: missing sret parameter", fd.Name)
			}
			fg.sret = cf.Params[0]
			paramOffset = 1
		}
		// Materialize scalar parameters into stack slots (the simple,
		// address-safe lowering; mem2reg can optimize them later). Large
		// aggregate parameters arrive as pointers to caller-made copies and
		// are bound directly; small Win64 variadic aggregate parameters arrive
		// as raw integer bits and are stored into a local aggregate object.
		for i, pname := range fd.Params {
			coreIdx := i + paramOffset
			if coreIdx >= len(cf.Params) {
				break
			}
			pt := fd.ParamTypes[i]
			ct, err := cg.convertType(pt)
			if err != nil {
				return nil, fmt.Errorf("function @%s param %s: %w", fd.Name, pname, err)
			}
			if frontend.IsBig(pt) {
				cp := cf.Params[coreIdx]
				if cp.Type == nil || !cp.Type.IsPtr() || cp.Type.Elem == nil || !cp.Type.Elem.Equal(ct) {
					return nil, fmt.Errorf("function @%s param %s: unsupported _BitInt parameter carrier", fd.Name, pname)
				}
				fg.bindVar(pname, &coreVar{typ: pt, ct: ct, addr: cp})
				continue
			}
			if pt.Kind == frontend.KStruct || pt.Kind == frontend.KUnion {
				cp := cf.Params[coreIdx]
				if cp.Type != nil && cp.Type.IsPtr() && cp.Type.Elem != nil && cp.Type.Elem.Kind == core.StructKind {
					fg.bindVar(pname, &coreVar{typ: pt, ct: ct, addr: cp})
					continue
				}
				raw, small, err := cg.dllRawAggType(ct)
				if err != nil {
					return nil, fmt.Errorf("function @%s param %s: %w", fd.Name, pname, err)
				}
				if !small || cp.Type == nil || !cp.Type.Equal(raw) {
					return nil, fmt.Errorf("function @%s param %s: unsupported aggregate parameter carrier %s", fd.Name, pname, cp.Type)
				}
				addr := fg.b.Alloca(ct, 0)
				rawPtr := fg.b.BitCast(addr, core.PtrTo(raw))
				fg.b.Store(rawPtr, cp, 0, false)
				fg.bindVar(pname, &coreVar{typ: pt, ct: ct, addr: addr})
				continue
			}
			addr := fg.b.Alloca(ct, 0)
			fg.b.Store(addr, cf.Params[coreIdx], 0, false)
			fg.bindVar(pname, &coreVar{typ: pt, ct: ct, addr: addr})
		}
		if err := fg.collectLabels(fd.Body); err != nil {
			return nil, fmt.Errorf("function @%s: %w", fd.Name, err)
		}
		if err := fg.emitBlockStmts(fd.Body.Stmts, false); err != nil {
			return nil, fmt.Errorf("function @%s: %w", fd.Name, err)
		}
		// Finish the reachable fallthrough before pruning so a live block
		// missing a terminator is diagnosed, while dead blocks are discarded.
		if err := fg.finishFunction(); err != nil {
			return nil, fmt.Errorf("function @%s: %w", fd.Name, err)
		}
		fg.pruneUnreachable()
		if err := fg.b.Err(); err != nil {
			return nil, fmt.Errorf("function @%s: %w", fd.Name, err)
		}
	}
	if err := cg.mod.Verify(); err != nil {
		return nil, fmt.Errorf("core IR verification failed: %w", err)
	}
	return cg.mod, nil
}

// convertFuncSignature lowers a C function signature to the core internal ABI:
// aggregate (struct/union) and _BitInt parameters become pointers to
// caller-made copies, and an aggregate/_BitInt return becomes a hidden first
// pointer parameter (sret) with a void core return. This is applied uniformly
// to definitions, prototypes, and function-pointer types so calls remain
// type-consistent.
func (cg *coreGen) convertFuncSignature(retFT *frontend.Type, paramFT []*frontend.Type, variadic bool) (*core.Type, error) {
	if variadic {
		if frontend.IsBig(retFT) {
			return nil, fmt.Errorf("_BitInt return from a variadic function is not implemented")
		}
		for _, pt := range paramFT {
			if frontend.IsBig(pt) {
				return nil, fmt.Errorf("_BitInt parameter in a variadic function is not implemented")
			}
		}
		// Variadic functions use the Win64 aggregate/variadic lowering so
		// internal variadic function pointers and imported DLL variadic
		// functions share one ABI (no wrapper translation needed).
		return cg.convertDLLFuncSignature(retFT, paramFT, true)
	}
	ret, err := cg.convertType(retFT)
	if err != nil {
		return nil, err
	}
	var params []*core.Type
	if ret.Kind == core.StructKind || frontend.IsBig(retFT) {
		params = append(params, core.PtrTo(ret))
		ret = core.VoidType
	}
	for _, pt := range paramFT {
		ct, err := cg.convertType(pt)
		if err != nil {
			return nil, err
		}
		if ct.Kind == core.StructKind || frontend.IsBig(pt) {
			ct = core.PtrTo(ct)
		}
		params = append(params, ct)
	}
	return core.FuncOf(ret, params, variadic), nil
}

func (cg *coreGen) convertFuncType(fd *frontend.FuncDecl) (*core.Type, error) {
	if fd != nil && fd.DLL != "" && !cg.linux {
		return cg.convertDLLFuncSignature(fd.Ret, fd.ParamTypes, fd.Variadic)
	}
	return cg.convertFuncSignature(fd.Ret, fd.ParamTypes, fd.Variadic)
}

// dllRawAggType reports whether a Win64 aggregate is passed/returned in a
// single integer register (size 1, 2, 4 or 8) and returns the raw integer core
// type used to carry its bytes. Larger aggregates pass by pointer / hidden sret.
func (cg *coreGen) dllRawAggType(ct *core.Type) (*core.Type, bool, error) {
	if ct == nil || ct.Kind != core.StructKind {
		return nil, false, nil
	}
	sz, err := cg.ti.SizeOf(ct)
	if err != nil {
		return nil, false, err
	}
	switch sz {
	case 1:
		return core.U8, true, nil
	case 2:
		return core.U16, true, nil
	case 4:
		return core.U32, true, nil
	case 8:
		return core.U64, true, nil
	}
	return nil, false, nil
}

// convertDLLFuncSignature lowers an imported Windows DLL prototype to the
// real Win64 ABI: aggregates of 1/2/4/8 bytes travel/return as raw integers in
// RAX/GP slots, while larger aggregates use a caller-provided pointer (and a
// hidden first sret pointer for returns). Internal goc functions keep the
// pointer-copy internal ABI from convertFuncSignature.
func (cg *coreGen) convertDLLFuncSignature(retFT *frontend.Type, paramFT []*frontend.Type, variadic bool) (*core.Type, error) {
	ret, err := cg.convertType(retFT)
	if err != nil {
		return nil, err
	}
	var params []*core.Type
	if ret.Kind == core.StructKind {
		raw, small, err := cg.dllRawAggType(ret)
		if err != nil {
			return nil, err
		}
		if small {
			ret = raw
		} else {
			params = append(params, core.PtrTo(ret))
			ret = core.VoidType
		}
	}
	for _, pt := range paramFT {
		ct, err := cg.convertType(pt)
		if err != nil {
			return nil, err
		}
		if ct.Kind == core.StructKind {
			raw, small, err := cg.dllRawAggType(ct)
			if err != nil {
				return nil, err
			}
			if small {
				ct = raw
			} else {
				ct = core.PtrTo(ct)
			}
		}
		params = append(params, ct)
	}
	return core.FuncOf(ret, params, variadic), nil
}

// dllAggregateWrapper creates (or returns the cached) internal-ABI wrapper
// function for an imported DLL function whose C signature passes or returns an
// aggregate by value. The wrapper receives the internal pointer/sret form and
// calls the lowered Win64 DLL signature, so the imported function's address
// can be stored in an ordinary internal function pointer and called indirectly.
func (cg *coreGen) dllAggregateWrapper(fd *frontend.FuncDecl, dllFn *core.Function) (*core.Function, error) {
	if fd == nil || dllFn == nil || dllFn.Type == nil || dllFn.Type.Kind != core.FuncKind {
		return nil, fmt.Errorf("internal: bad imported DLL function for aggregate wrapper")
	}
	if fd.DLL == "" || cg.linux {
		return nil, fmt.Errorf("internal: %s is not a Windows DLL import", fd.Name)
	}
	if fd.Variadic {
		return nil, fmt.Errorf("taking the address of imported DLL variadic function %q with aggregate by-value parameters or return is not implemented", fd.Name)
	}
	if w := cg.dllWrappers[dllFn]; w != nil {
		return w, nil
	}
	wft, err := cg.convertFuncSignature(fd.Ret, fd.ParamTypes, false)
	if err != nil {
		return nil, err
	}
	cg.dllWrapperSeq++
	base := asmIdent(fd.Name)
	if cg.unitPrefix != "" {
		base = cg.unitPrefix + "_" + base
	}
	wname := fmt.Sprintf("__goc_dllagg_%d_%s", cg.dllWrapperSeq, base)
	paramNames := make([]string, len(wft.Params))
	for i := range paramNames {
		paramNames[i] = fmt.Sprintf("p%d", i)
	}
	wf, err := cg.mod.NewFunction(wname, wft, paramNames)
	if err != nil {
		return nil, err
	}
	b := core.NewBuilder(wf)
	retAgg := isAggregateFrontendType(fd.Ret)
	dllFT := dllFn.Type
	dllRetHidden := retAgg && dllFT.Ret != nil && dllFT.Ret.IsVoid()
	dllParamOffset := 0
	if dllRetHidden {
		dllParamOffset = 1
	}
	internalOffset := 0
	if retAgg {
		internalOffset = 1
	}
	var args []*core.Value
	if dllRetHidden {
		if len(wf.Params) == 0 {
			return nil, fmt.Errorf("wrapper %s: missing sret parameter", wname)
		}
		args = append(args, wf.Params[0])
	}
	for i, pt := range fd.ParamTypes {
		if internalOffset+i >= len(wf.Params) || dllParamOffset+i >= len(dllFT.Params) {
			return nil, fmt.Errorf("wrapper %s: parameter %d missing", wname, i)
		}
		wp := wf.Params[internalOffset+i]
		dct := dllFT.Params[dllParamOffset+i]
		if isAggregateFrontendType(pt) {
			if dct.IsInt() {
				// Small aggregate: load the raw bytes from the internal
				// pointer-to-aggregate parameter into the integer carrier.
				if wp.Type == nil || !wp.Type.IsPtr() || wp.Type.Elem == nil || wp.Type.Elem.Kind != core.StructKind {
					return nil, fmt.Errorf("wrapper %s param %d: expected aggregate pointer, got %s", wname, i, wp.Type)
				}
				ptr := b.BitCast(wp, core.PtrTo(dct))
				raw := b.Load(ptr, 0, false)
				args = append(args, raw)
				continue
			}
			// Large aggregate: both ABIs pass a pointer to the caller copy.
			if !wp.Type.Equal(dct) {
				if wp.Type == nil || !wp.Type.IsPtr() || dct == nil || !dct.IsPtr() {
					return nil, fmt.Errorf("wrapper %s param %d: aggregate pointer mismatch", wname, i)
				}
				args = append(args, b.BitCast(wp, dct))
				continue
			}
			args = append(args, wp)
			continue
		}
		if !wp.Type.Equal(dct) {
			return nil, fmt.Errorf("wrapper %s param %d: scalar type %s, want %s", wname, i, wp.Type, dct)
		}
		args = append(args, wp)
	}
	res := b.Call(dllFn, args...)
	if retAgg {
		if !dllRetHidden {
			if res == nil || res.Type == nil || !res.Type.IsInt() {
				return nil, fmt.Errorf("wrapper %s: small aggregate return has no integer carrier", wname)
			}
			sret := wf.Params[0]
			ptr := b.BitCast(sret, core.PtrTo(res.Type))
			b.Store(ptr, res, 0, false)
		}
		b.Ret(nil)
	} else if wft.Ret != nil && wft.Ret.IsVoid() {
		b.Ret(nil)
	} else {
		if res == nil {
			return nil, fmt.Errorf("wrapper %s: call to @%s produced no result", wname, dllFn.Name)
		}
		b.Ret(res)
	}
	if err := b.Err(); err != nil {
		return nil, fmt.Errorf("wrapper %s: %w", wname, err)
	}
	cg.dllWrappers[dllFn] = wf
	return wf, nil
}

// convertType maps the M1 C subset onto core scalar/pointer/array/function
// types. Unsupported C features fail explicitly.
func (cg *coreGen) convertType(t *frontend.Type) (*core.Type, error) {
	if t == nil {
		return nil, fmt.Errorf("nil type")
	}
	switch t.Kind {
	case frontend.KVoid:
		return core.VoidType, nil
	case frontend.KBool:
		return core.I1, nil
	case frontend.KInt:
		switch t.Width {
		case 1:
			return core.IntType(8, t.Signed), nil
		case 2:
			return core.IntType(16, t.Signed), nil
		case 4:
			return core.IntType(32, t.Signed), nil
		case 8:
			return core.IntType(64, t.Signed), nil
		}
		return nil, fmt.Errorf("unsupported integer width %d", t.Width)
	case frontend.KPtr:
		elem, err := cg.convertType(t.Elem)
		if err != nil {
			return nil, err
		}
		return core.PtrTo(elem), nil
	case frontend.KArr:
		if t.Len <= 0 || t.VLALen != nil {
			return nil, fmt.Errorf("unsupported incomplete/VLA array type")
		}
		elem, err := cg.convertType(t.Elem)
		if err != nil {
			return nil, err
		}
		return core.ArrayOf(elem, int64(t.Len)), nil
	case frontend.KFunc:
		return cg.convertFuncSignature(t.Ret, t.Params, t.Variadic)
	case frontend.KStruct, frontend.KUnion:
		fields := make([]core.Field, 0, len(t.Members))
		for _, m := range t.Members {
			if m == nil {
				return nil, fmt.Errorf("nil aggregate member")
			}
			if m.AnonBase != nil {
				continue // promoted alias; storage lives in the anonymous shell
			}
			ft, err := cg.convertType(m.Type)
			if err != nil {
				return nil, fmt.Errorf("aggregate member %s: %w", m.Name, err)
			}
			fields = append(fields, core.Field{Name: m.Name, Type: ft, BitWidth: m.BitWidth})
		}
		if len(fields) == 0 {
			return nil, fmt.Errorf("empty struct/union type is not implemented in M1")
		}
		if t.Kind == frontend.KUnion {
			return core.UnionOf(t.Tag, fields...), nil
		}
		return core.StructOf(t.Tag, fields...), nil
	case frontend.KFloat:
		return core.F32, nil
	case frontend.KDouble:
		return core.F64, nil
	case frontend.KLongDouble:
		// Windows x64 follows the MSVC ABI where long double is binary64.
		// Linux x86-64 GCC/Clang use x87 80-bit extended precision, which
		// needs x87 lowering in the future Linux backend. The RISC-V psABI
		// uses 128-bit binary128 for long double on RV32 (and RV64), which the
		// RV32 legalizer does not implement; reject explicitly instead of
		// silently compiling it as double.
		if cg.linux {
			return nil, fmt.Errorf("long double on Linux x86-64 requires x87 support (not implemented yet)")
		}
		if cg.ti != nil && cg.ti.PointerBits == 32 {
			return nil, fmt.Errorf("long double (binary128) is not supported on the 32-bit target (use double instead)")
		}
		return core.F64, nil
	case frontend.KBitInt:
		return core.ArrayOf(core.U64, int64(bigWordCount(t))), nil
	}
	return nil, fmt.Errorf("unsupported C type kind %d", t.Kind)
}

// newStaticGlobal creates a module-level object backing a function-local
// static variable. Generated names are not entered into cg.globals, so they
// cannot be referenced from C source and never shadow user identifiers.
// stringLiteralGlobal returns the module-level byte-array global backing sl,
// deduplicating identical literals. C string literals include the terminating
// NUL; wide strings and non-byte encodings are rejected for now.
func (cg *coreGen) stringLiteralGlobal(sl *frontend.StrLit) (*core.Global, error) {
	if sl == nil {
		return nil, fmt.Errorf("nil string literal")
	}
	key := "n:" + string(sl.Bytes)
	var raw []byte
	var typ *core.Type
	if sl.Wide {
		if len(sl.Bytes)%2 != 0 {
			return nil, fmt.Errorf("malformed wide string literal bytes")
		}
		key = "w:" + string(sl.Bytes)
		raw = make([]byte, len(sl.Bytes)+2)
		copy(raw, sl.Bytes)
		typ = core.ArrayOf(core.U16, int64(len(raw)/2))
	} else {
		raw = make([]byte, len(sl.Bytes)+1)
		copy(raw, sl.Bytes)
		typ = core.ArrayOf(core.I8, int64(len(raw)))
	}
	if g, ok := cg.stringLits[key]; ok {
		return g, nil
	}
	name := fmt.Sprintf("__goc_str_%d", cg.stringSeq)
	if cg.unitPrefix != "" {
		name = fmt.Sprintf("__goc_str_%s_%d", cg.unitPrefix, cg.stringSeq)
	}
	cg.stringSeq++
	g := cg.mod.NewGlobal(name, typ, 0)
	g.Internal = true
	g.InitBytes = raw
	cg.stringLits[key] = g
	return g, nil
}

func (cg *coreGen) newStaticGlobal(base string, typ *core.Type) *core.Global {
	for {
		name := fmt.Sprintf("__goc_static_%d_%s", cg.staticSeq, base)
		if cg.unitPrefix != "" {
			name = fmt.Sprintf("__goc_static_%s_%d_%s", cg.unitPrefix, cg.staticSeq, base)
		}
		cg.staticSeq++
		used := false
		for _, g := range cg.mod.Globals {
			if g.Name == name {
				used = true
				break
			}
		}
		if !used {
			g := cg.mod.NewGlobal(name, typ, 0)
			g.Internal = true
			return g
		}
	}
}

func (cg *coreGen) addExternGlobal(g *frontend.DeclStmt) error {
	if g.Name == "" {
		return fmt.Errorf("global with empty name")
	}
	if _, dup := cg.globals[g.Name]; dup {
		return fmt.Errorf("duplicate global @%s", g.Name)
	}
	ct, err := cg.convertType(g.Typ)
	if err != nil {
		return fmt.Errorf("extern global @%s: %w", g.Name, err)
	}
	if ct.IsVoid() || ct.Kind == core.FuncKind {
		return fmt.Errorf("extern global @%s has invalid type %s", g.Name, ct)
	}
	gl := cg.mod.NewGlobal(g.Name, ct, 0)
	gl.External = true
	cg.globals[g.Name] = gl
	cg.globalTyp[g.Name] = g.Typ
	return nil
}

func (cg *coreGen) addGlobal(g *frontend.DeclStmt) error {
	if g.Name == "" {
		return fmt.Errorf("global with empty name")
	}
	if _, dup := cg.globals[g.Name]; dup {
		return fmt.Errorf("duplicate global @%s", g.Name)
	}
	ct, err := cg.convertType(g.Typ)
	if err != nil {
		return fmt.Errorf("global @%s: %w", g.Name, err)
	}
	if ct.IsVoid() || ct.Kind == core.FuncKind {
		return fmt.Errorf("global @%s has invalid type %s", g.Name, ct)
	}
	if g.Storage == "static" && cg.unitPrefix != "" {
		cg.globals[g.Name] = cg.newStaticGlobal(g.Name, ct)
	} else {
		gl := cg.mod.NewGlobal(g.Name, ct, 0)
		if g.Storage == "static" {
			gl.Internal = true
		}
		cg.globals[g.Name] = gl
	}
	cg.globalTyp[g.Name] = g.Typ
	if g.Init != nil {
		if g.Typ.Kind == frontend.KArr {
			if sl, ok := g.Init.(*frontend.StrLit); ok {
				raw, err := cg.stringArrayInitBytes(g.Typ, sl)
				if err != nil {
					return fmt.Errorf("global @%s initializer: %w", g.Name, err)
				}
				cg.globals[g.Name].InitBytes = raw
			} else {
				bi, ok := g.Init.(*frontend.BraceInit)
				if !ok {
					return fmt.Errorf("global @%s: array initializer must use braces or a string literal in core IR M1", g.Name)
				}
				vals, err := cg.constArrayBraceInit(g.Typ, bi)
				if err == nil {
					if arrayInitHasValue(vals) {
						cg.globals[g.Name].InitElems = vals
					}
				} else {
					// Arrays of aggregate elements (and nested rows that embed
					// string literals) are laid out directly as raw bytes.
					raw, relocs, aerr := cg.constAggregateInit(g.Typ, bi)
					if aerr != nil {
						return fmt.Errorf("global @%s initializer: %w", g.Name, aerr)
					}
					cg.globals[g.Name].InitBytes = raw
					cg.globals[g.Name].InitPtrs = relocs
				}
			}
		} else if g.Typ.Kind == frontend.KStruct || g.Typ.Kind == frontend.KUnion {
			bi, ok := g.Init.(*frontend.BraceInit)
			if !ok {
				return fmt.Errorf("global @%s: aggregate initializer must use braces in M1", g.Name)
			}
			raw, relocs, err := cg.constAggregateInit(g.Typ, bi)
			if err != nil {
				return fmt.Errorf("global @%s initializer: %w", g.Name, err)
			}
			cg.globals[g.Name].InitBytes = raw
			cg.globals[g.Name].InitPtrs = relocs
		} else {
			initExpr := g.Init
			if bi, ok := initExpr.(*frontend.BraceInit); ok {
				if len(bi.Elems) == 0 {
					initExpr = nil // C23 {} on a scalar: zeroinitializer
				} else if len(bi.Elems) == 1 && bi.Elems[0].Desig == "" && bi.Elems[0].DesigIdx < 0 {
					initExpr = bi.Elems[0].E
				} else {
					return fmt.Errorf("global @%s: invalid braced scalar initializer", g.Name)
				}
			}
			if initExpr != nil {
				v, err := cg.constInit(initExpr, ct)
				if err != nil {
					return fmt.Errorf("global @%s initializer: %w", g.Name, err)
				}
				cg.globals[g.Name].Init = v
			}
		}
	}
	return nil
}

// sizeOfFrontendType computes sizeof in the core target layout (this is what
// makes long double follow the target ABI rather than frontend's historical
// 16-byte default).
// ptrIndexCoreType is the signed integer type used for pointer/array indices
// and GEP offsets. On 64-bit targets this is i64 (unchanged historical
// behavior); on ILP32 targets it is i32 so pointer arithmetic does not
// synthesize i64 values that the 32-bit backend cannot legalize yet.
func (cg *coreGen) ptrIndexCoreType() *core.Type {
	if cg != nil && cg.ti != nil && cg.ti.PointerBits == 32 {
		return core.I32
	}
	return core.I64
}

// ptrUIndexCoreType is the unsigned counterpart used for pointer subtraction
// and size-like pointer-width arithmetic.
func (cg *coreGen) ptrUIndexCoreType() *core.Type {
	if cg != nil && cg.ti != nil && cg.ti.PointerBits == 32 {
		return core.U32
	}
	return core.U64
}

// ptrWidthFrontendInt returns a frontend integer type with pointer width
// (ptrdiff_t/size_t) for the active target.
func (cg *coreGen) ptrWidthFrontendInt(signed bool) *frontend.Type {
	w := 8
	if cg != nil && cg.ti != nil && cg.ti.PointerBits == 32 {
		w = 4
	}
	return &frontend.Type{Kind: frontend.KInt, Width: w, Signed: signed}
}

// numLitTypeTarget refines literal typing for ILP32 targets: an unsigned
// 32-bit literal (for example 3988292384u) is unsigned int, not u64.
func (cg *coreGen) numLitTypeTarget(x *frontend.NumLit) *frontend.Type {
	if cg == nil || cg.ti == nil || cg.ti.PointerBits != 32 {
		return numLitType(x)
	}
	if x.BigWords != nil || x.IsLongDouble || x.IsFloat || x.Kind == frontend.TDouble {
		return numLitType(x)
	}
	if x.LongLong || x.Long {
		if x.Long && !x.LongLong {
			fits := (x.Unsig && x.Val >= 0 && x.Val <= 0xffffffff) ||
				(!x.Unsig && x.Val >= -0x80000000 && x.Val <= 0x7fffffff)
			if fits {
				return &frontend.Type{Kind: frontend.KInt, Width: 4, Signed: !x.Unsig}
			}
		}
		return numLitType(x)
	}
	if x.Unsig && x.Val >= 0 && x.Val <= 0xffffffff {
		return &frontend.Type{Kind: frontend.KInt, Width: 4, Signed: false}
	}
	return numLitType(x)
}

func (cg *coreGen) sizeOfFrontendType(t *frontend.Type) (int64, error) {
	ct, err := cg.convertType(t)
	if err != nil {
		return 0, err
	}
	return cg.ti.SizeOf(ct)
}

// arrayLeafCount returns the number of scalar leaves in a frontend array type
// (row-major). Used to size flat constant initializers.
func (cg *coreGen) arrayLeafCount(t *frontend.Type) int {
	if t == nil || t.Kind != frontend.KArr {
		return 1
	}
	if t.Elem != nil && t.Elem.Kind == frontend.KArr {
		return t.Len * cg.arrayLeafCount(t.Elem)
	}
	return t.Len
}

func arrayInitHasValue(vals []*core.Value) bool {
	for _, v := range vals {
		if v != nil {
			return true
		}
	}
	return false
}

// constArrayBraceInit folds a global/static array brace initializer into a flat
// row-major slice of scalar constant Values, with nil entries meaning zero.
// Designated indices and nested arrays with their own braces are supported.
func (cg *coreGen) constArrayBraceInit(typ *frontend.Type, bi *frontend.BraceInit) ([]*core.Value, error) {
	if typ == nil || typ.Kind != frontend.KArr || typ.Elem == nil {
		return nil, fmt.Errorf("array initializer target is not an array")
	}
	if bi == nil {
		return nil, nil
	}
	vals := make([]*core.Value, cg.arrayLeafCount(typ))
	hasDesig, hasPos := false, false
	for _, el := range bi.Elems {
		if el.Desig != "" {
			return nil, fmt.Errorf("member designator %q is only valid in a struct/union initializer", el.Desig)
		}
		if el.DesigIdx >= 0 {
			hasDesig = true
		} else {
			hasPos = true
		}
	}
	if hasDesig && hasPos {
		return nil, fmt.Errorf("cannot mix positional and designated (\"[i] =\") initializers")
	}
	elemStride := cg.arrayLeafCount(typ.Elem)
	for i, el := range bi.Elems {
		idx := i
		if el.DesigIdx >= 0 {
			idx = el.DesigIdx
		}
		if idx < 0 || idx >= typ.Len {
			if hasDesig {
				return nil, fmt.Errorf("designator index %d out of range for array of %d element(s)", idx, typ.Len)
			}
			continue
		}
		off := idx * elemStride
		if typ.Elem.Kind == frontend.KArr {
			nbi, ok := el.E.(*frontend.BraceInit)
			if !ok {
				if _, isStr := el.E.(*frontend.StrLit); isStr {
					return nil, fmt.Errorf("string literal array initializer is not implemented in M1")
				}
				return nil, fmt.Errorf("nested array element requires a braced initializer in M1")
			}
			sub, err := cg.constArrayBraceInit(typ.Elem, nbi)
			if err != nil {
				return nil, err
			}
			copy(vals[off:off+elemStride], sub)
			continue
		}
		if _, isBrace := el.E.(*frontend.BraceInit); isBrace {
			return nil, fmt.Errorf("braced initializer for scalar array element type %s", typ.Elem)
		}
		ect, err := cg.convertType(typ.Elem)
		if err != nil {
			return nil, err
		}
		v, err := cg.constInit(el.E, ect)
		if err != nil {
			return nil, err
		}
		vals[off] = v
	}
	return vals, nil
}

// constAggregateInit folds a constant brace initializer for a struct, union,
// or array object into the exact raw bytes of its target layout, plus pointer
// relocation slots for &global/function/string pointer fields.
func (cg *coreGen) constAggregateInit(typ *frontend.Type, bi *frontend.BraceInit) ([]byte, []core.GlobalReloc, error) {
	if bi == nil {
		return nil, nil, fmt.Errorf("nil aggregate initializer")
	}
	ct, err := cg.convertType(typ)
	if err != nil {
		return nil, nil, err
	}
	sz, err := cg.ti.SizeOf(ct)
	if err != nil {
		return nil, nil, err
	}
	if sz < 0 || sz > 1<<20 {
		return nil, nil, fmt.Errorf("aggregate initializer size %d is not supported", sz)
	}
	raw := make([]byte, sz)
	var relocs []core.GlobalReloc
	if err := cg.writeConstObjectBytes(ct, typ, bi, raw, 0, &relocs); err != nil {
		return nil, nil, err
	}
	return raw, relocs, nil
}

func (cg *coreGen) coreFieldOffsetPath(ct *core.Type, path []int) (int64, *core.Type, error) {
	var off int64
	cur := ct
	for _, idx := range path {
		if cur == nil || cur.Kind != core.StructKind || idx < 0 || idx >= len(cur.Fields) {
			return 0, nil, fmt.Errorf("core member path index %d out of range", idx)
		}
		lay, err := cg.ti.LayoutStruct(cur)
		if err != nil {
			return 0, nil, err
		}
		off += lay.Offsets[idx]
		cur = cur.Fields[idx].Type
	}
	return off, cur, nil
}

func (cg *coreGen) writeConstObjectBytes(ct *core.Type, ft *frontend.Type, e frontend.Expr, raw []byte, off int64, relocs *[]core.GlobalReloc) error {
	if bi, ok := e.(*frontend.BraceInit); ok {
		switch ft.Kind {
		case frontend.KArr:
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
				return fmt.Errorf("cannot mix positional and designated initializers")
			}
			elemCt := ct.Elem
			stride, err := cg.ti.SizeOf(elemCt)
			if err != nil {
				return err
			}
			for i, el := range bi.Elems {
				idx := i
				if el.DesigIdx >= 0 {
					idx = el.DesigIdx
				}
				if idx < 0 || idx >= ft.Len {
					if hasDesig {
						return fmt.Errorf("designator index %d out of range for array of %d elements", idx, ft.Len)
					}
					continue
				}
				if err := cg.writeConstObjectBytes(elemCt, ft.Elem, el.E, raw, off+int64(idx)*stride, relocs); err != nil {
					return err
				}
			}
			return nil
		case frontend.KStruct:
			visible := visibleMembers(ft)
			for i, el := range bi.Elems {
				if el.DesigIdx >= 0 {
					return fmt.Errorf("array designator \"[%d] =\" is only valid in an array initializer", el.DesigIdx)
				}
				var m *frontend.Member
				var path []int
				var err error
				if el.Desig != "" {
					path, m, err = memberPath(ft, el.Desig)
					if err != nil {
						return fmt.Errorf("struct has no member %q", el.Desig)
					}
				} else {
					if i >= len(visible) {
						continue
					}
					m = visible[i]
					path, err = memberPathForDecl(ft, m)
					if err != nil {
						return err
					}
				}
				if m.BitWidth > 0 {
					return fmt.Errorf("bit-field in global aggregate initializer is not implemented")
				}
				fieldOff, fct, err := cg.coreFieldOffsetPath(ct, path)
				if err != nil {
					return err
				}
				if err := cg.writeConstObjectBytes(fct, m.Type, el.E, raw, off+fieldOff, relocs); err != nil {
					return err
				}
			}
			return nil
		case frontend.KUnion:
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
				path, m, err = memberPath(ft, el.Desig)
				if err != nil {
					return fmt.Errorf("union has no member %q", el.Desig)
				}
			} else {
				visible := visibleMembers(ft)
				if len(visible) == 0 {
					return nil
				}
				m = visible[0]
				path, err = memberPathForDecl(ft, m)
				if err != nil {
					return err
				}
			}
			if m.BitWidth > 0 {
				return fmt.Errorf("bit-field in global aggregate initializer is not implemented")
			}
			fieldOff, fct, err := cg.coreFieldOffsetPath(ct, path)
			if err != nil {
				return err
			}
			return cg.writeConstObjectBytes(fct, m.Type, el.E, raw, off+fieldOff, relocs)
		default:
			return fmt.Errorf("braced initializer for scalar type %s", ft)
		}
	}
	if ft.Kind == frontend.KArr {
		if sl, ok := e.(*frontend.StrLit); ok && ft.Elem != nil &&
			((sl.Wide && ft.Elem.Kind == frontend.KInt && ft.Elem.Width == 2) || (!sl.Wide && ft.Elem.IsChar())) {
			return cg.writeConstStringBytes(ct, sl, raw, off)
		}
		return fmt.Errorf("array field in a global aggregate initializer needs braces or a string literal")
	}
	if ft.Kind == frontend.KStruct || ft.Kind == frontend.KUnion {
		return fmt.Errorf("aggregate field in a global aggregate initializer needs nested braces")
	}
	v, err := cg.constInit(e, ct)
	if err != nil {
		return err
	}
	return cg.encodeConstBytes(v, ct, raw, off, relocs)
}

func (cg *coreGen) writeConstStringBytes(ct *core.Type, sl *frontend.StrLit, raw []byte, off int64) error {
	sz, err := cg.ti.SizeOf(ct)
	if err != nil {
		return err
	}
	need := int64(len(sl.Bytes) + 1)
	if sl.Wide {
		if ct.Elem == nil || ct.Elem.Kind != core.IntKind || ct.Elem.Bits != 16 || len(sl.Bytes)%2 != 0 {
			return fmt.Errorf("wide string literal requires a 2-byte wchar array field")
		}
		need = int64(len(sl.Bytes) + 2)
	}
	if need > sz || off+sz > int64(len(raw)) {
		return fmt.Errorf("string literal does not fit in char array field")
	}
	copy(raw[off:off+sz], sl.Bytes)
	return nil
}

func (cg *coreGen) encodeConstBytes(v *core.Value, ct *core.Type, raw []byte, off int64, relocs *[]core.GlobalReloc) error {
	if v == nil || ct == nil {
		return fmt.Errorf("nil aggregate constant")
	}
	sz, err := cg.ti.SizeOf(ct)
	if err != nil {
		return err
	}
	if off < 0 || off+sz > int64(len(raw)) {
		return fmt.Errorf("aggregate initializer field exceeds object size")
	}
	switch v.Kind {
	case core.VConstInt:
		u := uint64(v.Int)
		for i := int64(0); i < sz; i++ {
			raw[off+i] = byte(u >> (8 * uint(i)))
		}
		return nil
	case core.VConstFloat:
		var bits uint64
		if ct.Bits == 32 {
			bits = uint64(math.Float32bits(float32(v.Float)))
		} else {
			bits = math.Float64bits(v.Float)
		}
		for i := int64(0); i < sz; i++ {
			raw[off+i] = byte(bits >> (8 * uint(i)))
		}
		return nil
	case core.VConstNull:
		return nil
	case core.VGlobal, core.VFunc:
		if sz != int64(cg.ti.PointerBits/8) {
			return fmt.Errorf("relocated pointer field has unexpected width %d", sz)
		}
		if relocs != nil {
			*relocs = append(*relocs, core.GlobalReloc{Offset: off, Value: v})
		}
		return nil
	default:
		return fmt.Errorf("unsupported relocated field kind %d in aggregate initializer", v.Kind)
	}
}

// stringArrayInitBytes builds the exact byte initializer for a global/static
// char array initialized from a narrow string literal (NUL included, remaining
// elements zeroed).
func (cg *coreGen) stringArrayInitBytes(typ *frontend.Type, sl *frontend.StrLit) ([]byte, error) {
	if sl == nil {
		return nil, fmt.Errorf("nil string initializer")
	}
	if typ == nil || typ.Kind != frontend.KArr || typ.Elem == nil {
		return nil, fmt.Errorf("string literal initializer requires an array")
	}
	if sl.Wide {
		if typ.Elem.Kind != frontend.KInt || typ.Elem.Width != 2 || len(sl.Bytes)%2 != 0 {
			return nil, fmt.Errorf("wide string literal initializer requires a 2-byte wchar array")
		}
		units := len(sl.Bytes) / 2
		if units+1 > typ.Len {
			return nil, fmt.Errorf("wide string literal of %d units does not fit in array of %d elements", units, typ.Len)
		}
		raw := make([]byte, typ.Len*2)
		copy(raw, sl.Bytes)
		return raw, nil
	}
	if !typ.Elem.IsChar() {
		return nil, fmt.Errorf("string literal initializer requires a char array")
	}
	if len(sl.Bytes)+1 > typ.Len {
		return nil, fmt.Errorf("string literal of %d bytes does not fit in char array of %d bytes", len(sl.Bytes), typ.Len)
	}
	raw := make([]byte, typ.Len)
	copy(raw, sl.Bytes)
	return raw, nil
}

// constIntExpr folds the small integer constant expressions accepted in static
// initializer subscripts (designated indices use the parser's folded form).
func constIntExpr(e frontend.Expr) (int64, bool) {
	switch x := e.(type) {
	case *frontend.NumLit:
		if x.IsFloat || x.Kind == frontend.TDouble || x.IsLongDouble || x.BigWords != nil {
			return 0, false
		}
		return x.Val, true
	case *frontend.Ident:
		if v, ok := frontend.EnumConsts[x.Name]; ok {
			return v, true
		}
	case *frontend.CastExpr:
		return constIntExpr(x.E)
	case *frontend.Unary:
		v, ok := constIntExpr(x.E)
		if !ok {
			return 0, false
		}
		switch x.Op {
		case "+":
			return v, true
		case "-":
			return -v, true
		case "~":
			return ^v, true
		case "!":
			if v == 0 {
				return 1, true
			}
			return 0, true
		}
	case *frontend.Binary:
		a, aok := constIntExpr(x.L)
		b, bok := constIntExpr(x.R)
		if !aok || !bok {
			return 0, false
		}
		switch x.Op {
		case "+":
			return a + b, true
		case "-":
			return a - b, true
		case "*":
			return a * b, true
		case "/":
			if b == 0 {
				return 0, false
			}
			return a / b, true
		case "%":
			if b == 0 {
				return 0, false
			}
			return a % b, true
		case "<<":
			if b < 0 || b >= 64 {
				return 0, false
			}
			return a << uint(b), true
		case ">>":
			if b < 0 || b >= 64 {
				return 0, false
			}
			return a >> uint(b), true
		case "&":
			return a & b, true
		case "|":
			return a | b, true
		case "^":
			return a ^ b, true
		}
	}
	return 0, false
}

// constLValueAddr evaluates a compile-time global lvalue: a global object or a
// chain of constant array subscripts (m[1][2]). It returns the base global,
// byte offset from that base, and the frontend type of the designated object.
func (cg *coreGen) constLValueAddr(e frontend.Expr) (*core.Global, int64, *frontend.Type, error) {
	switch x := e.(type) {
	case *frontend.Ident:
		g, ok := cg.globals[x.Name]
		if !ok {
			return nil, 0, nil, fmt.Errorf("%q is not a global object", x.Name)
		}
		ft := cg.globalTyp[x.Name]
		if ft == nil || ft.Kind == frontend.KFunc {
			return nil, 0, nil, fmt.Errorf("global @%s has no object type", g.Name)
		}
		return g, 0, ft, nil
	case *frontend.Index:
		g, off, baseFT, err := cg.constLValueAddr(x.Base)
		if err != nil {
			return nil, 0, nil, err
		}
		if baseFT.Kind != frontend.KArr || baseFT.Elem == nil {
			return nil, 0, nil, fmt.Errorf("constant array address base is not an array")
		}
		n, ok := constIntExpr(x.Idx)
		if !ok {
			return nil, 0, nil, fmt.Errorf("array element address in a static initializer needs a constant index")
		}
		if n < 0 || n > int64(baseFT.Len) {
			return nil, 0, nil, fmt.Errorf("array element index [%d] is out of range for array of %d elements", n, baseFT.Len)
		}
		ect, err := cg.convertType(baseFT.Elem)
		if err != nil {
			return nil, 0, nil, err
		}
		es, err := cg.ti.SizeOf(ect)
		if err != nil {
			return nil, 0, nil, err
		}
		return g, off + n*es, baseFT.Elem, nil
	}
	return nil, 0, nil, fmt.Errorf("static initializer needs an addressable global object")
}

// constPtrEval evaluates a constant object-pointer expression: array decay,
// &global, &global[i]...[j], pointer +/- integer constant, integer + pointer,
// and pointer casts. isPtr=false means the expression is not an object-pointer
// constant (for example the integer literal 0, which is a null pointer).
func (cg *coreGen) constPtrEval(e frontend.Expr) (*core.Global, int64, *core.Type, bool, error) {
	switch x := e.(type) {
	case *frontend.Ident:
		g, ok := cg.globals[x.Name]
		if !ok {
			return nil, 0, nil, false, nil
		}
		ft := cg.globalTyp[x.Name]
		if ft != nil && ft.Kind == frontend.KArr && ft.Elem != nil {
			ect, err := cg.convertType(ft.Elem)
			if err != nil {
				return nil, 0, nil, false, err
			}
			return g, 0, core.PtrTo(ect), true, nil
		}
		return nil, 0, nil, false, nil
	case *frontend.Index:
		g, off, ft, err := cg.constLValueAddr(x)
		if err != nil {
			return nil, 0, nil, false, err
		}
		if ft != nil && ft.Kind == frontend.KArr && ft.Elem != nil {
			ect, err := cg.convertType(ft.Elem)
			if err != nil {
				return nil, 0, nil, false, err
			}
			return g, off, core.PtrTo(ect), true, nil
		}
		return nil, 0, nil, false, nil
	case *frontend.Unary:
		if x.Op == "&" {
			g, off, ft, err := cg.constLValueAddr(x.E)
			if err != nil {
				return nil, 0, nil, false, err
			}
			ect, err := cg.convertType(ft)
			if err != nil {
				return nil, 0, nil, false, err
			}
			return g, off, core.PtrTo(ect), true, nil
		}
		return nil, 0, nil, false, nil
	case *frontend.CastExpr:
		if x.Typ != nil && x.Typ.Kind == frontend.KPtr {
			return cg.constPtrEval(x.E)
		}
		return nil, 0, nil, false, nil
	case *frontend.Binary:
		if x.Op != "+" && x.Op != "-" {
			return nil, 0, nil, false, nil
		}
		if g, off, pct, isPtr, err := cg.constPtrEval(x.L); err != nil {
			return nil, 0, nil, false, err
		} else if isPtr {
			idx, ok := constIntExpr(x.R)
			if !ok {
				return nil, 0, nil, false, fmt.Errorf("pointer static initializer needs an integer constant offset")
			}
			es, err := cg.ti.SizeOf(pct.Elem)
			if err != nil {
				return nil, 0, nil, false, err
			}
			if x.Op == "-" {
				idx = -idx
			}
			return g, off + idx*es, pct, true, nil
		}
		if x.Op == "+" {
			if g, off, pct, isPtr, err := cg.constPtrEval(x.R); err != nil {
				return nil, 0, nil, false, err
			} else if isPtr {
				idx, ok := constIntExpr(x.L)
				if !ok {
					return nil, 0, nil, false, fmt.Errorf("pointer static initializer needs an integer constant offset")
				}
				es, err := cg.ti.SizeOf(pct.Elem)
				if err != nil {
					return nil, 0, nil, false, err
				}
				return g, off + idx*es, pct, true, nil
			}
		}
	}
	return nil, 0, nil, false, nil
}

// constInit evaluates the small constant forms accepted for global scalar
// initializers in M1.
func (cg *coreGen) constInit(e frontend.Expr, ct *core.Type) (*core.Value, error) {
	if e == nil {
		return nil, nil
	}
	if ct.IsInt() {
		if n, ok := constIntExpr(e); ok {
			if ct.Bits == 1 && n != 0 {
				n = 1
			}
			return &core.Value{Kind: core.VConstInt, Type: ct, Int: n}, nil
		}
	}
	// Object-pointer constants (array decay, &global[i]..., pointer arithmetic)
	// are handled before scalars; function pointers keep their dedicated paths
	// below so their VFunc representation is preserved.
	if ct.IsPtr() && ct.Elem != nil && ct.Elem.Kind != core.FuncKind {
		g, off, pct, isPtr, err := cg.constPtrEval(e)
		if err != nil {
			return nil, err
		}
		if isPtr {
			if off < 0 {
				return nil, fmt.Errorf("pointer initializer points before global @%s", g.Name)
			}
			if !pct.Equal(ct) {
				return nil, fmt.Errorf("pointer initializer has type %s, want %s", pct, ct)
			}
			return &core.Value{Kind: core.VGlobal, Type: ct, Global: g, Offset: off}, nil
		}
	}
	switch x := e.(type) {
	case *frontend.StrLit:
		g, err := cg.stringLiteralGlobal(x)
		if err != nil {
			return nil, err
		}
		pt := core.PtrTo(g.Type.Elem)
		if !ct.Equal(pt) {
			return nil, fmt.Errorf("string literal initializer has type %s, want %s", pt, ct)
		}
		return &core.Value{Kind: core.VGlobal, Type: pt, Global: g}, nil
	case *frontend.NumLit:
		if ct.IsFloat() {
			f := x.Fval
			if !x.IsFloat && x.Kind != frontend.TDouble && !x.IsLongDouble {
				f = float64(x.Val)
			}
			return &core.Value{Kind: core.VConstFloat, Type: ct, Float: f}, nil
		}
		if ct.IsPtr() {
			if x.Val == 0 {
				return &core.Value{Kind: core.VConstNull, Type: ct}, nil
			}
			return nil, fmt.Errorf("non-null pointer initializer not supported")
		}
		if !ct.IsInt() {
			return nil, fmt.Errorf("integer constant for non-integer type %s", ct)
		}
		return &core.Value{Kind: core.VConstInt, Type: ct, Int: x.Val}, nil
	case *frontend.Unary:
		if x.Op == "-" {
			n, ok := x.E.(*frontend.NumLit)
			if !ok || ct.IsPtr() {
				return nil, fmt.Errorf("unsupported unary constant initializer")
			}
			if ct.IsFloat() {
				f := n.Fval
				if !n.IsFloat && n.Kind != frontend.TDouble && !n.IsLongDouble {
					f = float64(n.Val)
				}
				return &core.Value{Kind: core.VConstFloat, Type: ct, Float: -f}, nil
			}
			return &core.Value{Kind: core.VConstInt, Type: ct, Int: -n.Val}, nil
		}
		if x.Op == "&" {
			if idx, ok := x.E.(*frontend.Index); ok {
				if id, ok := idx.Base.(*frontend.Ident); ok {
					if g, ok := cg.globals[id.Name]; ok && g.Type.Kind == core.ArrayKind && g.Type.Elem != nil {
						n, isConst := constIntExpr(idx.Idx)
						if !isConst {
							return nil, fmt.Errorf("array element address in a static initializer needs a constant index in M1")
						}
						if n < 0 || n > g.Type.ArrayLen {
							return nil, fmt.Errorf("address of array element [%d] is out of range for array of %d elements", n, g.Type.ArrayLen)
						}
						gt := core.PtrTo(g.Type.Elem)
						if !ct.Equal(gt) {
							return nil, fmt.Errorf("address-of-array-element initializer has type %s, want %s", gt, ct)
						}
						elemSize, err := cg.ti.SizeOf(g.Type.Elem)
						if err != nil {
							return nil, err
						}
						return &core.Value{Kind: core.VGlobal, Type: gt, Global: g, Offset: n * elemSize}, nil
					}
				}
			}
			if id, ok := x.E.(*frontend.Ident); ok {
				// &func and the function designator itself are the same address.
				if ct.IsPtr() && ct.Elem != nil && ct.Elem.Kind == core.FuncKind {
					if fd := cg.funcDeclFor(id.Name); fd != nil {
						return cg.constInit(id, ct)
					}
				}
				// &global (including a file-scope/function-local static) is a
				// relocated pointer constant in the global's data slot.
				if g, ok := cg.globals[id.Name]; ok {
					gt := core.PtrTo(g.Type)
					if ct.Equal(gt) {
						return &core.Value{Kind: core.VGlobal, Type: gt, Global: g}, nil
					}
					return nil, fmt.Errorf("address-of-global initializer has type %s, want %s", gt, ct)
				}
			}
		}
	case *frontend.CastExpr:
		// Convert the inner constant only if it is an integer literal.
		if ct.IsPtr() && isZeroLit(x.E) {
			return &core.Value{Kind: core.VConstNull, Type: ct}, nil
		}
		inner, err := cg.constInit(x.E, ct)
		return inner, err
	case *frontend.SizeofExpr:
		if x.Typ == nil {
			return nil, fmt.Errorf("sizeof(expr) initializer not supported")
		}
		n, err := cg.sizeOfFrontendType(x.Typ)
		if err != nil {
			return nil, err
		}
		return &core.Value{Kind: core.VConstInt, Type: ct, Int: n}, nil
	case *frontend.Ident:
		if ct.IsPtr() && ct.Elem != nil && ct.Elem.Kind == core.FuncKind {
			if fd := cg.funcDeclFor(x.Name); fd != nil {
				fn, err := cg.lookupFunction(x.Name)
				if err != nil {
					return nil, err
				}
				target := fn
				if fn.ImportLibrary != "" && funcDeclHasAggregateABI(fd) && !fd.Variadic {
					w, err := cg.dllAggregateWrapper(fd, fn)
					if err != nil {
						return nil, err
					}
					target = w
				}
				return &core.Value{Kind: core.VFunc, Type: core.PtrTo(target.Type), Func: target}, nil
			}
		}
		if g, ok := cg.globals[x.Name]; ok {
			// C array-to-pointer decay: "int *p = arr;" has the address of
			// arr[0], which is the same address as the global's base label.
			if g.Type != nil && g.Type.Kind == core.ArrayKind && g.Type.Elem != nil && ct.Equal(core.PtrTo(g.Type.Elem)) {
				return &core.Value{Kind: core.VGlobal, Type: ct, Global: g}, nil
			}
			if ct.IsPtr() {
				return nil, fmt.Errorf("address-of-global initializer not supported")
			}
		}
	}
	return nil, fmt.Errorf("unsupported constant initializer %T", e)
}

func isZeroLit(e frontend.Expr) bool {
	if n, ok := e.(*frontend.NumLit); ok {
		return n.Val == 0
	}
	return false
}

// finishFunction terminates a reachable fallthrough and removes the builder's
// entry-only terminator requirement.
func (fg *funcGen) finishFunction() error {
	if fg.cur == nil {
		return nil
	}
	if len(fg.cur.Instrs) > 0 && fg.cur.Instrs[len(fg.cur.Instrs)-1].IsTerminator() {
		return nil
	}
	// Unreachable trailing blocks (code after return/goto, or dead branches
	// whose only labels never got a reachable goto) are removed by
	// pruneUnreachable; a missing terminator there is not a C fallthrough.
	reach := core.BuildCFG(fg.fn).Reachable(fg.fn.Entry)
	if !reach[fg.cur] {
		return nil
	}
	if fg.fd.Ret != nil && fg.fd.Ret.Kind == frontend.KVoid {
		fg.b.SetBlock(fg.cur)
		fg.b.Ret(nil)
		return nil
	}
	// Reaching the end of a non-void function is undefined behaviour in C.
	// Emit a defined zero return for scalar results (goc's historical
	// fallback) so unreachable fallthroughs after a constant-true loop do not
	// prevent otherwise valid programs from lowering; aggregate returns still
	// need an explicit return because there is no scalar zero carrier.
	ct, err := fg.cg.convertType(fg.fd.Ret)
	if err != nil {
		return err
	}
	fg.b.SetBlock(fg.cur)
	switch {
	case ct.IsInt():
		fg.b.Ret(fg.b.ConstInt(0, ct))
	case ct.IsFloat():
		fg.b.Ret(fg.b.ConstFloat(0, ct))
	case ct.IsPtr():
		fg.b.Ret(fg.b.ConstNull(ct))
	default:
		return fmt.Errorf("control reaches end of non-void function")
	}
	return nil
}

// startDeadBlock materializes an unreachable block for code that follows a
// terminator. Continuing normal structured emission from it lets labels
// nested inside unreachable blocks/ifs/loops be emitted and targeted by goto;
// pruneUnreachable discards every block that no reachable goto reaches.
func (fg *funcGen) startDeadBlock() {
	fg.useBlock(fg.newBlock("dead"))
}

// collectLabels pre-creates one core block for every C label in the function
// body so forward gotos can target it before the label statement is emitted.
func (fg *funcGen) collectLabels(body *frontend.Block) error {
	if body == nil {
		return nil
	}
	fg.labels = map[string]*core.Block{}
	var dup string
	frontend.WalkStmts(body, func(st frontend.Stmt) {
		if lab, ok := st.(*frontend.LabelStmt); ok {
			if fg.labels[lab.Name] != nil {
				if dup == "" {
					dup = lab.Name
				}
				return
			}
			fg.labels[lab.Name] = fg.newBlock("label_" + asmIdent(lab.Name))
		}
	})
	if dup != "" {
		return fmt.Errorf("duplicate label %q", dup)
	}
	return nil
}

// pruneUnreachable removes blocks that became unreachable after goto/break/
// return restructuring (C permits unused labels and dead code after returns).
func (fg *funcGen) pruneUnreachable() {
	cfg := core.BuildCFG(fg.fn)
	reach := cfg.Reachable(fg.fn.Entry)
	removed := map[*core.Block]bool{}
	for _, b := range fg.fn.Blocks {
		if !reach[b] {
			removed[b] = true
		}
	}
	if len(removed) == 0 {
		return
	}
	removedVals := map[*core.Value]bool{}
	for _, b := range fg.fn.Blocks {
		if !removed[b] {
			continue
		}
		for _, in := range b.Instrs {
			if in.Result != nil {
				removedVals[in.Result] = true
			}
		}
	}
	for _, b := range fg.fn.Blocks {
		if removed[b] {
			continue
		}
		for _, in := range b.Instrs {
			if in.Op != core.OpPhi {
				continue
			}
			kept := in.Incoming[:0]
			for _, inc := range in.Incoming {
				if !removed[inc.Block] {
					kept = append(kept, inc)
				}
			}
			in.Incoming = kept
		}
	}
	outBlocks := fg.fn.Blocks[:0]
	for _, b := range fg.fn.Blocks {
		if removed[b] {
			continue
		}
		b.Index = len(outBlocks)
		outBlocks = append(outBlocks, b)
	}
	fg.fn.Blocks = outBlocks
	outVals := fg.fn.Values[:0]
	for _, v := range fg.fn.Values {
		if v == nil || removedVals[v] {
			continue
		}
		outVals = append(outVals, v)
	}
	fg.fn.Values = outVals
	if fg.cur != nil && removed[fg.cur] {
		fg.cur = nil
	}
}

func (fg *funcGen) pushScope() {
	fg.scopes = append(fg.scopes, map[string]*coreVar{})
}
func (fg *funcGen) popScope() {
	fg.scopes = fg.scopes[:len(fg.scopes)-1]
}
func (fg *funcGen) bindVar(name string, v *coreVar) {
	if name == "" {
		return
	}
	fg.scopes[len(fg.scopes)-1][name] = v
}
func (fg *funcGen) lookupVar(name string) *coreVar {
	for i := len(fg.scopes) - 1; i >= 0; i-- {
		if v, ok := fg.scopes[i][name]; ok {
			return v
		}
	}
	return nil
}

func (fg *funcGen) lookupFunction(name string) (*core.Function, error) {
	return fg.cg.lookupFunction(name)
}

// aggCopyHelper returns a synthetic void(dst *i8, src *i8, n i64) function
// that copies n bytes forward. It is created on demand by large aggregate
// assignments so 5 KB struct copies become a call plus a tiny loop instead of
// thousands of unrolled scalar loads/stores (which also push the containing
// function over the register allocator's large-function fallback threshold).
func (cg *coreGen) aggCopyHelper() (*core.Function, error) {
	if cg.aggCopyFn != nil {
		return cg.aggCopyFn, nil
	}
	base := "__goc_agg_copy"
	if cg.unitPrefix != "" {
		base = "__goc_static_fn_" + cg.unitPrefix + "_agg_copy"
	}
	name := base
	for n := 1; ; n++ {
		dup := false
		for _, fn := range cg.mod.Functions {
			if fn != nil && fn.Name == name {
				dup = true
				break
			}
		}
		if !dup {
			break
		}
		name = fmt.Sprintf("%s_%d", base, n)
	}
	ptr8 := core.PtrTo(core.I8)
	idxT := cg.ptrIndexCoreType()
	ft := core.FuncOf(core.VoidType, []*core.Type{ptr8, ptr8, idxT}, false)
	fn, err := cg.mod.NewFunction(name, ft, []string{"dst", "src", "n"})
	if err != nil {
		return nil, err
	}
	fn.Internal = true
	b := core.NewBuilder(fn)
	dst, src, count := fn.Params[0], fn.Params[1], fn.Params[2]
	zero := b.ConstInt(0, idxT)
	one := b.ConstInt(1, idxT)
	loop := fn.NewBlock("loop")
	done := fn.NewBlock("done")
	b.CondBr(b.ICmp(core.CmpUgt, count, zero), loop, done)

	b.SetBlock(loop)
	pos := b.Phi(idxT)
	b.AddIncoming(pos, fn.Entry, zero)
	v := b.Load(b.GEP(src, pos.Result), 1, false)
	b.Store(b.GEP(dst, pos.Result), v, 1, false)
	next := b.Add(pos.Result, one)
	b.AddIncoming(pos, loop, next)
	b.CondBr(b.ICmp(core.CmpUlt, next, count), loop, done)

	b.SetBlock(done)
	b.Ret(nil)
	if err := b.Err(); err != nil {
		return nil, err
	}
	cg.aggCopyFn = fn
	return fn, nil
}

func (cg *coreGen) lookupFunction(name string) (*core.Function, error) {
	if fn, ok := cg.funcs[name]; ok {
		return fn, nil
	}
	if p, ok := cg.protos[name]; ok {
		ft, err := cg.convertFuncType(p)
		if err != nil {
			return nil, err
		}
		fn, err := cg.mod.NewDeclaration(name, ft)
		if err != nil {
			return nil, err
		}
		fn.ImportLibrary = p.DLL
		fn.Line = p.Line
		cg.funcs[name] = fn
		return fn, nil
	}
	return nil, fmt.Errorf("call to undeclared/undefined function %q", name)
}

func (fg *funcGen) terminated() bool {
	return fg.cur == nil || (len(fg.cur.Instrs) > 0 && fg.cur.Instrs[len(fg.cur.Instrs)-1].IsTerminator())
}

func (fg *funcGen) useBlock(blk *core.Block) {
	fg.cur = blk
	fg.b.SetBlock(blk)
}

func (fg *funcGen) newBlock(name string) *core.Block {
	if name == "" {
		return fg.fn.NewBlock("")
	}
	if fg.blockCounts == nil {
		fg.blockCounts = map[string]int{}
	}
	n := fg.blockCounts[name]
	fg.blockCounts[name] = n + 1
	if n == 0 {
		return fg.fn.NewBlock(name)
	}
	return fg.fn.NewBlock(fmt.Sprintf("%s%d", name, n+1))
}

// typeName is used in diagnostics.
func typeName(t *frontend.Type) string {
	if t == nil {
		return "<nil>"
	}
	return strings.TrimSpace(fmt.Sprintf("%v", t.Kind))
}
