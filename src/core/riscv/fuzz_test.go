package riscv

import (
	"testing"

	"goc/core"
	"goc/core/machine"
)

func FuzzEmitModuleParsed(f *testing.F) {
	m := core.NewModule("fuzz", core.RV32())
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32}, false), []string{"x"})
	if err == nil {
		b := core.NewBuilder(fn)
		b.Ret(b.Add(fn.Params[0], b.ConstInt(1, core.I32)))
		if mir, err := LowerModule(m); err == nil {
			f.Add(mir.String())
		}
	}
	f.Add("machine \"x\" target=\"riscv32\"\nfunc @f() {\nb0 e:\n  ret v0\n}\n")
	f.Fuzz(func(t *testing.T, text string) {
		if len(text) > 32<<10 {
			return
		}
		m, err := machine.ParseModuleWithTargetInfo(text, newTargetInfo())
		if err != nil || m.Target != TargetName {
			return
		}
		if m.Info != nil && m.Info.WordBits() != 0 && m.Info.WordBits() != 32 {
			return
		}
		if err := m.Verify(); err != nil {
			return
		}
		n := 0
		for _, fn := range m.Functions {
			if fn == nil {
				continue
			}
			n += len(fn.Blocks)
			for _, b := range fn.Blocks {
				if b == nil {
					continue
				}
				n += len(b.Instrs)
			}
		}
		if n > 512 {
			return
		}
		// EmitModule mutates the module; parse fresh is already per-call.
		_, _ = EmitModuleWithOptions(m, EmitOptions{Verify: machine.VerifyFull})
	})
}
