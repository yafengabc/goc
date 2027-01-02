package machine

import (
	"strings"
	"testing"
)

func buildRoundTripModule() *Module {
	m := NewModule("rt", "x64")
	m.Info = NewTargetInfo("x64", 64, 64)
	m.Globals = append(m.Globals, &Global{Name: "g", Size: 8, Align: 8, Init: []byte{1, 0, 0, 0, 0, 0, 0, 0}})
	extParam := &VReg{ID: 0, Class: GPR64, Bits: 64, Signed: true}
	ext := &Function{
		Name: "ext", External: true, RetBits: 64, Params: []int{0},
		VRegs: []*VReg{extParam}, ParamBits: []int{64}, ParamPtr: []bool{false},
		ImportLibrary: "libc",
	}
	m.Functions = append(m.Functions, ext)
	fn := &Function{Name: "f", Entry: 0, RetBits: 64}
	fn.ParamBits = []int{64}
	fn.ParamPtr = []bool{true}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(GPR64, 64, false, true, "p")
	fn.Params = append(fn.Params, p.ID)
	slot := fn.NewVReg(GPR64, 64, false, true, "")
	base := fn.NewVReg(GPR64, 64, false, true, "")
	val := fn.NewVReg(GPR64, 64, true, false, "")
	cond := fn.NewVReg(GPR64, 1, false, false, "")
	sel := fn.NewVReg(GPR64, 64, true, false, "")
	called := fn.NewVReg(GPR64, 64, true, false, "")
	entry := fn.NewBlock("entry")
	one := fn.NewBlock("one")
	two := fn.NewBlock("two")
	dead := fn.NewBlock("dead")
	_ = dead
	entry.Instrs = []*Instr{
		{Op: OpAlloca, Dst: slot.ID, Size: 16, Align: 8},
		{Op: OpLa, Dst: base.ID, Args: []Operand{Sym("g", 4)}},
		{Op: OpLoad, Width: 64, Signed: true, Dst: val.ID, Args: []Operand{RegOff(base.ID, 8)}},
		{Op: OpCmp, Dst: cond.ID, Cond: CondLt, Width: 64, Args: []Operand{Reg(val.ID), Imm(3)}},
		{Op: OpSelect, Dst: sel.ID, Args: []Operand{Reg(cond.ID), Reg(val.ID), Imm(0)}},
		{Op: OpCondBr, Dst: -1, Args: []Operand{Reg(cond.ID)}, True: one.Index, False: two.Index},
	}
	one.Instrs = []*Instr{
		{Op: OpCall, Dst: called.ID, Callee: "ext", Args: []Operand{Reg(sel.ID)}},
		{Op: OpRet, Dst: -1, Args: []Operand{Reg(called.ID)}},
	}
	two.Instrs = []*Instr{
		{Op: OpSwitch, Dst: -1, Args: []Operand{Reg(sel.ID)}, Default: one.Index,
			Cases: []SwitchCase{{Value: -7, Dest: one.Index}, {Value: 9, Dest: dead.Index}}},
	}
	dead.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Reg(sel.ID)}}}
	return m
}

func TestParseModuleRoundTrip(t *testing.T) {
	m := buildRoundTripModule()
	if err := m.Verify(); err != nil {
		t.Fatalf("fixture verify: %v", err)
	}
	orig := m.String()
	parsed, err := ParseModule(orig)
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, orig)
	}
	if err := parsed.Verify(); err != nil {
		t.Fatalf("parsed verify: %v\n%s", err, orig)
	}
	if got := parsed.String(); got != orig {
		t.Fatalf("round-trip mismatch:\n--- want ---\n%s\n--- got ---\n%s", orig, got)
	}
}

func TestParseSwitchWithoutDefaultRoundTrip(t *testing.T) {
	m := NewModule("sw", "test")
	m.Info = NewTargetInfo("test", 32, 32)
	fn := &Function{Name: "f", Entry: 0}
	v := fn.NewVReg(GPR32, 32, true, false, "x")
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{{Op: OpSwitch, Dst: -1, Args: []Operand{Reg(v.ID)}, Default: -1,
		Cases: []SwitchCase{{Value: 1, Dest: 0}}}}
	m.Functions = append(m.Functions, fn)
	orig := m.String()
	if strings.Contains(orig, "default=b-1") {
		t.Fatalf("printer emitted negative default block: %s", orig)
	}
	parsed, err := ParseModule(orig)
	if err != nil {
		t.Fatalf("parse: %v\n%s", err, orig)
	}
	if got := parsed.String(); got != orig {
		t.Fatalf("round-trip mismatch:\n--- want ---\n%s\n--- got ---\n%s", orig, got)
	}
}

func TestParseModuleRejectsMalformed(t *testing.T) {
	cases := []string{
		"",
		"not a module",
		"machine \"x\" target=\"x64\"\nfunc @f() {\nb0 e:\n  bogus v0\n}\n",
		"machine \"x\" target=\"x64\"\nfunc @f() {\nb1 e:\n}\n",
		"machine \"x\" target=\"x64\"\nfunc @f() {\nb0 e:\n  ret v0\n",
		"machine \"x\" target=\"x64\"\nfunc @f() {\nb0 e:\n  condbr v0, b0\n}\n",
	}
	for _, in := range cases {
		if _, err := ParseModule(in); err == nil {
			t.Fatalf("malformed MIR accepted: %q", strings.TrimSpace(in))
		}
	}
}
