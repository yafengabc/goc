package machine

// Liveness holds per-block live-in/live-out bitsets for SSA MachineIR.
// Phi operands are treated as uses on the corresponding predecessor edge and
// phi destinations as definitions at block entry.
type Liveness struct {
	N       int
	VRegs   int
	LiveIn  []Bitset
	LiveOut []Bitset
	// PhiDefs[b] is the set of phi result vregs defined at entry of block b.
	PhiDefs []Bitset
}

// ComputeLiveness runs a backwards dataflow fixed point over the machine CFG.
// It assumes valid SSA input: each virtual register has a single definition.
func ComputeLiveness(fn *Function) *Liveness {
	if fn == nil {
		return &Liveness{}
	}
	n := len(fn.Blocks)
	nv := len(fn.VRegs)
	lv := &Liveness{N: n, VRegs: nv}
	lv.LiveIn = make([]Bitset, n)
	lv.LiveOut = make([]Bitset, n)
	lv.PhiDefs = make([]Bitset, n)
	for i := 0; i < n; i++ {
		lv.LiveIn[i] = NewBitset(nv)
		lv.LiveOut[i] = NewBitset(nv)
		lv.PhiDefs[i] = NewBitset(nv)
	}
	use := make([]Bitset, n)
	def := make([]Bitset, n)
	for i := 0; i < n; i++ {
		use[i] = NewBitset(nv)
		def[i] = NewBitset(nv)
	}
	cfg := BuildCFG(fn)
	// Per successor block and predecessor block, phi operand uses on that edge.
	phiEdgeUse := make([]map[int]Bitset, n)
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		phiEdgeUse[bi] = map[int]Bitset{}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			if in.Op != OpPhi {
				break
			}
			if in.Dst >= 0 {
				lv.PhiDefs[bi] = lv.PhiDefs[bi].Set(in.Dst)
			}
			for _, inc := range in.Phi {
				if inc.Value.Kind != OpndReg || inc.Value.Reg < 0 || inc.Value.Reg >= nv {
					continue
				}
				bs := phiEdgeUse[bi][inc.Block]
				if bs == nil {
					bs = NewBitset(nv)
				}
				bs = bs.Set(inc.Value.Reg)
				phiEdgeUse[bi][inc.Block] = bs
			}
		}
	}
	// Block local use/def sets from non-phi instructions. Phi destinations are
	// definitions at block entry, so they kill values for upward-exposed uses.
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		def[bi] = lv.PhiDefs[bi].Clone()
		for _, in := range b.Instrs {
			if in == nil || in.Op == OpPhi {
				continue
			}
			for _, a := range in.Args {
				if a.Kind == OpndReg && a.Reg >= 0 && a.Reg < nv && !def[bi].Has(a.Reg) {
					use[bi] = use[bi].Set(a.Reg)
				}
			}
			if in.Dst >= 0 && in.Dst < nv {
				def[bi] = def[bi].Set(in.Dst)
			}
			if in.HasDstHi && in.DstHi >= 0 && in.DstHi < nv {
				def[bi] = def[bi].Set(in.DstHi)
			}
		}
	}
	for iter := 0; iter < n+5; iter++ {
		changed := false
		for b := n - 1; b >= 0; b-- {
			var out Bitset = NewBitset(nv)
			for _, s := range cfg.Succs[b] {
				if s < 0 || s >= n {
					continue
				}
				// Values live-in to s, excluding s's own phi definitions (which
				// are defined on entry, not carried along the edge).
				part := lv.LiveIn[s].Clone()
				part.AndNotWith(lv.PhiDefs[s])
				if pu := phiEdgeUse[s][b]; pu != nil {
					part.OrWith(pu)
				}
				out.OrWith(part)
			}
			if !out.Equal(lv.LiveOut[b]) {
				lv.LiveOut[b] = out
				changed = true
			}
			in := use[b].Clone()
			live := lv.LiveOut[b].Clone()
			live.AndNotWith(def[b])
			live.AndNotWith(lv.PhiDefs[b])
			in.OrWith(live)
			if !in.Equal(lv.LiveIn[b]) {
				lv.LiveIn[b] = in
				changed = true
			}
		}
		if !changed {
			break
		}
	}
	return lv
}
