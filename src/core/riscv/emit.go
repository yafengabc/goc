package riscv

import (
	"fmt"
	"strings"

	"goc/core/emit"
	"goc/core/machine"
)

// Emitter adapts the RV32 MachineIR emitter to the shared emit.TargetEmitter
// contract. It produces GNU-style assembly text (DialectGAS); object output is
// outside the in-repo RV32 emitter boundary and is delegated to the external
// RISC-V assembler/linker (see tools/rv32qemu).
type Emitter struct{}

// NewEmitter returns the RV32 target emitter adapter.
func NewEmitter() *Emitter { return &Emitter{} }

func (e *Emitter) Target() string { return TargetName }

func (e *Emitter) Capabilities() emit.Capabilities {
	return emit.Capabilities{
		Assembly:         true,
		Object:           false,
		AssemblyDialects: []emit.AssemblyDialect{emit.DialectGAS},
		ConstantPool:     false,
		RuntimeHelpers:   true,
	}
}

// Emit emits assembly text from a RV32 MachineIR module and attaches the
// contract metadata (sections, symbols/visibility, data and code relocations,
// call sites, branch fixups and relaxation policy). The MachineIR module is
// mutated by register allocation/phi elimination exactly like EmitModule.
func (e *Emitter) Emit(req emit.Request) (*emit.Artifact, error) {
	if err := emit.ValidateRequest(req); err != nil {
		return nil, err
	}
	if req.Machine == nil || req.Core != nil {
		return nil, fmt.Errorf("RV32 emitter consumes MachineIR only (got Core IR)")
	}
	if req.Output != emit.OutputAssembly {
		return nil, fmt.Errorf("RV32 emitter: object output is not implemented; emit assembly text and assemble/link with the external RISC-V toolchain")
	}
	opts := EmitOptions{Verify: req.Verify}
	if req.TargetOptions != nil {
		switch o := req.TargetOptions.(type) {
		case EmitOptions:
			opts = o
		case *EmitOptions:
			if o == nil {
				return nil, fmt.Errorf("RV32 emitter: nil EmitOptions in request")
			}
			opts = *o
		default:
			return nil, fmt.Errorf("RV32 emitter: unsupported TargetOptions type %T", req.TargetOptions)
		}
	}
	m := req.Machine
	text, err := EmitModuleWithOptions(m, opts)
	if err != nil {
		return nil, err
	}
	art := e.artifact(m, text)
	if err := art.Validate(); err != nil {
		return nil, fmt.Errorf("RV32 emitter artifact: %w", err)
	}
	return art, nil
}

func (e *Emitter) artifact(m *machine.Module, text string) *emit.Artifact {
	art := &emit.Artifact{
		Output:          emit.OutputAssembly,
		Target:          TargetName,
		AssemblyDialect: emit.DialectGAS,
		Text:            text,
	}

	hasData := false
	for _, g := range m.Globals {
		if g != nil && !g.External {
			hasData = true
			break
		}
	}
	if hasData {
		art.Sections = append(art.Sections, emit.Section{Name: ".data", Kind: emit.SectionData, Align: 4})
	}
	art.Sections = append(art.Sections, emit.Section{Name: ".text", Kind: emit.SectionText, Align: 4})

	needed := neededRuntimeHelpers(m)
	moduleDefined := map[string]bool{}
	for _, fn := range m.Functions {
		if fn != nil && !fn.External {
			moduleDefined[fn.Name] = true
		}
	}
	runtimeDefined := map[string]bool{}
	if needed["__goc_udivdi3"] || needed["__goc_uremdi3"] {
		if !moduleDefined["__goc_udivdi3"] {
			runtimeDefined["__goc_udivdi3"] = true
		}
		if !moduleDefined["__goc_uremdi3"] {
			runtimeDefined["__goc_uremdi3"] = true
		}
	}
	needSoftFloat := false
	for name := range needed {
		if isSoftFloatHelper(name) {
			needSoftFloat = true
			break
		}
	}
	if needSoftFloat && !moduleDefinesSoftFloatHelper(m) {
		for _, name := range assemblyGlobals(softFloatRuntimeAsm) {
			if !moduleDefined[name] {
				runtimeDefined[name] = true
			}
		}
	}
	// Runtime helpers are emitted after module functions in .text.
	runtimeNames := make([]string, 0, len(runtimeDefined))
	if needed["__goc_udivdi3"] || needed["__goc_uremdi3"] {
		for _, name := range []string{"__goc_udivdi3", "__goc_uremdi3"} {
			if runtimeDefined[name] {
				runtimeNames = append(runtimeNames, name)
			}
		}
	}
	if needSoftFloat && !moduleDefinesSoftFloatHelper(m) {
		for _, name := range assemblyGlobals(softFloatRuntimeAsm) {
			if name == "__goc_udivdi3" || name == "__goc_uremdi3" {
				continue
			}
			if runtimeDefined[name] {
				runtimeNames = append(runtimeNames, name)
			}
		}
	}

	for _, g := range m.Globals {
		if g == nil {
			continue
		}
		if g.External {
			art.Symbols = append(art.Symbols, emit.Symbol{
				Name: g.Name, Kind: emit.SymbolObject, Visibility: emit.VisibilityImport,
			})
			continue
		}
		vis := emit.VisibilityExternal
		if g.Internal {
			vis = emit.VisibilityInternal
		}
		art.Symbols = append(art.Symbols, emit.Symbol{
			Name: g.Name, Kind: emit.SymbolObject, Section: ".data",
			Size: g.Size, Align: g.Align, Visibility: vis,
		})
	}

	for _, fn := range m.Functions {
		if fn == nil {
			continue
		}
		if fn.External {
			if runtimeDefined[fn.Name] {
				continue
			}
			art.Symbols = append(art.Symbols, emit.Symbol{
				Name: fn.Name, Kind: emit.SymbolFunction, Visibility: emit.VisibilityImport,
			})
			continue
		}
		vis := emit.VisibilityExternal
		if fn.Internal {
			vis = emit.VisibilityInternal
		}
		art.Symbols = append(art.Symbols, emit.Symbol{
			Name: fn.Name, Kind: emit.SymbolFunction, Section: ".text",
			Visibility: vis, Entry: true,
		})
	}
	for _, name := range runtimeNames {
		art.Symbols = append(art.Symbols, emit.Symbol{
			Name: name, Kind: emit.SymbolFunction, Section: ".text",
			Visibility: emit.VisibilityExternal, Runtime: true,
		})
	}

	// Data relocations from global initializers.
	for _, g := range m.Globals {
		if g == nil || g.External {
			continue
		}
		for _, r := range g.Relocs {
			art.Relocations = append(art.Relocations, emit.Relocation{
				Section: ".data", Offset: r.Offset, Symbol: r.Symbol, Addend: r.Addend,
				Kind: "riscv_abs32", Width: 32,
			})
		}
	}

	// Code references, calls, and branch fixups from the post-RA MIR.
	for _, fn := range m.Functions {
		if fn == nil || fn.External {
			continue
		}
		for _, b := range fn.Blocks {
			if b == nil {
				continue
			}
			for _, in := range b.Instrs {
				if in == nil {
					continue
				}
				if in.Op == machine.OpCall {
					cs := emit.CallSite{Function: fn.Name, Section: ".text", Offset: -1}
					if in.Indirect {
						cs.Indirect = true
					} else {
						cs.Target = in.Callee
						cs.Runtime = runtimeDefined[in.Callee]
						art.Relocations = append(art.Relocations, emit.Relocation{
							Section: ".text", Function: fn.Name, Offset: -1,
							Symbol: in.Callee, Kind: "riscv_call", Width: 32, PCRelative: true,
						})
					}
					art.Calls = append(art.Calls, cs)
					continue
				}
				for _, op := range in.Args {
					if op.Kind == machine.OpndSym && op.Sym != "" {
						art.Relocations = append(art.Relocations, emit.Relocation{
							Section: ".text", Function: fn.Name, Offset: -1,
							Symbol: op.Sym, Addend: op.Offset,
							Kind: "riscv_asm_fixup", Width: 32, PCRelative: true,
						})
					}
				}
			}
		}
		art.Branches.Fixups = append(art.Branches.Fixups, branchFixups(fn)...)
	}
	art.Branches.Mode = emit.RelaxAssembler
	art.Branches.ShortBranches = false
	return art
}

func assemblyGlobals(asm string) []string {
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(asm, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, ".globl ") {
			continue
		}
		name := strings.TrimSpace(strings.TrimPrefix(line, ".globl "))
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	return out
}

func branchFixups(fn *machine.Function) []emit.BranchFixup {
	nextNonNil := func(idx int) int {
		for j := idx + 1; j < len(fn.Blocks); j++ {
			if fn.Blocks[j] != nil {
				return j
			}
		}
		return -1
	}
	target := func(idx int) string { return blockLabel(fn.Name, idx) }
	var out []emit.BranchFixup
	add := func(bi, to int, kind emit.BranchKind) {
		if to < 0 {
			return
		}
		out = append(out, emit.BranchFixup{
			Function: fn.Name, Section: ".text", Offset: -1,
			Target: target(to), Kind: kind,
		})
	}
	for bi, b := range fn.Blocks {
		if b == nil {
			continue
		}
		next := nextNonNil(bi)
		for _, in := range b.Instrs {
			if in == nil {
				continue
			}
			switch in.Op {
			case machine.OpBr:
				if in.Target != next {
					add(bi, in.Target, emit.BranchUnconditional)
				}
			case machine.OpCondBr:
				if in.True == in.False {
					if in.True != next {
						add(bi, in.True, emit.BranchUnconditional)
					}
					continue
				}
				switch {
				case in.True == next:
					add(bi, in.False, emit.BranchConditional)
				case in.False == next:
					add(bi, in.True, emit.BranchConditional)
				default:
					add(bi, in.True, emit.BranchConditional)
					add(bi, in.False, emit.BranchUnconditional)
				}
			case machine.OpSwitch:
				for _, c := range in.Cases {
					add(bi, c.Dest, emit.BranchConditional)
				}
				if in.Default >= 0 && in.Default != next {
					add(bi, in.Default, emit.BranchUnconditional)
				}
			}
		}
	}
	return out
}
