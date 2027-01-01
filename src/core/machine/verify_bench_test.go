package machine

import "testing"

// buildLargeModule creates a valid SSA function with nBlocks linear blocks and
// about 3*nBlocks instructions. It is used to benchmark verifier/optimizer cost
// on large functions without depending on the C frontend.
func buildLargeModule(nBlocks int) *Module {
	m := NewModule("large", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "big", Entry: 0, RetBits: 32, ParamBits: []int{32}, ParamPtr: []bool{false}}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR32, 32, true, false, "n")
	fn.Params = append(fn.Params, p.ID)
	acc := p.ID
	blocks := make([]*Block, nBlocks)
	for i := range blocks {
		blocks[i] = fn.NewBlock("b")
	}
	for i := 0; i < nBlocks; i++ {
		c := fn.NewVReg(GPR32, 32, true, false, "")
		a := fn.NewVReg(GPR32, 32, true, false, "")
		b := fn.NewVReg(GPR32, 32, true, false, "")
		blocks[i].Instrs = []*Instr{
			{Op: OpLi, Dst: c.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Imm(int64(i))}},
			{Op: OpAdd, Dst: a.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Reg(acc), Reg(c.ID)}},
			{Op: OpXor, Dst: b.ID, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Reg(a.ID), Reg(c.ID)}},
		}
		acc = b.ID
		if i+1 < nBlocks {
			blocks[i].Instrs = append(blocks[i].Instrs, &Instr{Op: OpBr, Dst: -1, Slot: -1, Target: i + 1, True: -1, False: -1, Default: -1})
		} else {
			blocks[i].Instrs = append(blocks[i].Instrs, &Instr{Op: OpRet, Dst: -1, Slot: -1, Target: -1, True: -1, False: -1, Default: -1, Args: []Operand{Reg(acc)}})
		}
	}
	return m
}

func BenchmarkVerifyLarge(b *testing.B) {
	m := buildLargeModule(300)
	if err := m.Verify(); err != nil {
		b.Fatal(err)
	}
	b.Run("full", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if err := m.VerifyLevel(VerifyFull); err != nil {
				b.Fatal(err)
			}
		}
	})
	b.Run("light", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			if err := m.VerifyLevel(VerifyLight); err != nil {
				b.Fatal(err)
			}
		}
	})
}

func BenchmarkOptimizeLarge(b *testing.B) {
	for i := 0; i < b.N; i++ {
		m := buildLargeModule(300)
		fn := m.Functions[0]
		b.StopTimer()
		if err := m.Verify(); err != nil {
			b.Fatal(err)
		}
		b.StartTimer()
		Optimize(fn)
		if err := m.Verify(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestVerifyLevels(t *testing.T) {
	// Duplicate definition: fails full SSA verification, passes light
	// structural checks, and is skipped by VerifyOff.
	m := NewModule("levels", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	v := fn.NewVReg(GPR32, 32, true, false, "")
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{
		{Op: OpLi, Dst: v.ID, Slot: -1, Args: []Operand{Imm(1)}},
		{Op: OpLi, Dst: v.ID, Slot: -1, Args: []Operand{Imm(2)}},
		{Op: OpRet, Dst: -1, Slot: -1, Args: []Operand{Reg(v.ID)}},
	}
	if err := m.VerifyLevel(VerifyFull); err == nil {
		t.Fatalf("full verify accepted duplicate definition")
	}
	if err := m.VerifyLevel(VerifyLight); err != nil {
		t.Fatalf("light verify rejected structurally valid module: %v", err)
	}
	if err := m.VerifyLevel(VerifyOff); err != nil {
		t.Fatalf("verify off returned error: %v", err)
	}
	// Structural error is rejected by light (and full) but skipped by off.
	m2 := NewModule("levels2", "test")
	m2.Info = NewTargetInfo("test", 32, 32)
	fn2 := &Function{Name: "g", Entry: 0, RetBits: 0}
	m2.Functions = append(m2.Functions, fn2)
	blk2 := fn2.NewBlock("entry")
	blk2.Instrs = []*Instr{{Op: OpBr, Dst: -1, Slot: -1, Target: 9}}
	if err := m2.VerifyLevel(VerifyLight); err == nil {
		t.Fatalf("light verify accepted bad branch target")
	}
	if err := m2.VerifyLevel(VerifyOff); err != nil {
		t.Fatalf("verify off returned error: %v", err)
	}
	if err := m2.VerifyLevel(VerifyLevel(99)); err == nil {
		t.Fatalf("unknown verify level accepted")
	}
}
