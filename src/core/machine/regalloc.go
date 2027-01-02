package machine

import (
	"fmt"
	"sort"
)

// RegAllocSpec describes the target coloring parameters for AllocateRegisters.
type RegAllocSpec struct {
	// Class is the virtual register class handled by this allocation pass.
	Class RegClass
	// Palette lists allocatable physical register ids for Class, in preference
	// order.
	Palette []int
	// CallerSaved lists physical registers clobbered by OpCall. Virtual
	// registers live across a call are restricted to Palette\CallerSaved.
	CallerSaved map[int]bool
	// MaxSpills bounds the number of spill-and-retry iterations.
	MaxSpills int
}

// RegAllocResult is the coloring produced by AllocateRegisters.
type RegAllocResult struct {
	Color map[int]int // vreg id -> physical register id
	// Spills is kept as an alias of SpillRounds for compatibility with older
	// callers; new code should read SpillRounds.
	Spills       int
	SpillRounds  int
	SpilledVRegs []int // vregs selected for spilling, in round order
	ColoredVRegs int   // vregs assigned a color in the final graph
	ParamSpills  int   // incoming parameters spilled directly to slots
	Class        RegClass
	ParamColors  []int // physical color for each function parameter vreg, in order
}

// AllocateRegisters performs SSA register allocation by iterative graph
// coloring (Chaitin-Briggs with optimistic simplify and spill-and-retry).
// The function is preserved in SSA form: spilling introduces fresh vregs and
// explicit slot load/store instructions instead of breaking single definition.
// Colors are returned in the result; instruction operands keep their virtual
// register ids so target code can emit using the color map.
func AllocateRegisters(fn *Function, spec RegAllocSpec) (*RegAllocResult, error) {
	if fn == nil {
		return nil, fmt.Errorf("nil function")
	}
	if len(spec.Palette) == 0 {
		return nil, fmt.Errorf("empty register palette")
	}
	if spec.MaxSpills <= 0 {
		spec.MaxSpills = 64
	}
	seenPal := map[int]bool{}
	for _, r := range spec.Palette {
		if seenPal[r] {
			return nil, fmt.Errorf("duplicate palette register %d", r)
		}
		seenPal[r] = true
	}
	if len(fn.ParamSlots) == 0 && len(fn.Params) > 0 {
		fn.ParamSlots = make([]int, len(fn.Params))
		for i := range fn.ParamSlots {
			fn.ParamSlots[i] = -1
		}
	}
	spills := 0
	var spilledVRegs []int
	for round := 0; round <= spec.MaxSpills; round++ {
		lv := ComputeLiveness(fn)
		nodes, adj, callLive, err := buildInterference(fn, lv, spec)
		if err != nil {
			return nil, err
		}
		colors, spillV := colorGraph(fn, nodes, adj, callLive, spec)
		if spillV < 0 {
			paramSpills := 0
			res := &RegAllocResult{
				Color: colors, Spills: spills, SpillRounds: spills,
				SpilledVRegs: append([]int(nil), spilledVRegs...),
				ColoredVRegs: len(colors), Class: spec.Class,
			}
			for i, p := range fn.Params {
				if i < len(fn.ParamSlots) && fn.ParamSlots[i] >= 0 {
					res.ParamColors = append(res.ParamColors, -1)
					paramSpills++
					continue
				}
				c, ok := colors[p]
				if !ok {
					return nil, fmt.Errorf("parameter v%d was not colored", p)
				}
				res.ParamColors = append(res.ParamColors, c)
			}
			res.ParamSpills = paramSpills
			return res, nil
		}
		if spills >= spec.MaxSpills {
			return nil, fmt.Errorf("register allocation exceeded %d spill rounds (last spilled v%d)", spec.MaxSpills, spillV)
		}
		slot := fn.NewStackSlot(4, 4)
		slot.VReg = spillV
		spillVReg(fn, spillV, slot.ID)
		spilledVRegs = append(spilledVRegs, spillV)
		spills++
	}
	return nil, fmt.Errorf("register allocation did not converge")
}

func buildInterference(fn *Function, lv *Liveness, spec RegAllocSpec) (map[int]bool, []map[int]bool, map[int]bool, error) {
	nv := len(fn.VRegs)
	nodes := map[int]bool{}
	adj := make([]map[int]bool, nv)
	callLive := map[int]bool{}
	du := AnalyzeDefUse(fn)
	for v := range du.Defs {
		if v < 0 || v >= nv {
			return nil, nil, nil, fmt.Errorf("definition of bad vreg v%d", v)
		}
		if fn.VRegs[v].Class != spec.Class {
			return nil, nil, nil, fmt.Errorf("v%d has unsupported register class %s (allocator handles %s)", v, fn.VRegs[v].Class, spec.Class)
		}
		nodes[v] = true
	}
	for v := range du.Uses {
		if v < 0 || v >= nv {
			return nil, nil, nil, fmt.Errorf("use of bad vreg v%d", v)
		}
		if fn.VRegs[v].Class != spec.Class {
			return nil, nil, nil, fmt.Errorf("v%d has unsupported register class %s (allocator handles %s)", v, fn.VRegs[v].Class, spec.Class)
		}
		nodes[v] = true
	}
	addEdge := func(a, b int) {
		if a == b || a < 0 || b < 0 || a >= nv || b >= nv {
			return
		}
		if adj[a] == nil {
			adj[a] = map[int]bool{}
		}
		if adj[b] == nil {
			adj[b] = map[int]bool{}
		}
		adj[a][b] = true
		adj[b][a] = true
	}
	// Parameters are all defined simultaneously at function entry.
	for i := 0; i < len(fn.Params); i++ {
		for j := i + 1; j < len(fn.Params); j++ {
			addEdge(fn.Params[i], fn.Params[j])
		}
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		live := lv.LiveOut[bi].Clone()
		var phis []*Instr
		seenNonPhi := false
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			if in.Op == OpPhi {
				if !seenNonPhi {
					phis = append(phis, in)
				}
				continue
			}
			seenNonPhi = true
		}
		for ii := len(b.Instrs) - 1; ii >= 0; ii-- {
			in := b.Instrs[ii]
			if in == nil || in.Op == OpPhi {
				continue
			}
			var defs []int
			if in.Dst >= 0 {
				defs = append(defs, in.Dst)
			}
			if in.HasDstHi && in.DstHi >= 0 {
				defs = append(defs, in.DstHi)
			}
			isDef := func(v int) bool {
				for _, d := range defs {
					if d == v {
						return true
					}
				}
				return false
			}
			if in.Op == OpCall {
				live.ForEach(func(v int) {
					if !isDef(v) {
						callLive[v] = true
					}
				})
			}
			if len(defs) > 0 {
				for _, d := range defs {
					live.ForEach(func(v int) {
						if !isDef(v) {
							addEdge(d, v)
						}
					})
				}
				for i := 0; i < len(defs); i++ {
					for j := i + 1; j < len(defs); j++ {
						addEdge(defs[i], defs[j])
					}
				}
				for _, d := range defs {
					live = live.Clear(d)
				}
			}
			for _, a := range in.Args {
				if a.Kind == OpndReg {
					live = live.Set(a.Reg)
				}
			}
		}
		// All values simultaneously live at block entry (phi results plus
		// live-in values) interfere with each other.
		entry := lv.LiveIn[bi].Clone()
		for _, ph := range phis {
			if ph.Dst >= 0 {
				entry = entry.Set(ph.Dst)
			}
		}
		var vals []int
		entry.ForEach(func(v int) { vals = append(vals, v) })
		for i := 0; i < len(vals); i++ {
			for j := i + 1; j < len(vals); j++ {
				addEdge(vals[i], vals[j])
			}
		}
	}
	return nodes, adj, callLive, nil
}

func colorGraph(fn *Function, nodes map[int]bool, adj []map[int]bool, callLive map[int]bool, spec RegAllocSpec) (map[int]int, int) {
	allowed := make(map[int][]int, len(nodes))
	for v := range nodes {
		list := make([]int, 0, len(spec.Palette))
		for _, r := range spec.Palette {
			if callLive[v] && spec.CallerSaved[r] {
				continue
			}
			list = append(list, r)
		}
		allowed[v] = list
	}
	ids := make([]int, 0, len(nodes))
	for v := range nodes {
		ids = append(ids, v)
	}
	sort.Ints(ids)
	active := make(map[int]bool, len(nodes))
	for _, v := range ids {
		active[v] = true
	}
	du := AnalyzeDefUse(fn)
	cost := func(v int) int {
		c := du.UseCount(v) + 1
		if v >= 0 && v < len(fn.VRegs) && fn.VRegs[v] != nil {
			// Prefer spilling small-width temporaries when costs tie.
			if fn.VRegs[v].Bits > 0 && fn.VRegs[v].Bits < 32 {
				c--
			}
		}
		return c
	}
	var stack []int
	remaining := len(active)
	for remaining > 0 {
		found := -1
		var spillCandidate = -1
		bestCost := int(^uint(0) >> 1)
		for _, v := range ids {
			if !active[v] {
				continue
			}
			deg := 0
			for u := range adj[v] {
				if active[u] {
					deg++
				}
			}
			if deg < len(allowed[v]) {
				found = v
				break
			}
			c := cost(v)
			if c < bestCost {
				bestCost = c
				spillCandidate = v
			}
		}
		if found < 0 {
			if spillCandidate < 0 {
				return nil, -1
			}
			return nil, spillCandidate
		}
		delete(active, found)
		stack = append(stack, found)
		remaining--
	}
	colors := map[int]int{}
	for i := len(stack) - 1; i >= 0; i-- {
		v := stack[i]
		used := map[int]bool{}
		for u := range adj[v] {
			if c, ok := colors[u]; ok {
				used[c] = true
			}
		}
		chosen := -1
		for _, r := range allowed[v] {
			if !used[r] {
				chosen = r
				break
			}
		}
		if chosen < 0 {
			// This should be rare with optimistic simplification and
			// non-uniform palettes; retry by spilling this vreg.
			return nil, v
		}
		colors[v] = chosen
	}
	return colors, -1
}

func cloneSpillVReg(fn *Function, old int) int {
	ov := fn.VRegs[old]
	nv := fn.NewVReg(ov.Class, ov.Bits, ov.Signed, ov.Ptr, "")
	return nv.ID
}

// spillVReg rewrites all uses and definitions of vreg old to load/store via
// slot while keeping the function in SSA form.
func spillVReg(fn *Function, old, slot int) {
	if fn == nil || old < 0 || old >= len(fn.VRegs) {
		return
	}
	slotOp := StackOperand(slot)
	store := func(valReg int) *Instr {
		return &Instr{Op: OpStore, Width: 32, Dst: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []Operand{slotOp, Reg(valReg)}}
	}
	load := func(dst int) *Instr {
		return &Instr{Op: OpLoad, Width: 32, Signed: true, Dst: dst, Target: -1, True: -1, False: -1, Default: -1,
			Args: []Operand{slotOp}}
	}
	// Parameters: record that the incoming argument is stored directly to the
	// spill slot in the prologue; the parameter vreg itself leaves the
	// register allocation graph and uses are rewritten to loads below.
	entryStores := map[int][]*Instr{}
	if len(fn.ParamSlots) < len(fn.Params) {
		ps := make([]int, len(fn.Params))
		for i := range ps {
			if i < len(fn.ParamSlots) {
				ps[i] = fn.ParamSlots[i]
			} else {
				ps[i] = -1
			}
		}
		fn.ParamSlots = ps
	}
	for i, p := range fn.Params {
		if p == old {
			fn.ParamSlots[i] = slot
		}
	}
	// Phi definitions: give the phi a fresh result and store it after the phi
	// group. Phi operands equal to old are loaded in the predecessor block.
	predLoads := map[int][]*Instr{}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != OpPhi {
				continue
			}
			if in.Dst == old {
				d := cloneSpillVReg(fn, old)
				in.Dst = d
				entryStores[bi] = append(entryStores[bi], store(d))
			}
			for pi := range in.Phi {
				inc := &in.Phi[pi]
				if inc.Value.Kind == OpndReg && inc.Value.Reg == old {
					u := cloneSpillVReg(fn, old)
					inc.Value = Reg(u)
					// A phi predecessor must be an existing predecessor block;
					// load before its terminator.
					if inc.Block >= 0 && inc.Block < len(fn.Blocks) {
						predLoads[inc.Block] = append(predLoads[inc.Block], load(u))
					}
				}
			}
		}
	}
	// Rewrite body instructions: split into new instruction slices.
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		oldInstrs := b.Instrs
		newInstrs := make([]*Instr, 0, len(oldInstrs)+4)
		// Keep leading phis first.
		pi := 0
		for pi < len(oldInstrs) && oldInstrs[pi] != nil && oldInstrs[pi].Op == OpPhi {
			newInstrs = append(newInstrs, oldInstrs[pi])
			pi++
		}
		for _, st := range entryStores[bi] {
			newInstrs = append(newInstrs, st)
		}
		for ; pi < len(oldInstrs); pi++ {
			in := oldInstrs[pi]
			if in == nil {
				continue
			}
			// Load spilled value before each instruction that uses it.
			var needLoad int = -1
			for ai := range in.Args {
				a := &in.Args[ai]
				if a.Kind == OpndReg && a.Reg == old {
					if needLoad < 0 {
						needLoad = cloneSpillVReg(fn, old)
						newInstrs = append(newInstrs, load(needLoad))
					}
					a.Reg = needLoad // preserve operand offset (e.g. pair hi load)
				}
			}
			var storesAfter []*Instr
			if in.Dst == old {
				d := cloneSpillVReg(fn, old)
				in.Dst = d
				storesAfter = append(storesAfter, store(d))
			}
			if in.HasDstHi && in.DstHi == old {
				d := cloneSpillVReg(fn, old)
				in.DstHi = d
				storesAfter = append(storesAfter, store(d))
			}
			newInstrs = append(newInstrs, in)
			newInstrs = append(newInstrs, storesAfter...)
		}
		b.Instrs = newInstrs
	}
	// Insert phi-edge loads before predecessor terminators.
	for pred, loads := range predLoads {
		if pred < 0 || pred >= len(fn.Blocks) || fn.Blocks[pred] == nil {
			continue
		}
		b := fn.Blocks[pred]
		if len(b.Instrs) == 0 {
			b.Instrs = append(b.Instrs, loads...)
			continue
		}
		pos := len(b.Instrs) - 1
		ins := make([]*Instr, 0, len(b.Instrs)+len(loads))
		ins = append(ins, b.Instrs[:pos]...)
		ins = append(ins, loads...)
		ins = append(ins, b.Instrs[pos:]...)
		b.Instrs = ins
	}
}
