package riscv

import (
	"fmt"

	"goc/core/machine"
)

type parallelMove struct {
	dst int // physical register
	src machine.Operand
}

func moveInstr(dst int, src machine.Operand) *machine.Instr {
	in := &machine.Instr{Op: machine.OpMv, Dst: -1, Slot: -1, HasPhysDst: true, DstPhys: dst,
		Target: -1, True: -1, False: -1, Default: -1}
	switch src.Kind {
	case machine.OpndPhys:
		if src.Phys == dst {
			return nil
		}
		in.Args = []machine.Operand{src}
	case machine.OpndImm:
		in.Op = machine.OpLi
		in.Args = []machine.Operand{src}
	case machine.OpndSym:
		in.Op = machine.OpLa
		in.Args = []machine.Operand{src}
	default:
		// Caller resolves vregs to Phys before constructing moves.
		panic("moveInstr: non-physical source")
	}
	return in
}

// resolveParallel turns a set of simultaneous register/constant moves into a
// sequential instruction list, using scratch for cycles.
func resolveParallel(moves []parallelMove, scratch int) []*machine.Instr {
	pending := make([]parallelMove, 0, len(moves))
	for _, m := range moves {
		if m.src.Kind == machine.OpndPhys && m.src.Phys == m.dst {
			continue
		}
		pending = append(pending, m)
	}
	var out []*machine.Instr
	for len(pending) > 0 {
		progress := false
		for i := 0; i < len(pending); i++ {
			m := pending[i]
			usedAsSrc := false
			for j, other := range pending {
				if j != i && other.src.Kind == machine.OpndPhys && other.src.Phys == m.dst {
					usedAsSrc = true
					break
				}
			}
			if usedAsSrc {
				continue
			}
			if in := moveInstr(m.dst, m.src); in != nil {
				out = append(out, in)
			}
			pending = append(pending[:i], pending[i+1:]...)
			i--
			progress = true
		}
		if progress {
			continue
		}
		// Remaining moves form a cycle among physical registers. Save the
		// destination of the first move into scratch and redirect sources that
		// still need its old value to scratch.
		m := pending[0]
		out = append(out, moveInstr(scratch, machine.Phys(m.dst)))
		for j := range pending {
			if pending[j].src.Kind == machine.OpndPhys && pending[j].src.Phys == m.dst {
				pending[j].src = machine.Phys(scratch)
			}
		}
	}
	return out
}

func termTargets(in *machine.Instr) []int {
	if in == nil {
		return nil
	}
	var targets []int
	add := func(t int) {
		if t < 0 {
			return
		}
		for _, x := range targets {
			if x == t {
				return
			}
		}
		targets = append(targets, t)
	}
	switch in.Op {
	case machine.OpBr:
		add(in.Target)
	case machine.OpCondBr:
		add(in.True)
		add(in.False)
	case machine.OpSwitch:
		add(in.Default)
		for _, c := range in.Cases {
			add(c.Dest)
		}
	}
	return targets
}

func redirectTargets(in *machine.Instr, from, to int) {
	if in == nil {
		return
	}
	switch in.Op {
	case machine.OpBr:
		if in.Target == from {
			in.Target = to
		}
	case machine.OpCondBr:
		if in.True == from {
			in.True = to
		}
		if in.False == from {
			in.False = to
		}
	case machine.OpSwitch:
		if in.Default == from {
			in.Default = to
		}
		for i := range in.Cases {
			if in.Cases[i].Dest == from {
				in.Cases[i].Dest = to
			}
		}
	}
}

// eliminatePhis lowers every OpPhi to parallel copies on incoming edges after
// register allocation. color maps pre-allocation vregs to physical registers.
// Critical edges are split when a predecessor has multiple successors.
func eliminatePhis(fn *machine.Function, color map[int]int) error {
	_, err := eliminatePhisWithStats(fn, color)
	return err
}

// eliminatePhisWithStats is eliminatePhis with move/edge-block counters.
func eliminatePhisWithStats(fn *machine.Function, color map[int]int) (PhiElimStats, error) {
	var stats PhiElimStats
	if fn == nil {
		return stats, fmt.Errorf("nil function")
	}
	cfg := machine.BuildCFG(fn)
	// Snapshot blocks that have phis; newly created edge blocks have none.
	hasPhi := make([]bool, len(fn.Blocks))
	for i, b := range fn.Blocks {
		if b == nil {
			continue
		}
		for _, in := range b.Instrs {
			if in != nil && in.Op == machine.OpPhi {
				hasPhi[i] = true
				break
			}
		}
	}
	physOf := func(v int) (int, error) {
		c, ok := color[v]
		if !ok {
			return 0, fmt.Errorf("v%d has no allocated register", v)
		}
		if c == RegZero {
			return 0, fmt.Errorf("v%d allocated to zero register", v)
		}
		return c, nil
	}
	for s := 0; s < len(hasPhi); s++ {
		if !hasPhi[s] {
			continue
		}
		sb := fn.Blocks[s]
		if sb == nil {
			continue
		}
		// Collect phi instructions in sb.
		var phis []*machine.Instr
		for _, in := range sb.Instrs {
			if in != nil && in.Op == machine.OpPhi {
				phis = append(phis, in)
			}
		}
		var preds []int
		if s < len(cfg.Preds) {
			preds = append(preds, cfg.Preds[s]...)
		}
		for _, p := range preds {
			if p < 0 || p >= len(fn.Blocks) || fn.Blocks[p] == nil {
				continue
			}
			pb := fn.Blocks[p]
			if len(pb.Instrs) == 0 {
				return stats, fmt.Errorf("predecessor b%d has no terminator", p)
			}
			var moves []parallelMove
			for _, ph := range phis {
				dstPhys, err := physOf(ph.Dst)
				if err != nil {
					return stats, fmt.Errorf("phi result v%d: %w", ph.Dst, err)
				}
				found := false
				var src machine.Operand
				for _, inc := range ph.Phi {
					if inc.Block != p {
						continue
					}
					found = true
					switch inc.Value.Kind {
					case machine.OpndReg:
						c, err := physOf(inc.Value.Reg)
						if err != nil {
							return stats, fmt.Errorf("phi incoming v%d: %w", inc.Value.Reg, err)
						}
						src = machine.Phys(c)
					case machine.OpndPhys:
						src = inc.Value
					case machine.OpndImm, machine.OpndSym:
						src = inc.Value
					default:
						return stats, fmt.Errorf("phi incoming has unsupported operand %s", inc.Value)
					}
					break
				}
				if !found {
					return stats, fmt.Errorf("phi in b%d missing incoming from predecessor b%d", s, p)
				}
				if src.Kind == machine.OpndPhys && src.Phys == dstPhys {
					continue
				}
				moves = append(moves, parallelMove{dst: dstPhys, src: src})
			}
			if len(moves) == 0 {
				continue
			}
			targets := termTargets(pb.Instrs[len(pb.Instrs)-1])
			if len(targets) <= 1 {
				copies := resolveParallel(moves, scratch0)
				stats.PhiMoves += len(copies)
				term := pb.Instrs[len(pb.Instrs)-1]
				pb.Instrs = append(pb.Instrs[:len(pb.Instrs)-1], copies...)
				pb.Instrs = append(pb.Instrs, term)
			} else {
				nb := fn.NewBlock(fmt.Sprintf("%s_phi%d", pb.Name, s))
				stats.EdgeBlocks++
				copies := resolveParallel(moves, scratch0)
				stats.PhiMoves += len(copies)
				nb.Instrs = append(nb.Instrs, copies...)
				br := &machine.Instr{Op: machine.OpBr, Dst: -1, Slot: -1, Target: s, True: -1, False: -1, Default: -1}
				nb.Instrs = append(nb.Instrs, br)
				redirectTargets(pb.Instrs[len(pb.Instrs)-1], s, nb.Index)
			}
		}
		// Remove all phi instructions from sb.
		kept := sb.Instrs[:0]
		for _, in := range sb.Instrs {
			if in != nil && in.Op == machine.OpPhi {
				stats.PhisRemoved++
				continue
			}
			kept = append(kept, in)
		}
		sb.Instrs = kept
	}
	return stats, nil
}
