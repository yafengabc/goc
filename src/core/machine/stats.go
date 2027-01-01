package machine

import (
	"bytes"
	"fmt"
	"sort"
)

// ClassLive is a map from register class to a count. It is used for
// MaxLiveByClass and has a deterministic JSON encoding (known classes first
// in declaration order, unknown classes sorted by numeric id).
type ClassLive map[RegClass]int

func (c ClassLive) MarshalJSON() ([]byte, error) {
	if c == nil {
		return []byte("null"), nil
	}
	var b bytes.Buffer
	b.WriteByte('{')
	first := true
	write := func(key string, v int) {
		if !first {
			b.WriteByte(',')
		}
		first = false
		fmt.Fprintf(&b, "%q:%d", key, v)
	}
	known := []RegClass{GPR32, GPR64, FPR32, FPR64}
	seen := map[RegClass]bool{}
	for _, k := range known {
		if v, ok := c[k]; ok {
			write(k.String(), v)
			seen[k] = true
		}
	}
	var rest []int
	for k := range c {
		if !seen[k] {
			rest = append(rest, int(k))
		}
	}
	sort.Ints(rest)
	for _, rk := range rest {
		k := RegClass(rk)
		write(k.String(), c[k])
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

// Stats summarizes a machine function for pass and lowering diagnostics.
// VRegs is the cumulative number of vregs ever allocated (copy propagation and
// DCE do not reuse/remove vreg IDs, and spilling allocates fresh ones); use
// StatsWithPressure for live-range pressure.
type Stats struct {
	Instrs int `json:"instrs"`
	Phis   int `json:"phis"`
	Blocks int `json:"blocks"`
	VRegs  int `json:"vregs"`
	Moves  int `json:"moves"`

	DefinedVRegs int `json:"defined_vregs"`
	UsedVRegs    int `json:"used_vregs"`
	PairDefs     int `json:"pair_defs"`
	Allocas      int `json:"allocas"`
	Calls        int `json:"calls"`
	Loads        int `json:"loads"`
	Stores       int `json:"stores"`
	SpillLoads   int `json:"spill_loads"`
	SpillStores  int `json:"spill_stores"`

	Slots                int   `json:"slots"`
	AllocaSlots          int   `json:"alloca_slots"`
	SpillSlots           int   `json:"spill_slots"`
	ReferencedSlots      int   `json:"referenced_slots"`
	ReferencedSpillSlots int   `json:"referenced_spill_slots"`
	SlotBytes            int64 `json:"slot_bytes"`

	// Pressure fields are filled only by StatsWithPressure.
	HasPressure    bool      `json:"has_pressure,omitempty"`
	LiveVRegs      int       `json:"live_vregs,omitempty"`
	MaxLiveVRegs   int       `json:"max_live_vregs,omitempty"`
	MaxLiveByClass ClassLive `json:"max_live_by_class,omitempty"`
}

// Stats returns cheap structural counts without running liveness.
func (f *Function) Stats() Stats {
	s := Stats{}
	if f == nil {
		return s
	}
	s.Blocks = len(f.Blocks)
	s.VRegs = len(f.VRegs)
	s.Slots = len(f.Slots)
	allocaSlots := map[int]bool{}
	referencedSlots := map[int]bool{}
	referencedSpillSlots := map[int]bool{}
	isSpillSlot := func(id int) bool {
		return id >= 0 && id < len(f.Slots) && f.Slots[id] != nil && f.Slots[id].VReg >= 0
	}
	noteSlotRef := func(id int) {
		if id < 0 || id >= len(f.Slots) || f.Slots[id] == nil {
			return
		}
		referencedSlots[id] = true
		if isSpillSlot(id) {
			referencedSpillSlots[id] = true
		}
	}
	for _, sl := range f.Slots {
		if sl == nil {
			continue
		}
		s.SlotBytes += sl.Size
		if sl.VReg >= 0 {
			s.SpillSlots++
		}
	}
	for _, b := range f.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			s.Instrs++
			if in.Op == OpPhi {
				s.Phis++
			}
			if in.Op == OpMv {
				s.Moves++
			}
			if in.HasDstHi {
				s.PairDefs++
			}
			info, _ := in.Op.Info()
			isCall := in.Op == OpCall || info.Call && in.Op != OpRet
			if isCall {
				s.Calls++
			}
			isLoad := info.MayLoad && !isCall
			isStore := info.MayStore && !isCall
			if in.Op == OpAlloca {
				s.Allocas++
				if in.Slot >= 0 {
					allocaSlots[in.Slot] = true
					noteSlotRef(in.Slot)
				}
			}
			if isLoad {
				s.Loads++
				if len(in.Args) > 0 && in.Args[0].Kind == OpndSlot && isSpillSlot(in.Args[0].Slot) {
					s.SpillLoads++
				}
			}
			if isStore {
				s.Stores++
				if len(in.Args) > 0 && in.Args[0].Kind == OpndSlot && isSpillSlot(in.Args[0].Slot) {
					s.SpillStores++
				}
			}
			for _, a := range in.Args {
				if a.Kind == OpndSlot {
					noteSlotRef(a.Slot)
				}
			}
			for _, inc := range in.Phi {
				if inc.Value.Kind == OpndSlot {
					noteSlotRef(inc.Value.Slot)
				}
			}
		}
	}
	s.AllocaSlots = len(allocaSlots)
	s.ReferencedSlots = len(referencedSlots)
	s.ReferencedSpillSlots = len(referencedSpillSlots)
	du := AnalyzeDefUse(f)
	s.DefinedVRegs = len(du.Defs)
	s.UsedVRegs = len(du.Uses)
	return s
}

// StatsWithPressure returns Stats plus liveness pressure metrics from
// ComputeLiveness. It is intentionally opt-in because liveness is not free on
// the default compile path. MaxLiveVRegs counts virtual registers (not
// physical operands), treating HasDstHi pair results as two definitions and
// phi incoming values as edge uses via Liveness.LiveOut.
func (f *Function) StatsWithPressure() Stats {
	s := f.Stats()
	if f == nil || len(f.VRegs) == 0 {
		return s
	}
	lv := ComputeLiveness(f)
	nv := len(f.VRegs)
	ever := NewBitset(nv)
	classes := ClassLive{GPR32: 0, GPR64: 0, FPR32: 0, FPR64: 0}
	maxTotal := 0
	consider := func(live Bitset) {
		ever.OrWith(live)
		local := map[RegClass]int{}
		total := 0
		live.ForEach(func(v int) {
			if v < 0 || v >= len(f.VRegs) || f.VRegs[v] == nil {
				return
			}
			total++
			c := f.VRegs[v].Class
			local[c]++
		})
		if total > maxTotal {
			maxTotal = total
		}
		for c, n := range local {
			if n > classes[c] {
				classes[c] = n
			}
		}
	}
	for bi, b := range f.Blocks {
		if b == nil {
			continue
		}
		live := lv.LiveOut[bi].Clone()
		consider(live)
		for ii := len(b.Instrs) - 1; ii >= 0; ii-- {
			in := b.Instrs[ii]
			if in == nil || in.Op == OpPhi {
				continue
			}
			if in.Dst >= 0 {
				live = live.Clear(in.Dst)
			}
			if in.HasDstHi && in.DstHi >= 0 {
				live = live.Clear(in.DstHi)
			}
			for _, a := range in.Args {
				if a.Kind == OpndReg && a.Reg >= 0 && a.Reg < nv {
					live = live.Set(a.Reg)
				}
			}
			consider(live)
		}
		consider(lv.LiveIn[bi])
	}
	s.HasPressure = true
	s.LiveVRegs = ever.Count()
	s.MaxLiveVRegs = maxTotal
	s.MaxLiveByClass = classes
	return s
}
