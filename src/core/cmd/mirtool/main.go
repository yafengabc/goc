// Command mirtool verifies, optimizes and prints MachineIR modules in the
// limited textual form produced by machine.Module.String().
//
// Input selection:
//
//	mirtool [flags] [file ...]   read MIR text files ('-' means stdin)
//	mirtool -fixture [flags]     use a built-in programmatic MachineIR fixture
package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"

	"goc/core/machine"
)

type funcReport struct {
	Name     string                  `json:"name"`
	Before   machine.Stats           `json:"before"`
	After    machine.Stats           `json:"after"`
	Changes  int                     `json:"changes"`
	Optimize *machine.OptimizeReport `json:"optimize,omitempty"`
}

type moduleReport struct {
	Index     int          `json:"index"`
	Functions []funcReport `json:"functions"`
}

type statsReport struct {
	Tool    string         `json:"tool"`
	Modules []moduleReport `json:"modules"`
}

func main() {
	verify := flag.Bool("verify", true, "run machine.Module.Verify before and after passes")
	printOut := flag.Bool("print", true, "print the (final) module to stdout")
	passes := flag.Bool("passes", false, "run machine.Optimize on every function")
	statsOut := flag.Bool("stats", false, "print per-function MIR stats (including liveness pressure) to stderr")
	statsJSON := flag.Bool("stats-json", false, "print per-function MIR stats as JSON to stderr")
	passTrace := flag.Bool("pass-trace", false, "record per-pass deltas for machine.Optimize")
	dump := flag.Bool("dump", false, "dump module text before and after passes to stderr")
	fixture := flag.Bool("fixture", false, "use the built-in programmatic fixture instead of files/stdin")
	flag.Parse()
	runPasses := *passes || *passTrace
	wantStats := *statsOut || *statsJSON || *passTrace || *dump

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

	report := statsReport{Tool: "mirtool"}
	for mi, m := range modules {
		if *verify {
			if err := m.Verify(); err != nil {
				fail(fmt.Errorf("verify before passes: %w", err))
			}
		}
		if *dump {
			fmt.Fprintf(os.Stderr, "== mirtool dump module %d before ==\n%s", mi, m.String())
		}
		if *dump && !runPasses {
			fmt.Fprintf(os.Stderr, "== mirtool dump module %d after (no passes) ==\n%s", mi, m.String())
		}
		modRep := moduleReport{Index: mi}
		for _, fn := range m.Functions {
			if fn == nil || fn.External {
				continue
			}
			before := fn.Stats()
			if wantStats {
				before = fn.StatsWithPressure()
			}
			changes := 0
			var optRep *machine.OptimizeReport
			if runPasses {
				if *passTrace {
					rep := machine.OptimizeWithReport(fn)
					optRep = &rep
					changes = rep.TotalChanges
				} else {
					changes = machine.Optimize(fn)
				}
			}
			after := fn.Stats()
			if wantStats {
				after = fn.StatsWithPressure()
			}
			if *passes && !*statsJSON && !*statsOut && !*passTrace {
				fmt.Fprintf(os.Stderr, "mirtool-opt @%s: instr %d->%d moves %d->%d phis %d->%d blocks %d->%d changes=%d\n",
					fn.Name, before.Instrs, after.Instrs, before.Moves, after.Moves,
					before.Phis, after.Phis, before.Blocks, after.Blocks, changes)
			}
			if (*statsOut || *passTrace) && !*statsJSON {
				printHumanStats(fn.Name, before, after, changes, optRep)
			}
			modRep.Functions = append(modRep.Functions, funcReport{
				Name: fn.Name, Before: before, After: after, Changes: changes, Optimize: optRep,
			})
		}
		report.Modules = append(report.Modules, modRep)
		if *verify {
			if err := m.Verify(); err != nil {
				fail(fmt.Errorf("verify after passes: %w", err))
			}
		}
		if *dump && runPasses {
			fmt.Fprintf(os.Stderr, "== mirtool dump module %d after ==\n%s", mi, m.String())
		}
		if *printOut {
			fmt.Print(m.String())
		}
	}
	if *statsJSON {
		enc := json.NewEncoder(os.Stderr)
		enc.SetIndent("", "  ")
		if err := enc.Encode(report); err != nil {
			fail(err)
		}
	}
}

func printHumanStats(name string, before, after machine.Stats, changes int, rep *machine.OptimizeReport) {
	fmt.Fprintf(os.Stderr,
		"mirtool-stats @%s: before={instr:%d phis:%d blocks:%d vregs:%d def:%d use:%d live:%d maxlive:%d pair:%d slots:%d spillSlots:%d refSlots:%d} after={instr:%d phis:%d blocks:%d vregs:%d def:%d use:%d live:%d maxlive:%d pair:%d slots:%d spillSlots:%d refSlots:%d} changes=%d\n",
		name,
		before.Instrs, before.Phis, before.Blocks, before.VRegs, before.DefinedVRegs, before.UsedVRegs,
		before.LiveVRegs, before.MaxLiveVRegs, before.PairDefs, before.Slots, before.SpillSlots, before.ReferencedSlots,
		after.Instrs, after.Phis, after.Blocks, after.VRegs, after.DefinedVRegs, after.UsedVRegs,
		after.LiveVRegs, after.MaxLiveVRegs, after.PairDefs, after.Slots, after.SpillSlots, after.ReferencedSlots,
		changes)
	if rep != nil {
		for _, p := range rep.Passes {
			fmt.Fprintf(os.Stderr,
				"  r%d %-16s changes=%d instr %d->%d moves %d->%d phis %d->%d vregs %d->%d\n",
				p.Round, p.Pass, p.Changes, p.Before.Instrs, p.After.Instrs, p.Before.Moves, p.After.Moves,
				p.Before.Phis, p.After.Phis, p.Before.VRegs, p.After.VRegs)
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
		{Op: machine.OpAddImm, Dst: alt.ID, Args: []machine.Operand{machine.Reg(p.ID), machine.Imm(2)}},
		{Op: machine.OpRet, Dst: -1, Args: []machine.Operand{machine.Reg(alt.ID)}},
	}
	return m
}
