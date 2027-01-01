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
}

func buildX64Selection(fn *core.Function, useCount map[*core.Value]int) *x64Selection {
	sel := &x64Selection{fusedCmp: map[*core.Instr]*core.Instr{}}
	if fn == nil {
		return sel
	}
	for _, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			switch in.Op {
			case core.OpCondBr:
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
			case core.OpSelect:
				if len(in.Args) != 3 || in.Args[0] == nil {
					continue
				}
				cond := in.Args[0]
				def := cond.Def
				if def == nil || def.Op != core.OpICmp || cond.Block != b ||
					len(def.Args) != 2 || useCount[cond] != 1 {
					continue
				}
				sel.fusedCmp[in] = def
			}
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
