package rir8

import (
	"strings"
	"testing"

	"goc/core"
)

func buildAndRun(t *testing.T, m *core.Module) uint64 {
	t.Helper()
	if err := m.Verify(); err != nil {
		t.Fatalf("core verify: %v\n%s", err, m)
	}
	ir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	if err := Optimize(ir); err != nil {
		t.Fatalf("optimize: %v\n%s", err, ir)
	}
	data, err := Encode(ir)
	if err != nil {
		t.Fatalf("encode: %v\n%s", err, ir)
	}
	img, err := DecodeImage(data)
	if err != nil {
		t.Fatalf("decode: %v", err)
	}
	if err := VerifyImage(img); err != nil {
		t.Fatalf("verify image: %v", err)
	}
	if _, err := DisassembleImage(img); err != nil {
		t.Fatalf("disassemble: %v", err)
	}
	res, err := RunImage(data, Options{})
	if err != nil {
		t.Fatalf("run: %v\n%s", err, ir)
	}
	return res.Value
}

func TestRIR8AddMulCall(t *testing.T) {
	m := core.NewModule("t", core.RIR8())
	add, err := m.NewFunction("add", core.FuncOf(core.I32, []*core.Type{core.I32, core.I32}, false), []string{"a", "b"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(add)
	b.Ret(b.Add(add.Params[0], b.Mul(add.Params[1], b.ConstInt(3, core.I32))))
	main, err := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	mb := core.NewBuilder(main)
	mb.Ret(mb.Call(add, mb.ConstInt(20, core.I32), mb.ConstInt(22, core.I32)))
	if got := buildAndRun(t, m); got != 86 {
		t.Fatalf("result = %d, want 86", got)
	}
}

func TestRIR8GlobalsArraysAndLoops(t *testing.T) {
	m := core.NewModule("globals", core.RIR8())
	arr := m.NewGlobal("arr", core.ArrayOf(core.I32, 4), 4)
	arr.InitElems = []*core.Value{
		{Kind: core.VConstInt, Type: core.I32, Int: 10},
		nil,
		{Kind: core.VConstInt, Type: core.I32, Int: 30},
		nil,
	}
	main, err := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(main)
	loop := main.NewBlock("loop")
	done := main.NewBlock("done")
	i := b.Alloca(core.I32, 4)
	sum := b.Alloca(core.I32, 4)
	b.Store(i, b.ConstInt(0, core.I32), 4, false)
	b.Store(sum, b.ConstInt(0, core.I32), 4, false)
	b.Br(loop)
	b.SetBlock(loop)
	iv := b.Load(i, 4, false)
	cmp := b.ICmp(core.CmpSlt, iv, b.ConstInt(4, core.I32))
	tbody := main.NewBlock("body")
	b.CondBr(cmp, tbody, done)
	b.SetBlock(tbody)
	base := b.GlobalAddr(arr)
	ptr := b.GEP(base, b.ConstInt(0, core.I32), iv)
	el := b.Load(ptr, 4, false)
	sv := b.Load(sum, 4, false)
	b.Store(sum, b.Add(sv, el), 4, false)
	b.Store(i, b.Add(iv, b.ConstInt(1, core.I32)), 4, false)
	b.Br(loop)
	b.SetBlock(done)
	b.Ret(b.Load(sum, 4, false))
	if got := buildAndRun(t, m); got != 40 {
		t.Fatalf("result = %d, want 40", got)
	}
}

func TestRIR8RejectsFloatExplicitly(t *testing.T) {
	m := core.NewModule("float", core.RIR8())
	fn, err := m.NewFunction("main", core.FuncOf(core.F64, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	b.Ret(b.ConstFloat(1.5, core.F64))
	if _, err := LowerModule(m); err == nil || !strings.Contains(err.Error(), "floating-point") {
		t.Fatalf("expected explicit floating-point diagnostic, got %v", err)
	}
}

func lowerRun(t *testing.T, m *core.Module, opts Options) (uint64, error) {
	t.Helper()
	if err := m.Verify(); err != nil {
		t.Fatalf("core verify: %v\n%s", err, m)
	}
	ir, err := LowerModule(m)
	if err != nil {
		return 0, err
	}
	if err := Optimize(ir); err != nil {
		return 0, err
	}
	data, err := Encode(ir)
	if err != nil {
		return 0, err
	}
	res, err := RunImage(data, opts)
	return res.Value, err
}

func TestRIR8RejectsVariadicIndirectAsmAndWide(t *testing.T) {
	t.Run("variadic", func(t *testing.T) {
		m := core.NewModule("v", core.RIR8())
		if _, err := m.NewFunction("main", core.FuncOf(core.I32, nil, true), nil); err != nil {
			t.Fatal(err)
		}
		if _, err := LowerModule(m); err == nil || !strings.Contains(err.Error(), "variadic") {
			t.Fatalf("want variadic diagnostic, got %v", err)
		}
	})
	t.Run("indirect", func(t *testing.T) {
		m := core.NewModule("ind", core.RIR8())
		add, _ := m.NewFunction("add", core.FuncOf(core.I32, []*core.Type{core.I32, core.I32}, false), []string{"a", "b"})
		ba := core.NewBuilder(add)
		ba.Ret(ba.Add(add.Params[0], add.Params[1]))
		main, _ := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
		b := core.NewBuilder(main)
		fp := b.FuncAddr(add)
		b.Ret(b.CallIndirect(fp, b.ConstInt(1, core.I32), b.ConstInt(2, core.I32)))
		if _, err := LowerModule(m); err == nil || !strings.Contains(err.Error(), "indirect calls") {
			t.Fatalf("want indirect-call diagnostic, got %v", err)
		}
	})
	t.Run("inline-asm", func(t *testing.T) {
		m := core.NewModule("asm", core.RIR8())
		main, _ := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
		b := core.NewBuilder(main)
		b.InlineAsm("nop", nil, nil)
		b.Ret(b.ConstInt(0, core.I32))
		if _, err := LowerModule(m); err == nil || !strings.Contains(err.Error(), "inline assembly") {
			t.Fatalf("want inline-asm diagnostic, got %v", err)
		}
	})
	t.Run("wide-int", func(t *testing.T) {
		m := core.NewModule("wide", core.RIR8())
		p128 := core.IntType(128, true)
		if err := m.Verify(); err != nil {
			t.Fatal(err)
		}
		fn, err := m.NewFunction("main", core.FuncOf(p128, nil, false), nil)
		if err != nil {
			t.Fatal(err)
		}
		b := core.NewBuilder(fn)
		b.Ret(b.ConstInt(1, p128))
		if _, err := LowerModule(m); err == nil || !strings.Contains(err.Error(), "128") {
			t.Fatalf("want wide-integer diagnostic, got %v", err)
		}
	})
}

func TestRIR8BranchRelaxationDisasmAndRun(t *testing.T) {
	m := NewModule("relax")
	fn := &Function{Name: "main", Consts: []Const{{Kind: ConstInt}}}
	b0 := &Block{Name: "entry"}
	b0.Instrs = []*Instr{
		{Op: OpLdc, Args: []uint8{0, 0}, Target: -1},
		{Op: OpJnz, Args: []uint8{0}, Target: 2},
		{Op: OpJmp, Target: 1},
	}
	b1 := &Block{Name: "body"}
	for i := 0; i < 70; i++ {
		b1.Instrs = append(b1.Instrs, &Instr{Op: OpLdc, Args: []uint8{0, 0}, Target: -1})
	}
	b1.Instrs = append(b1.Instrs, &Instr{Op: OpJmp, Target: 2})
	b2 := &Block{Name: "exit"}
	b2.Instrs = []*Instr{{Op: OpRetv, Target: -1}}
	fn.Blocks = []*Block{b0, b1, b2}
	m.Functions = []*Function{fn}
	m.Entry = 0
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	data, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	img, err := DecodeImage(data)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifyImage(img); err != nil {
		t.Fatal(err)
	}
	dis, err := DisassembleImage(img)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(dis, "jnz16") {
		t.Fatalf("expected relaxed 16-bit branch in disassembly:\n%s", dis)
	}
	res, err := RunImage(data, Options{})
	if err != nil || res.Value != 0 {
		t.Fatalf("run = %d, %v; want 0", res.Value, err)
	}
}

func TestRIR8OptimizeRemovesNopsThreadsAndPrunes(t *testing.T) {
	m := NewModule("opt")
	fn := &Function{Name: "main"}
	b0 := &Block{Name: "entry", Instrs: []*Instr{{Op: OpJmp, Target: 1}}}
	b1 := &Block{Name: "hop", Instrs: []*Instr{{Op: OpJmp, Target: 2}}}
	b2 := &Block{Name: "exit", Instrs: []*Instr{{Op: OpNop}, {Op: OpRetv}}}
	b3 := &Block{Name: "dead", Instrs: []*Instr{{Op: OpRetv}}}
	fn.Blocks = []*Block{b0, b1, b2, b3}
	m.Functions = []*Function{fn}
	m.Entry = 0
	if err := Optimize(m); err != nil {
		t.Fatal(err)
	}
	if len(fn.Blocks) != 2 {
		t.Fatalf("optimized blocks = %d, want 2\n%s", len(fn.Blocks), m)
	}
	if fn.Blocks[0].Instrs[0].Target != 1 {
		t.Fatalf("jump target = %d, want remapped 1", fn.Blocks[0].Instrs[0].Target)
	}
	if len(fn.Blocks[1].Instrs) != 1 || fn.Blocks[1].Instrs[0].Op != OpRetv {
		t.Fatalf("nop not removed: %s", m)
	}
	if err := Optimize(m); err != nil {
		t.Fatalf("optimize not idempotent: %v", err)
	}
}

func TestRIR8ImageRejectsMalformed(t *testing.T) {
	m := NewModule("img")
	fn := &Function{Name: "main"}
	fn.Blocks = []*Block{{Name: "entry", Instrs: []*Instr{{Op: OpRetv}}}}
	m.Functions = []*Function{fn}
	m.Entry = 0
	good, err := Encode(m)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeImage([]byte("RIR8")); err == nil {
		t.Fatal("short image accepted")
	}
	badMagic := append([]byte(nil), good...)
	badMagic[0] = 'X'
	if _, err := DecodeImage(badMagic); err == nil {
		t.Fatal("bad magic accepted")
	}
	badVer := append([]byte(nil), good...)
	badVer[4] = 99
	if _, err := DecodeImage(badVer); err == nil {
		t.Fatal("bad version accepted")
	}
	if _, err := DecodeImage(append(append([]byte(nil), good...), 0)); err == nil {
		t.Fatal("trailing bytes accepted")
	}
	if _, err := DecodeImage(good[:len(good)-1]); err == nil {
		t.Fatal("truncated image accepted")
	}

	checkImage := func(name string, img *Image, want string) {
		t.Helper()
		err := VerifyImage(img)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: err=%v, want substring %q", name, err, want)
		}
	}
	base := func(code []byte) *Image {
		return &Image{
			Version: Version2,
			Entry:   0,
			Functions: []*ImageFunction{{
				Name: "main", Code: code,
			}},
		}
	}
	checkImage("unknown-op", base([]byte{0xff}), "unknown opcode")
	checkImage("const-index", base([]byte{byte(OpLdc), 0, 9, byte(OpRetv)}), "const index")
	checkImage("branch-target", base([]byte{byte(OpJmp), 5, byte(OpRetv)}), "instruction boundary")
	checkImage("norm-width", base([]byte{byte(OpNorm), 0, 0, 7, 0, byte(OpRetv)}), "norm width")
	checkImage("no-terminator", base([]byte{byte(OpNop)}), "does not end in a terminator")
	callImg := base([]byte{byte(OpCall), 0, 255, 0, byte(OpRetv)})
	callImg.Functions[0].ParamCount = 2
	checkImage("call-window", callImg, "argument window")
	badEntry := base([]byte{byte(OpRetv)})
	badEntry.Entry = 4
	checkImage("entry", badEntry, "entry function")
}

func TestRIR8HostFunctionAndExternGlobal(t *testing.T) {
	m := core.NewModule("host", core.RIR8())
	ext := m.NewGlobal("ext", core.I32, 4)
	ext.External = true
	host, err := m.NewDeclaration("host_add", core.FuncOf(core.I32, []*core.Type{core.I32, core.I32}, false))
	if err != nil {
		t.Fatal(err)
	}
	main, err := m.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(main)
	addr := b.GlobalAddr(ext)
	gv := b.Load(addr, 4, false)
	sum := b.Call(host, b.ConstInt(2, core.I32), b.ConstInt(3, core.I32))
	b.Ret(b.Add(gv, sum))

	opts := Options{
		Host: map[string]HostFunc{
			"host_add": func(vm *VM, args []uint64) (uint64, error) {
				a, ok := vm.GlobalAddr("ext")
				if !ok {
					t.Fatal("ext global address missing")
				}
				ev, err := vm.ReadUint(a, 4)
				if err != nil {
					return 0, err
				}
				return args[0] + args[1] + ev, nil
			},
		},
		ExternGlobals: map[string][]byte{"ext": {5, 0, 0, 0}},
	}
	got, err := lowerRun(t, m, opts)
	if err != nil || got != 15 {
		t.Fatalf("host run = %d, %v; want 15", got, err)
	}
	if _, err := lowerRun(t, m, Options{}); err == nil || !strings.Contains(err.Error(), "unresolved external") {
		t.Fatalf("missing host: got %v, want unresolved external", err)
	}
	if _, err := lowerRun(t, m, Options{ExternGlobals: map[string][]byte{"nope": {1}}}); err == nil || !strings.Contains(err.Error(), "unknown global") {
		t.Fatalf("unknown extern global: got %v, want diagnostic", err)
	}
}

func TestRIR8VMErrors(t *testing.T) {
	div := core.NewModule("div", core.RIR8())
	fn, _ := div.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	b := core.NewBuilder(fn)
	b.Ret(b.SDiv(b.ConstInt(10, core.I32), b.ConstInt(0, core.I32)))
	if _, err := lowerRun(t, div, Options{}); err == nil || !strings.Contains(err.Error(), "division by zero") {
		t.Fatalf("divide by zero: got %v", err)
	}

	loop := core.NewModule("loop", core.RIR8())
	lf, _ := loop.NewFunction("main", core.FuncOf(core.I32, nil, false), nil)
	lb := core.NewBuilder(lf)
	body := lf.NewBlock("body")
	lb.Br(body)
	lb.SetBlock(body)
	lb.Br(body)
	if _, err := lowerRun(t, loop, Options{MaxSteps: 50}); err == nil || !strings.Contains(err.Error(), "step limit") {
		t.Fatalf("step limit: got %v", err)
	}

	trap := NewModule("trap")
	tfn := &Function{Name: "main"}
	tfn.Blocks = []*Block{{Name: "entry", Instrs: []*Instr{{Op: OpTrap}}}}
	trap.Functions = []*Function{tfn}
	trap.Entry = 0
	if data, err := Encode(trap); err != nil {
		t.Fatal(err)
	} else if _, err := RunImage(data, Options{}); err == nil || !strings.Contains(err.Error(), "trap") {
		t.Fatalf("trap: got %v", err)
	}

	null := NewModule("null")
	nullFn := &Function{Name: "main", Consts: []Const{{Kind: ConstInt}}}
	nullFn.Blocks = []*Block{{Name: "entry", Instrs: []*Instr{
		{Op: OpLdc, Args: []uint8{0, 0}, Target: -1},
		{Op: OpLd64, Args: []uint8{1, 0}, Target: -1},
		{Op: OpRet, Args: []uint8{1}, Target: -1},
	}}}
	null.Functions = []*Function{nullFn}
	null.Entry = 0
	if data, err := Encode(null); err != nil {
		t.Fatal(err)
	} else if _, err := RunImage(data, Options{}); err == nil || !strings.Contains(err.Error(), "below data region") {
		t.Fatalf("null deref: got %v", err)
	}
}
