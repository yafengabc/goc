package amd64

import "goc/core/machine"

// SymbolName returns the assembly symbol spelling used by the x64 MIR
// emitter for a source-level function or global name.
func SymbolName(name string) string {
	return x64Sym(name)
}

// InternalSymbols returns the assembly symbol names of module definitions with
// internal linkage. The goa object writers need this classification to rename
// file-scope statics uniquely per object; external declarations and symbols
// that are both external and internal are omitted.
func InternalSymbols(m *machine.Module) map[string]bool {
	out := map[string]bool{}
	if m == nil {
		return out
	}
	for _, g := range m.Globals {
		if g != nil && g.Internal && !g.External && g.Name != "" {
			out[x64Sym(g.Name)] = true
		}
	}
	for _, fn := range m.Functions {
		if fn != nil && !fn.External && fn.Internal && fn.Name != "" {
			out[x64Sym(fn.Name)] = true
		}
	}
	return out
}
