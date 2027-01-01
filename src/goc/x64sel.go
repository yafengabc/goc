package compiler

import "goc/core"

// x64Selection holds target-specific instruction-selection decisions made
// before register allocation. Keeping this in one place is the first thin
// step toward a selected machine IR: the allocator and emitter agree on which
// compare operations are folded into a consumer, so operand lifetimes can be
// extended correctly across intervening instructions.
type x64Selection struct {
	// fusedCmp maps a CondBr or Select instruction to the ICmp/FCmp it
	// consumes directly (emitted at the consumer instead of in place).
	fusedCmp map[*core.Instr]*core.Instr
	// emitCmp marks the first select in a contiguous group sharing one
	// compare: later selects reuse the flags instead of re-emitting cmp/test.
	emitCmp map[*core.Instr]bool
}

func buildX64Selection(fn *core.Function, useCount map[*core.Value]int) *x64Selection {
	sel := &x64Selection{
		fusedCmp: map[*core.Instr]*core.Instr{},
		emitCmp:  map[*core.Instr]bool{},
	}
	if fn == nil {
		return sel
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil || in.Op != core.OpCondBr {
				continue
			}
			if len(in.Args) != 1 || in.Args[0] == nil {
				continue
			}
			cond := in.Args[0]
			def := cond.Def
			if def == nil || cond.Block != b || useCount[cond] != 1 {
				continue
			}
			if len(def.Args) != 2 {
				continue
			}
			if def.Op == core.OpICmp {
				sel.fusedCmp[in] = def
			} else if def.Op == core.OpFCmp {
				switch def.Pred {
				case core.CmpOeq, core.CmpEq, core.CmpOne, core.CmpNe,
					core.CmpOlt, core.CmpOle, core.CmpOgt, core.CmpOge:
					sel.fusedCmp[in] = def
				}
			}
		}
		// Group contiguous integer selects that share one same-block ICmp.
		// The first select emits cmp/flags; the rest reuse them because
		// contiguous select arms only use mov/lea/cmov and preserve flags.
		for i := 0; i < len(b.Instrs); {
			in := b.Instrs[i]
			if in == nil || in.Op != core.OpSelect || len(in.Args) != 3 || in.Args[0] == nil ||
				in.Result == nil || in.Result.Type == nil || in.Result.Type.IsFloat() {
				i++
				continue
			}
			cond := in.Args[0]
			def := cond.Def
			if def == nil || def.Op != core.OpICmp || cond.Block != b || len(def.Args) != 2 {
				i++
				continue
			}
			run := []*core.Instr{in}
			j := i + 1
			for j < len(b.Instrs) {
				sj := b.Instrs[j]
				if sj == nil || sj.Op != core.OpSelect || len(sj.Args) != 3 || sj.Args[0] != cond ||
					sj.Result == nil || sj.Result.Type == nil || sj.Result.Type.IsFloat() {
					break
				}
				run = append(run, sj)
				j++
			}
			if useCount[cond] == len(run) {
				for k, s := range run {
					sel.fusedCmp[s] = def
					if k == 0 {
						sel.emitCmp[s] = true
					}
				}
			}
			i = j
		}
	}
	return sel
}

// selectedCmp returns the compare instruction selected for consumer in, if any.
func (g *x64Gen) selectedCmp(in *core.Instr) *core.Instr {
	if g == nil || g.sel == nil {
		return nil
	}
	return g.sel.fusedCmp[in]
}
