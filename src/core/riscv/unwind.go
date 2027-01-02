package riscv

import "goc/core/machine"

// rvUnwindInfo builds the target-independent unwind description from the
// finalized RV32 frame. The CFA is the caller's sp, i.e. sp + frame.size; saved
// registers live at sp + saveOffset, so their CFA-relative offsets are
// saveOffset - frame.size. No CFI/eh_frame section is emitted yet; this metadata
// is consumed by future debug/unwind writers and tests.
func rvUnwindInfo(fr *rvFrame) *machine.UnwindInfo {
	if fr == nil {
		return nil
	}
	info := &machine.UnwindInfo{
		Present:     true,
		CFARegister: RegSP,
		CFAOffset:   fr.size,
		CodeAlign:   4,
		DataAlign:   4,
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
