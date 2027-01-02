package core

import (
	"fmt"
	"testing"
)

type analysisTestMutator struct {
	name    string
	changes ChangeSet
	mutate  func(*Module) error
}

func (p *analysisTestMutator) Name() string        { return p.name }
func (p *analysisTestMutator) Changes() ChangeSet  { return p.changes }
func (p *analysisTestMutator) Run(m *Module) error { return p.mutate(m) }

type analysisTestLoopReader struct {
	seen []*LoopInfo
}

func (p *analysisTestLoopReader) Name() string       { return "loop-reader" }
func (p *analysisTestLoopReader) Changes() ChangeSet { return ChangeNone }
func (p *analysisTestLoopReader) Run(m *Module) error {
	return fmt.Errorf("Run should not be called for a ContextPass")
}
func (p *analysisTestLoopReader) RunContext(ctx *PassContext) error {
	li, err := ctx.LoopInfo(ctx.Module.Functions[0])
	if err != nil {
		return err
	}
	p.seen = append(p.seen, li)
	return nil
}

// analysisTestPlainPass intentionally does not implement ChangeAware, so it
// must conservatively invalidate all cached analyses.
type analysisTestPlainPass struct{}

func (analysisTestPlainPass) Name() string        { return "plain" }
func (analysisTestPlainPass) Run(m *Module) error { return nil }

func TestPassManagerAnalysisCacheInvalidation(t *testing.T) {
	m, fn, header, _, exit := buildLoopInfoTestModule(t)

	const (
		keyInstr AnalysisKey = "test.instr"
		keyCFG   AnalysisKey = "test.cfg"
		keyMod   AnalysisKey = "test.module"
		keyFuncs AnalysisKey = "test.functions"
	)
	instrCount, cfgCount, modCount, funcsCount := 0, 0, 0, 0

	pm := Pipeline()
	pm.Analyses.RegisterFunctionAnalysis(keyInstr, DepInstructions, func(m *Module, fn *Function) (any, error) {
		instrCount++
		return instrCount, nil
	})
	pm.Analyses.RegisterFunctionAnalysis(keyCFG, DepCFG, func(m *Module, fn *Function) (any, error) {
		cfgCount++
		return cfgCount, nil
	})
	pm.Analyses.RegisterModuleAnalysis(keyMod, DepModule, func(m *Module) (any, error) {
		modCount++
		return modCount, nil
	})
	pm.Analyses.RegisterModuleAnalysis(keyFuncs, DepFunctions, func(m *Module) (any, error) {
		funcsCount++
		return funcsCount, nil
	})

	getFn := func(key AnalysisKey) int {
		t.Helper()
		v, err := pm.Analyses.GetFunction(m, fn, key)
		if err != nil {
			t.Fatalf("GetFunction(%s): %v", key, err)
		}
		return v.(int)
	}
	getMod := func(key AnalysisKey) int {
		t.Helper()
		v, err := pm.Analyses.GetModule(m, key)
		if err != nil {
			t.Fatalf("GetModule(%s): %v", key, err)
		}
		return v.(int)
	}
	getLoopInfo := func() *LoopInfo {
		t.Helper()
		li, err := pm.Analyses.LoopInfo(m, fn)
		if err != nil {
			t.Fatalf("LoopInfo: %v", err)
		}
		return li
	}
	run := func(p Pass) {
		t.Helper()
		pm.Passes = nil
		pm.Add(p)
		if err := pm.Run(m); err != nil {
			t.Fatalf("run %s: %v", p.Name(), err)
		}
	}

	// Initial computations are cached, including repeated gets.
	if got := getFn(keyInstr); got != 1 {
		t.Fatalf("instr analysis = %d, want 1", got)
	}
	if got := getFn(keyInstr); got != 1 || instrCount != 1 {
		t.Fatalf("instr analysis not cached: got=%d computes=%d", got, instrCount)
	}
	if got := getFn(keyCFG); got != 1 || cfgCount != 1 {
		t.Fatalf("cfg analysis = %d computes=%d, want 1/1", got, cfgCount)
	}
	if got := getMod(keyMod); got != 1 || modCount != 1 {
		t.Fatalf("module analysis = %d computes=%d, want 1/1", got, modCount)
	}
	if got := getMod(keyFuncs); got != 1 || funcsCount != 1 {
		t.Fatalf("function-list analysis = %d computes=%d, want 1/1", got, funcsCount)
	}
	li1 := getLoopInfo()
	if getLoopInfo() != li1 {
		t.Fatal("LoopInfo was not cached")
	}

	// A no-op context pass reuses the cached LoopInfo; VerifyPass changes nothing.
	reader := &analysisTestLoopReader{}
	run(reader)
	if len(reader.seen) != 1 || reader.seen[0] != li1 {
		t.Fatalf("context pass did not receive cached LoopInfo: %v", reader.seen)
	}
	run(VerifyPass{})
	if instrCount != 1 || cfgCount != 1 || modCount != 1 || funcsCount != 1 {
		t.Fatalf("verify invalidated analyses: %d %d %d %d", instrCount, cfgCount, modCount, funcsCount)
	}

	// Instruction-only change: instruction-dependent analyses are dropped,
	// CFG/module/function-list analyses and LoopInfo remain cached.
	run(&analysisTestMutator{name: "mutate-instr", changes: ChangeInstructions, mutate: func(m *Module) error {
		ret := exit.Instrs[len(exit.Instrs)-1]
		if ret == nil || ret.Op != OpRet || len(ret.Args) != 1 {
			return fmt.Errorf("unexpected exit terminator")
		}
		ret.Args[0].Int = 42
		return nil
	}})
	if got := getFn(keyInstr); got != 2 {
		t.Fatalf("instr analysis after instruction change = %d, want 2", got)
	}
	if got := getFn(keyCFG); got != 1 {
		t.Fatalf("cfg analysis invalidated by instruction-only change: %d", got)
	}
	if got := getMod(keyMod); got != 1 || getMod(keyFuncs) != 1 {
		t.Fatalf("module analyses invalidated by instruction-only change: %d %d", modCount, funcsCount)
	}
	if getLoopInfo() != li1 {
		t.Fatal("LoopInfo invalidated by instruction-only change")
	}

	// CFG change: both CFG and instruction analyses are dropped (CFG implies
	// instruction changes); module analyses stay; LoopInfo is recomputed.
	var newPre *Block
	run(&analysisTestMutator{name: "mutate-cfg", changes: ChangeCFG, mutate: func(m *Module) error {
		newPre = fn.NewBlock("new_pre")
		newPre.Instrs = []*Instr{{Op: OpBr, Target: header}}
		term := fn.Entry.Instrs[len(fn.Entry.Instrs)-1]
		if term == nil || term.Op != OpBr || term.Target != header {
			return fmt.Errorf("unexpected entry terminator")
		}
		term.Target = newPre
		return nil
	}})
	if got := getFn(keyInstr); got != 3 {
		t.Fatalf("instr analysis after CFG change = %d, want 3", got)
	}
	if got := getFn(keyCFG); got != 2 {
		t.Fatalf("cfg analysis after CFG change = %d, want 2", got)
	}
	if getMod(keyMod) != 1 || getMod(keyFuncs) != 1 {
		t.Fatalf("module analyses invalidated by CFG change: %d %d", modCount, funcsCount)
	}
	li2 := getLoopInfo()
	if li2 == li1 {
		t.Fatal("LoopInfo not invalidated by CFG change")
	}
	if li2.LoopFor(header) == nil || li2.LoopFor(header).Preheader != newPre {
		t.Fatalf("recomputed LoopInfo preheader = %+v, want new_pre", li2.LoopFor(header))
	}

	// Function-list change: function-scoped entries are dropped, module
	// analyses depending on functions are invalidated, module-only analyses
	// are preserved.
	run(&analysisTestMutator{name: "mutate-functions", changes: ChangeFunctions, mutate: func(m *Module) error {
		_, err := m.NewDeclaration("ext_decl", FuncOf(I32, nil, false))
		return err
	}})
	if got := getMod(keyFuncs); got != 2 {
		t.Fatalf("function-list analysis = %d, want 2", got)
	}
	if got := getMod(keyMod); got != 1 {
		t.Fatalf("module-only analysis invalidated by function change: %d", got)
	}
	if got := getFn(keyInstr); got != 4 {
		t.Fatalf("instr analysis after function change = %d, want 4", got)
	}
	if got := getFn(keyCFG); got != 3 {
		t.Fatalf("cfg analysis after function change = %d, want 3", got)
	}
	li3 := getLoopInfo()
	if li3 == li2 {
		t.Fatal("LoopInfo not invalidated by function change")
	}

	// Module-only change: module analyses depending on module state are
	// dropped; function/CFG lists and LoopInfo remain cached.
	run(&analysisTestMutator{name: "mutate-module", changes: ChangeModule, mutate: func(m *Module) error {
		m.NewGlobal("g_test", I32, 4)
		return nil
	}})
	if got := getMod(keyMod); got != 2 {
		t.Fatalf("module analysis after module change = %d, want 2", got)
	}
	if got := getMod(keyFuncs); got != 2 {
		t.Fatalf("function-list analysis invalidated by module change: %d", got)
	}
	if got := getFn(keyInstr); got != 4 {
		t.Fatalf("instr analysis invalidated by module-only change: %d", got)
	}
	if got := getFn(keyCFG); got != 3 {
		t.Fatalf("cfg analysis invalidated by module-only change: %d", got)
	}
	if getLoopInfo() != li3 {
		t.Fatal("LoopInfo invalidated by module-only change")
	}

	// A pass that does not declare Changes() conservatively drops everything.
	run(analysisTestPlainPass{})
	if got := getFn(keyCFG); got != 4 {
		t.Fatalf("cfg analysis after undeclared pass = %d, want 4", got)
	}
	if getLoopInfo() == li3 {
		t.Fatal("LoopInfo survived a pass without ChangeAware")
	}
}
