package core

// Cross-block must-available store value forwarding. A load can be replaced
// by a stored value when every path to the load has stored the same value to
// the exact same pointer key and no intervening call, opaque asm, volatile
// access, or may-alias store killed it. The analysis is a small forward
// dataflow over typed pointer keys with top -> concrete -> bottom cells.
// Only scalar (non-pointer) loads are forwarded so pointer-key expressions
// remain stable while rewriting uses.

type memCellState uint8

const (
	memBottom memCellState = iota
	memConcrete
	memTop
)

type memCell struct {
	state memCellState
	value *Value
	typ   *Type
}

type memKeyMeta struct {
	root   string
	rootOK bool
}

func memCellSame(a, b memCell) bool {
	if a.state != b.state {
		return false
	}
	if a.state != memConcrete {
		return true
	}
	if a.typ == nil || b.typ == nil || !a.typ.Equal(b.typ) {
		return false
	}
	ident := func(v *Value) *Value { return v }
	return simplifyValueKey(a.value, ident) == simplifyValueKey(b.value, ident)
}

func meetMemCell(a, b memCell) memCell {
	if a.state == memTop {
		return b
	}
	if b.state == memTop {
		return a
	}
	if a.state == memBottom || b.state == memBottom {
		return memCell{}
	}
	if memCellSame(a, b) {
		return a
	}
	return memCell{}
}

func cloneMemState(in map[string]memCell, keys []string) map[string]memCell {
	out := make(map[string]memCell, len(keys))
	for _, k := range keys {
		if c, ok := in[k]; ok {
			out[k] = c
		}
	}
	return out
}

func memStatesEqual(a, b map[string]memCell, keys []string) bool {
	for _, k := range keys {
		if !memCellSame(a[k], b[k]) {
			return false
		}
	}
	return true
}

func clearMemState(state map[string]memCell, keys []string) {
	for _, k := range keys {
		state[k] = memCell{}
	}
}

func meetMemStates(a, b map[string]memCell, keys []string) map[string]memCell {
	out := make(map[string]memCell, len(keys))
	for _, k := range keys {
		out[k] = meetMemCell(a[k], b[k])
	}
	return out
}

// transferMemState applies one block's memory effects to an entry state.
// When rewrite is true, matching scalar loads are recorded in repl.
func transferMemState(in map[string]memCell, b *Block, keys []string,
	meta map[string]memKeyMeta, storeKey map[*Instr]string,
	rewrite bool, repl map[*Value]*Value, resolve func(*Value) *Value) (map[string]memCell, bool) {
	out := cloneMemState(in, keys)
	changed := false
	for _, ins := range b.Instrs {
		if ins == nil {
			continue
		}
		switch ins.Op {
		case OpCall, OpInlineAsm:
			clearMemState(out, keys)
		case OpLoad:
			if ins.Volatile {
				clearMemState(out, keys)
				continue
			}
			if !rewrite || ins.Result == nil || ins.Result.Type == nil || ins.Result.Type.IsPtr() {
				continue
			}
			if len(ins.Args) != 1 || ins.Args[0] == nil {
				continue
			}
			ptr := ins.Args[0]
			if resolve != nil {
				ptr = resolve(ptr)
			}
			key := memoryPtrKey(ptr, resolve)
			cell, ok := out[key]
			if !ok || cell.state != memConcrete || cell.value == nil || cell.typ == nil {
				continue
			}
			if !ins.Result.Type.Equal(cell.typ) {
				continue
			}
			val := cell.value
			if resolve != nil {
				val = resolve(val)
			}
			if val != nil {
				repl[ins.Result] = val
				changed = true
			}
		case OpStore:
			if ins.Volatile {
				clearMemState(out, keys)
				continue
			}
			key := storeKey[ins]
			if key == "" || len(ins.Args) != 2 || ins.Args[1] == nil {
				continue
			}
			km := meta[key]
			for _, k := range keys {
				if k == key {
					continue
				}
				other := meta[k]
				if memoryRootsMayAlias(other.root, other.rootOK, km.root, km.rootOK) {
					out[k] = memCell{}
				}
			}
			val := ins.Args[1]
			if resolve != nil {
				val = resolve(val)
			}
			out[key] = memCell{state: memConcrete, value: val, typ: val.Type}
		}
	}
	return out, changed
}

// runCFGMemoryOpt forwards scalar load results across basic blocks when a
// single stored value is must-available on every incoming path.
func runCFGMemoryOpt(fn *Function, repl map[*Value]*Value, resolve func(*Value) *Value) bool {
	if fn == nil || len(fn.Blocks) < 2 {
		return false
	}
	meta := map[string]memKeyMeta{}
	storeKey := map[*Instr]string{}
	var keys []string
	keySet := map[string]bool{}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, ins := range b.Instrs {
			if ins == nil || ins.Op != OpStore || ins.Volatile || len(ins.Args) != 2 || ins.Args[0] == nil || ins.Args[1] == nil {
				continue
			}
			ptr := ins.Args[0]
			if resolve != nil {
				ptr = resolve(ptr)
			}
			key := memoryPtrKey(ptr, resolve)
			root, ok := memoryRoot(ptr, resolve, map[*Value]bool{})
			storeKey[ins] = key
			meta[key] = memKeyMeta{root: root, rootOK: ok}
			if !keySet[key] {
				keySet[key] = true
				keys = append(keys, key)
			}
		}
	}
	if len(keys) == 0 {
		return false
	}
	// The cross-block dataflow allocates per-block state maps and can become
	// quadratic on the large functions pulled in from goclib; forwarding is a
	// pure optimisation, so skip it for functions beyond this size.
	if len(fn.Blocks) > 48 || len(keys) > 24 {
		return false
	}
	cfg := BuildCFG(fn)
	n := len(fn.Blocks)
	bidx := map[*Block]int{}
	for i, b := range fn.Blocks {
		bidx[b] = i
	}
	topState := make(map[string]memCell, len(keys))
	for _, k := range keys {
		topState[k] = memCell{state: memTop}
	}
	outState := make([]map[string]memCell, n)
	for i := range outState {
		outState[i] = cloneMemState(topState, keys)
	}
	converged := false
	maxIter := len(fn.Blocks)*len(keys) + 64
	if maxIter > 512 {
		maxIter = 512
	}
	for iter := 0; iter < maxIter; iter++ {
		changed := false
		for bi, b := range fn.Blocks {
			var in map[string]memCell
			if b == fn.Entry || b == nil {
				in = map[string]memCell{}
			} else {
				preds := cfg.Preds[b]
				if len(preds) == 0 {
					in = map[string]memCell{}
				} else {
					first := preds[0]
					pi, ok := bidx[first]
					if !ok {
						in = map[string]memCell{}
					} else {
						in = outState[pi]
						for _, p := range preds[1:] {
							if pj, ok := bidx[p]; ok {
								in = meetMemStates(in, outState[pj], keys)
							}
						}
					}
				}
			}
			out, _ := transferMemState(in, b, keys, meta, storeKey, false, nil, resolve)
			if !memStatesEqual(out, outState[bi], keys) {
				outState[bi] = out
				changed = true
			}
		}
		if !changed {
			converged = true
			break
		}
	}
	if !converged {
		return false
	}
	changed := false
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		var in map[string]memCell
		if b == fn.Entry {
			in = map[string]memCell{}
		} else {
			preds := cfg.Preds[b]
			if len(preds) == 0 {
				in = map[string]memCell{}
			} else {
				first, ok := bidx[preds[0]]
				if !ok {
					in = map[string]memCell{}
				} else {
					in = outState[first]
					for _, p := range preds[1:] {
						if pj, ok := bidx[p]; ok {
							in = meetMemStates(in, outState[pj], keys)
						}
					}
				}
			}
		}
		_, bchanged := transferMemState(in, b, keys, meta, storeKey, true, repl, resolve)
		if bchanged {
			changed = true
		}
	}
	return changed
}
