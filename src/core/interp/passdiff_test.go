package interp_test

import (
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"goc/core"
	"goc/core/interp"
)

type diffPass struct {
	name  string
	apply func(*core.Module) error
}

func diffPasses() []diffPass {
	return []diffPass{
		{"Simplify", core.Simplify},
		{"PromoteAllocas", core.PromoteAllocas},
		{"ScalarReplaceAllocas", core.ScalarReplaceAllocas},
		{"InlineSimpleCalls", func(m *core.Module) error {
			_, err := core.InlineSimpleCalls(m)
			return err
		}},
		{"SimplifyAfterInline", core.Simplify},
		{"LayoutBlocks", func(m *core.Module) error {
			core.LayoutBlocks(m)
			return nil
		}},
		{"PruneUnreachableFunctions", func(m *core.Module) error {
			core.PruneUnreachableFunctions(m)
			return nil
		}},
	}
}

func evalPureModule(m *core.Module, fnName string, inputs []int) ([]int64, error) {
	vm, err := interp.New(m, interp.Options{StackSize: 1 << 16})
	if err != nil {
		return nil, err
	}
	outs := make([]int64, len(inputs))
	for i, x := range inputs {
		v, err := vm.Call(fnName, x)
		if err != nil {
			return nil, fmt.Errorf("%s(%d): %w", fnName, x, err)
		}
		outs[i] = v.Int64()
	}
	return outs, nil
}

func equalInt64s(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func buildWorkModule() *core.Module {
	m := core.NewModule("work", core.X86_64Windows())
	helper, _ := m.NewFunction("inc", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"v"})
	bh := core.NewBuilder(helper)
	bh.Ret(bh.Add(helper.Params[0], bh.ConstInt(1, core.I32)))

	fn, _ := m.NewFunction("work", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	b := core.NewBuilder(fn)
	x := fn.Params[0]
	zero := b.ConstInt(0, core.I32)
	one := b.ConstInt(1, core.I32)
	three := b.ConstInt(3, core.I32)
	five := b.ConstInt(5, core.I32)
	slot := b.Alloca(core.I32, 4)
	b.Store(slot, b.Add(x, five), 4, false)
	v := b.Load(slot, 4, false)
	cond := b.ICmp(core.CmpSgt, v, zero)
	left := fn.NewBlock("left")
	right := fn.NewBlock("right")
	merge := fn.NewBlock("merge")
	loop := fn.NewBlock("loop")
	body := fn.NewBlock("body")
	done := fn.NewBlock("done")
	b.CondBr(cond, left, right)

	b.SetBlock(left)
	lv := b.Sub(v, three)
	b.Br(merge)
	b.SetBlock(right)
	rv := b.Call(helper, v)
	b.Br(merge)

	b.SetBlock(merge)
	rphi := b.Phi(core.I32)
	b.Store(slot, rphi.Result, 4, false)
	base := b.Load(slot, 4, false)
	b.Br(loop)

	b.SetBlock(loop)
	i := b.Phi(core.I32)
	acc := b.Phi(core.I32)
	c := b.ICmp(core.CmpSlt, i.Result, b.ConstInt(4, core.I32))
	b.CondBr(c, body, done)

	b.SetBlock(body)
	sq := b.Mul(i.Result, i.Result)
	t := b.Add(acc.Result, b.Add(sq, i.Result))
	nextI := b.Add(i.Result, one)
	b.Br(loop)

	b.SetBlock(done)
	b.Ret(acc.Result)

	b.AddIncoming(rphi, left, lv)
	b.AddIncoming(rphi, right, rv)
	b.AddIncoming(i, merge, zero)
	b.AddIncoming(i, body, nextI)
	b.AddIncoming(acc, merge, base)
	b.AddIncoming(acc, body, t)
	return m
}

func TestPassDifferentialWorkModule(t *testing.T) {
	inputs := []int{-7, -1, 0, 1, 5, 40}
	m := buildWorkModule()
	if err := m.Verify(); err != nil {
		t.Fatalf("initial verify: %v", err)
	}
	want, err := evalPureModule(m, "work", inputs)
	if err != nil {
		t.Fatalf("baseline eval: %v", err)
	}
	for _, p := range diffPasses() {
		if err := p.apply(m); err != nil {
			t.Fatalf("%s: %v", p.name, err)
		}
		if err := m.Verify(); err != nil {
			t.Fatalf("after %s: verify: %v", p.name, err)
		}
		got, err := evalPureModule(m, "work", inputs)
		if err != nil {
			t.Fatalf("after %s: eval: %v", p.name, err)
		}
		if !equalInt64s(got, want) {
			t.Fatalf("after %s: outputs %v, want %v", p.name, got, want)
		}
	}
}

func randomBinary(b *core.Builder, rng *rand.Rand, lhs *core.Value, x *core.Value, c int64) *core.Value {
	switch rng.Intn(9) {
	case 0:
		return b.Add(lhs, x)
	case 1:
		return b.Sub(lhs, b.ConstInt(c, core.I32))
	case 2:
		return b.Xor(lhs, b.ConstInt(c, core.I32))
	case 3:
		return b.Mul(lhs, b.ConstInt(c|1, core.I32))
	case 4:
		return b.And(lhs, b.ConstInt(0xff, core.I32))
	case 5:
		return b.Or(lhs, b.ConstInt(1, core.I32))
	case 6:
		return b.LShr(lhs, b.ConstInt(1+int64(rng.Intn(3)), core.I32))
	case 7:
		return b.AShr(lhs, b.ConstInt(1+int64(rng.Intn(3)), core.I32))
	default:
		d := int64(1 + rng.Intn(7))
		return b.SDiv(lhs, b.ConstInt(d, core.I32))
	}
}

func buildSeedModule(seed int) *core.Module {
	rng := rand.New(rand.NewSource(int64(seed)))
	m := core.NewModule(fmt.Sprintf("seed%d", seed), core.X86_64Windows())
	fn, _ := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	b := core.NewBuilder(fn)
	x := fn.Params[0]
	zero := b.ConstInt(0, core.I32)
	one := b.ConstInt(1, core.I32)
	c1 := int64(rng.Intn(21) - 10)
	c2 := int64(rng.Intn(21) - 10)
	c3 := int64(rng.Intn(21) - 10)
	n := int64(2 + rng.Intn(8))

	slot := b.Alloca(core.I32, 4)
	b.Store(slot, b.Add(x, b.ConstInt(c1, core.I32)), 4, false)
	a := b.Load(slot, 4, false)
	cond := b.ICmp(core.CmpNe, b.And(a, one), zero)
	left := fn.NewBlock("left")
	right := fn.NewBlock("right")
	merge := fn.NewBlock("merge")
	loop := fn.NewBlock("loop")
	body := fn.NewBlock("body")
	done := fn.NewBlock("done")
	b.CondBr(cond, left, right)

	b.SetBlock(left)
	lv := randomBinary(b, rng, a, x, c2)
	b.Br(merge)
	b.SetBlock(right)
	rv := randomBinary(b, rng, a, x, c3)
	b.Br(merge)

	b.SetBlock(merge)
	rphi := b.Phi(core.I32)
	b.Store(slot, rphi.Result, 4, false)
	base := b.Load(slot, 4, false)
	b.Br(loop)

	b.SetBlock(loop)
	i := b.Phi(core.I32)
	acc := b.Phi(core.I32)
	c := b.ICmp(core.CmpSlt, i.Result, b.ConstInt(n, core.I32))
	b.CondBr(c, body, done)

	b.SetBlock(body)
	nextAcc := randomBinary(b, rng, acc.Result, x, int64(rng.Intn(9)-4))
	nextI := b.Add(i.Result, one)
	b.Br(loop)

	b.SetBlock(done)
	b.Ret(acc.Result)

	b.AddIncoming(rphi, left, lv)
	b.AddIncoming(rphi, right, rv)
	b.AddIncoming(i, merge, zero)
	b.AddIncoming(i, body, nextI)
	b.AddIncoming(acc, merge, base)
	b.AddIncoming(acc, body, nextAcc)
	return m
}

type savedDiffFailure struct {
	Seed      int     `json:"seed"`
	PassIndex int     `json:"pass_index"`
	Pass      string  `json:"pass"`
	Inputs    []int   `json:"inputs"`
	Before    []int64 `json:"before"`
	After     []int64 `json:"after"`
}

var passDiffInputs = []int{-9, -1, 0, 1, 2, 5, 123}

func runSeedDifferential(seed int) (*savedDiffFailure, error) {
	m := buildSeedModule(seed)
	if err := m.Verify(); err != nil {
		return nil, fmt.Errorf("initial verify: %w", err)
	}
	base, err := evalPureModule(m, "f", passDiffInputs)
	if err != nil {
		return nil, fmt.Errorf("baseline eval: %w", err)
	}
	for pi, p := range diffPasses() {
		before, err := evalPureModule(m, "f", passDiffInputs)
		if err != nil {
			return nil, fmt.Errorf("before %s: %w", p.name, err)
		}
		if err := p.apply(m); err != nil {
			return nil, fmt.Errorf("apply %s: %w", p.name, err)
		}
		if err := m.Verify(); err != nil {
			return nil, fmt.Errorf("verify after %s: %w", p.name, err)
		}
		after, err := evalPureModule(m, "f", passDiffInputs)
		if err != nil {
			return nil, fmt.Errorf("after %s: %w", p.name, err)
		}
		if !equalInt64s(before, after) || !equalInt64s(base, after) {
			return &savedDiffFailure{
				Seed:      seed,
				PassIndex: pi,
				Pass:      p.name,
				Inputs:    append([]int(nil), passDiffInputs...),
				Before:    before,
				After:     after,
			}, fmt.Errorf("seed %d pass %s changed results: before=%v after=%v base=%v", seed, p.name, before, after, base)
		}
	}
	return nil, nil
}

func recordDiffFailure(f savedDiffFailure) error {
	dir := filepath.Join("testdata", "diff_failures")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	path := filepath.Join(dir, fmt.Sprintf("seed_%d_pass_%d.json", f.Seed, f.PassIndex))
	return os.WriteFile(path, append(data, '\n'), 0o644)
}

func TestPassDifferentialSeeded(t *testing.T) {
	for seed := 1; seed <= 32; seed++ {
		fail, err := runSeedDifferential(seed)
		if err != nil {
			if fail != nil {
				if werr := recordDiffFailure(*fail); werr != nil {
					t.Errorf("seed %d: %v (also failed to save counterexample: %v)", seed, err, werr)
				} else {
					t.Errorf("seed %d: %v (saved counterexample under testdata/diff_failures)", seed, err)
				}
			} else {
				t.Errorf("seed %d: %v", seed, err)
			}
		}
	}
}

func TestPassDifferentialSavedFailures(t *testing.T) {
	dir := filepath.Join("testdata", "diff_failures")
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			t.Skip("no saved pass differential failures")
		}
		t.Fatal(err)
	}
	seen := map[int]bool{}
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Errorf("%s: %v", e.Name(), err)
			continue
		}
		var f savedDiffFailure
		if err := json.Unmarshal(data, &f); err != nil {
			t.Errorf("%s: %v", e.Name(), err)
			continue
		}
		if seen[f.Seed] {
			continue
		}
		seen[f.Seed] = true
		if fail, err := runSeedDifferential(f.Seed); err != nil {
			t.Errorf("saved counterexample %s (seed %d): %v (reproduced=%v)", e.Name(), f.Seed, err, fail != nil)
		}
	}
}
