package amd64

import "goc/core/machine"

// FuseCompareBranches is the initial x64 MIR selection step: a compare whose
// result is consumed only by the immediately following conditional branch in
// the same block is fused into the target-private OpX64CmpJcc terminator.
// The shared condition-value ops (OpCmp/OpCondBr) remain intact for shared
// passes and other targets; only x64 selection introduces EFLAGS-aware form.
//
// It returns the number of fused compare/branch pairs.
func FuseCompareBranches(fn *machine.Function) int {
	if fn == nil {
		return 0
	}
	fused := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		out := make([]*machine.Instr, 0, len(b.Instrs))
		for i := 0; i < len(b.Instrs); i++ {
			in := b.Instrs[i]
			if in == nil {
				continue
			}
			if in.Op == machine.OpCmp && in.Dst >= 0 && len(in.Args) == 2 &&
				i+1 < len(b.Instrs) && i+2 == len(b.Instrs) {
				cb := b.Instrs[i+1]
				if cb != nil && cb.Op == machine.OpCondBr && len(cb.Args) == 1 &&
					cb.Args[0].Kind == machine.OpndReg && cb.Args[0].Offset == 0 &&
					cb.Args[0].Reg == in.Dst && countVRegUses(fn, in.Dst) == 1 {
					f := &machine.Instr{
						Op:      OpX64CmpJcc,
						Dst:     -1,
						Cond:    in.Cond,
						Width:   in.Width,
						Args:    append([]machine.Operand(nil), in.Args...),
						Target:  -1,
						True:    cb.True,
						False:   cb.False,
						Default: -1,
						Loc:     in.Loc,
					}
					if !f.Loc.IsValid() {
						f.Loc = cb.Loc
					}
					out = append(out, f)
					i++ // skip condbr
					fused++
					continue
				}
			}
			out = append(out, in)
		}
		b.Instrs = out
	}
	return fused
}

func countVRegUses(fn *machine.Function, reg int) int {
	n := 0
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			for _, a := range in.Args {
				if a.Kind == machine.OpndReg && a.Reg == reg {
					n++
				}
			}
			for _, inc := range in.Phi {
				if inc.Value.Kind == machine.OpndReg && inc.Value.Reg == reg {
					n++
				}
			}
		}
	}
	return n
}
