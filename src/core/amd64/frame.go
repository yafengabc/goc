package amd64

import (
	"fmt"
	"sort"

	"goc/core"
	"goc/core/machine"
)

// x64Frame is the finalized rsp-relative frame layout of one function. All
// offsets are positive and measured from the current (post-prologue) rsp; a
// slot at offset off lives at [rsp+off]. The outgoing argument area occupies
// [0, outgoing); stack slots and callee-saved save slots sit above it.
//
// size is chosen so that rsp becomes 16-byte aligned after the prologue
// "sub rsp, size" (at entry rsp is 8 mod 16 because call pushed the return
// address, so size is forced to 8 mod 16 whenever any frame is needed).
type x64Frame struct {
	size            int64
	outgoing        int64
	savedRegs       []int
	saveOffsets     map[int]int64
	allocaOffsets   map[*machine.Instr]int64
	vaStructOffsets map[*machine.Instr]int64
	hasVaSave       bool
	vaSaveOffset    int64
	hasAsmSave      bool
	asmSaveOffset   int64
}

func alignUp(v, a int64) int64 {
	if a <= 1 {
		return v
	}
	return (v + a - 1) / a * a
}

// layoutFrame assigns concrete stack offsets to every stack slot, computes the
// outgoing argument area for the largest call, and records which callee-saved
// registers the coloring actually uses (so they can be saved/restored).
func layoutFrame(fn *machine.Function, color map[int]int, abi core.TargetABI) (*x64Frame, error) {
	if fn == nil {
		return nil, fmt.Errorf("nil function")
	}
	fr := &x64Frame{
		saveOffsets:     map[int]int64{},
		allocaOffsets:   map[*machine.Instr]int64{},
		vaStructOffsets: map[*machine.Instr]int64{},
	}
	shadow := abi.ShadowBytes()
	hasCall := false
	hasAsm := false
	var vaStarts []*machine.Instr
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			switch in.Op {
			case OpX64InlineAsm:
				hasAsm = true
			case machine.OpVaStart:
				if abi.FloatArgRegsIndependent() {
					vaStarts = append(vaStarts, in)
				}
			case machine.OpAlloca:
				if in.Slot < 0 || in.Slot >= len(fn.Slots) {
					s := fn.NewStackSlot(in.Size, in.Align)
					in.Slot = s.ID
				} else {
					s := fn.Slots[in.Slot]
					if s.Size < in.Size {
						s.Size = in.Size
					}
					if s.Align < in.Align {
						s.Align = in.Align
					}
				}
			case machine.OpCall:
				hasCall = true
				callArgs := in.Args
				if in.Indirect && len(callArgs) > 0 {
					callArgs = callArgs[1:]
				}
				infos := make([]x64ArgInfo, 0, len(callArgs))
				for _, a := range callArgs {
					cls, bits := x64OperandClassBits(fn, a)
					infos = append(infos, x64ArgInfo{class: cls, bits: bits})
				}
				_, end := x64LayoutArgs(abi, infos)
				need := alignUp(end, 16)
				if need < shadow {
					need = alignUp(shadow, 16)
				}
				if need > fr.outgoing {
					fr.outgoing = need
				}
			}
		}
	}
	// Callee-saved registers actually assigned to some value.
	used := map[int]bool{}
	for _, c := range color {
		if isX64CalleeSaved(abi, c) {
			used[c] = true
		}
	}
	// XMM14/XMM15 are reserved as float scratch registers. On Win64 they are
	// callee-saved, so save them whenever the function allocates any XMM value
	// (even if a scratch ends up unused).
	for _, c := range color {
		if c >= RegXMM0 {
			for _, sr := range []int{scratchXMM, scratchXMM2} {
				if isX64CalleeSaved(abi, sr) {
					used[sr] = true
				}
			}
			break
		}
	}
	for r := range used {
		fr.savedRegs = append(fr.savedRegs, r)
	}
	sort.Ints(fr.savedRegs)

	// Stack slots (alloca + spill), then callee-saved save slots.
	cursor := fr.outgoing
	for _, s := range fn.Slots {
		if s == nil {
			continue
		}
		if s.Align > 16 {
			return nil, fmt.Errorf("func @%s: stack slot alignment %d > 16 is not supported", fn.Name, s.Align)
		}
		cursor = alignUp(cursor, s.Align)
		s.Offset = cursor
		cursor += s.Size
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && in.Op == machine.OpAlloca {
				if in.Slot < 0 || in.Slot >= len(fn.Slots) {
					return nil, fmt.Errorf("func @%s: alloca has invalid slot %d", fn.Name, in.Slot)
				}
				fr.allocaOffsets[in] = fn.Slots[in.Slot].Offset
			}
		}
	}
	for _, r := range fr.savedRegs {
		if r >= RegXMM0 {
			// Callee-saved XMM registers hold the full 128-bit value.
			cursor = alignUp(cursor, 16)
			fr.saveOffsets[r] = cursor
			cursor += 16
			continue
		}
		cursor = alignUp(cursor, 8)
		fr.saveOffsets[r] = cursor
		cursor += 8
	}
	// SysV64 varargs: each OpVaStart gets a private 24-byte va_list struct
	// (gp_offset, fp_offset, overflow_arg_area, reg_save_area), and the
	// function gets a 176-byte register save area (6 GP slots + 8 16-byte XMM
	// slots) filled by the prologue.
	if len(vaStarts) > 0 {
		for _, in := range vaStarts {
			cursor = alignUp(cursor, 8)
			fr.vaStructOffsets[in] = cursor
			cursor += 24
		}
		cursor = alignUp(cursor, 16)
		fr.hasVaSave = true
		fr.vaSaveOffset = cursor
		cursor += 176
	}
	if hasAsm {
		cursor = alignUp(cursor, 8)
		fr.hasAsmSave = true
		fr.asmSaveOffset = cursor
		cursor += 15 * 8
	}
	if cursor == 0 && !hasCall {
		fr.size = 0
	} else {
		// Force size to 8 mod 16 so the post-prologue rsp is 16-byte aligned
		// (entry rsp is 8 mod 16 because call pushed the return address).
		fr.size = alignUp(cursor, 8)
		if fr.size%16 == 0 {
			fr.size += 8
		}
	}
	return fr, nil
}

// paramStackOffset returns the ABI StackOffset of the i-th parameter's stack
// slot (i >= the number of integer argument registers).
func paramStackOffset(abi core.TargetABI, i int) int64 {
	nInt := len(abi.IntArgRegs())
	k := i - nInt
	if k < 0 {
		k = 0
	}
	return abi.ShadowBytes() + int64(k)*int64(abi.WordBytes())
}

// x64UnwindInfo builds the target-independent unwind description from the
// finalized frame. CFA is the caller's rsp (rsp + size); saved registers live
// at rsp + saveOffset, i.e. CFA-relative offset saveOffset - size.
func x64UnwindInfo(fr *x64Frame) *machine.UnwindInfo {
	if fr == nil {
		return nil
	}
	info := &machine.UnwindInfo{
		Present:     true,
		CFARegister: RegRSP,
		CFAOffset:   fr.size,
		CodeAlign:   1,
		DataAlign:   8,
	}
	for _, r := range fr.savedRegs {
		off, ok := fr.saveOffsets[r]
		if !ok {
			continue
		}
		info.Rules = append(info.Rules, machine.UnwindRule{
			Register: r,
			Kind:     machine.UnwindRuleCFAOffset,
			Offset:   off - fr.size,
		})
	}
	return info
}

// VerifyPostRA checks the post-phi, post-frame-layout x64 function: physical
// operands resolve within the 16-GPR file, the frame regions are aligned and
// non-overlapping, every alloca maps to its recorded slot offset, and
// parameter spill slots/colors are consistent.
func VerifyPostRA(fn *machine.Function, res *machine.RegAllocResult, fr *x64Frame) error {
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
		ReadOnlyPhys: map[int]bool{RegRSP: true},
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

func verifyFrame(fn *machine.Function, fr *x64Frame) error {
	if fr == nil {
		return fmt.Errorf("nil frame")
	}
	if fr.size < 0 || fr.size%8 != 0 {
		return fmt.Errorf("frame size %d is not a non-negative multiple of 8", fr.size)
	}
	if fr.outgoing < 0 || fr.outgoing > fr.size || fr.outgoing%8 != 0 {
		return fmt.Errorf("outgoing area %d invalid for frame size %d", fr.outgoing, fr.size)
	}
	seenRegs := map[int]bool{}
	type interval struct {
		start, end int64
		name       string
	}
	var occupied []interval
	for _, r := range fr.savedRegs {
		if r < 0 || r >= 32 || r == RegRSP {
			return fmt.Errorf("frame saved register %d is invalid", r)
		}
		if seenRegs[r] {
			return fmt.Errorf("frame saves register %d twice", r)
		}
		seenRegs[r] = true
		off, ok := fr.saveOffsets[r]
		if !ok {
			return fmt.Errorf("frame missing save offset for register %d", r)
		}
		size := int64(8)
		if r >= RegXMM0 {
			size = 16
		}
		if off < 0 || off%8 != 0 || off+size > fr.size {
			return fmt.Errorf("saved register %d offset %d out of frame size %d", r, off, fr.size)
		}
		occupied = append(occupied, interval{off, off + size, fmt.Sprintf("save r%d", r)})
	}
	if len(fr.saveOffsets) != len(fr.savedRegs) {
		return fmt.Errorf("frame has %d save offsets for %d saved registers", len(fr.saveOffsets), len(fr.savedRegs))
	}
	for in, off := range fr.vaStructOffsets {
		if in == nil || in.Op != machine.OpVaStart {
			return fmt.Errorf("frame has va_list struct offset for non-va_start instruction")
		}
		if off < 0 || off%8 != 0 || off+24 > fr.size {
			return fmt.Errorf("va_start struct offset %d out of frame size %d", off, fr.size)
		}
		occupied = append(occupied, interval{off, off + 24, "va_list struct"})
	}
	if fr.hasVaSave {
		if fr.vaSaveOffset < 0 || fr.vaSaveOffset%16 != 0 || fr.vaSaveOffset+176 > fr.size {
			return fmt.Errorf("va register save area offset %d out of frame size %d", fr.vaSaveOffset, fr.size)
		}
		occupied = append(occupied, interval{fr.vaSaveOffset, fr.vaSaveOffset + 176, "va register save area"})
	}
	if fr.hasAsmSave {
		if fr.asmSaveOffset < 0 || fr.asmSaveOffset%8 != 0 || fr.asmSaveOffset+120 > fr.size {
			return fmt.Errorf("inline asm save area offset %d out of frame size %d", fr.asmSaveOffset, fr.size)
		}
		occupied = append(occupied, interval{fr.asmSaveOffset, fr.asmSaveOffset + 120, "inline asm save area"})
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
		if fn.Slots[ps].Size < 8 {
			return fmt.Errorf("param %d spill slot%d size %d < 8", i, ps, fn.Slots[ps].Size)
		}
	}
	return nil
}
