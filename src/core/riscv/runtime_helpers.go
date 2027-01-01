package riscv

import (
	"goc/core/machine"
)

var rv32RuntimeHelpers = []string{"__goc_udivdi3", "__goc_uremdi3"}

var rv32RuntimeHelperAsm = map[string]string{
	"__goc_udivdi3": rv32UDivAsm,
	"__goc_uremdi3": "",
}

const rv32UDivAsm = `__goc_udivdi3:
  li a4, 0
  li a5, 0
  li a6, 64
.Lgoc_rt_div_loop:
  srli t0, a1, 31
  srli t2, a0, 31
  slli a1, a1, 1
  or a1, a1, t2
  slli a0, a0, 1
  srli t3, a5, 31
  srli t2, a4, 31
  slli a5, a5, 1
  or a5, a5, t2
  slli a4, a4, 1
  or a4, a4, t0
  bne t3, zero, .Lgoc_rt_div_sub
  bltu a5, a3, .Lgoc_rt_div_skip
  bne a5, a3, .Lgoc_rt_div_sub
  bltu a4, a2, .Lgoc_rt_div_skip
.Lgoc_rt_div_sub:
  sltu t4, a4, a2
  sub a4, a4, a2
  sub a5, a5, a3
  sub a5, a5, t4
  ori a0, a0, 1
.Lgoc_rt_div_skip:
  addi a6, a6, -1
  bne a6, zero, .Lgoc_rt_div_loop
  mv a2, a4
  mv a3, a5
  ret
__goc_uremdi3:
  addi sp, sp, -16
  sw ra, 0(sp)
  call __goc_udivdi3
  mv a0, a2
  mv a1, a3
  lw ra, 0(sp)
  addi sp, sp, 16
  ret
`

// addRuntimeHelpers appends external declarations for runtime helper symbols
// referenced by lowered functions so the strong verifier can check direct
// call signatures. The emitter appends the matching assembly bodies.
func addRuntimeHelpers(m *machine.Module) {
	if m == nil {
		return
	}
	needed := map[string]bool{}
	for _, fn := range m.Functions {
		if fn == nil || fn.External {
			continue
		}
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			for _, in := range b.Instrs {
				if in == nil || in.Op != machine.OpCall || in.Indirect {
					continue
				}
				for _, name := range rv32RuntimeHelpers {
					if in.Callee == name {
						needed[name] = true
					}
				}
			}
		}
	}
	for _, name := range rv32RuntimeHelpers {
		if !needed[name] || m.Function(name) != nil {
			continue
		}
		mf := &machine.Function{
			Name: name, External: true, Internal: true,
			ParamBits: []int{32, 32, 32, 32},
			ParamPtr:  []bool{false, false, false, false},
			RetBits:   64,
			RetWords:  2,
		}
		for i := 0; i < 4; i++ {
			v := mf.NewVReg(machine.GPR32, 32, false, false, "")
			mf.Params = append(mf.Params, v.ID)
		}
		m.Functions = append(m.Functions, mf)
	}
}

func neededRuntimeHelpers(m *machine.Module) map[string]bool {
	needed := map[string]bool{}
	if m == nil {
		return needed
	}
	for _, fn := range m.Functions {
		if fn == nil || fn.External {
			continue
		}
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			for _, in := range b.Instrs {
				if in == nil || in.Op != machine.OpCall || in.Indirect {
					continue
				}
				if _, ok := rv32RuntimeHelperAsm[in.Callee]; ok {
					needed[in.Callee] = true
				}
			}
		}
	}
	return needed
}
