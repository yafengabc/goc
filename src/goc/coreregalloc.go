package compiler

import (
	"sort"

	"goc/core"
)

// x64 allocator register palettes. rax/rcx/rdx and xmm0-xmm5 are fixed scratch
// / call-argument registers in corex64.go and are not allocated. r8-r11 are
// caller-saved: they are available to values that do not live across a call;
// values live across or used by a call are restricted to the nonvolatile
// registers. rbx/rsi/rdi/r12-r15 and xmm6-xmm15 are nonvolatile under Win64 and
// are saved/restored by the prologue/epilogue only when used.
var coreCallerGPR = []string{"r8", "r9", "r10", "r11"}
var coreCalleeGPR = []string{"rbx", "rsi", "rdi", "r12", "r13", "r14", "r15"}
var coreGPRRegs = append(append([]string{}, coreCallerGPR...), coreCalleeGPR...)

// Non-variadic parameters must not be loaded into an incoming argument
// register (r8/r9) before a later parameter has read that incoming register.
// r10/r11 are not argument registers, so they remain usable for parameters.
var coreParamGPRRegs = append([]string{"r10", "r11"}, coreCalleeGPR...)
var coreXMMRegs = []string{"xmm6", "xmm7", "xmm8", "xmm9", "xmm10", "xmm11", "xmm12", "xmm13", "xmm14", "xmm15"}

type coreRegAllocResult struct {
	color   map[*core.Value]string
	usedGPR []string
	usedXMM []string
}

func (r *coreRegAllocResult) colorOf(v *core.Value) string {
	if r == nil || v == nil {
		return ""
	}
	return r.color[v]
}

func cloneIDSet(in map[int]bool) map[int]bool {
	out := make(map[int]bool, len(in))
	for k := range in {
		out[k] = true
	}
	return out
}

func sameIDSet(a, b map[int]bool) bool {
	if len(a) != len(b) {
		return false
	}
	for k := range a {
		if !b[k] {
			return false
		}
	}
	return true
}

type coreAllocClass int

const (
	coreClassGPR coreAllocClass = iota
	coreClassXMM
)

// allocateCoreRegisters performs liveness analysis, interference graph
// construction and Chaitin-Briggs style graph coloring over the SSA values of
// fn. Uncolored values remain in stack slots (spills). Functions containing
// inline assembly are left untouched so hand-written asm sees its expected
// stack-resident variable bindings.
func allocateCoreRegisters(fn *core.Function) *coreRegAllocResult {
	res := &coreRegAllocResult{color: map[*core.Value]string{}}
	if fn == nil {
		return res
	}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in != nil && in.Op == core.OpInlineAsm {
				return res
			}
		}
	}

	var allVals []*core.Value
	for _, v := range fn.Values {
		if v == nil || (v.Kind != core.VReg && v.Kind != core.VParam) {
			continue
		}
		if v.Type == nil || v.Type.IsVoid() {
			continue
		}
		allVals = append(allVals, v)
	}
	if len(allVals) == 0 {
		return res
	}
	// Graph coloring over thousands of SSA values (e.g. the large goclib
	// printf formatter) is quadratic and dominates compile time. Instead of
	// leaving every value in a stack slot, color a cost-bounded hot subset:
	// the rest keep the backend's existing stack-slot path.
	const maxColorValues = 600
	if len(allVals) > maxColorValues || len(fn.Blocks) > 64 {
		allVals = selectCoreHotValues(fn, allVals, maxColorValues)
	}
	var vals []*core.Value
	idx := map[*core.Value]int{}
	var class []coreAllocClass
	for _, v := range allVals {
		idx[v] = len(vals)
		vals = append(vals, v)
		if v.Type.IsFloat() {
			class = append(class, coreClassXMM)
		} else {
			class = append(class, coreClassGPR)
		}
	}
	n := len(vals)
	if n == 0 {
		return res
	}

	bidx := map[*core.Block]int{}
	for i, b := range fn.Blocks {
		bidx[b] = i
	}
	nblocks := len(fn.Blocks)
	entryDefs := make([]map[int]bool, nblocks)
	for i := range entryDefs {
		entryDefs[i] = map[int]bool{}
	}
	for bi, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in != nil && in.Op == core.OpPhi && in.Result != nil {
				if id, ok := idx[in.Result]; ok {
					entryDefs[bi][id] = true
				}
			}
		}
	}
	paramIDs := map[int]bool{}
	if ei, ok := bidx[fn.Entry]; ok {
		for _, p := range fn.Params {
			if id, ok := idx[p]; ok {
				entryDefs[ei][id] = true
				paramIDs[id] = true
			}
		}
	}
	fnVariadic := fn.Type != nil && fn.Type.Variadic

	// The x64 backend fuses an i1 comparison that is used only by a select
	// into the select's cmov (see icmpForSelect). The compare instruction is
	// not emitted, so its operands must stay live until the select itself.
	// Mirror the backend's use-count/fusion criteria exactly here so liveness,
	// call crossing, interference and spill costs all account for those late
	// uses.
	useCount := map[*core.Value]int{}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			for _, a := range in.Args {
				if a != nil {
					useCount[a]++
				}
			}
			if in.Indirect != nil {
				useCount[in.Indirect]++
			}
			for _, inc := range in.Incoming {
				if inc.Value != nil {
					useCount[inc.Value]++
				}
			}
		}
	}
	fusedCmp := map[*core.Instr]*core.Instr{}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in == nil || in.Op != core.OpSelect || len(in.Args) != 3 || in.Args[0] == nil {
				continue
			}
			cond := in.Args[0]
			if cond.Def == nil || cond.Def.Op != core.OpICmp || cond.Block != b ||
				len(cond.Def.Args) != 2 || useCount[cond] != 1 {
				continue
			}
			fusedCmp[in] = cond.Def
		}
	}

	operandIDs := func(in *core.Instr) []int {
		if in == nil {
			return nil
		}
		var out []int
		for _, a := range in.Args {
			if a == nil {
				continue
			}
			if id, ok := idx[a]; ok {
				out = append(out, id)
			}
		}
		if in.Indirect != nil {
			if id, ok := idx[in.Indirect]; ok {
				out = append(out, id)
			}
		}
		if cmp := fusedCmp[in]; cmp != nil {
			for _, a := range cmp.Args {
				if a == nil {
					continue
				}
				if id, ok := idx[a]; ok {
					out = append(out, id)
				}
			}
		}
		return out
	}

	cfg := core.BuildCFG(fn)

	// SSA liveness fixed point. Phi operands are used on the predecessor edge
	// into the phi's block; phi results (and function parameters in entry) are
	// defined at block entry.
	liveIn := make([]map[int]bool, nblocks)
	liveOut := make([]map[int]bool, nblocks)
	for i := range liveIn {
		liveIn[i] = map[int]bool{}
		liveOut[i] = map[int]bool{}
	}
	for {
		changed := false
		for bi, b := range fn.Blocks {
			live := cloneIDSet(liveOut[bi])
			for ii := len(b.Instrs) - 1; ii >= 0; ii-- {
				in := b.Instrs[ii]
				if in == nil || in.Op == core.OpPhi {
					continue
				}
				if in.Result != nil {
					if id, ok := idx[in.Result]; ok {
						delete(live, id)
					}
				}
				for _, u := range operandIDs(in) {
					live[u] = true
				}
			}
			for id := range entryDefs[bi] {
				delete(live, id)
			}
			if !sameIDSet(live, liveIn[bi]) {
				liveIn[bi] = live
				changed = true
			}
			out := map[int]bool{}
			for _, s := range cfg.Succs[b] {
				si := bidx[s]
				for id := range liveIn[si] {
					out[id] = true
				}
				for _, in := range s.Instrs {
					if in == nil || in.Op != core.OpPhi {
						continue
					}
					for _, inc := range in.Incoming {
						if inc.Block != b || inc.Value == nil {
							continue
						}
						if id, ok := idx[inc.Value]; ok {
							out[id] = true
						}
					}
				}
			}
			if !sameIDSet(out, liveOut[bi]) {
				liveOut[bi] = out
				changed = true
			}
		}
		if !changed {
			break
		}
	}

	// Mark values that must survive across (or be available to set up) a call.
	// Those cannot use caller-saved colors; a call result itself is defined by
	// the call and is not marked.
	crossesCall := make([]bool, n)
	for bi, b := range fn.Blocks {
		live := cloneIDSet(liveOut[bi])
		for ii := len(b.Instrs) - 1; ii >= 0; ii-- {
			in := b.Instrs[ii]
			if in == nil || in.Op == core.OpPhi {
				continue
			}
			ops := operandIDs(in)
			if in.Op == core.OpCall {
				resID := -1
				if in.Result != nil {
					if id, ok := idx[in.Result]; ok {
						resID = id
					}
				}
				for id := range live {
					if id != resID {
						crossesCall[id] = true
					}
				}
				for _, id := range ops {
					crossesCall[id] = true
				}
			}
			if in.Result != nil {
				if id, ok := idx[in.Result]; ok {
					delete(live, id)
				}
			}
			for _, u := range ops {
				live[u] = true
			}
		}
	}

	adj := make([]map[int]bool, n)
	for i := range adj {
		adj[i] = map[int]bool{}
	}
	addEdge := func(a, b int) {
		if a == b || class[a] != class[b] {
			return
		}
		adj[a][b] = true
		adj[b][a] = true
	}

	// Build the interference graph. Besides the classic def-vs-live-out edges,
	// values simultaneously live at a block entry form a clique (needed for SSA
	// values defined on different control-flow paths that meet at a merge), and
	// entry definitions (params and phis) all interfere with each other and
	// with values live through block entry.
	for bi, b := range fn.Blocks {
		live := cloneIDSet(liveOut[bi])
		for ii := len(b.Instrs) - 1; ii >= 0; ii-- {
			in := b.Instrs[ii]
			if in == nil || in.Op == core.OpPhi {
				continue
			}
			ops := operandIDs(in)
			if in.Result != nil {
				if d, ok := idx[in.Result]; ok {
					for u := range live {
						addEdge(d, u)
					}
					delete(live, d)
				}
			}
			for _, u := range ops {
				live[u] = true
			}
		}
		edefs := make([]int, 0, len(entryDefs[bi]))
		for id := range entryDefs[bi] {
			edefs = append(edefs, id)
		}
		sort.Ints(edefs)
		for i := 0; i < len(edefs); i++ {
			for j := i + 1; j < len(edefs); j++ {
				addEdge(edefs[i], edefs[j])
			}
		}
		for _, d := range edefs {
			for u := range live {
				addEdge(d, u)
			}
		}
		for id := range entryDefs[bi] {
			delete(live, id)
		}
		liveIDs := make([]int, 0, len(live))
		for id := range live {
			liveIDs = append(liveIDs, id)
		}
		for i := 0; i < len(liveIDs); i++ {
			for j := i + 1; j < len(liveIDs); j++ {
				addEdge(liveIDs[i], liveIDs[j])
			}
		}
	}

	// Phi move hints for biased coloring (mild coalescing: prefer the same
	// physical register as an already-colored phi partner when conflict-free).
	hints := make([]map[int]bool, n)
	for i := range hints {
		hints[i] = map[int]bool{}
	}
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in == nil || in.Result == nil {
				continue
			}
			r, ok := idx[in.Result]
			if !ok {
				continue
			}
			if in.Op == core.OpPhi {
				for _, inc := range in.Incoming {
					if inc.Value == nil {
						continue
					}
					if v, ok := idx[inc.Value]; ok && class[v] == class[r] {
						hints[r][v] = true
						hints[v][r] = true
					}
				}
				continue
			}
			// Mild instruction-level coalescing: prefer the result to reuse
			// an operand's register when the interference graph allows it, so
			// direct-destination ALU and result stores avoid extra moves.
			if in.Op == core.OpCall || in.Op == core.OpInlineAsm {
				continue
			}
			for _, v := range operandIDs(in) {
				if v != r && class[v] == class[r] {
					hints[r][v] = true
					hints[v][r] = true
				}
			}
		}
	}

	_, weight := coreBlockWeights(fn, cfg, bidx)
	cost := make([]int, n)
	for bi, b := range fn.Blocks {
		w := weight[bi]
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			if in.Result != nil {
				if id, ok := idx[in.Result]; ok {
					cost[id] += w
				}
			}
			if in.Op == core.OpPhi {
				continue
			}
			for _, u := range operandIDs(in) {
				cost[u] += w
			}
		}
		for _, s := range cfg.Succs[b] {
			for _, in := range s.Instrs {
				if in == nil || in.Op != core.OpPhi {
					continue
				}
				for _, inc := range in.Incoming {
					if inc.Block != b || inc.Value == nil {
						continue
					}
					if id, ok := idx[inc.Value]; ok {
						cost[id] += w
					}
				}
			}
		}
	}

	colorClass := func(ids []int, paletteFor func(int) []string) map[int]string {
		inSet := map[int]bool{}
		for _, id := range ids {
			inSet[id] = true
		}
		removed := map[int]bool{}
		stack := make([]int, 0, len(ids))
		remaining := len(ids)
		for remaining > 0 {
			chosen := -1
			for _, id := range ids {
				if removed[id] {
					continue
				}
				deg := 0
				for nb := range adj[id] {
					if inSet[nb] && !removed[nb] {
						deg++
					}
				}
				if deg < len(paletteFor(id)) {
					chosen = id
					break
				}
			}
			if chosen < 0 {
				bestScore := 0.0
				for _, id := range ids {
					if removed[id] {
						continue
					}
					deg := 0
					for nb := range adj[id] {
						if inSet[nb] && !removed[nb] {
							deg++
						}
					}
					if deg == 0 {
						deg = 1
					}
					score := float64(cost[id]+1) / float64(deg)
					if chosen < 0 || score < bestScore || (score == bestScore && id < chosen) {
						chosen = id
						bestScore = score
					}
				}
			}
			removed[chosen] = true
			stack = append(stack, chosen)
			remaining--
		}
		colors := map[int]string{}
		colorAllowed := func(id int, c string) bool {
			for _, p := range paletteFor(id) {
				if p == c {
					return true
				}
			}
			return false
		}
		for i := len(stack) - 1; i >= 0; i-- {
			id := stack[i]
			used := map[string]bool{}
			for nb := range adj[id] {
				if c, ok := colors[nb]; ok {
					used[c] = true
				}
			}
			chosen := ""
			hintIDs := make([]int, 0, len(hints[id]))
			for h := range hints[id] {
				hintIDs = append(hintIDs, h)
			}
			sort.Ints(hintIDs)
			for _, h := range hintIDs {
				if c, ok := colors[h]; ok && !used[c] && colorAllowed(id, c) {
					chosen = c
					break
				}
			}
			if chosen == "" {
				for _, c := range paletteFor(id) {
					if !used[c] {
						chosen = c
						break
					}
				}
			}
			if chosen != "" {
				colors[id] = chosen
			}
		}
		return colors
	}

	var gprIDs, xmmIDs []int
	for id := 0; id < n; id++ {
		if class[id] == coreClassXMM {
			xmmIDs = append(xmmIDs, id)
		} else {
			gprIDs = append(gprIDs, id)
		}
	}
	sort.Ints(gprIDs)
	sort.Ints(xmmIDs)
	gprColors := colorClass(gprIDs, func(id int) []string {
		if crossesCall[id] {
			return coreCalleeGPR
		}
		if !fnVariadic && paramIDs[id] {
			return coreParamGPRRegs
		}
		return coreGPRRegs
	})
	xmmColors := colorClass(xmmIDs, func(int) []string { return coreXMMRegs })
	usedG := map[string]bool{}
	usedX := map[string]bool{}
	for id, c := range gprColors {
		res.color[vals[id]] = c
		usedG[c] = true
	}
	for id, c := range xmmColors {
		res.color[vals[id]] = c
		usedX[c] = true
	}
	for _, r := range coreGPRRegs {
		if usedG[r] {
			res.usedGPR = append(res.usedGPR, r)
		}
	}
	for _, r := range coreXMMRegs {
		if usedX[r] {
			res.usedXMM = append(res.usedXMM, r)
		}
	}
	return res
}

// selectCoreHotValues picks at most budget values for graph coloring in a
// large function. Weighted use/def counts (multiplied by loop weight) favor
// values that save the most stack traffic; ties keep original IR order.
func selectCoreHotValues(fn *core.Function, cands []*core.Value, budget int) []*core.Value {
	if budget <= 0 || len(cands) <= budget {
		return cands
	}
	bidx := make(map[*core.Block]int, len(fn.Blocks))
	for i, b := range fn.Blocks {
		bidx[b] = i
	}
	cfg := core.BuildCFG(fn)
	_, weight := coreBlockWeights(fn, cfg, bidx)
	score := make(map[*core.Value]int64, len(cands))
	for _, v := range cands {
		score[v] = 0
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		w := int64(weight[bi])
		if w <= 0 {
			w = 1
		}
		note := func(v *core.Value) {
			if v == nil {
				return
			}
			if _, ok := score[v]; ok {
				score[v] += w
			}
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			if in.Result != nil {
				note(in.Result)
			}
			for _, a := range in.Args {
				note(a)
			}
			if in.Indirect != nil {
				note(in.Indirect)
			}
			for _, inc := range in.Incoming {
				if inc.Value != nil {
					note(inc.Value)
				}
			}
		}
	}
	type scoredVal struct {
		v  *core.Value
		id int
	}
	ordered := make([]scoredVal, len(cands))
	for i, v := range cands {
		ordered[i] = scoredVal{v: v, id: i}
	}
	sort.SliceStable(ordered, func(i, j int) bool {
		si, sj := score[ordered[i].v], score[ordered[j].v]
		if si != sj {
			return si > sj
		}
		return ordered[i].id < ordered[j].id
	})
	chosen := ordered[:budget]
	// Keep the original fn.Values order for deterministic allocation.
	sort.Slice(chosen, func(i, j int) bool { return chosen[i].id < chosen[j].id })
	out := make([]*core.Value, budget)
	for i := range chosen {
		out[i] = chosen[i].v
	}
	return out
}

// coreBlockWeights estimates natural-loop nesting depth and a matching spill
// cost multiplier (1, 8, 64, 512, capped at depth 6, mirroring toscc's loop
// weighted spill cost).
func coreBlockWeights(fn *core.Function, cfg *core.CFG, bidx map[*core.Block]int) ([]int, []int) {
	nb := len(fn.Blocks)
	depth := make([]int, nb)
	dt := core.Dominators(fn, cfg)
	for _, b := range fn.Blocks {
		for _, s := range cfg.Succs[b] {
			if dt == nil || !dt.Dominates(s, b) {
				continue
			}
			loop := map[int]bool{bidx[s]: true}
			stack := []*core.Block{b}
			for len(stack) > 0 {
				x := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				xi := bidx[x]
				if loop[xi] {
					continue
				}
				loop[xi] = true
				if x == s {
					continue
				}
				for _, p := range cfg.Preds[x] {
					stack = append(stack, p)
				}
			}
			for idx := range loop {
				depth[idx]++
			}
		}
	}
	weight := make([]int, nb)
	for i := range weight {
		d := depth[i]
		if d > 6 {
			d = 6
		}
		w := 1
		for j := 0; j < d; j++ {
			w *= 8
		}
		weight[i] = w
	}
	return depth, weight
}
