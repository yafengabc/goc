package compiler

import (
	"encoding/json"
	"fmt"
	"os"

	"goc/core"
	"goc/core/machine"
	"goc/core/riscv"
)

type coreStageStats struct {
	Stage string           `json:"stage"`
	Stats core.ModuleStats `json:"stats"`
}

type mirFunctionStats struct {
	Name     string                  `json:"name"`
	Stats    machine.Stats           `json:"stats"`
	Optimize *machine.OptimizeReport `json:"optimize,omitempty"`
}

type mirStageStats struct {
	Stage     string             `json:"stage"`
	Functions []mirFunctionStats `json:"functions"`
}

type gocStatsReport struct {
	Tool      string                    `json:"tool"`
	Core      []coreStageStats          `json:"core,omitempty"`
	MIR       []mirStageStats           `json:"mir,omitempty"`
	RiscvEmit []riscv.FunctionEmitStats `json:"riscv_emit,omitempty"`
	X64ASM    *CoreX64EmitStats         `json:"x64_asm,omitempty"`
	Target    string                    `json:"target,omitempty"`
}

type statsCollector struct {
	report    gocStatsReport
	human     bool
	json      bool
	passTrace bool
	flushed   bool
}

func newStatsCollector(cfg buildCfg) *statsCollector {
	if !cfg.stats && !cfg.statsJSON && !cfg.passTrace {
		return nil
	}
	return &statsCollector{
		report:    gocStatsReport{Tool: "goc"},
		human:     cfg.stats,
		json:      cfg.statsJSON,
		passTrace: cfg.passTrace,
	}
}

func (c *statsCollector) setTarget(name string) {
	if c == nil {
		return
	}
	c.report.Target = name
}

func (c *statsCollector) addCoreStage(stage string, mod *core.Module) {
	if c == nil || mod == nil {
		return
	}
	c.report.Core = append(c.report.Core, coreStageStats{Stage: stage, Stats: mod.Stats()})
}

func (c *statsCollector) addMIRStage(stage string, mir *machine.Module, reports map[string]*machine.OptimizeReport) {
	if c == nil || mir == nil {
		return
	}
	wantPressure := c.human || c.json
	st := mirStageStats{Stage: stage}
	for _, fn := range mir.Functions {
		if fn == nil || fn.External {
			continue
		}
		s := fn.Stats()
		if wantPressure {
			s = fn.StatsWithPressure()
		}
		st.Functions = append(st.Functions, mirFunctionStats{
			Name: fn.Name, Stats: s, Optimize: reports[fn.Name],
		})
	}
	c.report.MIR = append(c.report.MIR, st)
}

func (c *statsCollector) flush() {
	if c == nil || c.flushed {
		return
	}
	c.flushed = true
	if c.json {
		enc := json.NewEncoder(os.Stderr)
		enc.SetIndent("", "  ")
		_ = enc.Encode(c.report)
		return
	}
	if !c.human && !c.passTrace {
		return
	}
	for _, st := range c.report.Core {
		s := st.Stats
		fmt.Fprintf(os.Stderr,
			"goc-stats core=%s functions=%d blocks=%d reachable=%d instrs=%d phis=%d ssaDefs=%d allocas=%d calls=%d loads=%d stores=%d wideDefs=%d\n",
			st.Stage, s.Functions, s.Total.Blocks, s.Total.ReachableBlocks, s.Total.Instrs,
			s.Total.Phis, s.Total.SSADefs, s.Total.Allocas, s.Total.Calls, s.Total.Loads,
			s.Total.Stores, s.Total.WideDefs)
	}
	for _, st := range c.report.MIR {
		for _, fs := range st.Functions {
			s := fs.Stats
			if c.human {
				fmt.Fprintf(os.Stderr,
					"goc-stats mir=%s @%s instrs=%d phis=%d blocks=%d vregs=%d def=%d use=%d live=%d maxLive=%d byClass={gpr32:%d gpr64:%d fpr32:%d fpr64:%d} pairDefs=%d loads=%d stores=%d spill=%d/%d slots=%d allocaSlots=%d spillSlots=%d refSlots=%d refSpillSlots=%d slotBytes=%d\n",
					st.Stage, fs.Name, s.Instrs, s.Phis, s.Blocks, s.VRegs, s.DefinedVRegs, s.UsedVRegs,
					s.LiveVRegs, s.MaxLiveVRegs,
					s.MaxLiveByClass[machine.GPR32], s.MaxLiveByClass[machine.GPR64],
					s.MaxLiveByClass[machine.FPR32], s.MaxLiveByClass[machine.FPR64],
					s.PairDefs, s.Loads, s.Stores, s.SpillLoads, s.SpillStores, s.Slots,
					s.AllocaSlots, s.SpillSlots, s.ReferencedSlots, s.ReferencedSpillSlots, s.SlotBytes)
			}
			if c.passTrace && fs.Optimize != nil {
				fmt.Fprintf(os.Stderr, "goc-stats pass-trace @%s stage=%s rounds=%d changes=%d\n",
					fs.Name, st.Stage, fs.Optimize.Rounds, fs.Optimize.TotalChanges)
				for _, p := range fs.Optimize.Passes {
					fmt.Fprintf(os.Stderr,
						"  r%d %-16s changes=%d instr %d->%d phis %d->%d vregs %d->%d slots %d->%d\n",
						p.Round, p.Pass, p.Changes, p.Before.Instrs, p.After.Instrs,
						p.Before.Phis, p.After.Phis, p.Before.VRegs, p.After.VRegs,
						p.Before.Slots, p.After.Slots)
				}
			}
		}
	}
	if c.human {
		for _, fs := range c.report.RiscvEmit {
			fmt.Fprintf(os.Stderr,
				"goc-stats riscv-emit @%s preRA{instr:%d maxLive:%d slots:%d} ra{classes:%d spillRounds:%d spilled:%d colored:%d paramSpills:%d} postRA{spillLoads:%d spillStores:%d} remainingSpillSlots:%d phi{moves:%d edgeBlocks:%d removed:%d} frame{bytes:%d outgoing:%d savedRegs:%d} asm{instrs:%d prologue:%d epilogue:%d bytes:%d}\n",
				fs.Name, fs.PreRA.Instrs, fs.PreRA.MaxLiveVRegs, fs.PreRA.Slots,
				len(fs.RA.Classes), fs.RA.SpillRounds, fs.RA.SpilledCount, fs.RA.ColoredVRegs, fs.RA.ParamSpills,
				fs.PostRA.SpillLoads, fs.PostRA.SpillStores, fs.RemainingSpillSlots,
				fs.Phi.PhiMoves, fs.Phi.EdgeBlocks, fs.Phi.PhisRemoved,
				fs.Frame.FrameBytes, fs.Frame.OutgoingBytes, len(fs.Frame.SavedRegs),
				fs.AsmInstrs, fs.PrologueInstrs, fs.EpilogueInstrs, fs.AsmTextBytes)
		}
		if c.report.X64ASM != nil {
			x := c.report.X64ASM
			fmt.Fprintf(os.Stderr,
				"goc-stats x64-asm prePeephole{instrs:%d bytes:%d} postPeephole{instrs:%d bytes:%d} disabled:%v\n",
				x.PrePeepholeAsmInstrs, x.PrePeepholeAsmBytes,
				x.PostPeepholeAsmInstrs, x.PostPeepholeAsmBytes, x.PeepholeDisabled)
		}
	}
}

// optimizeMIRModuleForStats runs machine.Optimize over all defined functions.
// It preserves the legacy per-function diagnostic line when printLegacy is set.
// When passTrace is enabled it produces per-pass reports keyed by function.
func optimizeMIRModuleForStats(mir *machine.Module, cfg buildCfg, label string, printLegacy bool) map[string]*machine.OptimizeReport {
	if mir == nil {
		return nil
	}
	var reports map[string]*machine.OptimizeReport
	if cfg.passTrace {
		reports = map[string]*machine.OptimizeReport{}
	}
	for _, fn := range mir.Functions {
		if fn == nil || fn.External {
			continue
		}
		before := fn.Stats()
		var changes int
		if cfg.passTrace {
			rep := machine.OptimizeWithReport(fn)
			reports[fn.Name] = &rep
			changes = rep.TotalChanges
		} else {
			changes = machine.Optimize(fn)
		}
		after := fn.Stats()
		if printLegacy && !cfg.statsJSON {
			fmt.Fprintf(os.Stderr, "%s @%s: instr %d->%d moves %d->%d phis %d->%d changes=%d\n",
				label, fn.Name, before.Instrs, after.Instrs, before.Moves, after.Moves,
				before.Phis, after.Phis, changes)
		}
	}
	return reports
}
