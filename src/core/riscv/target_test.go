package riscv

import (
	"strings"
	"testing"

	"goc/core/machine"
)

func TestTargetPrivateOpsStayInRISCVTable(t *testing.T) {
	// The shared table must not know RISC-V private pseudo ops.
	if _, ok := machine.GenericOpTable().LookupName("seqz"); ok {
		t.Fatalf("generic table exposes seqz")
	}
	if _, ok := machine.GenericOpTable().LookupName("snez"); ok {
		t.Fatalf("generic table exposes snez")
	}
	ti := newTargetInfo()
	if op, ok := ti.Ops.LookupName("seqz"); !ok || op != OpSeqz || !op.IsTargetSpecific() {
		t.Fatalf("riscv table seqz lookup = %v,%v", op, ok)
	}

	// A module using a target-private op verifies only with the right table.
	m := machine.NewModule("priv", TargetName)
	fn := &machine.Function{Name: "f", Entry: 0, RetBits: 32, RetPtr: false}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(machine.GPR32, 32, true, false, "p")
	fn.Params = append(fn.Params, p.ID)
	fn.ParamBits = []int{32}
	fn.ParamPtr = []bool{false}
	r := fn.NewVReg(machine.GPR32, 32, true, false, "")
	blk := fn.NewBlock("entry")
	blk.Instrs = []*machine.Instr{
		{Op: OpSeqz, Dst: r.ID, Args: []machine.Operand{machine.Reg(p.ID)}},
		{Op: machine.OpRet, Dst: -1, Args: []machine.Operand{machine.Reg(r.ID)}},
	}
	if err := m.Verify(); err == nil {
		t.Fatalf("generic target table accepted riscv-private op")
	}
	m.Info = ti
	if err := m.Verify(); err != nil {
		t.Fatalf("riscv target table rejected its own op: %v", err)
	}

	// Text round-trip: the module printer uses table names; plain ParseModule
	// (generic table) must reject "seqz", while ParseModuleWithTargetInfo keeps it.
	text := m.String()
	if !strings.Contains(text, "seqz") {
		t.Fatalf("printed module does not use target op name:\n%s", text)
	}
	if _, err := machine.ParseModule(text); err == nil {
		t.Fatalf("plain ParseModule accepted target-private op")
	}
	parsed, err := machine.ParseModuleWithTargetInfo(text, newTargetInfo())
	if err != nil {
		t.Fatalf("parse with target table: %v\n%s", err, text)
	}
	if err := parsed.Verify(); err != nil {
		t.Fatalf("parsed verify: %v\n%s", err, text)
	}
	if got := parsed.String(); got != text {
		t.Fatalf("round-trip mismatch:\n--- want ---\n%s\n--- got ---\n%s", text, got)
	}
}
