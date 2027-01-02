// Package emit defines the target-independent output contract between
// MachineIR emitters and downstream assemblers, object writers, linkers, and
// test harnesses.
//
// The contract deliberately keeps two output boundaries explicit:
//
//   - OutputAssembly: the emitter produces assembly text in a named dialect.
//     Symbol/relocation/branch metadata describes the intended bindings, but
//     final byte offsets, branch relaxation, and instruction encoding belong to
//     the external assembler (for example GNU as for RV32).
//   - OutputObject: the emitter (or its internal assembler adapter) produces a
//     relocatable object image plus section, symbol, relocation, and constant
//     pool metadata. Linking and executable layout remain outside the emitter.
//
// Targets implement TargetEmitter and advertise what they support through
// Capabilities. Unsupported combinations must return an explicit diagnostic
// instead of silently falling back to a different output kind.
package emit

import (
	"fmt"
	"strings"

	"goc/core"
	"goc/core/machine"
)

// OutputKind is the boundary between textual assembly and relocatable objects.
type OutputKind uint8

const (
	OutputAssembly OutputKind = iota
	OutputObject
)

func (k OutputKind) String() string {
	switch k {
	case OutputAssembly:
		return "assembly"
	case OutputObject:
		return "object"
	}
	return fmt.Sprintf("output%d", k)
}

// AssemblyDialect identifies the assembly syntax produced by an emitter.
type AssemblyDialect uint8

const (
	// DialectGAS is GNU assembler syntax (used by the RV32 GNU as adapter).
	DialectGAS AssemblyDialect = iota
	// DialectIntel is Intel/NASM syntax (used by goa's own syntax and the
	// legacy x64 adapter).
	DialectIntel
	// DialectATT is x86 GAS AT&T syntax compatible with gcc/clang -S output.
	DialectATT
)

func (d AssemblyDialect) String() string {
	switch d {
	case DialectGAS:
		return "gas"
	case DialectIntel:
		return "intel"
	case DialectATT:
		return "att"
	}
	return fmt.Sprintf("dialect%d", d)
}

// ObjectFormat identifies the container format of an OutputObject artifact.
type ObjectFormat uint8

const (
	ObjectFormatUnknown ObjectFormat = iota
	ObjectCOFF
	ObjectELF32
	ObjectELF64
)

func (f ObjectFormat) String() string {
	switch f {
	case ObjectFormatUnknown:
		return "unknown"
	case ObjectCOFF:
		return "coff"
	case ObjectELF32:
		return "elf32"
	case ObjectELF64:
		return "elf64"
	}
	return fmt.Sprintf("format%d", f)
}

// Visibility describes the linkage visibility of a symbol in the output.
type Visibility uint8

const (
	// VisibilityExternal is a global symbol visible to other objects.
	VisibilityExternal Visibility = iota
	// VisibilityInternal is a file-local/static symbol (not exported).
	VisibilityInternal
	// VisibilityWeak is an overridable definition.
	VisibilityWeak
	// VisibilityImport is an undefined external symbol resolved by the linker.
	VisibilityImport
)

func (v Visibility) String() string {
	switch v {
	case VisibilityExternal:
		return "external"
	case VisibilityInternal:
		return "internal"
	case VisibilityWeak:
		return "weak"
	case VisibilityImport:
		return "import"
	}
	return fmt.Sprintf("visibility%d", v)
}

// SectionKind classifies an emitted section.
type SectionKind uint8

const (
	SectionText SectionKind = iota
	SectionReadOnlyData
	SectionData
	SectionBSS
)

func (k SectionKind) String() string {
	switch k {
	case SectionText:
		return "text"
	case SectionReadOnlyData:
		return "rodata"
	case SectionData:
		return "data"
	case SectionBSS:
		return "bss"
	}
	return fmt.Sprintf("section%d", k)
}

// Section is one output section. Size is 0 when the final size is decided by
// an external assembler (assembly text output); object writers should fill it.
type Section struct {
	Name  string
	Kind  SectionKind
	Align int64
	Size  int64
}

// SymbolKind classifies a symbol table entry.
type SymbolKind uint8

const (
	SymbolFunction SymbolKind = iota
	SymbolObject
	SymbolConstant
)

func (k SymbolKind) String() string {
	switch k {
	case SymbolFunction:
		return "function"
	case SymbolObject:
		return "object"
	case SymbolConstant:
		return "constant"
	}
	return fmt.Sprintf("symbol%d", k)
}

// Symbol is one defined or imported symbol. Offset is relative to Section.
// Entry marks a callable function entry label. Runtime marks a helper emitted
// by the target's runtime/soft-float support rather than user code. AliasOf,
// when non-empty, records that this symbol is an alias for another symbol.
type Symbol struct {
	Name       string
	Kind       SymbolKind
	Section    string
	Offset     int64
	Size       int64
	Align      int64
	Visibility Visibility
	Entry      bool
	Runtime    bool
	AliasOf    string
}

// Relocation is one link-time or assembler-time symbol reference. Offset is
// the byte offset within Section, or -1 when an external assembler decides the
// exact instruction/field offset from the textual assembly. Kind is a
// target-specific relocation/fixup name (for example "riscv_abs32",
// "riscv_call", "x64_abs64", "x64_rel32").
type Relocation struct {
	Section    string
	Function   string
	Offset     int64
	Symbol     string
	Addend     int64
	Kind       string
	Width      int
	PCRelative bool
}

// Constant is one entry in a target constant pool (for example an x64
// .rdata f64/f32/vector literal). Assembly text adapters may leave Bytes nil
// and describe the pool symbolically; object adapters should fill Bytes.
type Constant struct {
	Label   string
	Section string
	Align   int64
	Bytes   []byte
}

// CallSite is one call emitted or intended by the emitter. Target is the
// callee symbol for direct calls and empty for indirect calls. Offset is -1
// when the final instruction offset is assigned by an assembler.
type CallSite struct {
	Function string
	Target   string
	Indirect bool
	Runtime  bool
	Section  string
	Offset   int64
}

// BranchKind classifies a branch fixup.
type BranchKind uint8

const (
	BranchUnconditional BranchKind = iota
	BranchConditional
	BranchIndirect
)

func (k BranchKind) String() string {
	switch k {
	case BranchUnconditional:
		return "unconditional"
	case BranchConditional:
		return "conditional"
	case BranchIndirect:
		return "indirect"
	}
	return fmt.Sprintf("branch%d", k)
}

// BranchFixup is one control-flow reference whose final displacement is
// resolved during relaxation/encoding. Offset is -1 for assembly text output
// where the assembler computes the displacement.
type BranchFixup struct {
	Function string
	Section  string
	Offset   int64
	Target   string
	Kind     BranchKind
}

// BranchRelaxationMode identifies who resolves branch displacements and
// short/long branch choices.
type BranchRelaxationMode uint8

const (
	// RelaxNone means displacements are already final; no relaxation is needed.
	RelaxNone BranchRelaxationMode = iota
	// RelaxEmitter means the emitter itself expands long branches before output.
	RelaxEmitter
	// RelaxAssembler means an assembler/linker (external or goa) relaxes and
	// encodes branches and pseudoinstructions from labels/fixups.
	RelaxAssembler
)

func (m BranchRelaxationMode) String() string {
	switch m {
	case RelaxNone:
		return "none"
	case RelaxEmitter:
		return "emitter"
	case RelaxAssembler:
		return "assembler"
	}
	return fmt.Sprintf("relax%d", m)
}

// BranchRelaxation describes the branch displacement/relaxation policy and the
// branch fixups observed by the emitter. ShortBranches is true when the
// assembler starts with short encodings and relaxes to longer forms (x64 rel8
// to rel32); RV32 GNU as handles branch relocations from full-width branches,
// so it is false there.
type BranchRelaxation struct {
	Mode          BranchRelaxationMode
	ShortBranches bool
	Fixups        []BranchFixup
}

// Artifact is the complete result of one emission. For OutputAssembly, Text
// carries the assembly text and Object is nil. For OutputObject, Object holds
// the relocatable object bytes and ObjectFormat identifies the container;
// Text may optionally retain the assembly source used to build the object.
type Artifact struct {
	Output          OutputKind
	Target          string
	AssemblyDialect AssemblyDialect
	ObjectFormat    ObjectFormat
	Text            string
	Object          []byte
	EntrySymbol     string
	Sections        []Section
	Symbols         []Symbol
	Relocations     []Relocation
	Constants       []Constant
	Calls           []CallSite
	Branches        BranchRelaxation
}

// Request selects an emitter output boundary and provides the input IR.
// Exactly one of Machine (MachineIR, used by RV32 and future x64 MIR emitters)
// or Core (typed Core IR, used by the legacy x64 goa adapter until P2 parity)
// must be set. Verify applies to MachineIR input; adapters that consume Core
// IR perform Core verification themselves.
type Request struct {
	Output        OutputKind
	Format        ObjectFormat
	Machine       *machine.Module
	Core          *core.Module
	Verify        machine.VerifyLevel
	TargetOptions any
}

// Capabilities advertises the output kinds and features an emitter implements.
// SourceLocations, UnwindMetadata, and Disassembler are reserved extension
// points for P1.5.7/P2 and are false until implemented by a target.
type Capabilities struct {
	Assembly         bool
	Object           bool
	AssemblyDialects []AssemblyDialect
	ObjectFormats    []ObjectFormat
	ConstantPool     bool
	RuntimeHelpers   bool
	SourceLocations  bool
	UnwindMetadata   bool
	Disassembler     bool
}

// Supports reports whether the capability set covers the requested output and
// optional object format.
func (c Capabilities) Supports(out OutputKind, format ObjectFormat) error {
	switch out {
	case OutputAssembly:
		if !c.Assembly {
			return fmt.Errorf("assembly output is not supported")
		}
		if format != ObjectFormatUnknown {
			return fmt.Errorf("assembly output does not take an object format (%s)", format)
		}
		return nil
	case OutputObject:
		if !c.Object {
			return fmt.Errorf("object output is not supported")
		}
		if len(c.ObjectFormats) == 0 {
			return fmt.Errorf("object output has no declared formats")
		}
		if format == ObjectFormatUnknown {
			return nil
		}
		for _, f := range c.ObjectFormats {
			if f == format {
				return nil
			}
		}
		return fmt.Errorf("object format %s is not supported (want one of %v)", format, c.ObjectFormats)
	}
	return fmt.Errorf("unknown output kind %d", out)
}

func (c Capabilities) dialectSupported(d AssemblyDialect) bool {
	if len(c.AssemblyDialects) == 0 {
		return d == DialectGAS
	}
	for _, x := range c.AssemblyDialects {
		if x == d {
			return true
		}
	}
	return false
}

// TargetEmitter is the unified target emission interface. Implementations
// adapt an existing target emission pipeline (RV32 GNU asm, x64 goa) to the
// shared output contract without duplicating ABI/frame metadata.
type TargetEmitter interface {
	Target() string
	Capabilities() Capabilities
	Emit(req Request) (*Artifact, error)
}

// ValidateRequest checks the common request preconditions shared by all
// adapters. Target-specific requests/options may add further checks.
func ValidateRequest(req Request) error {
	if req.Output != OutputAssembly && req.Output != OutputObject {
		return fmt.Errorf("invalid output kind %d", req.Output)
	}
	hasCore := req.Core != nil
	hasMIR := req.Machine != nil
	if hasCore == hasMIR {
		return fmt.Errorf("emit request must provide exactly one input (machine or core module)")
	}
	if hasMIR && req.Core != nil {
		return fmt.Errorf("emit request cannot mix machine and core modules")
	}
	if req.Output == OutputAssembly && req.Format != ObjectFormatUnknown {
		return fmt.Errorf("assembly output does not accept object format %s", req.Format)
	}
	if req.TargetOptions != nil {
		// Adapters type-check their target options; the shared contract only
		// reserves the field.
	}
	return nil
}

// Run validates the request against the emitter capabilities, invokes Emit,
// and validates the returned artifact and its declared target/output shape.
func Run(e TargetEmitter, req Request) (*Artifact, error) {
	if e == nil {
		return nil, fmt.Errorf("nil target emitter")
	}
	if err := ValidateRequest(req); err != nil {
		return nil, err
	}
	caps := e.Capabilities()
	if err := caps.Supports(req.Output, req.Format); err != nil {
		return nil, fmt.Errorf("%s emitter: %w", e.Target(), err)
	}
	art, err := e.Emit(req)
	if err != nil {
		return nil, err
	}
	if art == nil {
		return nil, fmt.Errorf("%s emitter returned a nil artifact", e.Target())
	}
	if art.Target != e.Target() {
		return nil, fmt.Errorf("%s emitter returned artifact target %q", e.Target(), art.Target)
	}
	if art.Output != req.Output {
		return nil, fmt.Errorf("%s emitter returned %s artifact for %s request", e.Target(), art.Output, req.Output)
	}
	if req.Output == OutputObject && req.Format != ObjectFormatUnknown && art.ObjectFormat != req.Format {
		return nil, fmt.Errorf("%s emitter returned object format %s for %s request", e.Target(), art.ObjectFormat, req.Format)
	}
	if req.Output == OutputAssembly && !caps.dialectSupported(art.AssemblyDialect) {
		return nil, fmt.Errorf("%s emitter returned undeclared assembly dialect %s", e.Target(), art.AssemblyDialect)
	}
	if err := art.Validate(); err != nil {
		return nil, fmt.Errorf("%s emitter artifact: %w", e.Target(), err)
	}
	return art, nil
}

// Validate checks the structural invariants of an artifact. It is deliberately
// independent of any target ISA so new emitters can reuse it.
func (a *Artifact) Validate() error {
	if a == nil {
		return fmt.Errorf("nil artifact")
	}
	if a.Target == "" {
		return fmt.Errorf("artifact has no target")
	}
	switch a.Output {
	case OutputAssembly:
		if a.Text == "" {
			return fmt.Errorf("assembly artifact has empty text")
		}
		if len(a.Object) != 0 {
			return fmt.Errorf("assembly artifact must not carry object bytes")
		}
		if a.AssemblyDialect > DialectATT {
			return fmt.Errorf("assembly artifact has invalid dialect %d", a.AssemblyDialect)
		}
		if a.ObjectFormat != ObjectFormatUnknown {
			return fmt.Errorf("assembly artifact must not declare an object format (%s)", a.ObjectFormat)
		}
	case OutputObject:
		if len(a.Object) == 0 {
			return fmt.Errorf("object artifact has no object bytes")
		}
		if a.ObjectFormat == ObjectFormatUnknown {
			return fmt.Errorf("object artifact has unknown object format")
		}
		if a.ObjectFormat > ObjectELF64 {
			return fmt.Errorf("object artifact has invalid object format %d", a.ObjectFormat)
		}
		if a.AssemblyDialect > DialectATT {
			return fmt.Errorf("object artifact has invalid assembly dialect %d", a.AssemblyDialect)
		}
	default:
		return fmt.Errorf("invalid artifact output kind %d", a.Output)
	}

	sections := map[string]Section{}
	for _, s := range a.Sections {
		if s.Name == "" {
			return fmt.Errorf("section with empty name")
		}
		if _, dup := sections[s.Name]; dup {
			return fmt.Errorf("duplicate section %q", s.Name)
		}
		if s.Align < 0 || s.Size < 0 {
			return fmt.Errorf("section %q has negative align/size", s.Name)
		}
		sections[s.Name] = s
	}
	sectionExists := func(name string) bool {
		_, ok := sections[name]
		return ok
	}

	symbols := map[string]Symbol{}
	for _, sym := range a.Symbols {
		if sym.Name == "" {
			return fmt.Errorf("symbol with empty name")
		}
		if _, dup := symbols[sym.Name]; dup {
			return fmt.Errorf("duplicate symbol %q", sym.Name)
		}
		if sym.Kind > SymbolConstant {
			return fmt.Errorf("symbol %q has invalid kind %d", sym.Name, sym.Kind)
		}
		if sym.Visibility > VisibilityImport {
			return fmt.Errorf("symbol %q has invalid visibility %d", sym.Name, sym.Visibility)
		}
		if sym.Offset < 0 || sym.Size < 0 || sym.Align < 0 {
			return fmt.Errorf("symbol %q has negative offset/size/align", sym.Name)
		}
		if sym.Section != "" && !sectionExists(sym.Section) {
			return fmt.Errorf("symbol %q references unknown section %q", sym.Name, sym.Section)
		}
		symbols[sym.Name] = sym
	}
	for _, sym := range a.Symbols {
		if sym.AliasOf != "" {
			if _, ok := symbols[sym.AliasOf]; !ok {
				return fmt.Errorf("symbol %q aliases unknown symbol %q", sym.Name, sym.AliasOf)
			}
		}
	}

	for _, rel := range a.Relocations {
		if rel.Symbol == "" {
			return fmt.Errorf("relocation with empty symbol")
		}
		if rel.Kind == "" {
			return fmt.Errorf("relocation for %q has empty kind", rel.Symbol)
		}
		if rel.Section != "" && !sectionExists(rel.Section) {
			return fmt.Errorf("relocation for %q references unknown section %q", rel.Symbol, rel.Section)
		}
		if rel.Offset < -1 {
			return fmt.Errorf("relocation for %q has invalid offset %d", rel.Symbol, rel.Offset)
		}
		if rel.Width < 0 {
			return fmt.Errorf("relocation for %q has negative width", rel.Symbol)
		}
		if rel.Offset >= 0 && rel.Section != "" {
			sec := sections[rel.Section]
			if sec.Size > 0 && rel.Width > 0 {
				if end := rel.Offset + int64((rel.Width+7)/8); end > sec.Size {
					return fmt.Errorf("relocation for %q at %s+%d exceeds section size %d", rel.Symbol, rel.Section, rel.Offset, sec.Size)
				}
			}
		}
	}

	constants := map[string]bool{}
	for _, c := range a.Constants {
		if c.Label == "" {
			return fmt.Errorf("constant pool entry with empty label")
		}
		if constants[c.Label] {
			return fmt.Errorf("duplicate constant pool label %q", c.Label)
		}
		constants[c.Label] = true
		if c.Section != "" && !sectionExists(c.Section) {
			return fmt.Errorf("constant %q references unknown section %q", c.Label, c.Section)
		}
		if c.Align < 0 {
			return fmt.Errorf("constant %q has negative alignment", c.Label)
		}
	}

	for _, call := range a.Calls {
		if call.Function == "" {
			return fmt.Errorf("call site with empty function")
		}
		if !call.Indirect && call.Target == "" {
			return fmt.Errorf("direct call in %s has empty target", call.Function)
		}
		if call.Section != "" && !sectionExists(call.Section) {
			return fmt.Errorf("call in %s references unknown section %q", call.Function, call.Section)
		}
		if call.Offset < -1 {
			return fmt.Errorf("call in %s has invalid offset %d", call.Function, call.Offset)
		}
	}

	switch a.Branches.Mode {
	case RelaxNone, RelaxEmitter, RelaxAssembler:
	default:
		return fmt.Errorf("invalid branch relaxation mode %d", a.Branches.Mode)
	}
	for _, br := range a.Branches.Fixups {
		if br.Target == "" {
			return fmt.Errorf("branch fixup in %s has empty target", br.Function)
		}
		if br.Kind > BranchIndirect {
			return fmt.Errorf("branch fixup in %s has invalid kind %d", br.Function, br.Kind)
		}
		if br.Section != "" && !sectionExists(br.Section) {
			return fmt.Errorf("branch fixup in %s references unknown section %q", br.Function, br.Section)
		}
		if br.Offset < -1 {
			return fmt.Errorf("branch fixup in %s has invalid offset %d", br.Function, br.Offset)
		}
	}

	if a.EntrySymbol != "" {
		sym, ok := symbols[a.EntrySymbol]
		if !ok {
			return fmt.Errorf("entry symbol %q is not in the symbol table", a.EntrySymbol)
		}
		if sym.Kind != SymbolFunction {
			return fmt.Errorf("entry symbol %q is not a function", a.EntrySymbol)
		}
		if sym.Visibility == VisibilityImport {
			return fmt.Errorf("entry symbol %q is imported", a.EntrySymbol)
		}
	}
	return nil
}

// FormatSymbols returns symbols grouped by section for diagnostics and tests.
func (a *Artifact) FormatSymbols() string {
	var b strings.Builder
	for _, sym := range a.Symbols {
		fmt.Fprintf(&b, "%s %s %s:%d %s\n", sym.Kind, sym.Visibility, sym.Section, sym.Offset, sym.Name)
	}
	return b.String()
}
