package riscv

import (
	"testing"

	"goc/core/machine"
)

func TestVerifyFrameRejectsOverlapAndMisalignment(t *testing.T) {
	fn := &machine.Function{Name: "f", Entry: 0, Slots: []*machine.StackSlot{
		{ID: 0, Size: 4, Align: 4, Offset: 8},
	}}
	fr := &rvFrame{
		size:      32,
		outgoing:  0,
		savedRegs: []int{RegRA, RegS0},
		saveOffsets: map[int]int64{
			RegRA: 24,
			RegS0: 28,
		},
		allocaOffsets: map[*machine.Instr]int64{},
	}
	if err := verifyFrame(fn, fr); err != nil {
		t.Fatalf("valid frame rejected: %v", err)
	}

	bad := *fr
	bad.saveOffsets = map[int]int64{RegRA: 24, RegS0: 28}
	bad.savedRegs = []int{RegRA, RegS0}
	// Overlap slot with a saved register.
	fnOverlap := &machine.Function{Name: "f", Slots: []*machine.StackSlot{
		{ID: 0, Size: 8, Align: 4, Offset: 24},
	}}
	if err := verifyFrame(fnOverlap, &bad); err == nil {
		t.Fatalf("accepted overlapping slot/save region")
	}

	// Slot misaligned for its alignment.
	fnMis := &machine.Function{Name: "f", Slots: []*machine.StackSlot{
		{ID: 0, Size: 4, Align: 8, Offset: 4},
	}}
	if err := verifyFrame(fnMis, fr); err == nil {
		t.Fatalf("accepted misaligned slot")
	}

	// Frame size not a multiple of 16.
	badSize := *fr
	badSize.size = 20
	if err := verifyFrame(fn, &badSize); err == nil {
		t.Fatalf("accepted frame size 20")
	}

	// Missing ra save.
	badSave := *fr
	badSave.savedRegs = []int{RegS0}
	badSave.saveOffsets = map[int]int64{RegS0: 28}
	if err := verifyFrame(fn, &badSave); err == nil {
		t.Fatalf("accepted frame without ra save")
	}
}

func TestVerifyFrameAllocaOffsetMismatch(t *testing.T) {
	fn := &machine.Function{Name: "f", Entry: 0, Slots: []*machine.StackSlot{
		{ID: 0, Size: 16, Align: 8, Offset: 8},
	}}
	in := &machine.Instr{Op: machine.OpAlloca, Dst: 0, Slot: 0, Size: 12, Align: 4}
	blk := &machine.Block{Instrs: []*machine.Instr{in}}
	fn.Blocks = []*machine.Block{blk}
	fr := &rvFrame{
		size:          32,
		outgoing:      0,
		savedRegs:     []int{RegRA},
		saveOffsets:   map[int]int64{RegRA: 24},
		allocaOffsets: map[*machine.Instr]int64{in: 8},
	}
	if err := verifyFrame(fn, fr); err != nil {
		t.Fatalf("valid alloca frame rejected: %v", err)
	}
	fr.allocaOffsets[in] = 0
	if err := verifyFrame(fn, fr); err == nil {
		t.Fatalf("accepted alloca offset mismatch")
	}
}
