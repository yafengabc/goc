package emit

import (
	"strings"
	"testing"

	"goc/core"
	"goc/core/machine"
)

func validAssemblyArtifact() *Artifact {
	return &Artifact{
		Output:          OutputAssembly,
		Target:          "test32",
		AssemblyDialect: DialectGAS,
		Text:            ".text\nmain:\n  ret\n",
		EntrySymbol:     "main",
		Sections: []Section{
			{Name: ".data", Kind: SectionData, Align: 4},
			{Name: ".text", Kind: SectionText, Align: 4},
		},
		Symbols: []Symbol{
			{Name: "main", Kind: SymbolFunction, Section: ".text", Visibility: VisibilityExternal, Entry: true},
			{Name: "alias_main", Kind: SymbolFunction, Section: ".text", Visibility: VisibilityExternal, AliasOf: "main"},
			{Name: "g", Kind: SymbolObject, Section: ".data", Size: 4, Align: 4, Visibility: VisibilityExternal},
			{Name: "puts", Kind: SymbolFunction, Visibility: VisibilityImport},
		},
		Relocations: []Relocation{
			{Section: ".data", Offset: 0, Symbol: "g", Kind: "abs32", Width: 32},
			{Section: ".text", Function: "main", Offset: -1, Symbol: "puts", Kind: "call", Width: 32, PCRelative: true},
		},
		Constants: []Constant{
			{Label: ".LC0", Section: ".data", Align: 4, Bytes: []byte{1, 2, 3, 4}},
		},
		Calls: []CallSite{
			{Function: "main", Target: "puts", Section: ".text", Offset: -1},
			{Function: "main", Indirect: true, Section: ".text", Offset: -1},
		},
		Branches: BranchRelaxation{
			Mode: RelaxAssembler,
			Fixups: []BranchFixup{
				{Function: "main", Section: ".text", Offset: -1, Target: ".Lmain_b1", Kind: BranchConditional},
			},
		},
	}
}

func TestArtifactValidate(t *testing.T) {
	if err := validAssemblyArtifact().Validate(); err != nil {
		t.Fatalf("valid assembly artifact rejected: %v", err)
	}
	obj := &Artifact{
		Output:       OutputObject,
		Target:       "test64",
		ObjectFormat: ObjectCOFF,
		Object:       []byte{1, 2, 3},
		Sections:     []Section{{Name: ".text", Kind: SectionText, Size: 16}},
		Symbols:      []Symbol{{Name: "f", Kind: SymbolFunction, Section: ".text", Visibility: VisibilityInternal, Entry: true}},
		Relocations:  []Relocation{{Section: ".text", Offset: 0, Symbol: "puts", Kind: "rel32", Width: 32, PCRelative: true}},
		Branches:     BranchRelaxation{Mode: RelaxAssembler, ShortBranches: true},
	}
	if err := obj.Validate(); err != nil {
		t.Fatalf("valid object artifact rejected: %v", err)
	}

	mutate := []struct {
		name string
		edit func(*Artifact)
		want string
	}{
		{"nil target", func(a *Artifact) { a.Target = "" }, "no target"},
		{"empty asm text", func(a *Artifact) { a.Text = "" }, "empty text"},
		{"asm carries object", func(a *Artifact) { a.Object = []byte{1} }, "must not carry object"},
		{"object no bytes", func(a *Artifact) { *a = Artifact{Output: OutputObject, Target: "t", ObjectFormat: ObjectCOFF} }, "no object bytes"},
		{"object unknown format", func(a *Artifact) { *a = Artifact{Output: OutputObject, Target: "t", Object: []byte{1}} }, "unknown object format"},
		{"bad output kind", func(a *Artifact) { a.Output = OutputKind(9) }, "invalid artifact output"},
		{"duplicate section", func(a *Artifact) { a.Sections = append(a.Sections, Section{Name: ".text"}) }, "duplicate section"},
		{"unknown symbol section", func(a *Artifact) { a.Symbols[0].Section = ".missing" }, "unknown section"},
		{"duplicate symbol", func(a *Artifact) { a.Symbols = append(a.Symbols, Symbol{Name: "main"}) }, "duplicate symbol"},
		{"unknown alias", func(a *Artifact) { a.Symbols[1].AliasOf = "nope" }, "aliases unknown"},
		{"bad symbol kind", func(a *Artifact) { a.Symbols[0].Kind = SymbolKind(9) }, "invalid kind"},
		{"reloc empty symbol", func(a *Artifact) { a.Relocations[0].Symbol = "" }, "empty symbol"},
		{"reloc empty kind", func(a *Artifact) { a.Relocations[0].Kind = "" }, "empty kind"},
		{"reloc unknown section", func(a *Artifact) { a.Relocations[0].Section = ".missing" }, "unknown section"},
		{"reloc out of range", func(a *Artifact) {
			a.Sections[0].Size = 4
			a.Relocations[0].Offset = 4
			a.Relocations[0].Width = 32
		}, "exceeds section size"},
		{"reloc bad offset", func(a *Artifact) { a.Relocations[0].Offset = -2 }, "invalid offset"},
		{"duplicate constant", func(a *Artifact) { a.Constants = append(a.Constants, Constant{Label: ".LC0"}) }, "duplicate constant"},
		{"constant unknown section", func(a *Artifact) { a.Constants[0].Section = ".missing" }, "unknown section"},
		{"direct call no target", func(a *Artifact) { a.Calls[0].Target = "" }, "empty target"},
		{"call empty function", func(a *Artifact) { a.Calls[0].Function = "" }, "empty function"},
		{"branch bad mode", func(a *Artifact) { a.Branches.Mode = BranchRelaxationMode(9) }, "invalid branch relaxation"},
		{"branch empty target", func(a *Artifact) { a.Branches.Fixups[0].Target = "" }, "empty target"},
		{"branch bad kind", func(a *Artifact) { a.Branches.Fixups[0].Kind = BranchKind(9) }, "invalid kind"},
		{"entry unknown", func(a *Artifact) { a.EntrySymbol = "missing" }, "not in the symbol table"},
		{"entry not function", func(a *Artifact) { a.EntrySymbol = "g" }, "not a function"},
		{"entry imported", func(a *Artifact) { a.EntrySymbol = "puts" }, "imported"},
	}
	for _, tc := range mutate {
		t.Run(tc.name, func(t *testing.T) {
			a := validAssemblyArtifact()
			tc.edit(a)
			err := a.Validate()
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() error = %v, want containing %q", err, tc.want)
			}
		})
	}
}

type fakeEmitter struct {
	target string
	caps   Capabilities
	art    *Artifact
	called bool
	err    error
}

func (f *fakeEmitter) Target() string             { return f.target }
func (f *fakeEmitter) Capabilities() Capabilities { return f.caps }
func (f *fakeEmitter) Emit(req Request) (*Artifact, error) {
	f.called = true
	if f.err != nil {
		return nil, f.err
	}
	if f.art != nil {
		return f.art, nil
	}
	art := &Artifact{
		Output:          req.Output,
		Target:          f.target,
		AssemblyDialect: DialectGAS,
	}
	if req.Output == OutputAssembly {
		art.Text = "nop\n"
	} else {
		art.ObjectFormat = ObjectCOFF
		art.Object = []byte{1}
	}
	return art, nil
}

func TestAssemblyDialects(t *testing.T) {
	if DialectGAS.String() != "gas" || DialectIntel.String() != "intel" || DialectATT.String() != "att" {
		t.Fatalf("dialect names = %s/%s/%s", DialectGAS, DialectIntel, DialectATT)
	}
	a := validAssemblyArtifact()
	a.AssemblyDialect = DialectATT
	if err := a.Validate(); err != nil {
		t.Fatalf("ATT assembly artifact rejected: %v", err)
	}
}

func TestCapabilitiesAndRun(t *testing.T) {
	caps := Capabilities{
		Assembly:         true,
		Object:           true,
		AssemblyDialects: []AssemblyDialect{DialectGAS},
		ObjectFormats:    []ObjectFormat{ObjectCOFF},
	}
	if err := caps.Supports(OutputAssembly, ObjectFormatUnknown); err != nil {
		t.Fatalf("assembly support: %v", err)
	}
	if err := caps.Supports(OutputAssembly, ObjectCOFF); err == nil {
		t.Fatalf("assembly with object format should fail")
	}
	if err := caps.Supports(OutputObject, ObjectFormatUnknown); err != nil {
		t.Fatalf("object default format: %v", err)
	}
	if err := caps.Supports(OutputObject, ObjectCOFF); err != nil {
		t.Fatalf("object COFF: %v", err)
	}
	if err := caps.Supports(OutputObject, ObjectELF64); err == nil || !strings.Contains(err.Error(), "not supported") {
		t.Fatalf("object ELF64 error = %v", err)
	}
	if err := (Capabilities{}).Supports(OutputAssembly, ObjectFormatUnknown); err == nil {
		t.Fatalf("empty assembly caps should fail")
	}

	f := &fakeEmitter{target: "t", caps: Capabilities{Assembly: true, AssemblyDialects: []AssemblyDialect{DialectGAS}}}
	req := Request{Output: OutputAssembly, Core: &core.Module{}}
	art, err := Run(f, req)
	if err != nil {
		t.Fatalf("Run assembly: %v", err)
	}
	if art.Target != "t" || art.Text == "" {
		t.Fatalf("artifact = %+v", art)
	}

	// Capability rejection happens before Emit is invoked.
	objReq := Request{Output: OutputObject, Machine: &machine.Module{}}
	f.called = false
	if _, err := Run(f, objReq); err == nil || !strings.Contains(err.Error(), "object output is not supported") {
		t.Fatalf("Run unsupported object error = %v", err)
	}
	if f.called {
		t.Fatalf("Emit called despite unsupported capabilities")
	}

	// Request validation errors.
	if _, err := Run(f, Request{Output: OutputAssembly}); err == nil {
		t.Fatalf("empty request should fail")
	}
	if _, err := Run(f, Request{Output: OutputAssembly, Core: &core.Module{}, Machine: &machine.Module{}}); err == nil {
		t.Fatalf("mixed core/machine request should fail")
	}
	if _, err := Run(f, Request{Output: OutputAssembly, Core: &core.Module{}, Format: ObjectCOFF}); err == nil {
		t.Fatalf("assembly with format should fail")
	}
	if _, err := Run(nil, req); err == nil {
		t.Fatalf("nil emitter should fail")
	}

	// Target/output/format mismatches from adapters.
	badTarget := &fakeEmitter{target: "t", caps: caps, art: &Artifact{
		Output: OutputAssembly, Target: "other", AssemblyDialect: DialectGAS, Text: "nop\n",
	}}
	if _, err := Run(badTarget, req); err == nil || !strings.Contains(err.Error(), "artifact target") {
		t.Fatalf("target mismatch error = %v", err)
	}
	badOut := &fakeEmitter{target: "t", caps: caps, art: &Artifact{
		Output: OutputObject, Target: "t", ObjectFormat: ObjectCOFF, Object: []byte{1},
	}}
	if _, err := Run(badOut, req); err == nil || !strings.Contains(err.Error(), "artifact for assembly request") {
		t.Fatalf("output mismatch error = %v", err)
	}
	badFormat := &fakeEmitter{target: "t", caps: caps, art: &Artifact{
		Output: OutputObject, Target: "t", ObjectFormat: ObjectELF64, Object: []byte{1},
	}}
	if _, err := Run(badFormat, Request{Output: OutputObject, Machine: &machine.Module{}, Format: ObjectCOFF}); err == nil || !strings.Contains(err.Error(), "object format") {
		t.Fatalf("format mismatch error = %v", err)
	}
	badArt := &fakeEmitter{target: "t", caps: caps, art: &Artifact{Output: OutputAssembly, Target: "t", AssemblyDialect: DialectGAS}}
	if _, err := Run(badArt, req); err == nil || !strings.Contains(err.Error(), "artifact") {
		t.Fatalf("invalid artifact error = %v", err)
	}
	if _, err := Run(&fakeEmitter{target: "t", caps: caps, err: errFake}, req); err == nil || !strings.Contains(err.Error(), "fake failure") {
		t.Fatalf("emitter error not propagated: %v", err)
	}
}

var errFake = &fakeError{}

type fakeError struct{}

func (*fakeError) Error() string { return "fake failure" }
