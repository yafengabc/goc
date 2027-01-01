package core

import (
	"fmt"
	"math/bits"
)

// Verify checks structural, type, SSA definition and dominance invariants of
// the module. It returns the first error found; a valid module returns nil.
func (m *Module) Verify() error {
	if m == nil {
		return fmt.Errorf("nil module")
	}
	if m.Target == nil {
		return fmt.Errorf("module has no target")
	}
	fnSet := map[*Function]bool{}
	funcNames := map[string]bool{}
	for _, fn := range m.Functions {
		if fn == nil {
			return fmt.Errorf("nil function in module")
		}
		if fn.Name == "" {
			return fmt.Errorf("function with empty name")
		}
		if funcNames[fn.Name] {
			return fmt.Errorf("duplicate function %q", fn.Name)
		}
		funcNames[fn.Name] = true
		fnSet[fn] = true
	}
	globals := map[string]*Global{}
	for _, g := range m.Globals {
		if g == nil {
			return fmt.Errorf("nil global in module")
		}
		if g.Name == "" {
			return fmt.Errorf("global with empty name")
		}
		if _, ok := globals[g.Name]; ok {
			return fmt.Errorf("duplicate global %q", g.Name)
		}
		if err := g.Type.Validate(); err != nil {
			return fmt.Errorf("global @%s: %v", g.Name, err)
		}
		if g.Type.IsVoid() || g.Type.Kind == FuncKind {
			return fmt.Errorf("global @%s: invalid object type %s", g.Name, g.Type)
		}
		if g.Align < 0 || (g.Align > 0 && !isPow2(g.Align)) {
			return fmt.Errorf("global @%s: invalid alignment %d", g.Name, g.Align)
		}
		if g.External && g.Internal {
			return fmt.Errorf("global @%s: external declaration cannot have internal linkage", g.Name)
		}
		globals[g.Name] = g
	}
	for _, g := range m.Globals {
		if g.External {
			if g.Init != nil || len(g.InitElems) != 0 || len(g.InitBytes) != 0 || len(g.InitPtrs) != 0 {
				return fmt.Errorf("global @%s: external declaration cannot have an initializer", g.Name)
			}
			continue
		}
		if g.Type.Kind == ArrayKind {
			if g.Init != nil {
				return fmt.Errorf("global @%s: array initializer must use InitElems/InitBytes", g.Name)
			}
			if len(g.InitBytes) > 0 {
				if g.InitElems != nil {
					return fmt.Errorf("global @%s: array has both InitBytes and InitElems", g.Name)
				}
				ti := m.Target
				if ti == nil {
					ti = X86_64Windows()
				}
				sz, err := ti.SizeOf(g.Type)
				if err != nil {
					return fmt.Errorf("global @%s: initializer: %v", g.Name, err)
				}
				if int64(len(g.InitBytes)) != sz {
					return fmt.Errorf("global @%s: InitBytes has %d bytes, want %d", g.Name, len(g.InitBytes), sz)
				}
			}
			if g.InitElems != nil {
				leafTypes, err := ArrayLeafTypes(g.Type)
				if err != nil {
					return fmt.Errorf("global @%s: initializer: %v", g.Name, err)
				}
				if len(g.InitElems) != len(leafTypes) {
					return fmt.Errorf("global @%s: array initializer has %d leaves, want %d", g.Name, len(g.InitElems), len(leafTypes))
				}
				for i, v := range g.InitElems {
					if v == nil {
						continue // zero leaf
					}
					if err := verifyConstant(m, v, leafTypes[i]); err != nil {
						return fmt.Errorf("global @%s: array element %d: %v", g.Name, i, err)
					}
				}
			}
		} else {
			if len(g.InitElems) != 0 {
				return fmt.Errorf("global @%s: non-array global has array initializer", g.Name)
			}
			if len(g.InitBytes) != 0 {
				if g.Type.Kind != StructKind {
					return fmt.Errorf("global @%s: non-array global has byte initializer", g.Name)
				}
				if g.Init != nil {
					return fmt.Errorf("global @%s: struct has both Init and InitBytes", g.Name)
				}
				ti := m.Target
				if ti == nil {
					ti = X86_64Windows()
				}
				sz, err := ti.SizeOf(g.Type)
				if err != nil {
					return fmt.Errorf("global @%s: initializer: %v", g.Name, err)
				}
				if int64(len(g.InitBytes)) != sz {
					return fmt.Errorf("global @%s: InitBytes has %d bytes, want %d", g.Name, len(g.InitBytes), sz)
				}
			}
			if len(g.InitPtrs) != 0 {
				if len(g.InitBytes) == 0 {
					return fmt.Errorf("global @%s: InitPtrs requires InitBytes", g.Name)
				}
				ptrSize := int64(8)
				if m.Target != nil && m.Target.PointerBits > 0 {
					ptrSize = int64(m.Target.PointerBits / 8)
				}
				for i, r := range g.InitPtrs {
					if r.Offset < 0 || r.Offset%ptrSize != 0 || r.Offset+ptrSize > int64(len(g.InitBytes)) {
						return fmt.Errorf("global @%s: InitPtrs[%d] offset %d is out of range/aligned", g.Name, i, r.Offset)
					}
					if r.Value == nil || (r.Value.Kind != VGlobal && r.Value.Kind != VFunc) {
						return fmt.Errorf("global @%s: InitPtrs[%d] must be a VGlobal/VFunc relocation", g.Name, i)
					}
					if err := checkValueKind(m, r.Value, nil, globals); err != nil {
						return fmt.Errorf("global @%s: InitPtrs[%d]: %v", g.Name, i, err)
					}
				}
			}
			if g.Init != nil {
				if err := verifyConstant(m, g.Init, g.Type); err != nil {
					return fmt.Errorf("global @%s: initializer: %v", g.Name, err)
				}
			}
		}
	}
	for _, fn := range m.Functions {
		if !fn.External && fn.ImportLibrary != "" {
			return fmt.Errorf("func @%s: defined function cannot have an import library", fn.Name)
		}
		if fn.External {
			if fn.Entry != nil || len(fn.Blocks) != 0 || len(fn.Params) != 0 || len(fn.Values) != 0 {
				return fmt.Errorf("func @%s: external declaration must not have a body/params/values", fn.Name)
			}
			if fn.Type == nil || fn.Type.Kind != FuncKind {
				return fmt.Errorf("func @%s: declaration needs a function type", fn.Name)
			}
			if err := fn.Type.Validate(); err != nil {
				return fmt.Errorf("func @%s: %v", fn.Name, err)
			}
			continue
		}
		if err := verifyFunction(m, fn, fnSet, globals); err != nil {
			return fmt.Errorf("func @%s: %v", fn.Name, err)
		}
	}
	return nil
}

func verifyConstant(m *Module, v *Value, want *Type) error {
	if v == nil {
		return fmt.Errorf("nil value")
	}
	if !v.Type.Equal(want) {
		return fmt.Errorf("type %s does not match expected %s", v.Type, want)
	}
	switch v.Kind {
	case VConstInt:
		if !v.Type.IsInt() {
			return fmt.Errorf("integer constant has type %s", v.Type)
		}
	case VConstFloat:
		if !v.Type.IsFloat() {
			return fmt.Errorf("float constant has type %s", v.Type)
		}
	case VConstNull:
		if !v.Type.IsPtr() {
			return fmt.Errorf("null constant has type %s", v.Type)
		}
	case VGlobal:
		if v.Global == nil {
			return fmt.Errorf("global address has nil global")
		}
		if !globalAddrTypeOK(m, v, v.Global) {
			return fmt.Errorf("global address type %s does not match @%s", v.Type, v.Global.Name)
		}
	case VFunc:
		if v.Func == nil {
			return fmt.Errorf("function address has nil function")
		}
		found := false
		for _, f := range m.Functions {
			if f == v.Func {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("function @%s is not in this module", v.Func.Name)
		}
		if !v.Type.Equal(PtrTo(v.Func.Type)) {
			return fmt.Errorf("function address type %s does not match @%s", v.Type, v.Func.Name)
		}
	default:
		return fmt.Errorf("initializer must be a constant")
	}
	return nil
}

func isPow2(n int) bool { return n > 0 && n&(n-1) == 0 }

func opHasResult(op Opcode) bool {
	switch op {
	case OpBr, OpCondBr, OpSwitch, OpRet, OpUnreachable, OpStore, OpInlineAsm:
		return false
	case OpCall:
		return true // checked per-call (void calls have no result)
	}
	return true
}

func verifyFunction(m *Module, fn *Function, fnSet map[*Function]bool, globals map[string]*Global) error {
	if fn.Type == nil || fn.Type.Kind != FuncKind {
		return fmt.Errorf("function has no function type")
	}
	if err := fn.Type.Validate(); err != nil {
		return fmt.Errorf("function type: %v", err)
	}
	if fn.Entry == nil {
		return fmt.Errorf("function has no entry block")
	}
	if len(fn.Blocks) == 0 {
		return fmt.Errorf("function has no blocks")
	}
	blockSet := map[*Block]bool{}
	blockNames := map[string]bool{}
	for i, b := range fn.Blocks {
		if b == nil {
			return fmt.Errorf("nil block at index %d", i)
		}
		if b.Parent != fn {
			return fmt.Errorf("block %q does not point back to function", b.Name)
		}
		if b.Name == "" {
			return fmt.Errorf("block at index %d has empty name", i)
		}
		if blockNames[b.Name] {
			return fmt.Errorf("duplicate block name %q", b.Name)
		}
		blockNames[b.Name] = true
		blockSet[b] = true
		if b.Index != i {
			return fmt.Errorf("block %q has index %d, want %d", b.Name, b.Index, i)
		}
	}
	if !blockSet[fn.Entry] {
		return fmt.Errorf("entry block not in function block list")
	}

	// Validate owned values.
	valueSet := map[*Value]bool{}
	valueIDs := map[int]bool{}
	valueNames := map[string]bool{}
	for _, v := range fn.Values {
		if v == nil {
			return fmt.Errorf("nil value in function value list")
		}
		if v.Owner != fn {
			return fmt.Errorf("value %s has wrong owner", v)
		}
		if valueSet[v] {
			return fmt.Errorf("value %s appears twice in value list", v)
		}
		if valueIDs[v.ID] {
			return fmt.Errorf("duplicate value id %d", v.ID)
		}
		valueIDs[v.ID] = true
		if v.Name != "" {
			if valueNames[v.Name] {
				return fmt.Errorf("duplicate value name %q", v.Name)
			}
			valueNames[v.Name] = true
		}
		if err := v.Type.Validate(); err != nil {
			return fmt.Errorf("value %s: %v", v, err)
		}
		if v.Type.IsVoid() {
			return fmt.Errorf("value %s has void type", v)
		}
		valueSet[v] = true
	}
	if len(fn.Params) != len(fn.Type.Params) {
		return fmt.Errorf("%d parameter values, type has %d", len(fn.Params), len(fn.Type.Params))
	}
	paramSet := map[*Value]bool{}
	for i, p := range fn.Params {
		if p == nil || !valueSet[p] {
			return fmt.Errorf("parameter %d is not an owned value", i)
		}
		if paramSet[p] {
			return fmt.Errorf("parameter %d duplicated", i)
		}
		paramSet[p] = true
		if p.Kind != VParam || p.Def != nil || p.Block != fn.Entry {
			return fmt.Errorf("parameter %s must be a VParam in entry with no definition", p)
		}
		if !p.Type.Equal(fn.Type.Params[i]) {
			return fmt.Errorf("parameter %s type %s does not match function type %s", p, p.Type, fn.Type.Params[i])
		}
	}

	// Structural instruction checks.
	instrIndex := map[*Instr]int{}
	instrBlock := map[*Instr]*Block{}
	instrSet := map[*Instr]bool{}
	for _, b := range fn.Blocks {
		if len(b.Instrs) == 0 {
			return fmt.Errorf("block %q is empty (no terminator)", b.Name)
		}
		seenNonPhi := false
		for i, in := range b.Instrs {
			if in == nil {
				return fmt.Errorf("block %q has nil instruction", b.Name)
			}
			if in.Op > OpUnreachable {
				return fmt.Errorf("block %q: unknown opcode %d", b.Name, in.Op)
			}
			if instrSet[in] {
				return fmt.Errorf("block %q: instruction appears more than once", b.Name)
			}
			instrSet[in] = true
			instrBlock[in] = b
			instrIndex[in] = i
			if in.Op == OpPhi {
				if seenNonPhi {
					return fmt.Errorf("block %q: phi after non-phi instruction", b.Name)
				}
			} else {
				seenNonPhi = true
			}
			if in.IsTerminator() && i != len(b.Instrs)-1 {
				return fmt.Errorf("block %q: terminator %s before end of block", b.Name, in.Op)
			}
			if !in.IsTerminator() && i == len(b.Instrs)-1 {
				return fmt.Errorf("block %q: last instruction %s is not a terminator", b.Name, in.Op)
			}
			// Result/definition invariants.
			hasRes := opHasResult(in.Op)
			if in.Op == OpCall {
				// checked in type check; result presence depends on callee
			} else if hasRes && in.Result == nil {
				return fmt.Errorf("block %q: %s has no result", b.Name, in.Op)
			} else if !hasRes && in.Result != nil {
				return fmt.Errorf("block %q: %s must not have a result", b.Name, in.Op)
			}
			if in.Result != nil {
				r := in.Result
				if r.Kind != VReg || r.Owner != fn || r.Def != in || r.Block != b {
					return fmt.Errorf("block %q: result %s has inconsistent definition", b.Name, r)
				}
				if !valueSet[r] {
					return fmt.Errorf("block %q: result %s is not in function value list", b.Name, r)
				}
				if err := r.Type.Validate(); err != nil {
					return fmt.Errorf("block %q: result %s: %v", b.Name, r, err)
				}
				if r.Type.IsVoid() {
					return fmt.Errorf("block %q: result %s has void type", b.Name, r)
				}
			}
			// Operand ownership and constant kinds.
			for _, v := range in.Args {
				if v == nil {
					return fmt.Errorf("block %q: %s has nil operand", b.Name, in.Op)
				}
				if v.Owner != fn || !valueSet[v] {
					return fmt.Errorf("block %q: operand %s does not belong to function", b.Name, v)
				}
				if err := checkValueKind(m, v, fn, globals); err != nil {
					return fmt.Errorf("block %q: %s: %v", b.Name, in.Op, err)
				}
			}
			if in.Indirect != nil {
				if in.Indirect.Owner != fn || !valueSet[in.Indirect] {
					return fmt.Errorf("block %q: indirect callee %s does not belong to function", b.Name, in.Indirect)
				}
			}
		}
	}

	// Check all values in the value list: definitions and kinds.
	for _, v := range fn.Values {
		if err := checkValueKind(m, v, fn, globals); err != nil {
			return fmt.Errorf("value %s: %v", v, err)
		}
		switch v.Kind {
		case VReg:
			if v.Def == nil || !instrSet[v.Def] || v.Def.Result != v || v.Block == nil || !blockSet[v.Block] {
				return fmt.Errorf("value %s has invalid definition", v)
			}
		case VParam:
			if !paramSet[v] {
				return fmt.Errorf("parameter value %s not in parameter list", v)
			}
		default:
			if v.Def != nil || v.Block != nil {
				return fmt.Errorf("constant/global/function value %s has a definition/block", v)
			}
		}
	}

	cfg := BuildCFG(fn)
	reach := cfg.Reachable(fn.Entry)
	for _, b := range fn.Blocks {
		if !reach[b] {
			return fmt.Errorf("block %q is unreachable from entry", b.Name)
		}
	}
	if len(cfg.Preds[fn.Entry]) != 0 {
		return fmt.Errorf("entry block %q must have no predecessors", fn.Entry.Name)
	}
	dt := Dominators(fn, cfg)

	// Type and control-flow checks.
	for _, b := range fn.Blocks {
		for i, in := range b.Instrs {
			if err := verifyInstr(m, fn, b, in, blockSet, fnSet, globals, valueSet); err != nil {
				return fmt.Errorf("block %q instruction %d (%s): %v", b.Name, i, in.Op, err)
			}
			if in.Op == OpPhi {
				for _, inc := range in.Incoming {
					if inc.Value == nil {
						return fmt.Errorf("block %q: phi has nil incoming value", b.Name)
					}
					if !valueSet[inc.Value] {
						return fmt.Errorf("block %q: phi incoming value %s is not in function value list", b.Name, inc.Value)
					}
					if err := checkValueKind(m, inc.Value, fn, globals); err != nil {
						return fmt.Errorf("block %q: phi incoming value: %v", b.Name, err)
					}
				}
				if err := verifyPhi(fn, b, in, cfg, dt); err != nil {
					return fmt.Errorf("block %q: phi: %v", b.Name, err)
				}
				continue
			}
			for _, v := range in.Args {
				if err := verifyUseDominance(v, b, in, instrIndex, instrBlock, dt); err != nil {
					return fmt.Errorf("block %q instruction %d (%s): %v", b.Name, i, in.Op, err)
				}
			}
			if in.Indirect != nil {
				if err := verifyUseDominance(in.Indirect, b, in, instrIndex, instrBlock, dt); err != nil {
					return fmt.Errorf("block %q instruction %d (%s): %v", b.Name, i, in.Op, err)
				}
			}
		}
	}
	return nil
}

// globalAddrTypeOK accepts a pointer to the whole global object or, for an
// array global, a pointer to one of its elements (the C &arr[i] / array-decay
// form). Element pointers carry a non-negative byte offset that must be a
// multiple of the element size and within the object (one-past allowed).
func globalAddrTypeOK(m *Module, v *Value, g *Global) bool {
	if m == nil || v == nil || g == nil || g.Type == nil || v.Type == nil {
		return false
	}
	if v.Offset == 0 && v.Type.Equal(PtrTo(g.Type)) {
		return true
	}
	if g.Type.Kind != ArrayKind {
		return false
	}
	ti := m.Target
	if ti == nil {
		ti = X86_64Windows()
	}
	return arraySubobjectPtrOK(ti, g.Type, v.Offset, v.Type)
}

// arraySubobjectPtrOK checks whether want can be a pointer to a subobject of
// array type t at byte offset off: a direct element (including one-past), or a
// subobject nested inside an array element (e.g. &m[1][1] in [2 x [2 x i32]]).
func arraySubobjectPtrOK(ti *TargetInfo, t *Type, off int64, want *Type) bool {
	if t == nil || t.Kind != ArrayKind || t.Elem == nil || off < 0 {
		return false
	}
	elemSize, err := ti.SizeOf(t.Elem)
	if err != nil || elemSize <= 0 {
		return false
	}
	total, err := ti.SizeOf(t)
	if err != nil || off > total {
		return false
	}
	if off%elemSize == 0 && want.Equal(PtrTo(t.Elem)) {
		return true
	}
	if t.Elem.Kind == ArrayKind && off < total {
		idx := off / elemSize
		if idx < t.ArrayLen {
			return arraySubobjectPtrOK(ti, t.Elem, off%elemSize, want)
		}
	}
	return false
}

func checkValueKind(m *Module, v *Value, fn *Function, globals map[string]*Global) error {
	switch v.Kind {
	case VReg, VParam:
		return nil
	case VConstInt:
		if !v.Type.IsInt() {
			return fmt.Errorf("integer constant has type %s", v.Type)
		}
	case VConstFloat:
		if !v.Type.IsFloat() {
			return fmt.Errorf("float constant has type %s", v.Type)
		}
	case VConstNull:
		if !v.Type.IsPtr() {
			return fmt.Errorf("null constant has type %s", v.Type)
		}
	case VGlobal:
		if v.Global == nil {
			return fmt.Errorf("global value has nil global")
		}
		if globals[v.Global.Name] != v.Global {
			return fmt.Errorf("global @%s is not in this module", v.Global.Name)
		}
		if !globalAddrTypeOK(m, v, v.Global) {
			return fmt.Errorf("global value type %s does not match @%s", v.Type, v.Global.Name)
		}
	case VFunc:
		if v.Func == nil {
			return fmt.Errorf("function value has nil function")
		}
		found := false
		for _, f := range m.Functions {
			if f == v.Func {
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("function @%s is not in this module", v.Func.Name)
		}
		if v.Func.Type == nil || !v.Type.Equal(PtrTo(v.Func.Type)) {
			return fmt.Errorf("function value type %s does not match @%s", v.Type, v.Func.Name)
		}
	default:
		return fmt.Errorf("unknown value kind %d", v.Kind)
	}
	return nil
}

func verifyUseDominance(v *Value, useBlock *Block, useInstr *Instr, instrIndex map[*Instr]int, instrBlock map[*Instr]*Block, dt *DominatorTree) error {
	if v == nil {
		return fmt.Errorf("nil operand")
	}
	if v.Kind != VReg && v.Kind != VParam {
		return nil // constants/globals are always available
	}
	if v.Block == nil {
		return fmt.Errorf("value %s has no defining block", v)
	}
	if v.Block != useBlock && !dt.Dominates(v.Block, useBlock) {
		return fmt.Errorf("value %s defined in %q does not dominate %q", v, v.Block.Name, useBlock.Name)
	}
	if v.Def != nil && v.Block == useBlock {
		di, ok := instrIndex[v.Def]
		if !ok || instrBlock[v.Def] != useBlock {
			return fmt.Errorf("value %s definition is not in block %q", v, useBlock.Name)
		}
		ui, ok := instrIndex[useInstr]
		if !ok || di >= ui {
			return fmt.Errorf("value %s is used before its definition in block %q", v, useBlock.Name)
		}
	}
	return nil
}

func verifyPhi(fn *Function, b *Block, in *Instr, cfg *CFG, dt *DominatorTree) error {
	if in.Result == nil {
		return fmt.Errorf("phi has no result")
	}
	if len(in.Incoming) != len(cfg.Preds[b]) {
		return fmt.Errorf("phi has %d incoming edges, block has %d unique predecessors", len(in.Incoming), len(cfg.Preds[b]))
	}
	preds := map[*Block]bool{}
	for _, p := range cfg.Preds[b] {
		preds[p] = true
	}
	seen := map[*Block]bool{}
	for _, inc := range in.Incoming {
		if inc.Block == nil {
			return fmt.Errorf("phi incoming has nil predecessor")
		}
		if !preds[inc.Block] {
			return fmt.Errorf("phi incoming block %q is not a predecessor", inc.Block.Name)
		}
		if seen[inc.Block] {
			return fmt.Errorf("duplicate phi incoming from %q", inc.Block.Name)
		}
		seen[inc.Block] = true
		if inc.Value == nil {
			return fmt.Errorf("phi incoming from %q has nil value", inc.Block.Name)
		}
		if inc.Value.Owner != fn {
			return fmt.Errorf("phi incoming value %s belongs to another function", inc.Value)
		}
		if !inc.Value.Type.Equal(in.Result.Type) {
			return fmt.Errorf("phi incoming from %q has type %s, want %s", inc.Block.Name, inc.Value.Type, in.Result.Type)
		}
		if inc.Value.Kind == VReg || inc.Value.Kind == VParam {
			if inc.Value.Block == nil {
				return fmt.Errorf("phi incoming value %s has no defining block", inc.Value)
			}
			if inc.Value.Block != inc.Block && !dt.Dominates(inc.Value.Block, inc.Block) {
				return fmt.Errorf("phi incoming value %s does not dominate predecessor %q", inc.Value, inc.Block.Name)
			}
		}
	}
	return nil
}

func verifyInstr(m *Module, fn *Function, b *Block, in *Instr, blocks map[*Block]bool, funcs map[*Function]bool, globals map[string]*Global, values map[*Value]bool) error {
	ti := m.Target
	args := in.Args
	checkArgCount := func(n int) error {
		if len(args) != n {
			return fmt.Errorf("expected %d operands, got %d", n, len(args))
		}
		return nil
	}
	checkResult := func(want *Type) error {
		if in.Result == nil {
			return fmt.Errorf("missing result")
		}
		if !in.Result.Type.Equal(want) {
			return fmt.Errorf("result type %s, want %s", in.Result.Type, want)
		}
		return nil
	}
	blockInFn := func(dst *Block, what string) error {
		if dst == nil || !blocks[dst] || dst.Parent != fn {
			return fmt.Errorf("%s target is nil or not in function", what)
		}
		return nil
	}
	checkAlign := func() error {
		if in.Align < 0 || (in.Align > 0 && !isPow2(in.Align)) {
			return fmt.Errorf("invalid alignment %d", in.Align)
		}
		return nil
	}

	switch in.Op {
	case OpAdd, OpSub, OpMul, OpUDiv, OpSDiv, OpURem, OpSRem, OpShl, OpLShr, OpAShr, OpAnd, OpOr, OpXor:
		if err := checkArgCount(2); err != nil {
			return err
		}
		if !args[0].Type.IsInt() {
			return fmt.Errorf("operand type %s is not integer", args[0].Type)
		}
		if !args[1].Type.Equal(args[0].Type) {
			return fmt.Errorf("operand types differ: %s vs %s", args[0].Type, args[1].Type)
		}
		return checkResult(args[0].Type)
	case OpFAdd, OpFSub, OpFMul, OpFDiv:
		if err := checkArgCount(2); err != nil {
			return err
		}
		if !args[0].Type.IsFloat() {
			return fmt.Errorf("operand type %s is not float", args[0].Type)
		}
		if !args[1].Type.Equal(args[0].Type) {
			return fmt.Errorf("operand types differ: %s vs %s", args[0].Type, args[1].Type)
		}
		return checkResult(args[0].Type)
	case OpICmp:
		if err := checkArgCount(2); err != nil {
			return err
		}
		if !args[0].Type.IsInt() && !args[0].Type.IsPtr() {
			return fmt.Errorf("icmp operand type %s is not integer/pointer", args[0].Type)
		}
		if !args[0].Type.Equal(args[1].Type) {
			return fmt.Errorf("icmp operand types differ: %s vs %s", args[0].Type, args[1].Type)
		}
		if in.Pred > CmpUge {
			return fmt.Errorf("invalid integer comparison predicate %s", in.Pred)
		}
		return checkResult(I1)
	case OpFCmp:
		if err := checkArgCount(2); err != nil {
			return err
		}
		if !args[0].Type.IsFloat() || !args[0].Type.Equal(args[1].Type) {
			return fmt.Errorf("fcmp needs two identical float operands")
		}
		if in.Pred < CmpEq || in.Pred > CmpOge {
			return fmt.Errorf("invalid float comparison predicate %s", in.Pred)
		}
		return checkResult(I1)
	case OpTrunc:
		if err := checkArgCount(1); err != nil {
			return err
		}
		if !args[0].Type.IsInt() || in.Result == nil || !in.Result.Type.IsInt() || in.Result.Type.Bits >= args[0].Type.Bits {
			return fmt.Errorf("trunc needs integer source to narrower integer destination")
		}
		return nil
	case OpZExt, OpSExt:
		if err := checkArgCount(1); err != nil {
			return err
		}
		if !args[0].Type.IsInt() || in.Result == nil || !in.Result.Type.IsInt() || in.Result.Type.Bits <= args[0].Type.Bits {
			return fmt.Errorf("%s needs integer source to wider integer destination", in.Op)
		}
		return nil
	case OpPtrToInt:
		if err := checkArgCount(1); err != nil {
			return err
		}
		if !args[0].Type.IsPtr() || in.Result == nil || !in.Result.Type.IsInt() {
			return fmt.Errorf("ptrtoint needs pointer source and integer destination")
		}
		return nil
	case OpIntToPtr:
		if err := checkArgCount(1); err != nil {
			return err
		}
		if !args[0].Type.IsInt() || in.Result == nil || !in.Result.Type.IsPtr() {
			return fmt.Errorf("inttoptr needs integer source and pointer destination")
		}
		return nil
	case OpBitCast:
		if err := checkArgCount(1); err != nil {
			return err
		}
		if in.Result == nil || args[0].Type.IsAggregate() || in.Result.Type.IsAggregate() ||
			args[0].Type.IsVoid() || in.Result.Type.IsVoid() {
			return fmt.Errorf("bitcast needs two scalar types")
		}
		if args[0].Type.BitWidthOf(ti.PointerBits) != in.Result.Type.BitWidthOf(ti.PointerBits) ||
			args[0].Type.BitWidthOf(ti.PointerBits) == 0 {
			return fmt.Errorf("bitcast requires equal bit widths: %s vs %s", args[0].Type, in.Result.Type)
		}
		return nil
	case OpSIToFP, OpUIToFP:
		if err := checkArgCount(1); err != nil {
			return err
		}
		if !args[0].Type.IsInt() || in.Result == nil || !in.Result.Type.IsFloat() {
			return fmt.Errorf("%s needs integer source and float destination", in.Op)
		}
		return nil
	case OpFPToSI, OpFPToUI:
		if err := checkArgCount(1); err != nil {
			return err
		}
		if !args[0].Type.IsFloat() || in.Result == nil || !in.Result.Type.IsInt() {
			return fmt.Errorf("%s needs float source and integer destination", in.Op)
		}
		return nil
	case OpFPExt:
		if err := checkArgCount(1); err != nil {
			return err
		}
		if !args[0].Type.IsFloat() || in.Result == nil || !in.Result.Type.IsFloat() || in.Result.Type.Bits <= args[0].Type.Bits {
			return fmt.Errorf("fpext needs narrower float source to wider float destination")
		}
		return nil
	case OpFPTrunc:
		if err := checkArgCount(1); err != nil {
			return err
		}
		if !args[0].Type.IsFloat() || in.Result == nil || !in.Result.Type.IsFloat() || in.Result.Type.Bits >= args[0].Type.Bits {
			return fmt.Errorf("fptrunc needs wider float source to narrower float destination")
		}
		return nil
	case OpAlloca:
		if len(args) != 0 {
			return fmt.Errorf("alloca takes no operands in M0")
		}
		if in.AllocType == nil || in.AllocType.IsVoid() || in.AllocType.Kind == FuncKind || in.AllocType.Validate() != nil {
			return fmt.Errorf("alloca has invalid allocated type")
		}
		if err := checkAlign(); err != nil {
			return err
		}
		return checkResult(PtrTo(in.AllocType))
	case OpLoad:
		if err := checkArgCount(1); err != nil {
			return err
		}
		if !args[0].Type.IsPtr() || args[0].Type.Elem == nil ||
			args[0].Type.Elem.IsVoid() || args[0].Type.Elem.Kind == FuncKind {
			return fmt.Errorf("load operand must be a pointer to a value")
		}
		if err := checkAlign(); err != nil {
			return err
		}
		return checkResult(args[0].Type.Elem)
	case OpStore:
		if err := checkArgCount(2); err != nil {
			return err
		}
		if in.Result != nil {
			return fmt.Errorf("store must not have a result")
		}
		if !args[0].Type.IsPtr() || args[0].Type.Elem == nil ||
			args[0].Type.Elem.IsVoid() || args[0].Type.Elem.Kind == FuncKind {
			return fmt.Errorf("store destination must be a pointer to a value")
		}
		if !args[1].Type.Equal(args[0].Type.Elem) {
			return fmt.Errorf("store value type %s does not match pointee %s", args[1].Type, args[0].Type.Elem)
		}
		return checkAlign()
	case OpGEP:
		if len(args) < 1 {
			return fmt.Errorf("gep needs a base pointer")
		}
		if !args[0].Type.IsPtr() {
			return fmt.Errorf("gep base must be pointer, got %s", args[0].Type)
		}
		rt, err := GEPResultType(ti, args[0].Type, args[1:])
		if err != nil {
			return err
		}
		return checkResult(rt)
	case OpVaStart:
		if err := checkArgCount(0); err != nil {
			return err
		}
		if fn.Type == nil || !fn.Type.Variadic {
			return fmt.Errorf("va_start is only valid in a variadic function")
		}
		return checkResult(PtrTo(I8))
	case OpInlineAsm:
		if in.Result != nil {
			return fmt.Errorf("inline_asm must not have a result")
		}
		if len(in.AsmNames) != len(args) {
			return fmt.Errorf("inline_asm has %d binding names for %d pointers", len(in.AsmNames), len(args))
		}
		for i, a := range args {
			if a == nil || a.Type == nil || !a.Type.IsPtr() {
				return fmt.Errorf("inline_asm binding %d is not a pointer", i)
			}
			if in.AsmNames[i] == "" {
				return fmt.Errorf("inline_asm binding %d has an empty name", i)
			}
		}
		return nil
	case OpPhi:
		// Dominance and incoming edges checked in verifyPhi.
		if in.Result == nil || in.Result.Type.IsVoid() {
			return fmt.Errorf("phi needs a non-void result")
		}
		return nil
	case OpSelect:
		if err := checkArgCount(3); err != nil {
			return err
		}
		if !args[0].Type.Equal(I1) {
			return fmt.Errorf("select condition must be i1, got %s", args[0].Type)
		}
		if args[1].Type.IsVoid() || !args[1].Type.Equal(args[2].Type) {
			return fmt.Errorf("select value types must match and be non-void")
		}
		return checkResult(args[1].Type)
	case OpCall:
		var ft *Type
		if in.Callee != nil && in.Indirect != nil {
			return fmt.Errorf("call has both direct and indirect callee")
		}
		if in.Callee != nil {
			if !funcs[in.Callee] {
				return fmt.Errorf("callee @%s is not in module", in.Callee.Name)
			}
			ft = in.Callee.Type
		} else if in.Indirect != nil {
			if !in.Indirect.Type.IsPtr() || in.Indirect.Type.Elem == nil || in.Indirect.Type.Elem.Kind != FuncKind {
				return fmt.Errorf("indirect callee must be pointer to function")
			}
			ft = in.Indirect.Type.Elem
		} else {
			return fmt.Errorf("call has no callee")
		}
		if ft == nil || ft.Kind != FuncKind || len(args) < len(ft.Params) || (!ft.Variadic && len(args) != len(ft.Params)) {
			return fmt.Errorf("call argument count %d does not match function type", len(args))
		}
		for i, pt := range ft.Params {
			if !args[i].Type.Equal(pt) {
				return fmt.Errorf("call arg %d type %s, want %s", i, args[i].Type, pt)
			}
		}
		for _, a := range args[len(ft.Params):] {
			if a.Type.IsVoid() || a.Type.Kind == FuncKind {
				return fmt.Errorf("variadic argument has invalid type %s", a.Type)
			}
		}
		if ft.Ret.IsVoid() {
			if in.Result != nil {
				return fmt.Errorf("void call must not have a result")
			}
		} else if in.Result == nil || !in.Result.Type.Equal(ft.Ret) {
			return fmt.Errorf("call result type does not match return type %s", ft.Ret)
		}
		return nil
	case OpBr:
		if len(args) != 0 || in.Result != nil {
			return fmt.Errorf("br takes no operands and no result")
		}
		return blockInFn(in.Target, "br")
	case OpCondBr:
		if err := checkArgCount(1); err != nil {
			return err
		}
		if in.Result != nil || !args[0].Type.Equal(I1) {
			return fmt.Errorf("condbr needs i1 condition and no result")
		}
		if err := blockInFn(in.True, "condbr true"); err != nil {
			return err
		}
		return blockInFn(in.False, "condbr false")
	case OpSwitch:
		if err := checkArgCount(1); err != nil {
			return err
		}
		if in.Result != nil || !args[0].Type.IsInt() {
			return fmt.Errorf("switch needs integer operand and no result")
		}
		if err := blockInFn(in.Default, "switch default"); err != nil {
			return err
		}
		seen := map[int64]bool{}
		for _, c := range in.Cases {
			if seen[c.Value] {
				return fmt.Errorf("duplicate switch case value %d", c.Value)
			}
			seen[c.Value] = true
			if err := blockInFn(c.Dest, "switch case"); err != nil {
				return err
			}
		}
		return nil
	case OpRet:
		if in.Result != nil {
			return fmt.Errorf("ret must not have a result")
		}
		ret := fn.Type.Ret
		if ret.IsVoid() {
			if len(args) != 0 {
				return fmt.Errorf("void function ret must not have a value")
			}
			return nil
		}
		if len(args) != 1 {
			return fmt.Errorf("non-void ret needs exactly one value")
		}
		if !args[0].Type.Equal(ret) {
			return fmt.Errorf("ret value type %s, want %s", args[0].Type, ret)
		}
		return nil
	case OpUnreachable:
		if len(args) != 0 || in.Result != nil {
			return fmt.Errorf("unreachable takes no operands/result")
		}
		return nil
	}
	return fmt.Errorf("unknown opcode %d", in.Op)
}

// VerifyValue reports whether v is a well-formed scalar/pointer value of type
// t in the context of this module (helper for tests/passes).
func (m *Module) VerifyValue(v *Value, t *Type) error {
	if v == nil {
		return fmt.Errorf("nil value")
	}
	if err := t.Validate(); err != nil {
		return err
	}
	if !v.Type.Equal(t) {
		return fmt.Errorf("value %s has type %s, want %s", v, v.Type, t)
	}
	return nil
}

// TypeBitWidth is a convenience wrapper around Type.BitWidthOf.
func TypeBitWidth(t *Type, ti *TargetInfo) int {
	ptr := 32
	if ti != nil && ti.PointerBits > 0 {
		ptr = ti.PointerBits
	}
	return t.BitWidthOf(ptr)
}

// Ensure bits import is retained for future width helpers.
var _ = bits.UintSize
