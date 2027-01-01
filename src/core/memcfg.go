package core

import "strings"

// Cross-block must-available store value forwarding. A load can be replaced
// by a stored value when every path to the load has stored the same value to
// the exact same pointer key and no intervening call, opaque asm, volatile
// access, or may-alias store killed it. The analysis is a small forward
// dataflow over typed pointer keys. Only scalar (non-pointer) loads are
// forwarded so pointer-key expressions remain stable while rewriting uses.
//
// Fresh allocas are tracked with flow-sensitive escape state: a store through
// an unknown pointer cannot alias a local alloca until its address has escaped
// (passed to a call, stored into memory, or converted to an integer). Calls
// already invalidate available values, but marking their pointer arguments as
// escaped keeps later unknown accesses conservative.

type memCell struct {
	value *Value
	typ   *Type
}

type memKeyMeta struct {
	root   string
	rootOK bool
}

type memState struct {
	vals    map[string]memCell
	escaped map[string]bool
}

func newMemState() memState {
	return memState{}
}

func cloneMemState(in memState) memState {
	out := memState{
		vals:    make(map[string]memCell, len(in.vals)),
		escaped: make(map[string]bool, len(in.escaped)),
	}
	for k, c := range in.vals {
		out.vals[k] = c
	}
	for k, v := range in.escaped {
		out.escaped[k] = v
	}
	return out
}

func clearMemValues(s *memState) {
	if len(s.vals) != 0 {
		s.vals = make(map[string]memCell)
	}
}

func memCellSame(a, b memCell) bool {
	if a.typ == nil || b.typ == nil || !a.typ.Equal(b.typ) {
		return false
	}
	ident := func(v *Value) *Value { return v }
	return simplifyValueKey(a.value, ident) == simplifyValueKey(b.value, ident)
}

func memStateSame(a, b memState) bool {
	if len(a.vals) != len(b.vals) || len(a.escaped) != len(b.escaped) {
		return false
	}
	for k, ca := range a.vals {
		cb, ok := b.vals[k]
		if !ok || !memCellSame(ca, cb) {
			return false
		}
	}
	for k := range a.escaped {
		if !b.escaped[k] {
			return false
		}
	}
	return true
}

// meetMemState intersects available values (same value on all incoming paths)
// and unions escape flags (escaped on any incoming path).
func meetMemState(a, b memState) memState {
	out := memState{}
	if len(a.vals) != 0 && len(b.vals) != 0 {
		small, large := a.vals, b.vals
		if len(small) > len(large) {
			small, large = large, small
		}
		out.vals = make(map[string]memCell, len(small))
		for k, ca := range small {
			if cb, ok := large[k]; ok && memCellSame(ca, cb) {
				out.vals[k] = ca
			}
		}
	}
	if len(a.escaped) != 0 || len(b.escaped) != 0 {
		out.escaped = make(map[string]bool, len(a.escaped)+len(b.escaped))
		for k := range a.escaped {
			out.escaped[k] = true
		}
		for k := range b.escaped {
			out.escaped[k] = true
		}
	}
	return out
}

func collectAllocaRoots(v *Value, resolve func(*Value) *Value, out map[string]bool, seen map[*Value]bool) {
	if resolve != nil {
		v = resolve(v)
	}
	if v == nil || seen[v] {
		return
	}
	seen[v] = true
	if root, ok := memoryRoot(v, resolve, map[*Value]bool{}); ok {
		if strings.HasPrefix(root, "alloca:") {
			out[root] = true
		}
		return
	}
	if v.Def == nil {
		return
	}
	switch v.Def.Op {
	case OpGEP, OpBitCast:
		for _, a := range v.Def.Args {
			collectAllocaRoots(a, resolve, out, seen)
		}
	case OpPhi:
		for _, inc := range v.Def.Incoming {
			collectAllocaRoots(inc.Value, resolve, out, seen)
		}
	case OpSelect:
		for _, a := range v.Def.Args {
			collectAllocaRoots(a, resolve, out, seen)
		}
	}
}

func markPtrEscape(esc map[string]bool, v *Value, resolve func(*Value) *Value) {
	if v == nil || v.Type == nil || !v.Type.IsPtr() {
		return
	}
	collectAllocaRoots(v, resolve, esc, map[*Value]bool{})
}

func memAliasForStore(km, other memKeyMeta, escaped map[string]bool) bool {
	if km.rootOK && other.rootOK {
		return km.root == other.root
	}
	if km.rootOK {
		if strings.HasPrefix(km.root, "alloca:") {
			return escaped[km.root]
		}
		return true
	}
	if other.rootOK {
		if strings.HasPrefix(other.root, "alloca:") {
			return escaped[other.root]
		}
		return true
	}
	return true
}

// transferMemState applies one block's memory effects to an entry state.
// When rewrite is true, matching scalar loads are recorded in repl.
func transferMemState(in memState, b *Block,
	meta map[string]memKeyMeta, storeKey map[*Instr]string,
	rewrite bool, repl map[*Value]*Value, resolve func(*Value) *Value) (memState, bool) {
	out := cloneMemState(in)
	if out.vals == nil {
		out.vals = map[string]memCell{}
	}
	if out.escaped == nil {
		out.escaped = map[string]bool{}
	}
	changed := false
	for _, ins := range b.Instrs {
		if ins == nil {
			continue
		}
		switch ins.Op {
		case OpCall, OpInlineAsm:
			clearMemValues(&out)
			for _, a := range ins.Args {
				markPtrEscape(out.escaped, a, resolve)
			}
		case OpPtrToInt:
			for _, a := range ins.Args {
				markPtrEscape(out.escaped, a, resolve)
			}
		case OpLoad:
			if ins.Volatile {
				clearMemValues(&out)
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
			cell, ok := out.vals[key]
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
				clearMemValues(&out)
				continue
			}
			key := storeKey[ins]
			if key == "" || len(ins.Args) != 2 || ins.Args[1] == nil {
				continue
			}
			km := meta[key]
			for k := range out.vals {
				if k == key {
					continue
				}
				other := meta[k]
				if memAliasForStore(km, other, out.escaped) {
					delete(out.vals, k)
				}
			}
			val := ins.Args[1]
			markPtrEscape(out.escaped, val, resolve)
			if resolve != nil {
				val = resolve(val)
			}
			if val == nil || val.Type == nil {
				delete(out.vals, key)
				continue
			}
			out.vals[key] = memCell{value: val, typ: val.Type}
		}
	}
	return out, changed
}

func memBlockInState(b *Block, entry *Block, cfg *CFG, bidx map[*Block]int,
	outState []memState, valid []bool) memState {
	if b == entry {
		return newMemState()
	}
	var in memState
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
			in = meetMemState(in, outState[pi])
		}
	}
	if !have {
		return newMemState()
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
	outState := make([]memState, n)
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
		if valid[bi] && memStateSame(out, outState[bi]) {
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
