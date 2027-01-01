// Command mirtool verifies, optimizes and prints MachineIR modules in the
// limited textual form produced by machine.Module.String().
//
// Input selection:
//
//	mirtool [flags] [file ...]   read MIR text files ('-' means stdin)
//	mirtool -fixture [flags]     use a built-in programmatic MachineIR fixture
package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"goc/core/machine"
)

func main() {
	verify := flag.Bool("verify", true, "run machine.Module.Verify before and after passes")
	printOut := flag.Bool("print", true, "print the (final) module to stdout")
	passes := flag.Bool("passes", false, "run machine.Optimize on every function")
	fixture := flag.Bool("fixture", false, "use the built-in programmatic fixture instead of files/stdin")
	flag.Parse()

	var modules []*machine.Module
	if *fixture {
		modules = []*machine.Module{fixtureModule()}
	} else {
		inputs := flag.Args()
		if len(inputs) == 0 {
			inputs = []string{"-"}
		}
		for _, name := range inputs {
			var data []byte
			var err error
			if name == "-" {
				data, err = io.ReadAll(os.Stdin)
			} else {
				data, err = os.ReadFile(name)
			}
			if err != nil {
				fail(err)
			}
			m, err := machine.ParseModule(string(data))
			if err != nil {
				if name != "-" {
					fail(fmt.Errorf("%s: %w", name, err))
				}
				fail(err)
			}
			modules = append(modules, m)
		}
	}

	for _, m := range modules {
		if *verify {
			if err := m.Verify(); err != nil {
				fail(fmt.Errorf("verify before passes: %w", err))
			}
		}
		if *passes {
			for _, fn := range m.Functions {
				if fn == nil || fn.External {
					continue
				}
				before := fn.Stats()
				changes := machine.Optimize(fn)
				after := fn.Stats()
				fmt.Fprintf(os.Stderr, "mirtool-opt @%s: instr %d->%d moves %d->%d phis %d->%d blocks %d->%d changes=%d\n",
					fn.Name, before.Instrs, after.Instrs, before.Moves, after.Moves,
					before.Phis, after.Phis, before.Blocks, after.Blocks, changes)
			}
		}
		if *verify {
			if err := m.Verify(); err != nil {
				fail(fmt.Errorf("verify after passes: %w", err))
			}
		}
		if *printOut {
			fmt.Print(m.String())
		}
	}
}

func fail(err error) {
	fmt.Fprintf(os.Stderr, "mirtool: %v\n", err)
	os.Exit(1)
}

func fixtureModule() *machine.Module {
	m := machine.NewModule("fixture", "generic")
	m.Info = machine.NewTargetInfo("generic", 32, 32)
	fn := &machine.Function{Name: "pick", Entry: 0, RetBits: 32}
	m.Functions = append(m.Functions, fn)
	p := fn.NewVReg(machine.GPR32, 32, true, false, "x")
	fn.Params = append(fn.Params, p.ID)
	c1 := fn.NewVReg(machine.GPR32, 32, true, false, "")
	c2 := fn.NewVReg(machine.GPR32, 32, true, false, "")
	cond := fn.NewVReg(machine.GPR32, 1, false, false, "")
	copied := fn.NewVReg(machine.GPR32, 32, true, false, "")
	sum := fn.NewVReg(machine.GPR32, 32, true, false, "")
	alt := fn.NewVReg(machine.GPR32, 32, true, false, "")

	entry := fn.NewBlock("entry")
	yes := fn.NewBlock("yes")
	no := fn.NewBlock("no")
	entry.Instrs = []*machine.Instr{
		{Op: machine.OpLi, Dst: c1.ID, Args: []machine.Operand{machine.Imm(1)}},
		{Op: machine.OpLi, Dst: c2.ID, Args: []machine.Operand{machine.Imm(1)}},
		{Op: machine.OpCmp, Dst: cond.ID, Cond: machine.CondLt, Width: 32,
			Args: []machine.Operand{machine.Reg(p.ID), machine.Reg(c1.ID)}},
		{Op: machine.OpCondBr, Dst: -1, Args: []machine.Operand{machine.Reg(cond.ID)}, True: yes.Index, False: no.Index},
	}
	yes.Instrs = []*machine.Instr{
		{Op: machine.OpMv, Dst: copied.ID, Args: []machine.Operand{machine.Reg(c2.ID)}},
		{Op: machine.OpAdd, Dst: sum.ID, Args: []machine.Operand{machine.Reg(p.ID), machine.Reg(copied.ID)}},
		{Op: machine.OpRet, Dst: -1, Args: []machine.Operand{machine.Reg(sum.ID)}},
	}
	no.Instrs = []*machine.Instr{
		{Op: machine.OpAddi, Dst: alt.ID, Args: []machine.Operand{machine.Reg(p.ID), machine.Imm(2)}},
		{Op: machine.OpRet, Dst: -1, Args: []machine.Operand{machine.Reg(alt.ID)}},
	}
	return m
}
