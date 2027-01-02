package core

import "fmt"

// ChangeSet describes which IR facets a pass may modify. Passes that do not
// implement ChangeAware are conservatively treated as ChangeAll.
type ChangeSet uint8

const (
	ChangeNone         ChangeSet = 0
	ChangeInstructions ChangeSet = 1 << 0
	ChangeCFG          ChangeSet = 1 << 1
	ChangeFunctions    ChangeSet = 1 << 2
	ChangeModule       ChangeSet = 1 << 3
	ChangeAll                    = ChangeInstructions | ChangeCFG | ChangeFunctions | ChangeModule
)

// AnalysisDeps describes the IR facets an analysis depends on. When a pass
// declares a matching change, cached results of the analysis are invalidated.
type AnalysisDeps uint8

const (
	DepInstructions AnalysisDeps = 1 << 0
	DepCFG          AnalysisDeps = 1 << 1
	DepFunctions    AnalysisDeps = 1 << 2
	DepModule       AnalysisDeps = 1 << 3
)

// AnalysisKey names one cached analysis.
type AnalysisKey string

// LoopInfoAnalysis is the built-in per-function LoopInfo analysis.
const LoopInfoAnalysis AnalysisKey = "core.loopinfo"

// AnalysisFunc computes a per-function analysis. The result is cached until a
// pass invalidates a dependency of the analysis.
type AnalysisFunc func(m *Module, fn *Function) (any, error)

// ModuleAnalysisFunc computes a module-scoped analysis.
type ModuleAnalysisFunc func(m *Module) (any, error)

type moduleAnalysisSpec struct {
	deps    AnalysisDeps
	compute ModuleAnalysisFunc
}

type functionAnalysisSpec struct {
	deps    AnalysisDeps
	compute AnalysisFunc
}

// AnalysisManager owns the per-module analysis cache used by PassManager.
// Analyses are lazy, keyed by AnalysisKey and (for function analyses) by
// *Function, and invalidated according to AnalysisDeps when passes declare
// their ChangeSet.
type AnalysisManager struct {
	moduleSpecs   map[AnalysisKey]moduleAnalysisSpec
	functionSpecs map[AnalysisKey]functionAnalysisSpec

	moduleCache   map[AnalysisKey]any
	functionCache map[*Function]map[AnalysisKey]any
	boundModule   *Module
}

// NewAnalysisManager creates an analysis manager with the built-in LoopInfo
// analysis registered.
func NewAnalysisManager() *AnalysisManager {
	am := &AnalysisManager{}
	am.ensure()
	return am
}

func (am *AnalysisManager) ensure() {
	if am.moduleSpecs == nil {
		am.moduleSpecs = make(map[AnalysisKey]moduleAnalysisSpec)
	}
	if am.functionSpecs == nil {
		am.functionSpecs = make(map[AnalysisKey]functionAnalysisSpec)
	}
	if am.moduleCache == nil {
		am.moduleCache = make(map[AnalysisKey]any)
	}
	if am.functionCache == nil {
		am.functionCache = make(map[*Function]map[AnalysisKey]any)
	}
	if _, ok := am.functionSpecs[LoopInfoAnalysis]; !ok {
		am.functionSpecs[LoopInfoAnalysis] = functionAnalysisSpec{
			deps: DepCFG,
			compute: func(m *Module, fn *Function) (any, error) {
				if fn == nil {
					return nil, fmt.Errorf("nil function")
				}
				return ComputeLoopInfo(fn), nil
			},
		}
	}
}

func (am *AnalysisManager) bindModule(m *Module) {
	am.ensure()
	if am.boundModule != m {
		am.moduleCache = make(map[AnalysisKey]any)
		am.functionCache = make(map[*Function]map[AnalysisKey]any)
		am.boundModule = m
	}
}

// RegisterModuleAnalysis registers a module-scoped analysis. Registering an
// existing key replaces its implementation and drops any cached result.
func (am *AnalysisManager) RegisterModuleAnalysis(key AnalysisKey, deps AnalysisDeps, compute ModuleAnalysisFunc) {
	am.ensure()
	am.moduleSpecs[key] = moduleAnalysisSpec{deps: deps, compute: compute}
	delete(am.moduleCache, key)
}

// RegisterFunctionAnalysis registers a per-function analysis. Registering an
// existing key replaces its implementation and drops cached results for it.
func (am *AnalysisManager) RegisterFunctionAnalysis(key AnalysisKey, deps AnalysisDeps, compute AnalysisFunc) {
	am.ensure()
	am.functionSpecs[key] = functionAnalysisSpec{deps: deps, compute: compute}
	for _, entries := range am.functionCache {
		delete(entries, key)
	}
}

// GetModule returns the cached module-scoped analysis for key, computing it on
// first use.
func (am *AnalysisManager) GetModule(m *Module, key AnalysisKey) (any, error) {
	am.bindModule(m)
	spec, ok := am.moduleSpecs[key]
	if !ok || spec.compute == nil {
		return nil, fmt.Errorf("unknown module analysis %q", key)
	}
	if v, ok := am.moduleCache[key]; ok {
		return v, nil
	}
	v, err := spec.compute(m)
	if err != nil {
		return nil, fmt.Errorf("analysis %s: %w", key, err)
	}
	am.moduleCache[key] = v
	return v, nil
}

// GetFunction returns the cached per-function analysis for key, computing it
// on first use.
func (am *AnalysisManager) GetFunction(m *Module, fn *Function, key AnalysisKey) (any, error) {
	if fn == nil {
		return nil, fmt.Errorf("function analysis %q: nil function", key)
	}
	am.bindModule(m)
	spec, ok := am.functionSpecs[key]
	if !ok || spec.compute == nil {
		return nil, fmt.Errorf("unknown function analysis %q", key)
	}
	if entries := am.functionCache[fn]; entries != nil {
		if v, ok := entries[key]; ok {
			return v, nil
		}
	}
	v, err := spec.compute(m, fn)
	if err != nil {
		return nil, fmt.Errorf("analysis %s: %w", key, err)
	}
	entries := am.functionCache[fn]
	if entries == nil {
		entries = make(map[AnalysisKey]any)
		am.functionCache[fn] = entries
	}
	entries[key] = v
	return v, nil
}

// LoopInfo returns the cached natural-loop analysis for fn.
func (am *AnalysisManager) LoopInfo(m *Module, fn *Function) (*LoopInfo, error) {
	v, err := am.GetFunction(m, fn, LoopInfoAnalysis)
	if err != nil {
		return nil, err
	}
	li, ok := v.(*LoopInfo)
	if !ok {
		return nil, fmt.Errorf("analysis %s has unexpected result type %T", LoopInfoAnalysis, v)
	}
	return li, nil
}

// Invalidate drops cached analyses whose dependencies overlap changes.
//
// ChangeCFG is treated as implying ChangeInstructions (terminators/phis are
// instructions), and ChangeFunctions is treated as also changing per-function
// CFG/instruction state for existing functions. A CFG change therefore
// invalidates both CFG-based analyses (such as LoopInfo) and instruction-based
// analyses, while an instruction-only change preserves CFG-only cache entries.
func (am *AnalysisManager) Invalidate(changes ChangeSet) {
	if changes == ChangeNone {
		return
	}
	am.ensure()
	changes = normalizeChanges(changes)

	for key := range am.moduleCache {
		spec, ok := am.moduleSpecs[key]
		if !ok || analysisInvalidated(spec.deps, changes) {
			delete(am.moduleCache, key)
		}
	}

	if changes&ChangeFunctions != 0 {
		// Function identity/body may have changed; drop all per-function
		// entries, including ones keyed by removed functions.
		am.functionCache = make(map[*Function]map[AnalysisKey]any)
		return
	}
	for fn, entries := range am.functionCache {
		for key := range entries {
			spec, ok := am.functionSpecs[key]
			if !ok || analysisInvalidated(spec.deps, changes) {
				delete(entries, key)
			}
		}
		if len(entries) == 0 {
			delete(am.functionCache, fn)
		}
	}
}

func normalizeChanges(changes ChangeSet) ChangeSet {
	if changes&ChangeCFG != 0 {
		changes |= ChangeInstructions
	}
	if changes&ChangeFunctions != 0 {
		changes |= ChangeCFG | ChangeInstructions
	}
	return changes
}

func analysisInvalidated(deps AnalysisDeps, changes ChangeSet) bool {
	if changes&ChangeInstructions != 0 && deps&DepInstructions != 0 {
		return true
	}
	if changes&ChangeCFG != 0 && deps&DepCFG != 0 {
		return true
	}
	if changes&ChangeFunctions != 0 && deps&DepFunctions != 0 {
		return true
	}
	if changes&ChangeModule != 0 && deps&DepModule != 0 {
		return true
	}
	return false
}

// Pass is one module transformation. Passes are intentionally small and
// independently testable; a pass must either leave the module valid or return
// an error without claiming success.
type Pass interface {
	Name() string
	Run(m *Module) error
}

// ContextPass is an optional extension for passes that consume cached
// analyses. PassManager calls RunContext instead of Run when implemented.
type ContextPass interface {
	Pass
	RunContext(ctx *PassContext) error
}

// ChangeAware is an optional interface for passes to declare what they may
// modify. Passes that do not implement it invalidate all cached analyses.
type ChangeAware interface {
	Changes() ChangeSet
}

// PassContext exposes the current module and its analysis cache to a pass.
type PassContext struct {
	Module   *Module
	Analyses *AnalysisManager
}

// ModuleAnalysis returns a cached module-scoped analysis.
func (ctx *PassContext) ModuleAnalysis(key AnalysisKey) (any, error) {
	if ctx == nil {
		return nil, fmt.Errorf("nil pass context")
	}
	return ctx.Analyses.GetModule(ctx.Module, key)
}

// FunctionAnalysis returns a cached per-function analysis.
func (ctx *PassContext) FunctionAnalysis(fn *Function, key AnalysisKey) (any, error) {
	if ctx == nil {
		return nil, fmt.Errorf("nil pass context")
	}
	return ctx.Analyses.GetFunction(ctx.Module, fn, key)
}

// LoopInfo returns the cached LoopInfo for fn.
func (ctx *PassContext) LoopInfo(fn *Function) (*LoopInfo, error) {
	if ctx == nil {
		return nil, fmt.Errorf("nil pass context")
	}
	return ctx.Analyses.LoopInfo(ctx.Module, fn)
}

// VerifyPass runs Module.Verify.
type VerifyPass struct{}

func (VerifyPass) Name() string        { return "verify" }
func (VerifyPass) Run(m *Module) error { return m.Verify() }
func (VerifyPass) Changes() ChangeSet  { return ChangeNone }

// PassManager runs a fixed list of passes in order.
type PassManager struct {
	Passes   []Pass
	Analyses *AnalysisManager
}

func (pm *PassManager) Add(p Pass) {
	if p != nil {
		pm.Passes = append(pm.Passes, p)
	}
}

// Run executes all passes, invalidates cached analyses according to each
// pass's ChangeSet, and verifies the module after each transformation.
func (pm *PassManager) Run(m *Module) error {
	if pm == nil {
		return nil
	}
	if pm.Analyses == nil {
		pm.Analyses = NewAnalysisManager()
	}
	pm.Analyses.bindModule(m)
	ctx := &PassContext{Module: m, Analyses: pm.Analyses}
	for _, p := range pm.Passes {
		if p == nil {
			continue
		}
		changes := ChangeAll
		if ca, ok := p.(ChangeAware); ok {
			changes = ca.Changes()
		}
		var err error
		if cp, ok := p.(ContextPass); ok {
			err = cp.RunContext(ctx)
		} else {
			err = p.Run(m)
		}
		if err != nil {
			pm.Analyses.Invalidate(ChangeAll)
			return fmt.Errorf("pass %s: %w", p.Name(), err)
		}
		pm.Analyses.Invalidate(changes)
		if _, ok := p.(VerifyPass); !ok {
			if err := m.Verify(); err != nil {
				pm.Analyses.Invalidate(ChangeAll)
				return fmt.Errorf("after pass %s: %w", p.Name(), err)
			}
		}
	}
	return nil
}

// Pipeline is a convenience for building a manager.
func Pipeline(passes ...Pass) *PassManager {
	pm := &PassManager{Analyses: NewAnalysisManager()}
	for _, p := range passes {
		pm.Add(p)
	}
	return pm
}
