package compiler

import (
	"container/heap"
	"math/bits"
	"sort"

	"goc/core"
)

type coreIntHeap []int

func (h *coreIntHeap) Len() int { return len(*h) }
func (h *coreIntHeap) Less(i, j int) bool {
	return (*h)[i] < (*h)[j]
}
func (h *coreIntHeap) Swap(i, j int) { (*h)[i], (*h)[j] = (*h)[j], (*h)[i] }
func (h *coreIntHeap) Push(x any)    { *h = append(*h, x.(int)) }
func (h *coreIntHeap) Pop() any {
	old := *h
	n := len(old)
	x := old[n-1]
	*h = old[:n-1]
	return x
}

// x64 allocator register palettes. rax/rcx/rdx and xmm0-xmm3/xmm5 are fixed
// scratch / call-argument registers in corex64.go and are not allocated. r8-r11
// (and xmm4, which corex64 only uses while setting up call stack arguments) are
// caller-saved: they are available to values that do not live across a call;
// values live across a call are restricted to the nonvolatile registers, and
// call-argument-only values use the narrower palettes below (call setup may
// clobber r8/r9 and r10/xmm1-xmm3 as it loads later arguments). rbx/rsi/rdi/r12-r15 and xmm6-xmm15 are nonvolatile under Win64 and
// are saved/restored by the prologue/epilogue only when used.
var coreCallerGPR = []string{"r8", "r9", "r10", "r11"}
var coreCalleeGPR = []string{"rbx", "rsi", "rdi", "r12", "r13", "r14", "r15"}
var coreGPRRegs = append(append([]string{}, coreCallerGPR...), coreCalleeGPR...)

// Non-variadic parameters must not be loaded into an incoming argument
// register (r8/r9) before a later parameter has read that incoming register.
// r10/r11 are not argument registers, so they remain usable for parameters.
var coreParamGPRRegs = append([]string{"r10", "r11"}, coreCalleeGPR...)

// Call argument values only need a register that call setup itself will not
// clobber. r8/r9 receive later arguments and r10 holds an indirect target;
// r11 is never touched while setting up arguments, so it joins the
// callee-saved registers for call arguments (values live past the call are
// handled separately by crossesCall).
var coreArgGPRRegs = append([]string{"r11"}, coreCalleeGPR...)
var coreDirectArgGPRRegs = append([]string{"r10", "r11"}, coreCalleeGPR...)

var coreCallerXMM = []string{"xmm4"}
var coreTempXMM = []string{"xmm1", "xmm2", "xmm3", "xmm4"}
var coreCalleeXMM = []string{"xmm6", "xmm7", "xmm8", "xmm9", "xmm10", "xmm11", "xmm12", "xmm13", "xmm14", "xmm15"}
var coreXMMRegs = append(append([]string{}, coreTempXMM...), coreCalleeXMM...)
var coreArgXMM = append(append([]string{}, coreCallerXMM...), coreCalleeXMM...)
var coreCrossGPRPalette = append(append([]string{}, coreCalleeGPR...), coreCallerGPR...)
var coreCrossXMMPalette = append(append([]string{}, coreCalleeXMM...), coreTempXMM...)

func coreIsCalleeXMM(r string) bool {
	for _, c := range coreCalleeXMM {
		if c == r {
			return true
		}
	}
	return false
}

func coreIsCallerColor(r string) bool {
	switch r {
	case "r8", "r9", "r10", "r11", "xmm1", "xmm2", "xmm3", "xmm4":
		return true
	}
	return false
}

type coreRegAllocResult struct {
	color     map[*core.Value]string
	usedGPR   []string
	usedXMM   []string
	callSpill map[*core.Value]bool          // caller-saved values live across calls need a save slot
	callSaves map[*core.Instr][]*core.Value // values to save/restore around each call
}

func (r *coreRegAllocResult) colorOf(v *core.Value) string {
	if r == nil || v == nil {
		return ""
	}
	return r.color[v]
}

func coreBitSet(bs []uint64, id int)   { bs[id>>6] |= uint64(1) << uint(id&63) }
func coreBitClear(bs []uint64, id int) { bs[id>>6] &^= uint64(1) << uint(id&63) }
func coreBitHas(bs []uint64, id int) bool {
	return bs[id>>6]&(uint64(1)<<uint(id&63)) != 0
}

type coreAllocClass int

const (
	coreClassGPR coreAllocClass = iota
	coreClassXMM
)

// allocateCoreRegisters performs liveness analysis, interference graph
// construction and Chaitin-Briggs style graph coloring over all SSA values of
// fn. Uncolored values remain in stack slots (spills). Functions containing
// inline assembly are left untouched so hand-written asm sees its expected
// stack-resident variable bindings.
//
// The implementation uses per-block bitsets and a bitset interference matrix,
// so it scales to large functions (vfmt/tf128_fmt/double_to_hex) without
// falling back to a hot-subset allocation.
func allocateCoreRegisters(fn *core.Function, skip map[*core.Value]coreRematAddr, extraXMM bool) *coreRegAllocResult {
	res := &coreRegAllocResult{color: map[*core.Value]string{}}
	if fn == nil {
		return res
	}
	calleeGPR := coreCalleeGPR
	allGPR := coreGPRRegs
	paramGPR := coreParamGPRRegs
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && in.Op == core.OpInlineAsm {
				return res
			}
		}
	}

	var vals []*core.Value
	for _, v := range fn.Values {
		if v == nil || (v.Kind != core.VReg && v.Kind != core.VParam) {
			continue
		}
		if v.Type == nil || v.Type.IsVoid() {
			continue
		}
		if _, ok := skip[v]; ok {
			continue
		}
		vals = append(vals, v)
	}
	n := len(vals)
	if n == 0 {
		return res
	}
	idx := make(map[*core.Value]int, n)
	isXMM := make([]bool, n)
	for i, v := range vals {
		idx[v] = i
		isXMM[i] = v.Type.IsFloat()
	}
	nblocks := len(fn.Blocks)
	bidx := make(map[*core.Block]int, nblocks)
	for i, b := range fn.Blocks {
		bidx[b] = i
	}
	words := (n + 63) / 64

	// Values defined at block entry: phis and function parameters (entry).
	entryDefs := make([][]int, nblocks)
	paramIDs := make([]bool, n)
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && in.Op == core.OpPhi && in.Result != nil {
				if id, ok := idx[in.Result]; ok {
					entryDefs[bi] = append(entryDefs[bi], id)
				}
			}
		}
	}
	if ei, ok := bidx[fn.Entry]; ok {
		for _, p := range fn.Params {
			if id, ok := idx[p]; ok {
				entryDefs[ei] = append(entryDefs[ei], id)
				paramIDs[id] = true
			}
		}
	}
	fnVariadic := fn.Type != nil && fn.Type.Variadic

	// The x64 backend fuses an i1 comparison that is used only by a select
	// into the select's cmov (see icmpForSelect). Mirror the backend's
	// criteria here so liveness, call crossing, interference and spill costs
	// all account for those late uses.
	useCount := make(map[*core.Value]int, n)
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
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
		if b == nil {
			continue
		}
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

	// Cache per-instruction operand IDs (including fused compare operands) to
	// avoid reallocating slices on every liveness/interference pass.
	opsCache := make(map[*core.Instr][]int, n)
	opsOf := func(in *core.Instr) []int {
		if in == nil {
			return nil
		}
		if ops, ok := opsCache[in]; ok {
			return ops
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
		opsCache[in] = out
		return out
	}

	cfg := core.BuildCFG(fn)
	succIdx := make([][]int, nblocks)
	edgePhiUse := make([][]uint64, nblocks)
	for bi, b := range fn.Blocks {
		edgePhiUse[bi] = make([]uint64, words)
		if b == nil {
			continue
		}
		for _, s := range cfg.Succs[b] {
			si, ok := bidx[s]
			if !ok {
				continue
			}
			succIdx[bi] = append(succIdx[bi], si)
			for _, in := range s.Instrs {
				if in == nil || in.Op != core.OpPhi {
					continue
				}
				for _, inc := range in.Incoming {
					if inc.Block != b || inc.Value == nil {
						continue
					}
					if id, ok := idx[inc.Value]; ok {
						coreBitSet(edgePhiUse[bi], id)
					}
				}
			}
		}
	}

	// Per-block use/def transfer bitsets for SSA liveness. Phi operands are
	// uses on the predecessor edge (edgePhiUse) and phi results/params are
	// defined at block entry (in defB).
	useB := make([][]uint64, nblocks)
	defB := make([][]uint64, nblocks)
	for bi, b := range fn.Blocks {
		use := make([]uint64, words)
		def := make([]uint64, words)
		for _, id := range entryDefs[bi] {
			coreBitSet(def, id)
		}
		if b != nil {
			for ii := len(b.Instrs) - 1; ii >= 0; ii-- {
				in := b.Instrs[ii]
				if in == nil || in.Op == core.OpPhi {
					continue
				}
				for _, u := range opsOf(in) {
					if !coreBitHas(def, u) {
						coreBitSet(use, u)
					}
				}
				if in.Result != nil {
					if id, ok := idx[in.Result]; ok {
						coreBitSet(def, id)
						coreBitClear(use, id)
					}
				}
			}
		}
		useB[bi] = use
		defB[bi] = def
	}

	liveIn := make([][]uint64, nblocks)
	liveOut := make([][]uint64, nblocks)
	for bi := 0; bi < nblocks; bi++ {
		liveIn[bi] = make([]uint64, words)
		liveOut[bi] = make([]uint64, words)
	}
	for {
		changed := false
		for bi := nblocks - 1; bi >= 0; bi-- {
			out := liveOut[bi]
			for w := 0; w < words; w++ {
				out[w] = 0
			}
			for _, si := range succIdx[bi] {
				in := liveIn[si]
				for w := 0; w < words; w++ {
					out[w] |= in[w]
				}
			}
			for w := 0; w < words; w++ {
				out[w] |= edgePhiUse[bi][w]
			}
			in := liveIn[bi]
			ub := useB[bi]
			db := defB[bi]
			blockChanged := false
			for w := 0; w < words; w++ {
				nv := ub[w] | (out[w] &^ db[w])
				if nv != in[w] {
					in[w] = nv
					blockChanged = true
				}
			}
			if blockChanged {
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
	callArgXMM := make([]bool, n)
	callArgGPR := make([]bool, n)
	callArgIndirect := make([]bool, n)
	callLive := make(map[*core.Instr][]int)
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		live := make([]uint64, words)
		copy(live, liveOut[bi])
		for ii := len(b.Instrs) - 1; ii >= 0; ii-- {
			in := b.Instrs[ii]
			if in == nil || in.Op == core.OpPhi {
				continue
			}
			ops := opsOf(in)
			if in.Op == core.OpCall {
				resID := -1
				if in.Result != nil {
					if id, ok := idx[in.Result]; ok {
						resID = id
					}
				}
				var liveAcross []int
				for w, word := range live {
					for word != 0 {
						t := bits.TrailingZeros64(word)
						id := w*64 + t
						if id < n && id != resID {
							crossesCall[id] = true
							liveAcross = append(liveAcross, id)
						}
						word &= word - 1
					}
				}
				if len(liveAcross) > 0 {
					callLive[in] = liveAcross
				}
				for _, id := range ops {
					// XMM argument values are not live across the call; they
					// only need a register that call argument setup will not
					// clobber (xmm4 or a callee-saved XMM, not xmm2/xmm3 which
					// may hold later arguments' values).
					if isXMM[id] {
						callArgXMM[id] = true
					} else {
						callArgGPR[id] = true
						if in.Indirect != nil {
							callArgIndirect[id] = true
						}
					}
				}
			}
			if in.Result != nil {
				if id, ok := idx[in.Result]; ok {
					coreBitClear(live, id)
				}
			}
			for _, u := range ops {
				coreBitSet(live, u)
			}
		}
	}

	// Bitset interference matrix.
	adj := make([]uint64, n*words)
	addEdge := func(a, b int) {
		if a == b || isXMM[a] != isXMM[b] {
			return
		}
		adj[a*words+(b>>6)] |= uint64(1) << uint(b&63)
		adj[b*words+(a>>6)] |= uint64(1) << uint(a&63)
	}
	eachBit := func(bs []uint64, fn func(int)) {
		for w, word := range bs {
			for word != 0 {
				t := bits.TrailingZeros64(word)
				id := w*64 + t
				if id < n {
					fn(id)
				}
				word &= word - 1
			}
		}
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		live := make([]uint64, words)
		copy(live, liveOut[bi])
		for ii := len(b.Instrs) - 1; ii >= 0; ii-- {
			in := b.Instrs[ii]
			if in == nil || in.Op == core.OpPhi {
				continue
			}
			ops := opsOf(in)
			if in.Result != nil {
				if d, ok := idx[in.Result]; ok {
					eachBit(live, func(u int) { addEdge(d, u) })
					coreBitClear(live, d)
				}
			}
			for _, u := range ops {
				coreBitSet(live, u)
			}
		}
		edefs := entryDefs[bi]
		for i := 0; i < len(edefs); i++ {
			for j := i + 1; j < len(edefs); j++ {
				addEdge(edefs[i], edefs[j])
			}
		}
		for _, d := range edefs {
			eachBit(live, func(u int) { addEdge(d, u) })
		}
		for _, d := range edefs {
			coreBitClear(live, d)
		}
		// Values simultaneously live at block entry form a clique.
		var liveIDs []int
		eachBit(live, func(id int) { liveIDs = append(liveIDs, id) })
		for i := 0; i < len(liveIDs); i++ {
			for j := i + 1; j < len(liveIDs); j++ {
				addEdge(liveIDs[i], liveIDs[j])
			}
		}
	}

	// Phi move and instruction-operand hints for biased coloring (mild
	// coalescing: prefer the same physical register as an already-colored
	// partner when conflict-free).
	type phiColorPair struct{ a, b int }
	var phiPairs []phiColorPair
	hints := make([]map[int]bool, n)
	addHint := func(a, b int) {
		if a == b || isXMM[a] != isXMM[b] {
			return
		}
		if hints[a] == nil {
			hints[a] = map[int]bool{}
		}
		if hints[b] == nil {
			hints[b] = map[int]bool{}
		}
		hints[a][b] = true
		hints[b][a] = true
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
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
					if v, ok := idx[inc.Value]; ok {
						if v != r {
							phiPairs = append(phiPairs, phiColorPair{r, v})
						}
						addHint(r, v)
					}
				}
				continue
			}
			if in.Op == core.OpCall || in.Op == core.OpInlineAsm {
				continue
			}
			for _, v := range opsOf(in) {
				addHint(r, v)
			}
		}
	}
	sortedHints := make([][]int, n)
	for id, set := range hints {
		if len(set) == 0 {
			continue
		}
		hs := make([]int, 0, len(set))
		for h := range set {
			hs = append(hs, h)
		}
		sort.Ints(hs)
		sortedHints[id] = hs
	}

	_, weight := coreBlockWeights(fn, cfg, bidx)
	cost := make([]int64, n)
	saveCost := make([]int64, n)
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		w := int64(weight[bi])
		if w <= 0 {
			w = 1
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			if in.Op == core.OpCall {
				for _, id := range callLive[in] {
					saveCost[id] += 2 * w
				}
			}
			if in.Result != nil {
				if id, ok := idx[in.Result]; ok {
					cost[id] += w
				}
			}
			if in.Op == core.OpPhi {
				continue
			}
			for _, u := range opsOf(in) {
				cost[u] += w
			}
		}
		for _, si := range succIdx[bi] {
			s := fn.Blocks[si]
			if s == nil {
				continue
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
						cost[id] += w
					}
				}
			}
		}
	}

	allowCallerCross := make([]bool, n)
	for id := 0; id < n; id++ {
		if !crossesCall[id] || callArgGPR[id] || callArgXMM[id] || callArgIndirect[id] {
			continue
		}
		if isXMM[id] && !extraXMM {
			continue
		}
		if cost[id] > 4*saveCost[id] {
			allowCallerCross[id] = true
		}
	}
	paletteFor := func(id int) []string {
		if isXMM[id] {
			if crossesCall[id] {
				if allowCallerCross[id] {
					return coreCrossXMMPalette
				}
				return coreCalleeXMM
			}
			if callArgXMM[id] || !extraXMM {
				return coreArgXMM
			}
			return coreXMMRegs
		}
		if crossesCall[id] {
			if allowCallerCross[id] {
				return coreCrossGPRPalette
			}
			return calleeGPR
		}
		if callArgGPR[id] {
			if callArgIndirect[id] {
				return coreArgGPRRegs
			}
			return coreDirectArgGPRRegs
		}
		if !fnVariadic && paramIDs[id] {
			return paramGPR
		}
		return allGPR
	}
	colorBit := map[string]uint32{}
	bitSeq := uint32(0)
	for _, r := range allGPR {
		colorBit[r] = uint32(1) << bitSeq
		bitSeq++
	}
	for _, r := range coreXMMRegs {
		colorBit[r] = uint32(1) << bitSeq
		bitSeq++
	}
	paletteLen := make([]int, n)
	allowMask := make([]uint32, n)
	for id := 0; id < n; id++ {
		pal := paletteFor(id)
		paletteLen[id] = len(pal)
		var mask uint32
		for _, c := range pal {
			mask |= colorBit[c]
		}
		allowMask[id] = mask
	}

	// Simplify: repeatedly remove nodes with degree < palette size. When no
	// such node exists, pick the spill candidate with the best cost/degree
	// ratio and push it anyway (it may still receive a color during select).
	removed := make([]bool, n)
	queued := make([]bool, n)
	deg := make([]int, n)
	for i := 0; i < n; i++ {
		base := i * words
		count := 0
		for w := 0; w < words; w++ {
			count += bits.OnesCount64(adj[base+w])
		}
		deg[i] = count
	}
	queue := make(coreIntHeap, 0, n)
	for i := 0; i < n; i++ {
		if deg[i] < paletteLen[i] {
			queued[i] = true
			queue = append(queue, i)
		}
	}
	heap.Init(&queue)
	stack := make([]int, 0, n)
	for len(stack) < n {
		chosen := -1
		for len(queue) > 0 {
			id := heap.Pop(&queue).(int)
			if !removed[id] {
				chosen = id
				break
			}
		}
		if chosen < 0 {
			bestScore := 0.0
			for id := 0; id < n; id++ {
				if removed[id] {
					continue
				}
				d := deg[id]
				if d == 0 {
					d = 1
				}
				score := float64(cost[id]+1) / float64(d)
				if chosen < 0 || score < bestScore || (score == bestScore && id < chosen) {
					chosen = id
					bestScore = score
				}
			}
		}
		removed[chosen] = true
		stack = append(stack, chosen)
		base := chosen * words
		for w := 0; w < words; w++ {
			word := adj[base+w]
			for word != 0 {
				t := bits.TrailingZeros64(word)
				nb := w*64 + t
				if nb < n && !removed[nb] {
					deg[nb]--
					if !queued[nb] && deg[nb] < paletteLen[nb] {
						queued[nb] = true
						heap.Push(&queue, nb)
					}
				}
				word &= word - 1
			}
		}
	}

	colors := make([]string, n)
	coloredMask := make([]uint64, words)
	for i := len(stack) - 1; i >= 0; i-- {
		id := stack[i]
		var used uint32
		base := id * words
		for w := 0; w < words; w++ {
			word := adj[base+w] & coloredMask[w]
			for word != 0 {
				t := bits.TrailingZeros64(word)
				nb := w*64 + t
				if nb < n {
					if c := colors[nb]; c != "" {
						used |= colorBit[c]
					}
				}
				word &= word - 1
			}
		}
		chosen := ""
		for _, h := range sortedHints[id] {
			c := colors[h]
			if c == "" {
				continue
			}
			bit := colorBit[c]
			if used&bit == 0 && allowMask[id]&bit != 0 {
				chosen = c
				break
			}
		}
		if chosen == "" {
			for _, c := range paletteFor(id) {
				bit := colorBit[c]
				if used&bit == 0 {
					chosen = c
					break
				}
			}
		}
		if chosen != "" {
			colors[id] = chosen
			coloredMask[id>>6] |= uint64(1) << uint(id&63)
		}
	}

	// Post-coloring phi move coalescing: if a phi result and an incoming value
	// got different colors, recolor one to match the other whenever its
	// palette allows it and no interfering neighbor already uses that color.
	// This removes edge copies without changing the interference graph.
	neighborHasColor := func(id int, bit uint32) bool {
		base := id * words
		for w := 0; w < words; w++ {
			word := adj[base+w]
			for word != 0 {
				t := bits.TrailingZeros64(word)
				nb := w*64 + t
				if nb < n {
					if c := colors[nb]; c != "" && colorBit[c] == bit {
						return true
					}
				}
				word &= word - 1
			}
		}
		return false
	}
	for pass := 0; pass < 4; pass++ {
		coalesced := false
		for _, pp := range phiPairs {
			ca, cb := colors[pp.a], colors[pp.b]
			if ca == "" || cb == "" || ca == cb {
				continue
			}
			if allowMask[pp.a]&colorBit[cb] != 0 && !neighborHasColor(pp.a, colorBit[cb]) {
				colors[pp.a] = cb
				coalesced = true
				continue
			}
			if allowMask[pp.b]&colorBit[ca] != 0 && !neighborHasColor(pp.b, colorBit[ca]) {
				colors[pp.b] = ca
				coalesced = true
			}
		}
		if !coalesced {
			break
		}
	}

	usedG := map[string]bool{}
	usedX := map[string]bool{}
	res.callSpill = map[*core.Value]bool{}
	res.callSaves = map[*core.Instr][]*core.Value{}
	for id := 0; id < n; id++ {
		c := colors[id]
		if c == "" {
			continue
		}
		res.color[vals[id]] = c
		if isXMM[id] {
			usedX[c] = true
		} else {
			usedG[c] = true
		}
		if coreIsCallerColor(c) && crossesCall[id] {
			res.callSpill[vals[id]] = true
		}
	}
	for in, ids := range callLive {
		var saves []*core.Value
		for _, id := range ids {
			c := colors[id]
			if c != "" && coreIsCallerColor(c) {
				saves = append(saves, vals[id])
			}
		}
		if len(saves) > 0 {
			res.callSaves[in] = saves
		}
	}
	for _, r := range allGPR {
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
