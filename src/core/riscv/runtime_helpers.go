package riscv

import (
	"sort"

	"goc/core/machine"
)

var rv32RuntimeHelpers = []string{"__goc_udivdi3", "__goc_uremdi3"}

// runtimeHelperSpec describes the machine-level ABI signature of a runtime
// helper so the strong verifier can check direct calls before the helper
// implementation is appended at emission time.
type runtimeHelperSpec struct {
	Params   int
	RetBits  int
	RetPtr   bool
	RetWords int
}

var rv32RuntimeHelperSpecs = map[string]runtimeHelperSpec{
	"__goc_udivdi3": {4, 64, false, 2},
	"__goc_uremdi3": {4, 64, false, 2},

	// double arithmetic / comparison / conversions (softfloat.c)
	"__adddf3":       {4, 64, false, 2},
	"__subdf3":       {4, 64, false, 2},
	"__muldf3":       {4, 64, false, 2},
	"__divdf3":       {4, 64, false, 2},
	"__eqdf2":        {4, 32, false, 0},
	"__ltdf2":        {4, 32, false, 0},
	"__ledf2":        {4, 32, false, 0},
	"__gtdf2":        {4, 32, false, 0},
	"__gedf2":        {4, 32, false, 0},
	"__extendsfdf2":  {1, 64, false, 2},
	"__truncdfsf2":   {2, 32, false, 0},
	"__fixdfdi":      {2, 64, false, 2},
	"__fixunsdfdi":   {2, 64, false, 2},
	"__floatdidf":    {2, 64, false, 2},
	"__floatunsidf":  {1, 64, false, 2},
	"__floatunsdfdi": {2, 64, false, 2},

	// single-precision helpers (delegate to double inside softfloat.c)
	"__addsf3":      {2, 32, false, 0},
	"__subsf3":      {2, 32, false, 0},
	"__mulsf3":      {2, 32, false, 0},
	"__divsf3":      {2, 32, false, 0},
	"__eqsf2":       {2, 32, false, 0},
	"__ltsf2":       {2, 32, false, 0},
	"__lesf2":       {2, 32, false, 0},
	"__gtsf2":       {2, 32, false, 0},
	"__gesf2":       {2, 32, false, 0},
	"__floatsisf":   {1, 32, false, 0},
	"__floatdisf":   {2, 32, false, 0},
	"__floatunsisf": {1, 32, false, 0},
	"__floatundisf": {2, 32, false, 0},
}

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
// call signatures. The emitter appends the matching assembly bodies (or the
// soft-float library) when needed.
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
				if _, ok := rv32RuntimeHelperSpecs[in.Callee]; ok {
					needed[in.Callee] = true
				}
			}
		}
	}
	var names []string
	for name := range needed {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if m.Function(name) != nil {
			continue
		}
		spec := rv32RuntimeHelperSpecs[name]
		mf := &machine.Function{
			Name: name, External: true, Internal: true,
			RetBits: spec.RetBits, RetPtr: spec.RetPtr, RetWords: spec.RetWords,
		}
		for i := 0; i < spec.Params; i++ {
			mf.ParamBits = append(mf.ParamBits, 32)
			mf.ParamPtr = append(mf.ParamPtr, false)
			v := mf.NewVReg(machine.GPR32, 32, false, false, "")
			mf.Params = append(mf.Params, v.ID)
		}
		m.Functions = append(m.Functions, mf)
	}
}

func isSoftFloatHelper(name string) bool {
	if name == "__goc_udivdi3" || name == "__goc_uremdi3" {
		return false
	}
	_, ok := rv32RuntimeHelperSpecs[name]
	return ok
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
				name := in.Callee
				if _, ok := rv32RuntimeHelperAsm[name]; ok || isSoftFloatHelper(name) {
					needed[name] = true
				}
			}
		}
	}
	return needed
}

// moduleDefinesSoftFloatHelper reports whether the module itself defines any
// soft-float helper as a non-external function (for example when compiling
// softfloat.c); in that case the embedded precompiled runtime is not appended.
func moduleDefinesSoftFloatHelper(m *machine.Module) bool {
	if m == nil {
		return false
	}
	for _, fn := range m.Functions {
		if fn == nil || fn.External {
			continue
		}
		if isSoftFloatHelper(fn.Name) {
			return true
		}
	}
	return false
}
