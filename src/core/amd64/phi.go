package amd64

import (
	"fmt"

	"goc/core/machine"
)

// phi.go eliminates SSA phis after register allocation by lowering each OpPhi
// to a parallel copy on the incoming edges. The structure mirrors riscv/phi.go
// but is x64-specific in two ways: there is no hard-wired zero register, and
// the target-private OpX64CmpJcc/OpX64Jcc terminators participate in critical
// edge splitting and target redirection.

type parallelMove struct {
	dst int // physical register
	src machine.Operand
}

// moveInstr builds a physical move (HasPhysDst) from a resolved parallel-move
// source. A physical register source becomes OpMv, an immediate OpLi, and a
// symbol OpLa. A move whose source already equals the destination is dropped.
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
		panic("moveInstr: non-physical source")
	}
	return in
}

// resolveParallel turns a set of simultaneous register moves into a sequential
// instruction list, using scratch for cycles.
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
		// Remaining moves form a cycle among physical registers: save the
		// first destination into scratch and redirect sources that still need
		// its old value to scratch.
		m := pending[0]
		cycScratch := scratch
		if m.dst >= RegXMM0 {
			cycScratch = scratchXMM
		}
		out = append(out, moveInstr(cycScratch, machine.Phys(m.dst)))
		for j := range pending {
			if pending[j].src.Kind == machine.OpndPhys && pending[j].src.Phys == m.dst {
				pending[j].src = machine.Phys(cycScratch)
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
	case OpX64CmpJcc, OpX64Jcc:
		add(in.True)
		add(in.False)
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
	case OpX64CmpJcc, OpX64Jcc:
		if in.True == from {
			in.True = to
		}
		if in.False == from {
			in.False = to
		}
	}
}

// eliminatePhis lowers every OpPhi to parallel copies on incoming edges after
// register allocation. color maps pre-allocation vregs to physical registers.
// Critical edges (a predecessor with multiple successors feeding a phi) are
// split with a fresh edge block so the copies run on exactly one edge.
func eliminatePhis(fn *machine.Function, color map[int]int) error {
	if fn == nil {
		return fmt.Errorf("nil function")
	}
	cfg := machine.BuildCFG(fn)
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
				return fmt.Errorf("predecessor b%d has no terminator", p)
			}
			var moves []parallelMove
			for _, ph := range phis {
				dstPhys, err := physOf(ph.Dst)
				if err != nil {
					return fmt.Errorf("phi result v%d: %w", ph.Dst, err)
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
							return fmt.Errorf("phi incoming v%d: %w", inc.Value.Reg, err)
						}
						src = machine.Phys(c)
					case machine.OpndPhys:
						src = inc.Value
					case machine.OpndImm, machine.OpndSym:
						src = inc.Value
					default:
						return fmt.Errorf("phi incoming has unsupported operand %s", inc.Value)
					}
					break
				}
				if !found {
					return fmt.Errorf("phi in b%d missing incoming from predecessor b%d", s, p)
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
				term := pb.Instrs[len(pb.Instrs)-1]
				pb.Instrs = append(pb.Instrs[:len(pb.Instrs)-1], copies...)
				pb.Instrs = append(pb.Instrs, term)
			} else {
				nb := fn.NewBlock(fmt.Sprintf("%s_phi%d", pb.Name, s))
				copies := resolveParallel(moves, scratch0)
				nb.Instrs = append(nb.Instrs, copies...)
				br := &machine.Instr{Op: machine.OpBr, Dst: -1, Slot: -1, Target: s, True: -1, False: -1, Default: -1}
				nb.Instrs = append(nb.Instrs, br)
				redirectTargets(pb.Instrs[len(pb.Instrs)-1], s, nb.Index)
			}
		}
		kept := sb.Instrs[:0]
		for _, in := range sb.Instrs {
			if in != nil && in.Op == machine.OpPhi {
				continue
			}
			kept = append(kept, in)
		}
		sb.Instrs = kept
	}
	return nil
}
