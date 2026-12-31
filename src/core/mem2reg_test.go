package core

import (
	"strings"
	"testing"
)

func countOps(fn *Function, op Opcode) int {
	n := 0
	for _, b := range fn.Blocks {
		for _, in := range b.Instrs {
			if in.Op == op {
				n++
			}
		}
	}
	return n
}

func TestDominanceFrontiers(t *testing.T) {
	m := buildSumModule(t)
	fn := m.Functions[0]
	cfg := BuildCFG(fn)
	dt := Dominators(fn, cfg)
	df := DominanceFrontiers(fn, cfg, dt)
	loop := fn.BlockByName("loop")
	body := fn.BlockByName("body")
	has := func(blocks []*Block, want *Block) bool {
		for _, b := range blocks {
			if b == want {
				return true
			}
		}
		return false
	}
	if !has(df[body], loop) {
		t.Errorf("DF(body) = %v, want loop", df[body])
	}
	if !has(df[loop], loop) {
		t.Errorf("DF(loop) = %v, want loop (self-loop through body)", df[loop])
	}
}

func TestMem2RegDiamond(t *testing.T) {
	m := NewModule("diamond", X86_64Windows())
	fn, err := m.NewFunction("pick", FuncOf(I32, []*Type{I32}, false), []string{"c"})
	if err != nil {
		t.Fatal(err)
	}
	left := fn.NewBlock("left")
	right := fn.NewBlock("right")
	merge := fn.NewBlock("merge")
	b := NewBuilder(fn)
	c := fn.Params[0]
	x := b.Alloca(I32, 4)
	b.Store(x, b.ConstInt(1, I32), 4, false)
	b.CondBr(b.ICmp(CmpNe, c, b.ConstInt(0, I32)), left, right)

	b.SetBlock(left)
	b.Store(x, b.ConstInt(10, I32), 4, false)
	b.Br(merge)

	b.SetBlock(right)
	b.Store(x, b.ConstInt(20, I32), 4, false)
	b.Br(merge)

	b.SetBlock(merge)
	b.Ret(b.Load(x, 4, false))
	if err := b.Err(); err != nil {
		t.Fatal(err)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := PromoteAllocas(m); err != nil {
		t.Fatalf("promote: %v", err)
	}
	if n := countOps(fn, OpAlloca); n != 0 {
		t.Errorf("allocas remain: %d", n)
	}
	if n := countOps(fn, OpStore); n != 0 {
		t.Errorf("stores remain: %d", n)
	}
	if n := countOps(fn, OpLoad); n != 0 {
		t.Errorf("loads remain: %d", n)
	}
	var phi *Instr
	for _, in := range merge.Instrs {
		if in.Op == OpPhi {
			phi = in
			break
		}
	}
	if phi == nil {
		t.Fatalf("no phi inserted in merge:\n%s", m.String())
	}
	if len(phi.Incoming) != 2 {
		t.Fatalf("phi incoming = %d, want 2", len(phi.Incoming))
	}
	var vals []int64
	for _, inc := range phi.Incoming {
		if inc.Value.Kind != VConstInt {
			t.Fatalf("phi incoming %s is not constant", inc.Value)
		}
		vals = append(vals, inc.Value.Int)
	}
	if !((vals[0] == 10 && vals[1] == 20) || (vals[0] == 20 && vals[1] == 10)) {
		t.Errorf("phi incoming constants = %v, want 10 and 20", vals)
	}
}

func TestMem2RegLoop(t *testing.T) {
	m := NewModule("loop", X86_64Windows())
	fn, err := m.NewFunction("sum", FuncOf(I32, []*Type{I32}, false), []string{"n"})
	if err != nil {
		t.Fatal(err)
	}
	loop := fn.NewBlock("loop")
	body := fn.NewBlock("body")
	done := fn.NewBlock("done")
	b := NewBuilder(fn)
	n := fn.Params[0]
	i := b.Alloca(I32, 4)
	s := b.Alloca(I32, 4)
	b.Store(i, b.ConstInt(0, I32), 4, false)
	b.Store(s, b.ConstInt(0, I32), 4, false)
	b.Br(loop)

	b.SetBlock(loop)
	cond := b.ICmp(CmpSlt, b.Load(i, 4, false), n)
	b.CondBr(cond, body, done)

	b.SetBlock(body)
	next := b.Add(b.Load(i, 4, false), b.ConstInt(1, I32))
	sum := b.Add(b.Load(s, 4, false), next)
	b.Store(i, next, 4, false)
	b.Store(s, sum, 4, false)
	b.Br(loop)

	b.SetBlock(done)
	b.Ret(b.Load(s, 4, false))
	if err := b.Err(); err != nil {
		t.Fatal(err)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := PromoteAllocas(m); err != nil {
		t.Fatalf("promote: %v", err)
	}
	if n := countOps(fn, OpAlloca) + countOps(fn, OpLoad) + countOps(fn, OpStore); n != 0 {
		t.Errorf("memory ops remain after promotion:\n%s", m.String())
	}
	if n := countOps(fn, OpPhi); n != 2 {
		t.Fatalf("loop phis = %d, want 2:\n%s", n, m.String())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after promote: %v", err)
	}
}

func TestMem2RegLeavesEscapedAndAggregateAllocas(t *testing.T) {
	m := NewModule("escape", X86_64Windows())
	fn, err := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := NewBuilder(fn)
	x := b.Alloca(I32, 4)
	arr := b.Alloca(ArrayOf(I32, 4), 4)
	b.Store(x, b.ConstInt(7, I32), 4, false)
	ap := b.GEP(arr, b.ConstInt(0, I32), b.ConstInt(0, I32))
	b.Store(ap, b.ConstInt(9, I32), 4, false)
	// GEP makes x's address escape (only direct load/store are promotable).
	p := b.GEP(x, b.ConstInt(0, I32))
	b.Ret(b.Load(p, 4, false))
	if err := b.Err(); err != nil {
		t.Fatal(err)
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("pre-verify: %v", err)
	}
	if err := PromoteAllocas(m); err != nil {
		t.Fatalf("promote: %v", err)
	}
	if n := countOps(fn, OpAlloca); n != 2 {
		t.Errorf("escaped/aggregate allocas were removed: %d remain, want 2", n)
	}
	if n := countOps(fn, OpLoad); n != 1 {
		t.Errorf("loads = %d, want 1", n)
	}
	if n := countOps(fn, OpStore); n != 2 {
		t.Errorf("stores = %d, want 2", n)
	}
}

func TestMem2RegStoreOnlyRemovesDeadStore(t *testing.T) {
	m := NewModule("dead", X86_64Windows())
	fn, err := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := NewBuilder(fn)
	x := b.Alloca(I32, 4)
	b.Store(x, b.ConstInt(7, I32), 4, false)
	b.Ret(b.ConstInt(3, I32))
	if err := b.Err(); err != nil {
		t.Fatal(err)
	}
	if err := PromoteAllocas(m); err != nil {
		t.Fatalf("promote: %v", err)
	}
	if n := countOps(fn, OpAlloca) + countOps(fn, OpStore); n != 0 {
		t.Errorf("dead alloca/store not removed:\n%s", m.String())
	}
	if err := m.Verify(); err != nil {
		t.Fatalf("verify after promote: %v", err)
	}
}

func TestMem2RegRejectsInvalidModule(t *testing.T) {
	m := NewModule("bad", X86_64Windows())
	fn, _ := m.NewFunction("f", FuncOf(I32, nil, false), nil)
	b := NewBuilder(fn)
	b.Ret(b.Add(b.ConstInt(1, I32), b.ConstInt(2, I64)))
	if err := PromoteAllocas(m); err == nil || !strings.Contains(err.Error(), "promote allocas input") {
		t.Fatalf("invalid module error = %v", err)
	}
}
