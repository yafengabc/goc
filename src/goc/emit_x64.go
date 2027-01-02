package compiler

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"goa"
	"goc/core"
	"goc/core/emit"
)

// X64EmitterOptions configures the x64 Core-IR -> goa emitter adapter.
// The adapter wraps the existing legacy x64 backend and goa assembler chain
// until the P2 MachineIR x64 emitter lands.
type X64EmitterOptions struct {
	// Relocatable forces relocatable output for assembly requests (object
	// requests always enable it).
	Relocatable bool
	OptLevel    int
	OptSet      bool
	NoPeephole  bool
	// InternalSyms/LibSyms override the symbol classification handed to goa
	// for object output. Nil means derive InternalSyms from the module and use
	// an empty library-symbol set.
	InternalSyms map[string]bool
	LibSyms      map[string]bool
}

// X64Emitter adapts the existing Core IR -> x64 Intel assembly -> goa pipeline
// to the shared emit.TargetEmitter contract. It consumes Core IR (Request.Core)
// because the x64 MachineIR emitter is a P2 deliverable; the RV32/amd64 MIR
// emitters use Request.Machine instead.
type X64Emitter struct {
	opts X64EmitterOptions
}

// NewX64Emitter returns an x64 goa emitter adapter.
func NewX64Emitter(opts X64EmitterOptions) *X64Emitter {
	return &X64Emitter{opts: opts}
}

func (e *X64Emitter) Target() string { return "x86_64-windows" }

func (e *X64Emitter) Capabilities() emit.Capabilities {
	return emit.Capabilities{
		Assembly:         true,
		Object:           true,
		AssemblyDialects: []emit.AssemblyDialect{emit.DialectIntel},
		ObjectFormats:    []emit.ObjectFormat{emit.ObjectCOFF},
		ConstantPool:     true,
	}
}

// Emit emits Intel-syntax assembly text or a COFF relocatable object from Core
// IR through the legacy core-x64 backend and goa. The Core module is mutated by
// the legacy backend's optimization pipeline exactly like EmitCoreX64.
func (e *X64Emitter) Emit(req emit.Request) (*emit.Artifact, error) {
	if err := emit.ValidateRequest(req); err != nil {
		return nil, err
	}
	if req.Core == nil || req.Machine != nil {
		return nil, fmt.Errorf("x86_64 goa emitter consumes Core IR only; MachineIR x64 emission is not implemented yet (P2)")
	}
	if req.Output == emit.OutputObject && req.Format != emit.ObjectFormatUnknown && req.Format != emit.ObjectCOFF {
		return nil, fmt.Errorf("x86_64-windows emitter supports COFF objects only (got %s)", req.Format)
	}
	opts := e.opts
	if req.TargetOptions != nil {
		switch o := req.TargetOptions.(type) {
		case X64EmitterOptions:
			opts = o
		case *X64EmitterOptions:
			if o == nil {
				return nil, fmt.Errorf("x86_64 emitter: nil X64EmitterOptions in request")
			}
			opts = *o
		default:
			return nil, fmt.Errorf("x86_64 emitter: unsupported TargetOptions type %T", req.TargetOptions)
		}
	}
	relocatable := opts.Relocatable || req.Output == emit.OutputObject
	coreOpts := CoreX64Options{
		Relocatable: relocatable,
		OptLevel:    opts.OptLevel,
		OptSet:      opts.OptSet,
		NoPeephole:  opts.NoPeephole,
	}
	asm, err := EmitCoreX64WithOptions(req.Core, coreOpts)
	if err != nil {
		return nil, err
	}
	art := &emit.Artifact{
		Output:          emit.OutputAssembly,
		Target:          e.Target(),
		AssemblyDialect: emit.DialectIntel,
		Text:            asm,
	}
	if req.Output == emit.OutputObject {
		internal := opts.InternalSyms
		if internal == nil {
			internal = CoreX64InternalSymbols(req.Core)
		}
		bytes, err := assembleX64ObjectBytes(asm, internal, opts.LibSyms)
		if err != nil {
			return nil, err
		}
		art.Output = emit.OutputObject
		art.ObjectFormat = emit.ObjectCOFF
		art.Object = bytes
	}
	e.populateMetadata(art, req.Core, asm, relocatable)
	if err := art.Validate(); err != nil {
		return nil, fmt.Errorf("x86_64 emitter artifact: %w", err)
	}
	return art, nil
}

func assembleX64ObjectBytes(asm string, internal, libs map[string]bool) ([]byte, error) {
	dir, err := os.MkdirTemp("", "goc-x64-emit-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	// Fixed basename keeps object headers deterministic across runs.
	out := filepath.Join(dir, "module.o")
	if _, err := goa.AssembleObject(asm, out, false, goa.AssembleOpts{
		InternalSyms: internal,
		LibSyms:      libs,
	}); err != nil {
		return nil, fmt.Errorf("goa (core x64 object): %w", err)
	}
	data, err := os.ReadFile(out)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func x64GlobalSection(gl *core.Global) string {
	if gl == nil || gl.Type == nil {
		return ".data"
	}
	switch gl.Type.Kind {
	case core.ArrayKind:
		if len(gl.InitBytes) > 0 {
			return ".data"
		}
		if len(gl.InitElems) == 0 {
			return ".bss"
		}
		return ".data"
	case core.StructKind:
		if len(gl.InitBytes) > 0 {
			return ".data"
		}
		return ".bss"
	default:
		return ".data"
	}
}

type x64AsmSymbolUse struct {
	target string
	kind   string
	width  int
	pcRel  bool
}

func splitAsmLine(line string) string {
	line = strings.TrimSpace(line)
	if i := strings.IndexByte(line, ';'); i >= 0 {
		line = strings.TrimSpace(line[:i])
	}
	return line
}

// populateMetadata extracts the contract metadata from the emitted assembly
// text and the post-pass Core module. The legacy x64 emitter is textual, so
// instruction offsets are intentionally reported as -1 (assembler-determined).
func (e *X64Emitter) populateMetadata(art *emit.Artifact, m *core.Module, asm string, relocatable bool) {
	sections := map[string]bool{}
	addSection := func(name string) {
		if name == "" || sections[name] {
			return
		}
		sections[name] = true
		kind := emit.SectionText
		switch name {
		case ".rdata", ".rodata":
			kind = emit.SectionReadOnlyData
		case ".data":
			kind = emit.SectionData
		case ".bss":
			kind = emit.SectionBSS
		}
		art.Sections = append(art.Sections, emit.Section{Name: name, Kind: kind})
	}
	addSection(".text")

	symbols := map[string]emit.Symbol{}
	addSymbol := func(sym emit.Symbol) {
		if sym.Name == "" {
			return
		}
		if _, exists := symbols[sym.Name]; exists {
			return
		}
		symbols[sym.Name] = sym
		art.Symbols = append(art.Symbols, sym)
	}

	entryActive := !relocatable
	for _, fn := range m.Functions {
		if fn != nil && !fn.External && fn.Name == "main" {
			entryActive = true
		}
	}
	if entryActive {
		addSymbol(emit.Symbol{
			Name: "_start", Kind: emit.SymbolFunction, Section: ".text",
			Visibility: emit.VisibilityExternal, Entry: true,
		})
		art.EntrySymbol = "_start"
	}

	extGlobals := map[string]bool{}
	for _, g := range m.Globals {
		if g == nil {
			continue
		}
		if g.External {
			label := asmIdent(g.Name)
			extGlobals[label] = true
			addSymbol(emit.Symbol{Name: label, Kind: emit.SymbolObject, Visibility: emit.VisibilityImport})
			continue
		}
		label := "G_" + asmIdent(g.Name)
		sec := x64GlobalSection(g)
		vis := emit.VisibilityExternal
		if g.Internal {
			vis = emit.VisibilityInternal
		}
		var size, align int64
		if g.Type != nil {
			if sz, err := m.Target.SizeOf(g.Type); err == nil {
				size = sz
			}
			if al, err := m.Target.AlignOf(g.Type); err == nil {
				align = int64(al)
			}
			if g.Type.Kind != core.ArrayKind && g.Type.Kind != core.StructKind {
				// Legacy x64 stores scalar/pointer globals in 8-byte dq slots.
				size = 8
				align = 8
			}
		}
		addSymbol(emit.Symbol{
			Name: label, Kind: emit.SymbolObject, Section: sec,
			Size: size, Align: align, Visibility: vis,
		})
		if !g.Internal {
			alias := asmIdent(g.Name)
			if alias != "" && alias != label {
				addSymbol(emit.Symbol{
					Name: alias, Kind: emit.SymbolObject, Section: sec,
					Size: size, Align: align, Visibility: emit.VisibilityExternal, AliasOf: label,
				})
			}
		}
	}

	for _, fn := range m.Functions {
		if fn == nil {
			continue
		}
		label := asmIdent(fn.Name)
		if fn.External {
			addSymbol(emit.Symbol{Name: label, Kind: emit.SymbolFunction, Visibility: emit.VisibilityImport})
			continue
		}
		vis := emit.VisibilityExternal
		if fn.Internal {
			vis = emit.VisibilityInternal
		}
		addSymbol(emit.Symbol{
			Name: label, Kind: emit.SymbolFunction, Section: ".text",
			Visibility: vis, Entry: true,
		})
	}

	// Parse the textual assembly for sections, imports, calls/fixups, data
	// pointer relocations, constant pools, and branch relaxation metadata.
	type constEntry struct {
		label string
		bytes []byte
	}
	var consts []constEntry
	constIndex := map[string]int{}
	section := ""
	curFn := ""
	var pendingConst = -1
	for _, raw := range strings.Split(asm, "\n") {
		line := splitAsmLine(raw)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "section ") {
			section = strings.TrimSpace(strings.TrimPrefix(line, "section "))
			addSection(section)
			curFn = ""
			pendingConst = -1
			continue
		}
		if strings.HasPrefix(line, "extern ") {
			rest := strings.TrimSpace(strings.TrimPrefix(line, "extern "))
			name := strings.TrimSpace(strings.SplitN(rest, ",", 2)[0])
			if name != "" {
				if extGlobals[name] {
					addSymbol(emit.Symbol{Name: name, Kind: emit.SymbolObject, Visibility: emit.VisibilityImport})
				} else {
					addSymbol(emit.Symbol{Name: name, Kind: emit.SymbolFunction, Visibility: emit.VisibilityImport})
				}
			}
			continue
		}
		if section == ".rdata" {
			if strings.HasSuffix(line, ":") && !strings.ContainsAny(line, " \t") {
				label := strings.TrimSuffix(line, ":")
				if _, ok := constIndex[label]; !ok {
					constIndex[label] = len(consts)
					consts = append(consts, constEntry{label: label})
					pendingConst = len(consts) - 1
				} else {
					pendingConst = constIndex[label]
				}
				continue
			}
			if pendingConst >= 0 && strings.HasPrefix(line, "db ") {
				for _, part := range strings.Split(strings.TrimSpace(strings.TrimPrefix(line, "db ")), ",") {
					var b int
					if _, err := fmt.Sscanf(strings.TrimSpace(part), "%d", &b); err == nil {
						consts[pendingConst].bytes = append(consts[pendingConst].bytes, byte(b))
					}
				}
				continue
			}
		}
		if strings.HasSuffix(line, ":") && !strings.ContainsAny(line, " \t") {
			label := strings.TrimSuffix(line, ":")
			if section == ".text" && !strings.HasPrefix(label, ".") {
				curFn = label
			}
			continue
		}
		if label, dir, rest, ok := parseX64DataLine(line); ok {
			switch dir {
			case "dq":
				if rest != "" && !(rest[0] >= '0' && rest[0] <= '9') && rest[0] != '-' && rest[0] != '+' {
					sym, addend := parseSymbolAddend(rest)
					if sym != "" {
						art.Relocations = append(art.Relocations, emit.Relocation{
							Section: section, Offset: -1, Symbol: sym, Addend: addend,
							Kind: "x64_abs64", Width: 64,
						})
					}
				}
			case "db":
				if section == ".rdata" {
					if label == "" {
						label = ""
						if pendingConst >= 0 {
							label = consts[pendingConst].label
						}
					}
					if label != "" {
						if _, exists := constIndex[label]; !exists {
							constIndex[label] = len(consts)
							consts = append(consts, constEntry{label: label})
						}
						idx := constIndex[label]
						for _, part := range strings.Split(rest, ",") {
							var b int
							if _, err := fmt.Sscanf(strings.TrimSpace(part), "%d", &b); err == nil {
								consts[idx].bytes = append(consts[idx].bytes, byte(b))
							}
						}
					}
				}
			}
			continue
		}
		if section != ".text" {
			continue
		}
		if strings.HasPrefix(line, "call ") {
			op := strings.TrimSpace(strings.TrimPrefix(line, "call "))
			if isAsmSymbolName(op) && !isX64RegisterName(op) {
				art.Calls = append(art.Calls, emit.CallSite{
					Function: curFn, Target: op, Section: ".text", Offset: -1,
				})
				art.Relocations = append(art.Relocations, emit.Relocation{
					Section: ".text", Function: curFn, Offset: -1, Symbol: op,
					Kind: "x64_rel32", Width: 32, PCRelative: true,
				})
			} else if op != "" {
				// Indirect call through a register or memory operand: record the
				// site but no symbolic relocation (the legacy emitter selects the
				// address in a register or RIP-relative slot already).
				art.Calls = append(art.Calls, emit.CallSite{
					Function: curFn, Indirect: true, Section: ".text", Offset: -1,
				})
			}
			continue
		}
		if br, target, ok := parseX64Branch(line); ok {
			art.Branches.Fixups = append(art.Branches.Fixups, emit.BranchFixup{
				Function: curFn, Section: ".text", Offset: -1, Target: target, Kind: br,
			})
			continue
		}
	}
	for _, c := range consts {
		art.Constants = append(art.Constants, emit.Constant{
			Label: c.label, Section: ".rdata", Align: 1, Bytes: append([]byte(nil), c.bytes...),
		})
	}
	art.Branches.Mode = emit.RelaxAssembler
	art.Branches.ShortBranches = true
}

// parseX64DataLine recognizes goa data syntax in both `label dq value` and
// `label: dq value` (or directive-first) forms.
func parseX64DataLine(line string) (label, dir, rest string, ok bool) {
	fields := strings.Fields(line)
	if len(fields) == 0 {
		return "", "", "", false
	}
	if fields[0] == "dq" || fields[0] == "db" {
		return "", fields[0], strings.TrimSpace(strings.TrimPrefix(line, fields[0])), true
	}
	if len(fields) >= 2 && (fields[1] == "dq" || fields[1] == "db") {
		lbl := strings.TrimSuffix(fields[0], ":")
		idx := strings.Index(line, fields[1])
		rest := ""
		if idx >= 0 {
			rest = strings.TrimSpace(line[idx+len(fields[1]):])
		}
		return lbl, fields[1], rest, true
	}
	return "", "", "", false
}

func parseSymbolAddend(s string) (string, int64) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", 0
	}
	// Split a trailing +/- numeric addend.
	for i := len(s) - 1; i > 0; i-- {
		if s[i] == '+' || s[i] == '-' {
			if add, err := strconv.ParseInt(s[i:], 10, 64); err == nil {
				return strings.TrimSpace(s[:i]), add
			}
			break
		}
	}
	return s, 0
}

func isX64RegisterName(s string) bool {
	if s == "" {
		return false
	}
	switch s {
	case "rax", "rbx", "rcx", "rdx", "rsi", "rdi", "rbp", "rsp",
		"eax", "ebx", "ecx", "edx", "esi", "edi", "ebp", "esp",
		"ax", "bx", "cx", "dx", "al", "bl", "cl", "dl":
		return true
	}
	if len(s) >= 2 && s[0] == 'r' {
		if _, err := strconv.Atoi(s[1:]); err == nil {
			return true
		}
	}
	if strings.HasPrefix(s, "xmm") || strings.HasPrefix(s, "ymm") {
		if _, err := strconv.Atoi(s[3:]); err == nil {
			return true
		}
	}
	return false
}

func isAsmSymbolName(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || c == '.' {
			continue
		}
		if i > 0 && c >= '0' && c <= '9' {
			continue
		}
		return false
	}
	return true
}

func parseX64Branch(line string) (emit.BranchKind, string, bool) {
	fields := strings.Fields(line)
	if len(fields) < 2 {
		return 0, "", false
	}
	mn := strings.ToLower(fields[0])
	if mn == "jmp" {
		if !isAsmSymbolName(fields[1]) {
			return emit.BranchIndirect, "", false
		}
		return emit.BranchUnconditional, fields[1], true
	}
	if len(mn) < 2 || mn[0] != 'j' {
		return 0, "", false
	}
	switch mn[1:] {
	case "z", "nz", "e", "ne", "l", "le", "g", "ge", "b", "be", "a", "ae",
		"s", "ns", "o", "no", "p", "np", "c", "nc", "nae", "nbe":
		if isAsmSymbolName(fields[1]) {
			return emit.BranchConditional, fields[1], true
		}
	}
	return 0, "", false
}
