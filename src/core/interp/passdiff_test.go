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
	switch seed % 3 {
	case 1:
		return buildSeedAggFloatModule(seed)
	case 2:
		return buildSeedVarargsModule(seed)
	default:
		return buildSeedIntModule(seed)
	}
}

func seedKind(seed int) string {
	switch seed % 3 {
	case 1:
		return "agg_float"
	case 2:
		return "varargs"
	default:
		return "i32_cfg"
	}
}

func buildSeedIntModule(seed int) *core.Module {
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

// buildSeedAggFloatModule generates a struct/float mix: field stores and loads,
// whole-aggregate copy, float conversion/round-trip and a branch on fcmp.
func buildSeedAggFloatModule(seed int) *core.Module {
	rng := rand.New(rand.NewSource(int64(seed)))
	m := core.NewModule(fmt.Sprintf("seed_agg_%d", seed), core.X86_64Windows())
	agg := core.StructOf("SeedAgg",
		core.Field{Name: "i", Type: core.I32},
		core.Field{Name: "f", Type: core.F64},
		core.Field{Name: "j", Type: core.I32},
	)
	fn, _ := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	b := core.NewBuilder(fn)
	x := fn.Params[0]
	z := b.ConstInt(0, core.I32)
	f0 := b.ConstInt(0, core.I32)
	f1 := b.ConstInt(1, core.I32)
	f2 := b.ConstInt(2, core.I32)
	c1 := int64(rng.Intn(21) - 10)
	c2 := int64(rng.Intn(21) - 10)
	c3 := int64(rng.Intn(21) - 10)
	fm1 := float64(rng.Intn(8)+1) / 4.0
	fa1 := float64(rng.Intn(12)-6) / 2.0
	thresh := float64(rng.Intn(5)-1) / 2.0

	p := b.Alloca(agg, 8)
	pi := b.GEP(p, z, f0)
	pf := b.GEP(p, z, f1)
	b.Store(pi, b.Add(x, b.ConstInt(c1, core.I32)), 4, false)
	xf := b.SIToFP(x, core.F64)
	fv := b.FAdd(b.FMul(xf, b.ConstFloat(fm1, core.F64)), b.ConstFloat(fa1, core.F64))
	b.Store(pf, fv, 8, false)

	q := b.Alloca(agg, 8)
	whole := b.Load(p, 8, false)
	b.Store(q, whole, 8, false)
	qi := b.GEP(q, z, f0)
	qf := b.GEP(q, z, f1)
	qj := b.GEP(q, z, f2)
	iv := b.Load(qi, 4, false)
	fdec := b.Load(qf, 8, false)
	f32 := b.FPTrunc(fdec, core.F32)
	f64 := b.FPExt(f32, core.F64)
	cond := b.FCmp(core.CmpOgt, f64, b.ConstFloat(thresh, core.F64))
	conv := b.FPToSI(f64, core.I32)

	left := fn.NewBlock("left")
	right := fn.NewBlock("right")
	merge := fn.NewBlock("merge")
	b.CondBr(cond, left, right)

	b.SetBlock(left)
	lv := randomBinary(b, rng, b.Add(conv, iv), x, c2)
	b.Br(merge)
	b.SetBlock(right)
	rv := randomBinary(b, rng, b.Sub(conv, iv), x, c3)
	b.Br(merge)

	b.SetBlock(merge)
	r := b.Phi(core.I32)
	b.Store(qj, r.Result, 4, false)
	out := b.Load(qj, 4, false)
	b.Ret(out)

	b.AddIncoming(r, left, lv)
	b.AddIncoming(r, right, rv)
	return m
}

// buildSeedVarargsModule generates a variadic helper that walks 8-byte
// argument slots with va_start, called from a seeded wrapper function.
func buildSeedVarargsModule(seed int) *core.Module {
	rng := rand.New(rand.NewSource(int64(seed)))
	m := core.NewModule(fmt.Sprintf("seed_va_%d", seed), core.X86_64Windows())
	ft := core.FuncOf(core.I32, []*core.Type{core.I32}, true)
	vsum, _ := m.NewFunction("vsum", ft, []string{"n"})
	bv := core.NewBuilder(vsum)
	zero := bv.ConstInt(0, core.I32)
	one := bv.ConstInt(1, core.I32)
	eight := bv.ConstInt(8, core.I32)
	va := bv.VaStart()
	loop := vsum.NewBlock("loop")
	body := vsum.NewBlock("body")
	done := vsum.NewBlock("done")
	bv.Br(loop)

	bv.SetBlock(loop)
	i := bv.Phi(core.I32)
	cur := bv.Phi(core.PtrTo(core.I8))
	acc := bv.Phi(core.I32)
	lc := bv.ICmp(core.CmpSlt, i.Result, vsum.Params[0])
	bv.CondBr(lc, body, done)

	bv.SetBlock(body)
	p64 := bv.BitCast(cur.Result, core.PtrTo(core.I64))
	raw := bv.Load(p64, 8, false)
	val := bv.Trunc(raw, core.I32)
	nextAcc := randomBinary(bv, rng, acc.Result, val, int64(rng.Intn(9)-4))
	nextCur := bv.GEP(cur.Result, eight)
	nextI := bv.Add(i.Result, one)
	bv.Br(loop)

	bv.SetBlock(done)
	bv.Ret(acc.Result)

	bv.SetBlock(vsum.Entry)
	bv.AddIncoming(i, vsum.Entry, zero)
	bv.AddIncoming(cur, vsum.Entry, va)
	bv.AddIncoming(acc, vsum.Entry, zero)
	bv.AddIncoming(i, body, nextI)
	bv.AddIncoming(cur, body, nextCur)
	bv.AddIncoming(acc, body, nextAcc)

	fn, _ := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	b := core.NewBuilder(fn)
	x := fn.Params[0]
	a0 := randomBinary(b, rng, x, x, int64(rng.Intn(21)-10))
	a1 := b.Add(x, b.ConstInt(int64(rng.Intn(15)-7), core.I32))
	a2 := b.Sub(x, b.ConstInt(int64(rng.Intn(15)-7), core.I32))
	r := b.Call(vsum, b.ConstInt(3, core.I32), a0, a1, a2)
	b.Ret(randomBinary(b, rng, r, x, int64(rng.Intn(9)-4)))
	return m
}

type savedDiffFailure struct {
	Seed      int     `json:"seed"`
	Kind      string  `json:"kind"`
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
				Kind:      seedKind(seed),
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
	for seed := 1; seed <= 48; seed++ {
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
