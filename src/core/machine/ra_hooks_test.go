package machine

import (
	"strings"
	"testing"
)

func buildRAParamsTestFunc(t *testing.T, nparams int, withCall bool) (*Module, *Function, []int) {
	t.Helper()
	m := NewModule("ra-hooks", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	m.Functions = append(m.Functions, &Function{Name: "ext", External: true, RetBits: 32})
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	var pids []int
	for i := 0; i < nparams; i++ {
		v := fn.NewVReg(GPR32, 32, true, false, "")
		fn.Params = append(fn.Params, v.ID)
		fn.ParamBits = append(fn.ParamBits, 32)
		fn.ParamPtr = append(fn.ParamPtr, false)
		pids = append(pids, v.ID)
	}
	acc := pids[0]
	blk := fn.NewBlock("entry")
	var instrs []*Instr
	if withCall {
		r := fn.NewVReg(GPR32, 32, true, false, "")
		instrs = append(instrs, &Instr{Op: OpCall, Dst: r.ID, Callee: "ext"})
		// Keep the first parameter live across the call; define a fresh vreg
		// for the sum so SSA single-definition remains valid.
		merged := fn.NewVReg(GPR32, 32, true, false, "")
		instrs = append(instrs, &Instr{Op: OpAdd, Dst: merged.ID, Args: []Operand{Reg(acc), Reg(r.ID)}})
		acc = merged.ID
	}
	for i := 1; i < nparams; i++ {
		nv := fn.NewVReg(GPR32, 32, true, false, "")
		instrs = append(instrs, &Instr{Op: OpAdd, Dst: nv.ID, Args: []Operand{Reg(acc), Reg(pids[i])}})
		acc = nv.ID
	}
	instrs = append(instrs, &Instr{Op: OpRet, Dst: -1, Args: []Operand{Reg(acc)}})
	blk.Instrs = instrs
	if err := m.Verify(); err != nil {
		t.Fatalf("verify test function: %v", err)
	}
	return m, fn, pids
}

func TestMachineRegAllocPrecolored(t *testing.T) {
	_, fn, pids := buildRAParamsTestFunc(t, 2, false)
	spec := RegAllocSpec{
		Class:      GPR32,
		Palette:    []int{5, 6},
		Precolored: map[int]int{pids[0]: 6},
	}
	res, err := AllocateRegisters(fn, spec)
	if err != nil {
		t.Fatalf("alloc: %v", err)
	}
	if res.Color[pids[0]] != 6 {
		t.Fatalf("precolored param colored %d, want 6", res.Color[pids[0]])
	}
	if res.Color[pids[1]] == 6 {
		t.Fatalf("interfering param stole precolored color 6: %v", res.Color)
	}
	if err := VerifyRA(fn, res, spec); err != nil {
		t.Fatalf("VerifyRA: %v", err)
	}

	// Two interfering vregs cannot both be fixed to the same register.
	_, fn2, pids2 := buildRAParamsTestFunc(t, 2, false)
	_, err = AllocateRegisters(fn2, RegAllocSpec{
		Class:      GPR32,
		Palette:    []int{5, 6},
		Precolored: map[int]int{pids2[0]: 5, pids2[1]: 5},
	})
	if err == nil || !strings.Contains(err.Error(), "interfering precolored") {
		t.Fatalf("conflicting precolored error = %v", err)
	}

	// A precolored caller-saved register live across a call is rejected.
	_, fn3, pids3 := buildRAParamsTestFunc(t, 1, true)
	// pids3[0] is the accumulator and is live across the call.
	_, err = AllocateRegisters(fn3, RegAllocSpec{
		Class:       GPR32,
		Palette:     []int{5, 10},
		CallClobber: map[int]bool{5: true},
		Precolored:  map[int]int{pids3[0]: 5},
	})
	if err == nil || !strings.Contains(err.Error(), "live across a call") {
		t.Fatalf("call-live precolored error = %v", err)
	}

	// Fixed register must be in the palette and class.
	_, fn4, pids4 := buildRAParamsTestFunc(t, 1, false)
	_, err = AllocateRegisters(fn4, RegAllocSpec{
		Class:      GPR32,
		Palette:    []int{5, 6},
		Precolored: map[int]int{pids4[0]: 7},
	})
	if err == nil || !strings.Contains(err.Error(), "not in the palette") {
		t.Fatalf("non-palette precolored error = %v", err)
	}

	// VerifyRA rejects a result that ignored a precolor.
	_, fn5, pids5 := buildRAParamsTestFunc(t, 2, false)
	spec5 := RegAllocSpec{Class: GPR32, Palette: []int{5, 6}, Precolored: map[int]int{pids5[0]: 6}}
	res5, err := AllocateRegisters(fn5, spec5)
	if err != nil {
		t.Fatalf("alloc fn5: %v", err)
	}
	bad := &RegAllocResult{
		Color: map[int]int{}, Class: GPR32, ParamColors: res5.ParamColors,
		SpilledVRegs: res5.SpilledVRegs, SpillRounds: res5.SpillRounds,
	}
	for v, c := range res5.Color {
		bad.Color[v] = c
	}
	bad.Color[pids5[0]] = 5
	if err := VerifyRA(fn5, bad, spec5); err == nil || !strings.Contains(err.Error(), "precolored") {
		t.Fatalf("VerifyRA bad precolor error = %v", err)
	}
}

func TestMachineRegAllocCallClobberAlias(t *testing.T) {
	// CallClobber is the canonical spelling; CallerSaved remains supported and
	// both maps are unioned.
	for name, spec := range map[string]RegAllocSpec{
		"callclobber": {Class: GPR32, Palette: []int{5, 6, 10}, CallClobber: map[int]bool{5: true, 6: true}},
		"callersaved": {Class: GPR32, Palette: []int{5, 6, 10}, CallerSaved: map[int]bool{5: true, 6: true}},
		"union":       {Class: GPR32, Palette: []int{5, 6, 10}, CallClobber: map[int]bool{5: true}, CallerSaved: map[int]bool{6: true}},
	} {
		t.Run(name, func(t *testing.T) {
			_, fn, pids := buildRAParamsTestFunc(t, 1, true)
			res, err := AllocateRegisters(fn, spec)
			if err != nil {
				t.Fatalf("alloc: %v", err)
			}
			if res.Color[pids[0]] != 10 {
				t.Fatalf("call-live param colored %d, want 10", res.Color[pids[0]])
			}
			if err := VerifyRA(fn, res, spec); err != nil {
				t.Fatalf("VerifyRA: %v", err)
			}
		})
	}
}

func TestMachineRegAllocSpillCostHook(t *testing.T) {
	_, fn, pids := buildRAParamsTestFunc(t, 3, false)
	calls := map[int]int{}
	spec := RegAllocSpec{
		Class:   GPR32,
		Palette: []int{5, 6},
		SpillCost: func(fn *Function, vreg int, uses int) int {
			calls[vreg]++
			if vreg == pids[1] {
				return 0
			}
			return 100 + uses
		},
	}
	res, err := AllocateRegisters(fn, spec)
	if err != nil {
		t.Fatalf("alloc: %v", err)
	}
	if len(res.SpilledVRegs) == 0 || res.SpilledVRegs[0] != pids[1] {
		t.Fatalf("spill cost hook did not choose p1 first: spilled=%v", res.SpilledVRegs)
	}
	if calls[pids[1]] == 0 {
		t.Fatalf("spill cost hook was not consulted for p1")
	}

	_, fnBad, pidsBad := buildRAParamsTestFunc(t, 3, false)
	_, err = AllocateRegisters(fnBad, RegAllocSpec{
		Class:   GPR32,
		Palette: []int{5, 6},
		SpillCost: func(fn *Function, vreg int, uses int) int {
			if vreg == pidsBad[2] {
				return -1
			}
			return 10
		},
	})
	if err == nil || !strings.Contains(err.Error(), "spill cost hook") {
		t.Fatalf("negative spill cost error = %v", err)
	}
}

func TestMachineRegAllocSpillSlotHook(t *testing.T) {
	_, fn, _ := buildRAParamsTestFunc(t, 5, false)
	widths := map[int]int{}
	spec := RegAllocSpec{
		Class:   GPR32,
		Palette: []int{5, 6},
		SpillSlot: func(fn *Function, vreg int, widthBits int) (SpillSlotSpec, error) {
			widths[vreg] = widthBits
			return SpillSlotSpec{Size: 8, Align: 8}, nil
		},
	}
	res, err := AllocateRegisters(fn, spec)
	if err != nil {
		t.Fatalf("alloc: %v", err)
	}
	if res.Spills == 0 || len(fn.Slots) != res.Spills {
		t.Fatalf("spills=%d slots=%d", res.Spills, len(fn.Slots))
	}
	for _, slot := range fn.Slots {
		if slot == nil || slot.Size != 8 || slot.Align != 8 {
			t.Fatalf("spill slot = %+v, want size/align 8/8", slot)
		}
	}
	if len(widths) == 0 {
		t.Fatalf("spill slot hook was not called")
	}
	for v, w := range widths {
		if w != 32 {
			t.Fatalf("hook width for v%d = %d, want 32", v, w)
		}
	}

	_, fnBad, _ := buildRAParamsTestFunc(t, 5, false)
	_, err = AllocateRegisters(fnBad, RegAllocSpec{
		Class:   GPR32,
		Palette: []int{5, 6},
		SpillSlot: func(fn *Function, vreg int, widthBits int) (SpillSlotSpec, error) {
			return SpillSlotSpec{Size: 8, Align: 3}, nil
		},
	})
	if err == nil || !strings.Contains(err.Error(), "bad size/align") {
		t.Fatalf("bad spill slot align error = %v", err)
	}

	// Reserved hooks are accepted on the spec without changing allocation.
	_, fnReserved, _ := buildRAParamsTestFunc(t, 2, false)
	res, err = AllocateRegisters(fnReserved, RegAllocSpec{
		Class:      GPR32,
		Palette:    []int{5, 6},
		ShrinkWrap: &ShrinkWrapPolicy{EntryBlock: 0, ExitBlocks: []int{0}},
	})
	if err != nil || len(res.Color) == 0 {
		t.Fatalf("reserved hooks alloc = %+v, %v", res, err)
	}
}
