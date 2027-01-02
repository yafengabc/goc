package machine

import "fmt"

// VerifyRA validates a register allocation result against the function's
// current SSA form and the allocation spec:
//
//   - every defined/used vreg handled by the allocation has the spec's class
//     and a color from the palette (spilled parameters are accounted for by
//     ParamSlots and ParamColors);
//   - parameters have consistent ParamColors;
//   - no two interfering vregs share a color;
//   - values live across an OpCall are not colored with a caller-saved
//     register.
//
// The function is not mutated. Callers normally invoke this before phi
// elimination while vreg operands are still explicit.
func VerifyRA(fn *Function, res *RegAllocResult, spec RegAllocSpec) error {
	if fn == nil {
		return fmt.Errorf("nil function")
	}
	if res == nil {
		return fmt.Errorf("nil register allocation result")
	}
	if len(spec.Palette) == 0 {
		return fmt.Errorf("empty register palette")
	}
	pal := make(map[int]bool, len(spec.Palette))
	for _, r := range spec.Palette {
		if r < 0 {
			return fmt.Errorf("negative palette register %d", r)
		}
		if pal[r] {
			return fmt.Errorf("duplicate palette register %d", r)
		}
		pal[r] = true
	}
	if res.Class != spec.Class {
		return fmt.Errorf("result class %s does not match spec class %s", res.Class, spec.Class)
	}
	if res.Spills < 0 || res.SpillRounds < 0 {
		return fmt.Errorf("negative spill count (spills=%d rounds=%d)", res.Spills, res.SpillRounds)
	}
	if res.Spills != res.SpillRounds {
		return fmt.Errorf("spills=%d differs from spill rounds=%d", res.Spills, res.SpillRounds)
	}
	if res.SpillRounds != len(res.SpilledVRegs) {
		return fmt.Errorf("spill rounds=%d differs from spilled vreg count=%d", res.SpillRounds, len(res.SpilledVRegs))
	}
	for _, id := range res.SpilledVRegs {
		if id < 0 || id >= len(fn.VRegs) || fn.VRegs[id] == nil {
			return fmt.Errorf("spilled vreg v%d is invalid", id)
		}
	}
	for i, v := range fn.VRegs {
		if v == nil || v.ID != i {
			if v == nil {
				return fmt.Errorf("nil vreg entry %d", i)
			}
			return fmt.Errorf("vreg entry %d has id %d", i, v.ID)
		}
	}
	if len(fn.ParamSlots) > 0 && len(fn.ParamSlots) != len(fn.Params) {
		return fmt.Errorf("ParamSlots has %d entries for %d params", len(fn.ParamSlots), len(fn.Params))
	}
	for i, s := range fn.ParamSlots {
		if s < -1 || s >= len(fn.Slots) {
			return fmt.Errorf("param %d has invalid spill slot %d", i, s)
		}
	}

	clobber := spec.callClobberRegs()
	precolored := map[int]int{}
	for v, fixed := range spec.Precolored {
		if v < 0 || v >= len(fn.VRegs) || fn.VRegs[v] == nil {
			return fmt.Errorf("precolored vreg v%d is invalid", v)
		}
		if fn.VRegs[v].Class != spec.Class {
			return fmt.Errorf("precolored v%d has class %s (allocator handles %s)", v, fn.VRegs[v].Class, spec.Class)
		}
		if !pal[fixed] {
			return fmt.Errorf("precolored v%d register %d is not in the palette", v, fixed)
		}
		c, ok := res.Color[v]
		if !ok {
			return fmt.Errorf("precolored v%d has no color", v)
		}
		if c != fixed {
			return fmt.Errorf("precolored v%d colored r%d, want r%d", v, c, fixed)
		}
		precolored[v] = fixed
	}
	for v, c := range res.Color {
		if v < 0 || v >= len(fn.VRegs) || fn.VRegs[v] == nil {
			return fmt.Errorf("color for invalid vreg v%d", v)
		}
		if fn.VRegs[v].Class != spec.Class {
			return fmt.Errorf("v%d has class %s but was allocated by %s", v, fn.VRegs[v].Class, spec.Class)
		}
		if !pal[c] {
			return fmt.Errorf("v%d colored with non-palette register %d", v, c)
		}
		if fixed, ok := precolored[v]; ok && c != fixed {
			return fmt.Errorf("precolored v%d colored r%d, want r%d", v, c, fixed)
		}
	}

	du := AnalyzeDefUse(fn)
	active := make(map[int]bool, len(du.Defs)+len(du.Uses))
	for v := range du.Defs {
		active[v] = true
	}
	for v := range du.Uses {
		active[v] = true
	}
	spilledParam := make(map[int]bool)
	for i, p := range fn.Params {
		if i < len(fn.ParamSlots) && fn.ParamSlots[i] >= 0 {
			spilledParam[p] = true
			if c, ok := res.Color[p]; ok {
				return fmt.Errorf("spilled parameter v%d still has color %d", p, c)
			}
		}
	}
	if len(res.ParamColors) != len(fn.Params) {
		return fmt.Errorf("ParamColors has %d entries for %d params", len(res.ParamColors), len(fn.Params))
	}
	for i, p := range fn.Params {
		if spilledParam[p] {
			if res.ParamColors[i] != -1 {
				return fmt.Errorf("spilled parameter %d has ParamColor %d, want -1", i, res.ParamColors[i])
			}
			continue
		}
		c, ok := res.Color[p]
		if !ok {
			return fmt.Errorf("parameter v%d has no color", p)
		}
		if res.ParamColors[i] != c {
			return fmt.Errorf("parameter %d ParamColor %d differs from color %d", i, res.ParamColors[i], c)
		}
	}
	for v := range active {
		if v < 0 || v >= len(fn.VRegs) || fn.VRegs[v] == nil {
			return fmt.Errorf("reference to invalid vreg v%d", v)
		}
		if spilledParam[v] {
			return fmt.Errorf("spilled parameter v%d is still referenced", v)
		}
		if fn.VRegs[v].Class != spec.Class {
			return fmt.Errorf("v%d has class %s, want %s", v, fn.VRegs[v].Class, spec.Class)
		}
		if _, ok := res.Color[v]; !ok {
			return fmt.Errorf("live v%d has no color", v)
		}
	}

	lv := ComputeLiveness(fn)
	nodes, adj, callLive, err := buildInterference(fn, lv, map[RegClass]RegAllocSpec{spec.Class: spec})
	if err != nil {
		return fmt.Errorf("interference graph: %w", err)
	}
	for v := range nodes {
		c, ok := res.Color[v]
		if !ok {
			return fmt.Errorf("interference node v%d has no color", v)
		}
		if callLive[v] && clobber[c] {
			return fmt.Errorf("v%d is live across a call but colored caller-saved r%d", v, c)
		}
	}
	for u := range nodes {
		cu := res.Color[u]
		for v := range adj[u] {
			if v <= u {
				continue
			}
			if c, ok := res.Color[v]; ok && c == cu {
				return fmt.Errorf("interfering v%d and v%d share color r%d", u, v, c)
			}
		}
	}
	return nil
}

// VerifyRAForClasses validates a multi-class allocation result. It mirrors
// VerifyRA, but each class is checked against its own palette, precolor set,
// and call-clobber map; interference edges exist only within a class.
func VerifyRAForClasses(fn *Function, res *RegAllocResult, specs []RegAllocSpec) error {
	if fn == nil {
		return fmt.Errorf("nil function")
	}
	if res == nil {
		return fmt.Errorf("nil register allocation result")
	}
	if len(specs) == 0 {
		return fmt.Errorf("empty register allocation spec list")
	}
	byClass := make(map[RegClass]RegAllocSpec, len(specs))
	palByGroup := make(map[RegClass]map[int]bool, len(specs))
	clobberByGroup := make(map[RegClass]map[int]bool, len(specs))
	globalPal := map[int]RegClass{}
	for _, spec := range specs {
		members := append([]RegClass{spec.Class}, spec.Classes...)
		for _, c := range members {
			if _, dup := byClass[c]; dup {
				return fmt.Errorf("duplicate register allocation class %s", c)
			}
			byClass[c] = spec
		}
		if len(spec.Palette) == 0 {
			return fmt.Errorf("empty register palette for class %s", spec.Class)
		}
		if _, dup := palByGroup[spec.Class]; dup {
			return fmt.Errorf("duplicate register allocation class %s", spec.Class)
		}
		pal := make(map[int]bool, len(spec.Palette))
		for _, r := range spec.Palette {
			if r < 0 {
				return fmt.Errorf("negative palette register %d", r)
			}
			if pal[r] {
				return fmt.Errorf("duplicate palette register %d", r)
			}
			if prev, ok := globalPal[r]; ok && prev != spec.Class {
				return fmt.Errorf("palette register %d shared by classes %s and %s", r, prev, spec.Class)
			}
			pal[r] = true
			globalPal[r] = spec.Class
		}
		palByGroup[spec.Class] = pal
		clobberByGroup[spec.Class] = spec.callClobberRegs()
	}
	if res.Spills < 0 || res.SpillRounds < 0 || res.Spills != res.SpillRounds || res.SpillRounds != len(res.SpilledVRegs) {
		return fmt.Errorf("invalid spill accounting (spills=%d rounds=%d spilled=%d)",
			res.Spills, res.SpillRounds, len(res.SpilledVRegs))
	}
	for _, id := range res.SpilledVRegs {
		if id < 0 || id >= len(fn.VRegs) || fn.VRegs[id] == nil {
			return fmt.Errorf("spilled vreg v%d is invalid", id)
		}
	}
	for i, v := range fn.VRegs {
		if v == nil || v.ID != i {
			if v == nil {
				return fmt.Errorf("nil vreg entry %d", i)
			}
			return fmt.Errorf("vreg entry %d has id %d", i, v.ID)
		}
	}
	if len(fn.ParamSlots) > 0 && len(fn.ParamSlots) != len(fn.Params) {
		return fmt.Errorf("ParamSlots has %d entries for %d params", len(fn.ParamSlots), len(fn.Params))
	}
	precolored := map[int]int{}
	for _, spec := range specs {
		for v, fixed := range spec.Precolored {
			if v < 0 || v >= len(fn.VRegs) || fn.VRegs[v] == nil {
				return fmt.Errorf("precolored vreg v%d is invalid", v)
			}
			if byClass[fn.VRegs[v].Class].Class != spec.Class {
				return fmt.Errorf("precolored v%d has class %s (spec class %s)", v, fn.VRegs[v].Class, spec.Class)
			}
			if !palByGroup[spec.Class][fixed] {
				return fmt.Errorf("precolored v%d register %d is not in the palette", v, fixed)
			}
			if c, ok := res.Color[v]; !ok || c != fixed {
				return fmt.Errorf("precolored v%d colored r%d, want r%d", v, c, fixed)
			}
			precolored[v] = fixed
		}
	}
	for v, c := range res.Color {
		if v < 0 || v >= len(fn.VRegs) || fn.VRegs[v] == nil {
			return fmt.Errorf("color for invalid vreg v%d", v)
		}
		cls := fn.VRegs[v].Class
		spec, ok := byClass[cls]
		if !ok {
			return fmt.Errorf("v%d has unallocated class %s", v, cls)
		}
		if !palByGroup[spec.Class][c] {
			return fmt.Errorf("v%d colored with non-palette register %d for class %s", v, c, cls)
		}
		if fixed, ok := spec.Precolored[v]; ok && c != fixed {
			return fmt.Errorf("precolored v%d colored r%d, want r%d", v, c, fixed)
		}
	}
	du := AnalyzeDefUse(fn)
	active := make(map[int]bool, len(du.Defs)+len(du.Uses))
	for v := range du.Defs {
		active[v] = true
	}
	for v := range du.Uses {
		active[v] = true
	}
	spilledParam := map[int]bool{}
	for i, p := range fn.Params {
		if i < len(fn.ParamSlots) && fn.ParamSlots[i] >= 0 {
			spilledParam[p] = true
			if c, ok := res.Color[p]; ok {
				return fmt.Errorf("spilled parameter v%d still has color %d", p, c)
			}
		}
	}
	if len(res.ParamColors) != len(fn.Params) {
		return fmt.Errorf("ParamColors has %d entries for %d params", len(res.ParamColors), len(fn.Params))
	}
	for i, p := range fn.Params {
		if spilledParam[p] {
			if res.ParamColors[i] != -1 {
				return fmt.Errorf("spilled parameter %d has ParamColor %d, want -1", i, res.ParamColors[i])
			}
			continue
		}
		c, ok := res.Color[p]
		if !ok {
			return fmt.Errorf("parameter v%d has no color", p)
		}
		if res.ParamColors[i] != c {
			return fmt.Errorf("parameter %d ParamColor %d differs from color %d", i, res.ParamColors[i], c)
		}
	}
	for v := range active {
		if v < 0 || v >= len(fn.VRegs) || fn.VRegs[v] == nil {
			return fmt.Errorf("reference to invalid vreg v%d", v)
		}
		if spilledParam[v] {
			return fmt.Errorf("spilled parameter v%d is still referenced", v)
		}
		if _, ok := byClass[fn.VRegs[v].Class]; !ok {
			return fmt.Errorf("v%d has class %s with no allocation spec", v, fn.VRegs[v].Class)
		}
		if _, ok := res.Color[v]; !ok {
			return fmt.Errorf("live v%d has no color", v)
		}
	}
	lv := ComputeLiveness(fn)
	nodes, adj, callLive, err := buildInterference(fn, lv, byClass)
	if err != nil {
		return fmt.Errorf("interference graph: %w", err)
	}
	for v := range nodes {
		c, ok := res.Color[v]
		if !ok {
			return fmt.Errorf("interference node v%d has no color", v)
		}
		cls := fn.VRegs[v].Class
		if callLive[v] && clobberByGroup[byClass[cls].Class][c] {
			return fmt.Errorf("v%d is live across a call but colored caller-saved r%d", v, c)
		}
	}
	for u := range nodes {
		cu := res.Color[u]
		for v := range adj[u] {
			if v <= u {
				continue
			}
			if c, ok := res.Color[v]; ok && c == cu {
				return fmt.Errorf("interfering v%d and v%d share color r%d", u, v, c)
			}
		}
	}
	return nil
}

// PhysicalOptions configures target-independent post-phi physical checks.
type PhysicalOptions struct {
	PhysCount    int
	ReadOnlyPhys map[int]bool
	AllowPhi     bool
}

// VerifyPhysical validates the post-phi physical form of a machine function:
// physical/virtual operands must resolve to valid registers, destinations must
// not target read-only registers, stack slot references must be in range and
// within the declared slot size, and alloca instructions must reference valid
// slots. It does not mutate the function.
func VerifyPhysical(fn *Function, color map[int]int, opts PhysicalOptions) error {
	if fn == nil {
		return fmt.Errorf("nil function")
	}
	if opts.PhysCount <= 0 {
		return fmt.Errorf("physical register count must be positive")
	}
	validPhys := func(r int) bool { return r >= 0 && r < opts.PhysCount }
	validDestPhys := func(r int) bool {
		return validPhys(r) && !opts.ReadOnlyPhys[r]
	}
	colorOf := func(v int) (int, error) {
		c, ok := color[v]
		if !ok {
			return 0, fmt.Errorf("v%d has no allocated color", v)
		}
		if !validPhys(c) {
			return 0, fmt.Errorf("v%d colored with invalid physical register %d", v, c)
		}
		return c, nil
	}
	checkSlot := func(bi, ii int, in *Instr, ai int, op Operand) error {
		if op.Slot < 0 || op.Slot >= len(fn.Slots) || fn.Slots[op.Slot] == nil {
			return fmt.Errorf("b%d:%d %s invalid stack slot %d", bi, ii, in.Op, op.Slot)
		}
		slot := fn.Slots[op.Slot]
		if slot.Size <= 0 || slot.Align <= 0 || slot.Align&(slot.Align-1) != 0 {
			return fmt.Errorf("b%d:%d %s slot%d has bad size/align %d/%d", bi, ii, in.Op, op.Slot, slot.Size, slot.Align)
		}
		width := slotAccessWidth(in, ai)
		if width > 0 {
			if op.Offset < 0 || op.Offset+width > slot.Size {
				return fmt.Errorf("b%d:%d %s slot%d offset %d width %d exceeds slot size %d",
					bi, ii, in.Op, op.Slot, op.Offset, width, slot.Size)
			}
		} else if op.Offset < 0 || op.Offset > slot.Size {
			return fmt.Errorf("b%d:%d %s slot%d offset %d out of range %d", bi, ii, in.Op, op.Slot, op.Offset, slot.Size)
		}
		return nil
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			return fmt.Errorf("nil block b%d", bi)
		}
		for ii, in := range b.Instrs {
			if in == nil {
				return fmt.Errorf("b%d:%d nil instruction", bi, ii)
			}
			if in.Op == OpPhi {
				if !opts.AllowPhi {
					return fmt.Errorf("b%d:%d phi survived phi elimination", bi, ii)
				}
				continue
			}
			if in.HasPhysDst {
				if !validDestPhys(in.DstPhys) {
					return fmt.Errorf("b%d:%d %s invalid/read-only physical dst r%d", bi, ii, in.Op, in.DstPhys)
				}
				if in.Dst != -1 {
					return fmt.Errorf("b%d:%d %s has both physical dst r%d and vreg dst v%d",
						bi, ii, in.Op, in.DstPhys, in.Dst)
				}
			} else if in.Dst >= 0 {
				c, err := colorOf(in.Dst)
				if err != nil {
					return fmt.Errorf("b%d:%d %s dst: %w", bi, ii, in.Op, err)
				}
				if !validDestPhys(c) {
					return fmt.Errorf("b%d:%d %s dst v%d mapped to read-only physical r%d",
						bi, ii, in.Op, in.Dst, c)
				}
			}
			if in.HasDstHi {
				c, err := colorOf(in.DstHi)
				if err != nil {
					return fmt.Errorf("b%d:%d %s high dst: %w", bi, ii, in.Op, err)
				}
				if !validDestPhys(c) {
					return fmt.Errorf("b%d:%d %s high dst v%d mapped to read-only physical r%d",
						bi, ii, in.Op, in.DstHi, c)
				}
			}
			if in.Op == OpAlloca {
				if in.Slot < 0 || in.Slot >= len(fn.Slots) || fn.Slots[in.Slot] == nil {
					return fmt.Errorf("b%d:%d alloca has invalid slot %d", bi, ii, in.Slot)
				}
				if in.Size <= 0 || in.Align <= 0 {
					return fmt.Errorf("b%d:%d alloca has bad size/align %d/%d", bi, ii, in.Size, in.Align)
				}
			}
			for ai, a := range in.Args {
				switch a.Kind {
				case OpndPhys:
					if !validPhys(a.Phys) {
						return fmt.Errorf("b%d:%d %s invalid physical operand r%d", bi, ii, in.Op, a.Phys)
					}
				case OpndReg:
					if _, err := colorOf(a.Reg); err != nil {
						return fmt.Errorf("b%d:%d %s arg%d: %w", bi, ii, in.Op, ai, err)
					}
				case OpndSlot:
					if err := checkSlot(bi, ii, in, ai, a); err != nil {
						return err
					}
				}
			}
			switch in.Op {
			case OpCall:
				// Call arguments may reference private spill slots directly;
				// the target emitter materializes them into ABI registers or
				// outgoing stack slots without needing a live register.
			case OpRet:
				for ai, a := range in.Args {
					if a.Kind != OpndReg && a.Kind != OpndPhys {
						return fmt.Errorf("b%d:%d ret arg %d must be a register, got %s", bi, ii, ai, a)
					}
				}
			}
		}
	}
	return nil
}

func slotAccessWidth(in *Instr, ai int) int64 {
	if in == nil || ai != 0 {
		return 0
	}
	switch in.Op {
	case OpLoad, OpStore:
		if in.Width <= 0 {
			return 0
		}
		return int64(in.Width / 8)
	}
	return 0
}
