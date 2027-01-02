package amd64

import (
	"testing"

	"goc/core"
	"goc/core/machine"
)

func TestX64OpInfoAndConstraints(t *testing.T) {
	ti := newTargetInfoFor(core.X86_64Windows())
	op, ok := ti.Ops.LookupName("x64cmpjcc")
	if !ok || op != OpX64CmpJcc || !op.IsTargetSpecific() {
		t.Fatalf("x64cmpjcc lookup = op 0x%x ok=%v", op, ok)
	}
	info, ok := ti.Ops.Lookup(OpX64CmpJcc)
	if !ok || !info.Terminator || info.NArgs != 2 || info.HasResult || !info.Target {
		t.Fatalf("x64cmpjcc OpInfo = %+v ok=%v", info, ok)
	}
	if _, ok := machine.GenericOpTable().LookupName("x64cmpjcc"); ok {
		t.Fatalf("generic op table must not know x64-private names")
	}
	if _, ok := machine.GenericOpTable().Lookup(OpX64CmpJcc); ok {
		t.Fatalf("generic op table must not know x64-private opcodes")
	}
	if _, ok := ti.Ops.LookupName("x64lea"); !ok {
		t.Fatalf("x64lea not registered")
	}
	if got := X64PrivateOps(); len(got) < 10 || got[0] != OpX64CmpJcc {
		t.Fatalf("private ops = %v", got)
	}

	add, ok := X64ConstraintsFor(machine.OpAdd)
	if !ok || !add.TwoAddress || add.MaxImmBits != 32 || len(add.Operands) != 2 ||
		add.Operands[1].ImmBits != 32 || add.Operands[1].RegClass != X64ClassGPR {
		t.Fatalf("add constraints = %+v", add)
	}
	div, ok := X64ConstraintsFor(machine.OpDiv)
	if !ok || div.FixedDst != RegRAX || len(div.ImplicitUses) != 2 || len(div.ImplicitDefs) != 2 {
		t.Fatalf("div constraints = %+v", div)
	}
	sh, ok := X64ConstraintsFor(machine.OpShl)
	if !ok || !sh.TwoAddress || sh.FixedSrcs[1] != RegRCX || sh.MaxImmBits != 8 {
		t.Fatalf("shl constraints = %+v", sh)
	}
	cj, ok := X64ConstraintsFor(OpX64CmpJcc)
	if !ok || !cj.FlagsDef || !cj.FlagsUse || cj.MaxImmBits != 32 {
		t.Fatalf("cmp+jcc constraints = %+v", cj)
	}
	cmp, ok := X64ConstraintsFor(OpX64Cmp)
	if !ok || !cmp.FlagsDef || cmp.FlagsUse {
		t.Fatalf("x64cmp constraints = %+v", cmp)
	}
	jcc, ok := X64ConstraintsFor(OpX64Jcc)
	if !ok || jcc.FlagsDef || !jcc.FlagsUse {
		t.Fatalf("x64jcc constraints = %+v", jcc)
	}
	lea, ok := X64ConstraintsFor(OpX64Lea)
	if !ok || len(lea.AddressModes) != 3 {
		t.Fatalf("lea constraints = %+v", lea)
	}
	wantAddr := map[X64AddrMode]bool{
		X64AddrBaseDisp: true, X64AddrBaseIndexScaleDisp: true, X64AddrRIPRel: true,
	}
	for _, m := range lea.AddressModes {
		if !wantAddr[m] {
			t.Fatalf("lea unexpected mode %s", m)
		}
	}
	load, ok := X64ConstraintsFor(machine.OpLoad)
	if !ok || len(load.AddressModes) != 5 {
		t.Fatalf("load constraints = %+v", load)
	}
	hasMode := false
	for _, m := range load.AddressModes {
		if m == X64AddrBaseIndexScaleDisp {
			hasMode = true
		}
	}
	if !hasMode {
		t.Fatalf("load missing base+index*scale+disp mode: %+v", load.AddressModes)
	}
	call, ok := X64ConstraintsFor(machine.OpCall)
	if !ok || !call.IsCall {
		t.Fatalf("call constraints = %+v", call)
	}
	fadd, ok := X64ConstraintsFor(OpX64FAdd)
	if !ok || fadd.ResultClass != X64ClassXMM || len(fadd.Operands) != 2 ||
		fadd.Operands[0].RegClass != X64ClassXMM || fadd.Operands[1].RegClass != X64ClassXMM {
		t.Fatalf("fadd constraints = %+v", fadd)
	}
	fcmp, ok := X64ConstraintsFor(OpX64FCmp)
	if !ok || fcmp.ResultClass != X64ClassGPR || fcmp.Operands[0].RegClass != X64ClassXMM {
		t.Fatalf("fcmp constraints = %+v", fcmp)
	}
	i2f, ok := X64ConstraintsFor(OpX64IntToFP)
	if !ok || i2f.ResultClass != X64ClassXMM || i2f.Operands[0].RegClass != X64ClassGPR {
		t.Fatalf("inttofp constraints = %+v", i2f)
	}
	f2i, ok := X64ConstraintsFor(OpX64FPToInt)
	if !ok || f2i.ResultClass != X64ClassGPR || f2i.Operands[0].RegClass != X64ClassXMM {
		t.Fatalf("fptoint constraints = %+v", f2i)
	}

	winClobber := X64CallClobberRegs(core.X86_64Windows())
	sysvClobber := X64CallClobberRegs(core.X86_64Linux())
	has := func(regs []int, r int) bool {
		for _, x := range regs {
			if x == r {
				return true
			}
		}
		return false
	}
	if !has(winClobber, RegRAX) || !has(winClobber, RegR9) || has(winClobber, RegRDI) {
		t.Fatalf("win64 call clobber = %v", winClobber)
	}
	if !has(sysvClobber, RegRDI) || has(sysvClobber, RegRBX) {
		t.Fatalf("sysv64 call clobber = %v", sysvClobber)
	}
	winAlign, winShadow := X64StackFrameContract(core.X86_64Windows())
	sysvAlign, sysvShadow := X64StackFrameContract(core.X86_64Linux())
	if winAlign != 16 || winShadow != 32 || sysvAlign != 16 || sysvShadow != 0 {
		t.Fatalf("call frame contract win=(%d,%d) sysv=(%d,%d)", winAlign, winShadow, sysvAlign, sysvShadow)
	}
}

func TestX64FuseCompareBranches(t *testing.T) {
	m := core.NewModule("fuse", core.X86_64Windows())
	fn, err := m.NewFunction("sum", core.FuncOf(core.I64, []*core.Type{core.I64}, false), []string{"n"})
	if err != nil {
		t.Fatal(err)
	}
	b := core.NewBuilder(fn)
	n := fn.Params[0]
	header := fn.NewBlock("header")
	body := fn.NewBlock("body")
	exit := fn.NewBlock("exit")
	b.Br(header)
	b.SetBlock(header)
	iv := b.Phi(core.I64)
	acc := b.Phi(core.I64)
	b.AddIncoming(iv, fn.Entry, b.ConstInt(0, core.I64))
	b.AddIncoming(acc, fn.Entry, b.ConstInt(0, core.I64))
	cond := b.ICmp(core.CmpSlt, iv.Result, n)
	b.CondBr(cond, body, exit)
	b.SetBlock(body)
	nxt := b.Add(iv.Result, b.ConstInt(1, core.I64))
	sum := b.Add(acc.Result, iv.Result)
	b.AddIncoming(iv, body, nxt)
	b.AddIncoming(acc, body, sum)
	b.Br(header)
	b.SetBlock(exit)
	b.Ret(acc.Result)
	if err := m.Verify(); err != nil {
		t.Fatal(err)
	}
	mir, err := LowerModule(m)
	if err != nil {
		t.Fatalf("lower: %v", err)
	}
	mf := mir.Function("sum")
	if mf == nil {
		t.Fatal("missing sum MIR function")
	}
	if got := FuseCompareBranches(mf); got != 1 {
		t.Fatalf("FuseCompareBranches = %d, want 1\n%s", got, mf)
	}
	if err := mir.Verify(); err != nil {
		t.Fatalf("verify after fusion: %v\n%s", err, mf)
	}
	fused := 0
	condBr := 0
	for _, blk := range mf.Blocks {
		for _, in := range blk.Instrs {
			if in.Op == OpX64CmpJcc {
				fused++
				if in.Cond != machine.CondLt || in.Width != 64 || len(in.Args) != 2 || in.True < 0 || in.False < 0 {
					t.Fatalf("bad fused cmp+jcc: %+v", in)
				}
			}
			if in.Op == machine.OpCondBr {
				condBr++
			}
		}
	}
	if fused != 1 || condBr != 0 {
		t.Fatalf("fused=%d condbr=%d\n%s", fused, condBr, mf)
	}
	// CFG/liveness must see both successors of the target-private terminator.
	cfg := machine.BuildCFG(mf)
	edges := 0
	for _, s := range cfg.Succs {
		edges += len(s)
	}
	if edges < 4 {
		t.Fatalf("unexpected CFG edges after fusion: %+v", cfg.Succs)
	}
	machine.ComputeLiveness(mf)
	if got := FuseCompareBranches(mf); got != 0 {
		t.Fatalf("already fused graph fused again: %d", got)
	}
}

func TestX64FuseCompareBranchesSkipsSharedCmp(t *testing.T) {
	ti := newTargetInfoFor(core.X86_64Windows())
	fn := &machine.Function{Name: "shared", Entry: 0, RetBits: 64}
	p0 := fn.NewVReg(machine.GPR64, 64, true, false, "a")
	p1 := fn.NewVReg(machine.GPR64, 64, true, false, "b")
	cond := fn.NewVReg(machine.GPR64, 1, false, false, "")
	sel := fn.NewVReg(machine.GPR64, 64, true, false, "")
	fn.Params = []int{p0.ID, p1.ID}
	fn.ParamBits = []int{64, 64}
	fn.ParamPtr = []bool{false, false}
	entry := fn.NewBlock("entry")
	tb := fn.NewBlock("t")
	fb := fn.NewBlock("f")
	entry.Instrs = []*machine.Instr{
		{Op: machine.OpCmp, Dst: cond.ID, Cond: machine.CondLt, Width: 64, Args: []machine.Operand{machine.Reg(p0.ID), machine.Reg(p1.ID)}, Target: -1, True: -1, False: -1, Default: -1},
		{Op: machine.OpSelect, Dst: sel.ID, Args: []machine.Operand{machine.Reg(cond.ID), machine.Imm(1), machine.Imm(0)}, Target: -1, True: -1, False: -1, Default: -1},
		{Op: machine.OpCondBr, Dst: -1, Args: []machine.Operand{machine.Reg(cond.ID)}, Target: -1, True: tb.Index, False: fb.Index, Default: -1},
	}
	tb.Instrs = []*machine.Instr{{Op: machine.OpRet, Dst: -1, Args: []machine.Operand{machine.Reg(sel.ID)}, Target: -1, True: -1, False: -1, Default: -1}}
	fb.Instrs = []*machine.Instr{{Op: machine.OpRet, Dst: -1, Args: []machine.Operand{machine.Reg(sel.ID)}, Target: -1, True: -1, False: -1, Default: -1}}
	_ = ti
	if got := FuseCompareBranches(fn); got != 0 {
		t.Fatalf("fused compare with shared use: %d", got)
	}
	if err := (&machine.Module{Target: TargetName, Info: ti, Functions: []*machine.Function{fn}}).Verify(); err != nil {
		t.Fatalf("verify: %v", err)
	}
}
