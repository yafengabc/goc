package riscv

import (
	"testing"

	"goc/core"
	"goc/core/machine"
)

func buildFuzzCoreModule(data []byte) *core.Module {
	m := core.NewModule("fuzz", core.RV32())
	fn, err := m.NewFunction("f", core.FuncOf(core.I32, []*core.Type{core.I32, core.I32}, false), []string{"a", "b"})
	if err != nil {
		return nil
	}
	b := core.NewBuilder(fn)
	vals := []*core.Value{fn.Params[0], fn.Params[1], b.ConstInt(3, core.I32)}
	slot := b.Alloca(core.I32, 4)
	for i, op := range data {
		if len(vals) > 32 {
			vals = vals[len(vals)-16:]
		}
		x := vals[len(vals)-1]
		y := vals[(int(op)+i)%len(vals)]
		var v *core.Value
		switch op % 16 {
		case 0:
			v = b.Add(x, y)
		case 1:
			v = b.Sub(x, y)
		case 2:
			v = b.Mul(x, y)
		case 3:
			v = b.And(x, y)
		case 4:
			v = b.Or(x, y)
		case 5:
			v = b.Xor(x, y)
		case 6:
			v = b.Shl(x, y)
		case 7:
			v = b.LShr(x, y)
		case 8:
			v = b.AShr(x, y)
		case 9:
			v = b.UDiv(x, y)
		case 10:
			v = b.SDiv(x, y)
		case 11:
			v = b.URem(x, y)
		case 12:
			v = b.SRem(x, y)
		case 13:
			c := b.ICmp(core.CmpSlt, x, y)
			v = b.ZExt(c, core.I32)
		case 14:
			b.Store(slot, x, 4, false)
			v = b.Load(slot, 4, false)
			if v == nil {
				continue
			}
		case 15:
			c := b.ICmp(core.CmpNe, x, y)
			v = b.Select(c, x, y)
		}
		if b.Err() != nil {
			return nil
		}
		if v != nil {
			vals = append(vals, v)
		}
	}
	if len(vals) > 0 {
		b.Ret(vals[len(vals)-1])
	}
	if b.Err() != nil {
		return nil
	}
	return m
}

// FuzzLowerFromBytes fuzzes Core→RV32 MIR lowering with small structured
// arithmetic/memory programs so malformed or unusual core shapes exercise the
// legalizer/lowering paths without depending on the C front end.
func FuzzLowerFromBytes(f *testing.F) {
	f.Add([]byte{0, 1, 2, 3, 4, 5})
	f.Add([]byte{13, 9, 10, 11, 12, 14, 15})
	f.Add([]byte{})
	f.Fuzz(func(t *testing.T, data []byte) {
		if len(data) > 64 {
			return
		}
		mod := buildFuzzCoreModule(data)
		if mod == nil {
			return
		}
		if err := mod.Verify(); err != nil {
			return
		}
		_, _ = LowerModuleWithOptions(mod, LowerOptions{Verify: machine.VerifyFull})
	})
}
