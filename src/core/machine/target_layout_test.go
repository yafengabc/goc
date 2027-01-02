package machine

import (
	"testing"

	"goc/core"
)

func TestTargetInfoProjectsCoreDataLayout(t *testing.T) {
	layout := core.X86_64Linux()
	ti := NewTargetInfoFromLayout("x64", layout)
	if ti.Name != "x64" || ti.DataLayout() != layout {
		t.Fatalf("layout projection lost: name=%q layout=%p", ti.Name, ti.DataLayout())
	}
	if ti.PointerBits() != 64 || ti.WordBits() != 64 {
		t.Fatalf("projected widths = ptr %d word %d", ti.PointerBits(), ti.WordBits())
	}
	if ti.Ops == nil || ti.Ops.Name() != "x64" {
		t.Fatalf("op table not owned by target: %+v", ti.Ops)
	}

	rv := NewTargetInfoFromLayout("riscv32", core.RV32())
	if rv.PointerBits() != 32 || rv.WordBits() != 32 {
		t.Fatalf("rv projected widths = ptr %d word %d", rv.PointerBits(), rv.WordBits())
	}

	legacy := NewTargetInfo("test", 32, 32)
	if legacy.PointerBits() != 32 || legacy.WordBits() != 32 {
		t.Fatalf("legacy widths = ptr %d word %d", legacy.PointerBits(), legacy.WordBits())
	}

	// A parsed module with an explicit layout-backed target descriptor must
	// infer 64-bit vreg declarations from that layout and round-trip.
	m := NewModule("projection", "x64")
	m.Info = ti
	fn := &Function{Name: "f", Entry: 0, RetBits: 64}
	fn.ParamBits = []int{64}
	fn.ParamPtr = []bool{false}
	p := fn.NewVReg(GPR64, 64, true, false, "x")
	fn.Params = append(fn.Params, p.ID)
	blk := fn.NewBlock("entry")
	blk.Instrs = []*Instr{{Op: OpRet, Dst: -1, Args: []Operand{Reg(p.ID)}}}
	m.Functions = append(m.Functions, fn)
	if err := m.Verify(); err != nil {
		t.Fatalf("fixture verify: %v", err)
	}
	text := m.String()
	parsed, err := ParseModuleWithTargetInfo(text, NewTargetInfoFromLayout("x64", core.X86_64Linux()))
	if err != nil {
		t.Fatalf("parse layout target: %v\n%s", err, text)
	}
	if parsed.Info == nil || parsed.Info.PointerBits() != 64 || parsed.Info.WordBits() != 64 {
		t.Fatalf("parsed target projection = %+v", parsed.Info)
	}
	if err := parsed.Verify(); err != nil {
		t.Fatalf("parsed verify: %v", err)
	}
	if got := parsed.String(); got != text {
		t.Fatalf("round-trip mismatch:\n--- want ---\n%s\n--- got ---\n%s", text, got)
	}
}
