package core

// Cross-block must-available store value forwarding. A load can be replaced
// by a stored value when every path to the load has stored the same value to
// the exact same pointer key and no intervening call, opaque asm, volatile
// access, or may-alias store killed it. The analysis is a small forward
// dataflow over typed pointer keys. Only scalar (non-pointer) loads are
// forwarded so pointer-key expressions remain stable while rewriting uses.
//
// States are sparse maps: a missing key means "not available" (bottom), and
// only keys that are concrete on all incoming paths are stored. Top is implicit
// at the start of the worklist (an unprocessed predecessor contributes no
// constraint), so large functions do not pay for a dense block x key matrix.

type memCell struct {
	value *Value
	typ   *Type
}

type memKeyMeta struct {
	root   string
	rootOK bool
}

func memCellSame(a, b memCell) bool {
	if a.typ == nil || b.typ == nil || !a.typ.Equal(b.typ) {
		return false
	}
	ident := func(v *Value) *Value { return v }
	return simplifyValueKey(a.value, ident) == simplifyValueKey(b.value, ident)
}

func cloneMemState(in map[string]memCell) map[string]memCell {
	out := make(map[string]memCell, len(in))
	for k, c := range in {
		out[k] = c
	}
	return out
}

func memStatesEqual(a, b map[string]memCell) bool {
	if len(a) != len(b) {
		return false
	}
	for k, ca := range a {
		cb, ok := b[k]
		if !ok || !memCellSame(ca, cb) {
			return false
		}
	}
	return true
}

// meetMemStates intersects two available-store maps: a key survives only when
// both paths have the same concrete value for it.
func meetMemStates(a, b map[string]memCell) map[string]memCell {
	if len(a) == 0 || len(b) == 0 {
		return map[string]memCell{}
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	out := make(map[string]memCell, len(a))
	for k, ca := range a {
		if cb, ok := b[k]; ok && memCellSame(ca, cb) {
			out[k] = ca
		}
	}
	return out
}

// transferMemState applies one block's memory effects to an entry state.
// When rewrite is true, matching scalar loads are recorded in repl.
func transferMemState(in map[string]memCell, b *Block,
	meta map[string]memKeyMeta, storeKey map[*Instr]string,
	rewrite bool, repl map[*Value]*Value, resolve func(*Value) *Value) (map[string]memCell, bool) {
	out := cloneMemState(in)
	changed := false
	clearAll := func() {
		if len(out) != 0 {
			out = make(map[string]memCell)
		}
	}
	for _, ins := range b.Instrs {
		if ins == nil {
			continue
		}
		switch ins.Op {
		case OpCall, OpInlineAsm:
			clearAll()
		case OpLoad:
			if ins.Volatile {
				clearAll()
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
			if !ok || cell.value == nil || cell.typ == nil {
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
				clearAll()
				continue
			}
			key := storeKey[ins]
			if key == "" || len(ins.Args) != 2 || ins.Args[1] == nil {
				continue
			}
			km := meta[key]
			for k := range out {
				if k == key {
					continue
				}
				other := meta[k]
				if memoryRootsMayAlias(other.root, other.rootOK, km.root, km.rootOK) {
					delete(out, k)
				}
			}
			val := ins.Args[1]
			if resolve != nil {
				val = resolve(val)
			}
			if val == nil || val.Type == nil {
				delete(out, key)
				continue
			}
			out[key] = memCell{value: val, typ: val.Type}
		}
	}
	return out, changed
}

func memBlockInState(b *Block, entry *Block, cfg *CFG, bidx map[*Block]int,
	outState []map[string]memCell, valid []bool) map[string]memCell {
	if b == entry {
		return nil
	}
	var in map[string]memCell
	have := false
	for _, p := range cfg.Preds[b] {
		pi, ok := bidx[p]
		if !ok || !valid[pi] {
			continue
		}
		if !have {
			in = outState[pi]
			have = true
		} else {
			in = meetMemStates(in, outState[pi])
		}
	}
	if !have {
		return nil
	}
	return in
}

// runCFGMemoryOpt forwards scalar load results across basic blocks when a
// single stored value is must-available on every incoming path.
func runCFGMemoryOpt(fn *Function, repl map[*Value]*Value, resolve func(*Value) *Value) bool {
	if fn == nil || len(fn.Blocks) < 2 || fn.Entry == nil {
		return false
	}
	meta := map[string]memKeyMeta{}
	storeKey := map[*Instr]string{}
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
			keySet[key] = true
		}
	}
	if len(keySet) == 0 {
		return false
	}
	cfg := BuildCFG(fn)
	n := len(fn.Blocks)
	bidx := make(map[*Block]int, n)
	for i, b := range fn.Blocks {
		if b != nil {
			bidx[b] = i
		}
	}
	entryIdx, ok := bidx[fn.Entry]
	if !ok {
		return false
	}
	outState := make([]map[string]memCell, n)
	valid := make([]bool, n)
	inQueue := make([]bool, n)
	queue := make([]int, 0, n)
	queue = append(queue, entryIdx)
	inQueue[entryIdx] = true
	for head := 0; head < len(queue); head++ {
		bi := queue[head]
		inQueue[bi] = false
		b := fn.Blocks[bi]
		if b == nil {
			continue
		}
		in := memBlockInState(b, fn.Entry, cfg, bidx, outState, valid)
		out, _ := transferMemState(in, b, meta, storeKey, false, nil, resolve)
		if valid[bi] && memStatesEqual(out, outState[bi]) {
			continue
		}
		valid[bi] = true
		outState[bi] = out
		for _, s := range cfg.Succs[b] {
			si, ok := bidx[s]
			if !ok || inQueue[si] {
				continue
			}
			inQueue[si] = true
			queue = append(queue, si)
		}
	}
	changed := false
	for bi, b := range fn.Blocks {
		if b == nil || !valid[bi] {
			continue
		}
		in := memBlockInState(b, fn.Entry, cfg, bidx, outState, valid)
		_, bchanged := transferMemState(in, b, meta, storeKey, true, repl, resolve)
		if bchanged {
			changed = true
		}
	}
	return changed
}
