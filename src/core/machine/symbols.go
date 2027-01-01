package machine

import "fmt"

// SymbolKind identifies whether a module symbol is a function or a global.
type SymbolKind uint8

const (
	SymFunction SymbolKind = iota
	SymGlobal
)

func (k SymbolKind) String() string {
	if k == SymGlobal {
		return "global"
	}
	return "function"
}

// Symbol is a resolved reference to a function or global data object.
type Symbol struct {
	Name   string
	Kind   SymbolKind
	Func   *Function
	Global *Global
}

// Function returns the module function with the given name, if any.
func (m *Module) Function(name string) *Function {
	if m == nil {
		return nil
	}
	for _, f := range m.Functions {
		if f != nil && f.Name == name {
			return f
		}
	}
	return nil
}

// Global returns the module global with the given name, if any.
func (m *Module) Global(name string) *Global {
	if m == nil {
		return nil
	}
	for _, g := range m.Globals {
		if g != nil && g.Name == name {
			return g
		}
	}
	return nil
}

// LookupSymbol resolves a symbol name to a function (including external
// declarations) or a module global.
func (m *Module) LookupSymbol(name string) (Symbol, bool) {
	if m == nil || name == "" {
		return Symbol{}, false
	}
	if f := m.Function(name); f != nil {
		return Symbol{Name: name, Kind: SymFunction, Func: f}, true
	}
	if g := m.Global(name); g != nil {
		return Symbol{Name: name, Kind: SymGlobal, Global: g}, true
	}
	return Symbol{}, false
}

func verifyModuleSymbols(m *Module) error {
	seen := map[string]string{}
	checkName := func(name, kind string) error {
		if name == "" {
			return fmt.Errorf("empty %s name", kind)
		}
		if prev, dup := seen[name]; dup {
			return fmt.Errorf("duplicate symbol %q (%s and %s)", name, prev, kind)
		}
		seen[name] = kind
		return nil
	}
	for _, g := range m.Globals {
		if g == nil {
			return fmt.Errorf("nil global entry")
		}
		if err := checkName(g.Name, "global"); err != nil {
			return err
		}
		if g.Size < 0 || g.Align < 0 {
			return fmt.Errorf("global @%s: negative size/align", g.Name)
		}
		if g.External && (len(g.Init) > 0 || len(g.Relocs) > 0) {
			return fmt.Errorf("global @%s: external declaration has initializer", g.Name)
		}
		if g.Size > 0 && int64(len(g.Init)) > g.Size {
			return fmt.Errorf("global @%s: init data %d exceeds size %d", g.Name, len(g.Init), g.Size)
		}
	}
	for _, f := range m.Functions {
		if f == nil {
			continue
		}
		if err := checkName(f.Name, "function"); err != nil {
			return err
		}
		np := len(f.ParamBits)
		if len(f.ParamPtr) != 0 && len(f.ParamPtr) != np {
			return fmt.Errorf("func @%s: ParamPtr length %d != ParamBits length %d", f.Name, len(f.ParamPtr), np)
		}
		for i, b := range f.ParamBits {
			if b <= 0 || b > 128 {
				return fmt.Errorf("func @%s: bad param %d width %d", f.Name, i, b)
			}
		}
	}
	// Resolve relocations against the completed symbol table.
	for _, g := range m.Globals {
		if g == nil {
			continue
		}
		for _, r := range g.Relocs {
			if r.Offset < 0 || (g.Size > 0 && r.Offset >= g.Size) {
				return fmt.Errorf("global @%s: reloc offset %d out of range (size %d)", g.Name, r.Offset, g.Size)
			}
			if _, ok := m.LookupSymbol(r.Symbol); !ok {
				return fmt.Errorf("global @%s: reloc references unknown symbol %q", g.Name, r.Symbol)
			}
		}
	}
	return nil
}
