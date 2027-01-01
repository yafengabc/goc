package machine

// Def records where a virtual register is defined.
type Def struct {
	VReg  int
	Block int
	Instr int // instruction index within Block; -1 for a function parameter
	Param bool
}

// Use records a single use of a virtual register.
type Use struct {
	VReg     int
	Block    int
	Instr    int
	Arg      int  // operand index within Args, or phi incoming index
	Phi      bool // use is a phi incoming value
	PhiBlock int  // predecessor block of the phi incoming (only if Phi)
}

// DefUse is a per-function definition/use index built in one pass over the
// blocks. It is intended for shared analyses (liveness, RA, phi cleanup and
// verifier helpers) that must not depend on target instruction shapes.
type DefUse struct {
	Defs  map[int]Def
	Uses  map[int][]Use
	ByUse map[int]int // vreg -> total number of uses
}

// AnalyzeDefUse builds a definition/use table for fn. Duplicate definitions
// are recorded as the first definition; verifier catches duplicates separately.
func AnalyzeDefUse(fn *Function) *DefUse {
	du := &DefUse{
		Defs:  map[int]Def{},
		Uses:  map[int][]Use{},
		ByUse: map[int]int{},
	}
	if fn == nil {
		return du
	}
	for i, p := range fn.Params {
		if i < len(fn.ParamSlots) && fn.ParamSlots[i] >= 0 {
			// Parameter was spilled at entry; its incoming value lives in the
			// stack slot, not in a register value.
			continue
		}
		if _, exists := du.Defs[p]; exists {
			continue
		}
		du.Defs[p] = Def{VReg: p, Block: fn.Entry, Instr: -1, Param: true}
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for ii, in := range b.Instrs {
			if in == nil {
				continue
			}
			if in.Dst >= 0 {
				if _, exists := du.Defs[in.Dst]; !exists {
					du.Defs[in.Dst] = Def{VReg: in.Dst, Block: bi, Instr: ii}
				}
			}
			if in.HasDstHi && in.DstHi >= 0 {
				if _, exists := du.Defs[in.DstHi]; !exists {
					du.Defs[in.DstHi] = Def{VReg: in.DstHi, Block: bi, Instr: ii}
				}
			}
			for ai, a := range in.Args {
				if a.Kind != OpndReg {
					continue
				}
				du.Uses[a.Reg] = append(du.Uses[a.Reg], Use{
					VReg: a.Reg, Block: bi, Instr: ii, Arg: ai,
				})
				du.ByUse[a.Reg]++
			}
			for pi, inc := range in.Phi {
				if inc.Value.Kind != OpndReg {
					continue
				}
				du.Uses[inc.Value.Reg] = append(du.Uses[inc.Value.Reg], Use{
					VReg: inc.Value.Reg, Block: bi, Instr: ii, Arg: pi,
					Phi: true, PhiBlock: inc.Block,
				})
				du.ByUse[inc.Value.Reg]++
			}
		}
	}
	return du
}

// Def returns the definition site of vreg v.
func (d *DefUse) Def(v int) (Def, bool) {
	if d == nil {
		return Def{}, false
	}
	def, ok := d.Defs[v]
	return def, ok
}

// UsesOf returns all uses of vreg v.
func (d *DefUse) UsesOf(v int) []Use {
	if d == nil {
		return nil
	}
	return d.Uses[v]
}

// UseCount returns the total number of register uses of vreg v.
func (d *DefUse) UseCount(v int) int {
	if d == nil {
		return 0
	}
	return d.ByUse[v]
}
