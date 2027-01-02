package core

import "goc/core/alias"

// Cross-block must-available load CSE. A load of a scalar from a pointer key
// may reuse an earlier load result when every path to it passes through that
// load and no intervening store, call, inline asm, or volatile access can
// observe or modify may-aliasing memory. The forward dataflow starts with
// incomplete predecessor sets ignored (top) and intersects incoming states at
// joins, so loop backedges correctly kill values that a loop body may store.
// Alias/barrier queries use the shared alias.MemoryEffects interface.

type loadCell struct {
	value *Value
	typ   *Type
	loc   alias.Location
}

type loadKeyMeta struct {
	loc alias.Location
}

func loadCellsEqual(a, b loadCell) bool {
	return a.value == b.value && a.typ == b.typ
}

func cloneLoadState(in map[string]loadCell) map[string]loadCell {
	out := make(map[string]loadCell, len(in))
	for k, c := range in {
		out[k] = c
	}
	return out
}

func loadStatesEqual(a, b map[string]loadCell) bool {
	if len(a) != len(b) {
		return false
	}
	for k, ca := range a {
		cb, ok := b[k]
		if !ok || !loadCellsEqual(ca, cb) {
			return false
		}
	}
	return true
}

func meetLoadStates(a, b map[string]loadCell) map[string]loadCell {
	if len(a) == 0 || len(b) == 0 {
		return map[string]loadCell{}
	}
	if len(a) > len(b) {
		a, b = b, a
	}
	out := make(map[string]loadCell, len(a))
	for k, ca := range a {
		if cb, ok := b[k]; ok && loadCellsEqual(ca, cb) {
			out[k] = ca
		}
	}
	return out
}

func transferLoadState(in map[string]loadCell, b *Block,
	meta map[string]loadKeyMeta, tracked map[string]bool,
	rewrite bool, repl map[*Value]*Value, resolve func(*Value) *Value) map[string]loadCell {
	out := cloneLoadState(in)
	ca := newCoreAlias(resolve)
	fx := ca.effects
	clearAll := func() {
		if len(out) != 0 {
			out = map[string]loadCell{}
		}
	}
	for _, ins := range b.Instrs {
		if ins == nil {
			continue
		}
		switch ins.Op {
		case OpCall, OpInlineAsm:
			eff := alias.CallEffect()
			if ins.Op == OpInlineAsm {
				eff = alias.InlineAsmEffect()
			}
			if fx.IsBarrier(eff) {
				clearAll()
			}
		case OpLoad:
			var eff alias.Effect
			if len(ins.Args) == 1 && ins.Args[0] != nil {
				eff = ca.loadEffect(ins.Args[0], ins.Align, ins.Volatile)
			} else {
				eff = alias.UnknownEffect()
			}
			if fx.IsBarrier(eff) {
				clearAll()
				continue
			}
			if ins.Result == nil || ins.Result.Type == nil || ins.Result.Type.IsPtr() ||
				len(ins.Args) != 1 || ins.Args[0] == nil {
				continue
			}
			ptr := ins.Args[0]
			if resolve != nil {
				ptr = resolve(ptr)
			}
			key := memoryPtrKey(ptr, resolve)
			if !tracked[key] {
				continue
			}
			if cell, ok := out[key]; ok && cell.value != nil && cell.typ != nil &&
				ins.Result.Type.Equal(cell.typ) {
				if rewrite {
					repl[ins.Result] = cell.value
				}
				continue
			}
			km := meta[key]
			out[key] = loadCell{
				value: ins.Result,
				typ:   ins.Result.Type,
				loc:   km.loc,
			}
		case OpStore:
			if len(ins.Args) != 2 || ins.Args[0] == nil {
				clearAll()
				continue
			}
			ptr := ins.Args[0]
			if resolve != nil {
				ptr = resolve(ptr)
			}
			acc := ca.storeAccess(ptr, ins.Align, ins.Volatile)
			eff := alias.AccessEffect(acc)
			if fx.IsBarrier(eff) {
				clearAll()
				continue
			}
			for k, cell := range out {
				if fx.MayClobber(eff, cell.loc) {
					delete(out, k)
				}
			}
		}
	}
	return out
}

func loadBlockInState(b *Block, entry *Block, cfg *CFG, bidx map[*Block]int,
	outState []map[string]loadCell, valid []bool) map[string]loadCell {
	if b == entry {
		return nil
	}
	var in map[string]loadCell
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
			in = meetLoadStates(in, outState[pi])
		}
	}
	if !have {
		return nil
	}
	return in
}

func runCFGLoadCSE(fn *Function, repl map[*Value]*Value, resolve func(*Value) *Value) bool {
	if fn == nil || len(fn.Blocks) < 2 || fn.Entry == nil {
		return false
	}
	ca := newCoreAlias(resolve)
	// Only track keys that actually occur in at least two loads. This keeps
	// the sparse dataflow state small in large functions full of one-off
	// memory reads.
	meta := map[string]loadKeyMeta{}
	loadsPerKey := map[string]int{}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, ins := range b.Instrs {
			if ins == nil || ins.Op != OpLoad || ins.Volatile || ins.Result == nil ||
				ins.Result.Type == nil || ins.Result.Type.IsPtr() ||
				len(ins.Args) != 1 || ins.Args[0] == nil {
				continue
			}
			ptr := ins.Args[0]
			if resolve != nil {
				ptr = resolve(ptr)
			}
			key := memoryPtrKey(ptr, resolve)
			if loadsPerKey[key] == 0 {
				meta[key] = loadKeyMeta{loc: ca.location(ptr, ins.Align)}
			}
			loadsPerKey[key]++
		}
	}
	tracked := map[string]bool{}
	for k, n := range loadsPerKey {
		if n >= 2 {
			tracked[k] = true
		}
	}
	if len(tracked) == 0 {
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
	outState := make([]map[string]loadCell, n)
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
		in := loadBlockInState(b, fn.Entry, cfg, bidx, outState, valid)
		out := transferLoadState(in, b, meta, tracked, false, nil, resolve)
		if valid[bi] && loadStatesEqual(out, outState[bi]) {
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
		in := loadBlockInState(b, fn.Entry, cfg, bidx, outState, valid)
		// Count rewrites by observing repl length before/after; transfer only
		// adds replacements for redundant loads.
		before := len(repl)
		transferLoadState(in, b, meta, tracked, true, repl, resolve)
		if len(repl) > before {
			changed = true
		}
	}
	return changed
}
