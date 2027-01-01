package core

// Stats is a lightweight size/operations summary of one core SSA function.
// It counts instructions in every non-nil block (including blocks that are not
// reachable yet, which ReachableBlocks exposes separately). SSADefs counts
// instruction results, not every Value owned by the function: parameters and
// constants live in Function.Values too and must not be mistaken for SSA
// definitions.
type Stats struct {
	Blocks          int `json:"blocks"`
	ReachableBlocks int `json:"reachable_blocks"`
	Instrs          int `json:"instrs"`
	Phis            int `json:"phis"`
	Params          int `json:"params"`
	SSADefs         int `json:"ssa_defs"`
	Allocas         int `json:"allocas"`
	Calls           int `json:"calls"`
	Loads           int `json:"loads"`
	Stores          int `json:"stores"`
	GEPs            int `json:"geps"`
	Casts           int `json:"casts"`
	WideDefs        int `json:"wide_defs"`
}

// FunctionStat pairs a function name with its Stats for module summaries.
type FunctionStat struct {
	Name string `json:"name"`
	Stats
}

// ModuleStats is the aggregate Stats plus per-function breakdown of a module.
type ModuleStats struct {
	Functions        int            `json:"functions"`
	DefinedFunctions int            `json:"defined_functions"`
	Total            Stats          `json:"total"`
	FunctionStats    []FunctionStat `json:"function_stats"`
}

// Stats returns a lightweight summary of fn. It never mutates the IR.
func (f *Function) Stats() Stats {
	var s Stats
	if f == nil {
		return s
	}
	s.Params = len(f.Params)
	seenBlocks := map[*Block]bool{}
	for _, b := range f.Blocks {
		if b == nil {
			continue
		}
		seenBlocks[b] = true
		s.Blocks++
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			s.Instrs++
			if in.Result != nil {
				s.SSADefs++
				if f.wideValueType(in.Result.Type) {
					s.WideDefs++
				}
			}
			switch in.Op {
			case OpPhi:
				s.Phis++
			case OpAlloca:
				s.Allocas++
			case OpCall:
				s.Calls++
			case OpLoad:
				s.Loads++
			case OpStore:
				s.Stores++
			case OpGEP:
				s.GEPs++
			case OpTrunc, OpZExt, OpSExt, OpPtrToInt, OpIntToPtr, OpBitCast,
				OpSIToFP, OpUIToFP, OpFPToSI, OpFPToUI, OpFPExt, OpFPTrunc:
				s.Casts++
			}
		}
	}
	// Reachability is computed on the function's own CFG. BuildCFG uses block
	// pointers, and an entry block may still have no instructions in a freshly
	// constructed function, so walk terminators directly here.
	if f.Entry != nil {
		stack := []*Block{f.Entry}
		reach := map[*Block]bool{f.Entry: true}
		for len(stack) > 0 {
			b := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if b == nil || len(b.Instrs) == 0 {
				continue
			}
			term := b.Instrs[len(b.Instrs)-1]
			if term == nil {
				continue
			}
			for _, succ := range term.Successors() {
				if succ != nil && !reach[succ] {
					reach[succ] = true
					stack = append(stack, succ)
				}
			}
		}
		for b := range reach {
			if seenBlocks[b] {
				s.ReachableBlocks++
			}
		}
	}
	return s
}

// wideValueType reports whether t needs legalization into target-width
// operations. The rule is deliberately simple: scalar integer/float widths
// wider than the target's widest native integer are considered wide (i64/f64/
// f128 on rv32, f128 on x86-64).
func (f *Function) wideValueType(t *Type) bool {
	if t == nil || (t.Kind != IntKind && t.Kind != FloatKind) || t.Bits <= 0 {
		return false
	}
	limit := 64
	if f != nil && f.Module != nil && f.Module.Target != nil {
		ti := f.Module.Target
		limit = ti.PointerBits
		for _, w := range ti.LegalInts {
			if w > limit {
				limit = w
			}
		}
		if limit <= 0 {
			limit = 64
		}
	}
	return t.Bits > limit
}

// Module Stats returns aggregate and per-function core IR statistics. External
// declarations have no blocks and are only counted in Functions.
func (m *Module) Stats() ModuleStats {
	var ms ModuleStats
	if m == nil {
		return ms
	}
	ms.FunctionStats = make([]FunctionStat, 0, len(m.Functions))
	for _, fn := range m.Functions {
		if fn == nil {
			continue
		}
		ms.Functions++
		if fn.External {
			continue
		}
		ms.DefinedFunctions++
		fs := fn.Stats()
		ms.FunctionStats = append(ms.FunctionStats, FunctionStat{Name: fn.Name, Stats: fs})
		ms.Total.Blocks += fs.Blocks
		ms.Total.ReachableBlocks += fs.ReachableBlocks
		ms.Total.Instrs += fs.Instrs
		ms.Total.Phis += fs.Phis
		ms.Total.Params += fs.Params
		ms.Total.SSADefs += fs.SSADefs
		ms.Total.Allocas += fs.Allocas
		ms.Total.Calls += fs.Calls
		ms.Total.Loads += fs.Loads
		ms.Total.Stores += fs.Stores
		ms.Total.GEPs += fs.GEPs
		ms.Total.Casts += fs.Casts
		ms.Total.WideDefs += fs.WideDefs
	}
	return ms
}
