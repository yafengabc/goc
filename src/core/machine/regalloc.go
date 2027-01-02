package machine

import (
	"fmt"
	"sort"
	"strings"
)

// RegAllocSpec describes the target coloring parameters for AllocateRegisters.
type RegAllocSpec struct {
	// Class is the virtual register class handled by this allocation pass.
	Class RegClass
	// Classes optionally lists additional classes sharing this spec's physical
	// register file (for example FPR32 and FPR64 both live in XMM registers).
	// Members of one spec interfere with each other and are colored together.
	Classes []RegClass
	// Palette lists allocatable physical register ids for Class, in preference
	// order.
	Palette []int
	// CallClobber lists physical registers clobbered by OpCall. Virtual
	// registers live across a call are restricted to Palette\CallClobber.
	// If both CallClobber and the legacy CallerSaved alias are set, their
	// union is used.
	CallClobber map[int]bool
	// CallerSaved is the legacy alias for CallClobber; new target specs should
	// use CallClobber.
	CallerSaved map[int]bool
	// Precolored fixes a vreg to a specific physical register. The register
	// must be in Palette and of Class; conflicting or call-live caller-saved
	// precolors are rejected. Precolored vregs are never spilled.
	Precolored map[int]int
	// SpillCost optionally overrides the default spill heuristic.
	SpillCost SpillCostFunc
	// SpillSlot optionally constrains spill slot size/alignment.
	SpillSlot SpillSlotHook
	// CallSlotArgs allows spilled values used as call arguments to be passed
	// as private stack-slot operands (OpndSlot) instead of reload temporaries.
	// Targets whose call emitter supports slot operands (x64) enable it; other
	// targets keep the reload path.
	CallSlotArgs bool
	// OptimisticColor enables Briggs-style optimistic coloring with a degree
	// worklist (faster and fewer spills on large functions such as goclib).
	// Targets that gate output snapshots keep the original Chaitin order.
	OptimisticColor bool
	// Reserved extension hooks for future allocation passes (currently stored
	// but not invoked): coalescing, rematerialization, and shrink-wrapping.
	Coalescing     CoalescingPolicy
	Rematerializer RematerializationHook
	ShrinkWrap     *ShrinkWrapPolicy
	// MaxSpills bounds the number of spill-and-retry iterations.
	MaxSpills int
}

func (spec RegAllocSpec) callClobberRegs() map[int]bool {
	out := map[int]bool{}
	for r := range spec.CallClobber {
		out[r] = true
	}
	for r := range spec.CallerSaved {
		out[r] = true
	}
	return out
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
	// Classes lists every register class handled by a multi-class allocation
	// (single-class AllocateRegisters leaves it nil for compatibility).
	Classes     []RegClass
	ParamColors []int // physical color for each function parameter vreg, in order
}

// AllocateRegisters performs SSA register allocation by iterative graph
// coloring (Chaitin-Briggs with optimistic simplify and spill-and-retry).
// The function is preserved in SSA form: spilling introduces fresh vregs and
// explicit slot load/store instructions instead of breaking single definition.
// Colors are returned in the result; instruction operands keep their virtual
// register ids so target code can emit using the color map.
func AllocateRegisters(fn *Function, spec RegAllocSpec) (*RegAllocResult, error) {
	return allocateRegisters(fn, []RegAllocSpec{spec}, spec.Class)
}

// AllocateRegistersForClasses allocates several register classes in one pass.
// Register classes own disjoint physical register files (for example x64 GPR
// and XMM), so interference edges only connect vregs of the same class and each
// class is colored with its own palette/call-clobber/precolor rules.
func AllocateRegistersForClasses(fn *Function, specs []RegAllocSpec) (*RegAllocResult, error) {
	if len(specs) == 0 {
		return nil, fmt.Errorf("empty register allocation spec list")
	}
	seenClass := map[RegClass]bool{}
	for _, s := range specs {
		if seenClass[s.Class] {
			return nil, fmt.Errorf("duplicate register allocation class %s", s.Class)
		}
		seenClass[s.Class] = true
	}
	return allocateRegisters(fn, specs, specs[0].Class)
}

func allocateRegisters(fn *Function, list []RegAllocSpec, primaryClass RegClass) (*RegAllocResult, error) {
	if fn == nil {
		return nil, fmt.Errorf("nil function")
	}
	specs := make(map[RegClass]RegAllocSpec, len(list))
	classes := make([]RegClass, 0, len(list))
	globalPal := map[int]RegClass{}
	maxSpills := 0
	for _, raw := range list {
		spec := raw
		if len(spec.Palette) == 0 {
			return nil, fmt.Errorf("empty register palette")
		}
		if spec.MaxSpills <= 0 {
			spec.MaxSpills = 64
		}
		if spec.MaxSpills > maxSpills {
			maxSpills = spec.MaxSpills
		}
		members := append([]RegClass{spec.Class}, spec.Classes...)
		seenMember := map[RegClass]bool{}
		for _, c := range members {
			if seenMember[c] {
				return nil, fmt.Errorf("duplicate register allocation class %s", c)
			}
			if _, exists := specs[c]; exists {
				return nil, fmt.Errorf("duplicate register allocation class %s", c)
			}
			seenMember[c] = true
		}
		if len(members) > 1 && len(spec.Classes) > 0 {
			// Normalize aliases so group comparisons use spec.Class.
			spec.Classes = append([]RegClass(nil), spec.Classes...)
		}
		seenPal := map[int]bool{}
		for _, r := range spec.Palette {
			if seenPal[r] {
				return nil, fmt.Errorf("duplicate palette register %d", r)
			}
			if prev, ok := globalPal[r]; ok && prev != spec.Class {
				return nil, fmt.Errorf("palette register %d shared by classes %s and %s", r, prev, spec.Class)
			}
			seenPal[r] = true
			globalPal[r] = spec.Class
		}
		for _, c := range members {
			specs[c] = spec
		}
		classes = append(classes, spec.Class)
	}
	sort.Slice(classes, func(i, j int) bool { return classes[i] < classes[j] })
	specHandles := func(spec RegAllocSpec, c RegClass) bool {
		if spec.Class == c {
			return true
		}
		for _, m := range spec.Classes {
			if m == c {
				return true
			}
		}
		return false
	}
	if len(fn.ParamSlots) == 0 && len(fn.Params) > 0 {
		fn.ParamSlots = make([]int, len(fn.Params))
		for i := range fn.ParamSlots {
			fn.ParamSlots[i] = -1
		}
	}
	// Validate precolored constraints up front so errors do not depend on
	// graph simplification/spill order.
	for _, cls := range classes {
		spec := specs[cls]
		seenPal := map[int]bool{}
		for _, r := range spec.Palette {
			seenPal[r] = true
		}
		for v, reg := range spec.Precolored {
			if v < 0 || v >= len(fn.VRegs) || fn.VRegs[v] == nil {
				return nil, fmt.Errorf("precolored vreg v%d is invalid", v)
			}
			if !specHandles(spec, fn.VRegs[v].Class) {
				return nil, fmt.Errorf("precolored v%d has class %s (allocator handles %s)", v, fn.VRegs[v].Class, spec.Class)
			}
			if !seenPal[reg] {
				return nil, fmt.Errorf("precolored v%d register %d is not in the palette", v, reg)
			}
			for i, p := range fn.Params {
				if p == v && i < len(fn.ParamSlots) && fn.ParamSlots[i] >= 0 {
					return nil, fmt.Errorf("precolored parameter v%d cannot also be pre-spilled", v)
				}
			}
		}
	}
	spills := 0
	var spilledVRegs []int
	// Reload/definition temporaries introduced by spillVReg are deliberately
	// excluded from further spill selection: spilling such a short-lived
	// temporary cannot reduce pressure at its use point (the reload still
	// needs a register there) and would loop forever choosing the same
	// low-cost temporary each round. Pressure must be relieved by spilling an
	// original long-lived value instead.
	spillExempt := map[int]bool{}
	for round := 0; round <= maxSpills; round++ {
		lv := ComputeLiveness(fn)
		nodes, adj, callLive, err := buildInterference(fn, lv, specs)
		if err != nil {
			return nil, err
		}
		for _, cls := range classes {
			spec := specs[cls]
			if err := validatePrecolored(fn, spec, adj, callLive, nodes, spec.callClobberRegs()); err != nil {
				return nil, err
			}
		}
		colors, spillV, err := colorGraphMulti(fn, nodes, adj, callLive, specs, classes, spillExempt)
		if err != nil {
			return nil, err
		}
		if spillV < 0 {
			paramSpills := 0
			res := &RegAllocResult{
				Color: colors, Spills: spills, SpillRounds: spills,
				SpilledVRegs: append([]int(nil), spilledVRegs...),
				ColoredVRegs: len(colors), Class: primaryClass,
			}
			if len(classes) > 1 || len(list) > 0 && len(list[0].Classes) > 0 {
				for _, cls := range classes {
					res.Classes = append(res.Classes, cls)
					res.Classes = append(res.Classes, specs[cls].Classes...)
				}
				sort.Slice(res.Classes, func(i, j int) bool { return res.Classes[i] < res.Classes[j] })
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
		if spillV < 0 || spillV >= len(fn.VRegs) || fn.VRegs[spillV] == nil {
			return nil, fmt.Errorf("allocator selected invalid spill vreg v%d", spillV)
		}
		spillSpec := specs[fn.VRegs[spillV].Class]
		if _, fixed := spillSpec.Precolored[spillV]; fixed {
			return nil, fmt.Errorf("allocator attempted to spill precolored v%d", spillV)
		}
		if spillExempt[spillV] {
			return nil, fmt.Errorf("register allocation cannot reduce pressure: selected spill-generated v%d", spillV)
		}
		if spills >= maxSpills {
			return nil, fmt.Errorf("register allocation exceeded %d spill rounds (last spilled v%d)", maxSpills, spillV)
		}
		slotSpec := SpillSlotSpec{Size: 4, Align: 4}
		if spillSpec.SpillSlot != nil {
			width := fn.VRegs[spillV].Bits
			var herr error
			slotSpec, herr = spillSpec.SpillSlot(fn, spillV, width)
			if herr != nil {
				return nil, fmt.Errorf("spill slot hook for v%d: %w", spillV, herr)
			}
		}
		if slotSpec.Size < 4 || slotSpec.Align <= 0 || slotSpec.Align&(slotSpec.Align-1) != 0 {
			return nil, fmt.Errorf("spill slot for v%d has bad size/align %d/%d", spillV, slotSpec.Size, slotSpec.Align)
		}
		slot := fn.NewStackSlot(slotSpec.Size, slotSpec.Align)
		slot.VReg = spillV
		for _, id := range spillVReg(fn, spillV, slot.ID, spillSpec.CallSlotArgs) {
			spillExempt[id] = true
		}
		spilledVRegs = append(spilledVRegs, spillV)
		spills++
	}
	return nil, fmt.Errorf("register allocation did not converge")
}

func classListString(specs map[RegClass]RegAllocSpec) string {
	classes := make([]RegClass, 0, len(specs))
	for c := range specs {
		classes = append(classes, c)
	}
	sort.Slice(classes, func(i, j int) bool { return classes[i] < classes[j] })
	parts := make([]string, len(classes))
	for i, c := range classes {
		parts[i] = c.String()
	}
	return strings.Join(parts, ",")
}

func validatePrecolored(fn *Function, spec RegAllocSpec, adj []map[int]bool, callLive map[int]bool, nodes map[int]bool, clobber map[int]bool) error {
	for v, fixed := range spec.Precolored {
		if v < 0 || v >= len(adj) {
			return fmt.Errorf("precolored v%d is out of range", v)
		}
		if !nodes[v] {
			continue
		}
		if callLive[v] && clobber[fixed] {
			return fmt.Errorf("precolored v%d fixed to caller-saved register %d but live across a call", v, fixed)
		}
		for u := range adj[v] {
			if fu, ok := spec.Precolored[u]; ok && u != v && fu == fixed {
				return fmt.Errorf("interfering precolored v%d and v%d both fixed to register %d", v, u, fixed)
			}
		}
	}
	return nil
}

func buildInterference(fn *Function, lv *Liveness, specs map[RegClass]RegAllocSpec) (map[int]bool, []map[int]bool, map[int]bool, error) {
	nv := len(fn.VRegs)
	nodes := map[int]bool{}
	adj := make([]map[int]bool, nv)
	callLive := map[int]bool{}
	du := AnalyzeDefUse(fn)
	handled := classListString(specs)
	hasClass := func(c RegClass) bool {
		_, ok := specs[c]
		return ok
	}
	for v := range du.Defs {
		if v < 0 || v >= nv {
			return nil, nil, nil, fmt.Errorf("definition of bad vreg v%d", v)
		}
		if !hasClass(fn.VRegs[v].Class) {
			return nil, nil, nil, fmt.Errorf("v%d has unsupported register class %s (allocator handles %s)", v, fn.VRegs[v].Class, handled)
		}
		nodes[v] = true
	}
	for v := range du.Uses {
		if v < 0 || v >= nv {
			return nil, nil, nil, fmt.Errorf("use of bad vreg v%d", v)
		}
		if !hasClass(fn.VRegs[v].Class) {
			return nil, nil, nil, fmt.Errorf("v%d has unsupported register class %s (allocator handles %s)", v, fn.VRegs[v].Class, handled)
		}
		nodes[v] = true
	}
	addEdge := func(a, b int) {
		if a == b || a < 0 || b < 0 || a >= nv || b >= nv {
			return
		}
		// Different register files do not interfere. Classes listed in one
		// spec (e.g. FPR32/FPR64 sharing XMM) are in the same group and do.
		if fn.VRegs[a] == nil || fn.VRegs[b] == nil {
			return
		}
		sa, oka := specs[fn.VRegs[a].Class]
		sb, okb := specs[fn.VRegs[b].Class]
		if !oka || !okb || sa.Class != sb.Class {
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

// colorGraphMulti colors each class independently. Interference edges were
// already filtered to same-class pairs by buildInterference, so each class can
// reuse the single-class graph colorer.
func colorGraphMulti(fn *Function, nodes map[int]bool, adj []map[int]bool, callLive map[int]bool, specs map[RegClass]RegAllocSpec, classes []RegClass, spillExempt map[int]bool) (map[int]int, int, error) {
	colors := map[int]int{}
	for _, cls := range classes {
		classNodes := map[int]bool{}
		for v := range nodes {
			if fn.VRegs[v] != nil && specs[fn.VRegs[v].Class].Class == cls {
				classNodes[v] = true
			}
		}
		if len(classNodes) == 0 {
			continue
		}
		cs, spillV, err := colorGraph(fn, classNodes, adj, callLive, specs[cls], spillExempt)
		if err != nil {
			return nil, -1, err
		}
		if spillV >= 0 {
			return nil, spillV, nil
		}
		for v, c := range cs {
			colors[v] = c
		}
	}
	return colors, -1, nil
}

func colorGraph(fn *Function, nodes map[int]bool, adj []map[int]bool, callLive map[int]bool, spec RegAllocSpec, spillExempt map[int]bool) (map[int]int, int, error) {
	clobber := spec.callClobberRegs()
	fixedColors := map[int]int{}
	for v, reg := range spec.Precolored {
		fixedColors[v] = reg
	}
	ids := make([]int, 0, len(nodes))
	for v := range nodes {
		ids = append(ids, v)
	}
	sort.Ints(ids)
	allowed := make(map[int][]int, len(nodes))
	for _, v := range ids {
		if reg, ok := spec.Precolored[v]; ok {
			allowed[v] = []int{reg}
			continue
		}
		blockedFixed := map[int]bool{}
		for u := range adj[v] {
			if reg, ok := fixedColors[u]; ok {
				blockedFixed[reg] = true
			}
		}
		list := make([]int, 0, len(spec.Palette))
		for _, r := range spec.Palette {
			if callLive[v] && clobber[r] {
				continue
			}
			if blockedFixed[r] {
				continue
			}
			list = append(list, r)
		}
		if len(list) == 0 {
			// No physical register satisfies this value's call-live/clobber
			// and precolored-neighbor constraints (for example an FPR value
			// live across a call on SysV64, where every XMM register is
			// caller-saved). Force a spill instead of failing allocation.
			if spillExempt[v] {
				return nil, -1, fmt.Errorf("v%d has no allocatable register (palette/call-clobber/precolored constraints)", v)
			}
			return nil, v, nil
		}
		allowed[v] = list
	}
	active := make(map[int]bool, len(nodes))
	for _, v := range ids {
		if _, fixed := spec.Precolored[v]; fixed {
			continue
		}
		active[v] = true
	}
	du := AnalyzeDefUse(fn)
	cost := func(v int) (int, error) {
		uses := du.UseCount(v)
		if spec.SpillCost != nil {
			c := spec.SpillCost(fn, v, uses)
			if c < 0 {
				return 0, fmt.Errorf("spill cost hook returned %d for v%d", c, v)
			}
			return c, nil
		}
		c := uses + 1
		if v >= 0 && v < len(fn.VRegs) && fn.VRegs[v] != nil {
			// Prefer spilling small-width temporaries when costs tie.
			if fn.VRegs[v].Bits > 0 && fn.VRegs[v].Bits < 32 {
				c--
			}
		}
		return c, nil
	}
	var stack []int
	remaining := len(active)
	if !spec.OptimisticColor {
		// Original Chaitin simplify/spill order; kept for targets whose code
		// shape is snapshot-gated (RV32).
		for remaining > 0 {
			found := -1
			var spillCandidate = -1
			bestCost := int(^uint(0) >> 1)
			for _, v := range ids {
				if !active[v] {
					continue
				}
				d := 0
				for u := range adj[v] {
					if active[u] {
						d++
					}
				}
				if d < len(allowed[v]) {
					found = v
					break
				}
				if spillExempt[v] {
					continue
				}
				c, err := cost(v)
				if err != nil {
					return nil, -1, err
				}
				if c < bestCost {
					bestCost = c
					spillCandidate = v
				}
			}
			if found < 0 {
				if spillCandidate < 0 {
					return nil, -1, fmt.Errorf("no spillable vreg remains for constrained color graph")
				}
				return nil, spillCandidate, nil
			}
			delete(active, found)
			stack = append(stack, found)
			remaining--
		}
	} else {
		deg := make([]int, len(fn.VRegs))
		worklist := make([]int, 0, len(nodes))
		for _, v := range ids {
			if !active[v] {
				continue
			}
			d := 0
			for u := range adj[v] {
				if active[u] {
					d++
				}
			}
			deg[v] = d
			if d < len(allowed[v]) {
				worklist = append(worklist, v)
			}
		}
		for remaining > 0 {
			found := -1
			for len(worklist) > 0 && found < 0 {
				v := worklist[len(worklist)-1]
				worklist = worklist[:len(worklist)-1]
				if active[v] && deg[v] < len(allowed[v]) {
					found = v
				}
			}
			if found < 0 {
				// Optimistic (Briggs-style) coloring: push the cheapest
				// high-degree candidate and try to color it on the pop pass;
				// only spill if the final color assignment actually fails.
				var spillCandidate = -1
				bestCost := int(^uint(0) >> 1)
				for _, v := range ids {
					if !active[v] || spillExempt[v] {
						continue
					}
					c, err := cost(v)
					if err != nil {
						return nil, -1, err
					}
					if c < bestCost {
						bestCost = c
						spillCandidate = v
					}
				}
				if spillCandidate >= 0 {
					found = spillCandidate
				} else {
					for _, v := range ids {
						if active[v] {
							found = v
							break
						}
					}
				}
				if found < 0 {
					return nil, -1, fmt.Errorf("no spillable vreg remains for constrained color graph")
				}
			}
			delete(active, found)
			stack = append(stack, found)
			remaining--
			neigh := make([]int, 0, len(adj[found]))
			for u := range adj[found] {
				if active[u] {
					neigh = append(neigh, u)
				}
			}
			sort.Ints(neigh)
			for _, u := range neigh {
				deg[u]--
				if deg[u] < len(allowed[u]) {
					worklist = append(worklist, u)
				}
			}
		}
	}
	colors := map[int]int{}
	// Precolored nodes are fixed before normal coloring so their neighbors
	// always see the reserved colors and can never steal them.
	for v, reg := range spec.Precolored {
		if _, ok := nodes[v]; ok {
			colors[v] = reg
		}
	}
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
			return nil, v, nil
		}
		colors[v] = chosen
	}
	return colors, -1, nil
}

func cloneSpillVReg(fn *Function, old int) int {
	ov := fn.VRegs[old]
	nv := fn.NewVReg(ov.Class, ov.Bits, ov.Signed, ov.Ptr, "")
	return nv.ID
}

// spillVReg rewrites all uses and definitions of vreg old to load/store via
// slot while keeping the function in SSA form. It returns the fresh vregs it
// created (reload/definition temporaries), which callers keep exempt from
// further spill selection.
func spillVReg(fn *Function, old, slot int, callSlotArgs bool) []int {
	if fn == nil || old < 0 || old >= len(fn.VRegs) {
		return nil
	}
	var created []int
	clone := func() int {
		id := cloneSpillVReg(fn, old)
		created = append(created, id)
		return id
	}
	// Keep the spilled value's width: 64-bit GPR64/FPR64 values must not be
	// truncated to 32 bits when stored to and reloaded from the spill slot.
	// Widths below 32 stay 32 to preserve the RV32 GPR32 convention.
	width := 32
	if ov := fn.VRegs[old]; ov != nil && ov.Bits > 32 {
		width = ov.Bits
	}
	slotOp := StackOperand(slot)
	store := func(valReg int) *Instr {
		return &Instr{Op: OpStore, Width: width, Dst: -1, Target: -1, True: -1, False: -1, Default: -1,
			Args: []Operand{slotOp, Reg(valReg)}}
	}
	load := func(dst int) *Instr {
		return &Instr{Op: OpLoad, Width: width, Signed: true, Dst: dst, Target: -1, True: -1, False: -1, Default: -1,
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
				d := clone()
				in.Dst = d
				entryStores[bi] = append(entryStores[bi], store(d))
			}
			for pi := range in.Phi {
				inc := &in.Phi[pi]
				if inc.Value.Kind == OpndReg && inc.Value.Reg == old {
					u := clone()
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
			// Call arguments are the exception: pass the private stack slot
			// directly so calls with more live arguments than the GPR palette
			// (e.g. many variadic printf arguments) do not keep reload
			// temporaries simultaneously live. The x64 emitter loads slot
			// arguments straight into the ABI register or outgoing stack slot.
			var needLoad int = -1
			for ai := range in.Args {
				a := &in.Args[ai]
				if a.Kind == OpndReg && a.Reg == old {
					if callSlotArgs && in.Op == OpCall && !(in.Indirect && ai == 0) {
						sp := slotOp
						sp.Offset = a.Offset
						*a = sp
						continue
					}
					if needLoad < 0 {
						needLoad = clone()
						newInstrs = append(newInstrs, load(needLoad))
					}
					a.Reg = needLoad // preserve operand offset (e.g. pair hi load)
				}
			}
			var storesAfter []*Instr
			if in.Dst == old {
				d := clone()
				in.Dst = d
				storesAfter = append(storesAfter, store(d))
			}
			if in.HasDstHi && in.DstHi == old {
				d := clone()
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
	return created
}
