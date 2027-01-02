package riscv

import (
	"fmt"
	"sort"

	"goc/core/machine"
)

// VerifyPostRA checks the post-phi, post-frame-layout RV32 function:
//
//   - physical/virtual register operands and stack-slot references are valid
//     (via machine.VerifyPhysical, with x0 read-only);
//   - frame slots, saved registers and outgoing argument area fit in frame.size,
//     are aligned and do not overlap;
//   - every alloca maps to a valid slot with the recorded offset;
//   - parameter spill slots and parameter colors are consistent.
func VerifyPostRA(fn *machine.Function, res *machine.RegAllocResult, fr *rvFrame) error {
	if fn == nil {
		return fmt.Errorf("nil function")
	}
	if res == nil {
		return fmt.Errorf("nil register allocation result")
	}
	if err := verifyFrame(fn, fr); err != nil {
		return err
	}
	if err := machine.VerifyPhysical(fn, res.Color, machine.PhysicalOptions{
		PhysCount:    32,
		ReadOnlyPhys: map[int]bool{RegZero: true},
	}); err != nil {
		return err
	}
	if len(res.ParamColors) != len(fn.Params) {
		return fmt.Errorf("ParamColors has %d entries for %d params", len(res.ParamColors), len(fn.Params))
	}
	for i, p := range fn.Params {
		spilled := i < len(fn.ParamSlots) && fn.ParamSlots[i] >= 0
		if spilled {
			if res.ParamColors[i] != -1 {
				return fmt.Errorf("spilled parameter %d has color %d, want -1", i, res.ParamColors[i])
			}
			continue
		}
		c, ok := res.Color[p]
		if !ok {
			return fmt.Errorf("parameter v%d has no color", p)
		}
		if res.ParamColors[i] != c {
			return fmt.Errorf("parameter %d color %d differs from v%d color %d", i, res.ParamColors[i], p, c)
		}
	}
	return nil
}

func verifyFrame(fn *machine.Function, fr *rvFrame) error {
	if fr == nil {
		return fmt.Errorf("nil frame")
	}
	if fr.size < 0 || fr.size%16 != 0 {
		return fmt.Errorf("frame size %d is not a non-negative multiple of 16", fr.size)
	}
	if fr.outgoing < 0 || fr.outgoing > fr.size || fr.outgoing%4 != 0 {
		return fmt.Errorf("outgoing area %d invalid for frame size %d", fr.outgoing, fr.size)
	}
	if len(fr.savedRegs) == 0 || fr.savedRegs[0] != RegRA {
		return fmt.Errorf("frame saved registers %v must start with ra", fr.savedRegs)
	}
	seenRegs := map[int]bool{}
	type interval struct {
		start, end int64
		name       string
	}
	var occupied []interval
	for i, r := range fr.savedRegs {
		if r < 0 || r >= 32 || r == RegZero {
			return fmt.Errorf("frame saved register %d is invalid", r)
		}
		if seenRegs[r] {
			return fmt.Errorf("frame saves register %d twice", r)
		}
		seenRegs[r] = true
		if i > 0 && !isCalleeSaved(r) {
			return fmt.Errorf("frame saves non-callee-saved register %d", r)
		}
		off, ok := fr.saveOffsets[r]
		if !ok {
			return fmt.Errorf("frame missing save offset for register %d", r)
		}
		if off < 0 || off%4 != 0 || off+4 > fr.size {
			return fmt.Errorf("saved register %d offset %d out of frame size %d", r, off, fr.size)
		}
		occupied = append(occupied, interval{off, off + 4, fmt.Sprintf("save r%d", r)})
	}
	if len(fr.saveOffsets) != len(fr.savedRegs) {
		return fmt.Errorf("frame has %d save offsets for %d saved registers", len(fr.saveOffsets), len(fr.savedRegs))
	}
	if fr.hasVaArea {
		if fr.vaOffset < 0 || fr.vaOffset%4 != 0 || fr.vaOffset+32 > fr.size {
			return fmt.Errorf("variadic save area offset %d size 32 out of frame size %d", fr.vaOffset, fr.size)
		}
		occupied = append(occupied, interval{fr.vaOffset, fr.vaOffset + 32, "variadic save area"})
	}
	if fn.Variadic && !fr.hasVaArea {
		return fmt.Errorf("variadic function has no register save area")
	}
	if !fn.Variadic && fr.hasVaArea {
		return fmt.Errorf("non-variadic function has a variadic save area")
	}
	for i, s := range fn.Slots {
		if s == nil {
			return fmt.Errorf("nil stack slot %d", i)
		}
		if s.Size <= 0 || s.Align <= 0 || s.Align > 16 || s.Align&(s.Align-1) != 0 {
			return fmt.Errorf("slot%d has bad size/align %d/%d", i, s.Size, s.Align)
		}
		if s.Offset < 0 || s.Offset%s.Align != 0 || s.Offset+s.Size < s.Offset || s.Offset+s.Size > fr.size {
			return fmt.Errorf("slot%d offset %d size %d align %d out of frame size %d",
				i, s.Offset, s.Size, s.Align, fr.size)
		}
		if s.Offset < fr.outgoing {
			return fmt.Errorf("slot%d offset %d overlaps outgoing area [0,%d)", i, s.Offset, fr.outgoing)
		}
		occupied = append(occupied, interval{s.Offset, s.Offset + s.Size, fmt.Sprintf("slot%d", i)})
	}
	sort.Slice(occupied, func(i, j int) bool {
		if occupied[i].start != occupied[j].start {
			return occupied[i].start < occupied[j].start
		}
		return occupied[i].end < occupied[j].end
	})
	for i := 1; i < len(occupied); i++ {
		if occupied[i].start < occupied[i-1].end {
			return fmt.Errorf("frame regions overlap: %s [%d,%d) and %s [%d,%d)",
				occupied[i-1].name, occupied[i-1].start, occupied[i-1].end,
				occupied[i].name, occupied[i].start, occupied[i].end)
		}
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for ii, in := range b.Instrs {
			if in == nil || in.Op != machine.OpAlloca {
				continue
			}
			if in.Slot < 0 || in.Slot >= len(fn.Slots) || fn.Slots[in.Slot] == nil {
				return fmt.Errorf("b%d:%d alloca invalid slot %d", bi, ii, in.Slot)
			}
			slot := fn.Slots[in.Slot]
			off, ok := fr.allocaOffsets[in]
			if !ok {
				return fmt.Errorf("b%d:%d alloca has no frame offset", bi, ii)
			}
			if off != slot.Offset {
				return fmt.Errorf("b%d:%d alloca offset %d differs from slot%d offset %d",
					bi, ii, off, in.Slot, slot.Offset)
			}
			if in.Size > slot.Size || in.Align > slot.Align {
				return fmt.Errorf("b%d:%d alloca size/align %d/%d exceeds slot%d %d/%d",
					bi, ii, in.Size, in.Align, in.Slot, slot.Size, slot.Align)
			}
		}
	}
	for i, ps := range fn.ParamSlots {
		if ps < 0 {
			continue
		}
		if ps >= len(fn.Slots) || fn.Slots[ps] == nil {
			return fmt.Errorf("param %d invalid spill slot %d", i, ps)
		}
		if fn.Slots[ps].Size < 4 {
			return fmt.Errorf("param %d spill slot%d size %d < 4", i, ps, fn.Slots[ps].Size)
		}
	}
	return nil
}
