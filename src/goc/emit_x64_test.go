package compiler

import (
	"strings"
	"testing"

	"goc/core"
	"goc/core/emit"
	"goc/core/machine"
)

func genX64EmitModule(t *testing.T, src string) *core.Module {
	t.Helper()
	prog, err := parseCoreModule(t, src)
	if err != nil {
		t.Fatal(err)
	}
	mod, err := GenCoreModule(prog, false)
	if err != nil {
		t.Fatalf("GenCoreModule: %v", err)
	}
	return mod
}

func TestX64EmitterContractAssembly(t *testing.T) {
	src := `
int g = 7;
int *gp = &g;
static int helper(int x) {
    if (x < 0) return helper(-x);
    return x + 3;
}
int main(void) {
    double d = 2.5;
    return helper(g) + (int)(d * 2.0) + *gp;
}`
	mod := genX64EmitModule(t, src)
	em := NewX64Emitter(X64EmitterOptions{})
	caps := em.Capabilities()
	if em.Target() != "x86_64-windows" || !caps.Assembly || !caps.Object || !caps.ConstantPool {
		t.Fatalf("emitter target/caps = %s %+v", em.Target(), caps)
	}
	art, err := emit.Run(em, emit.Request{
		Output: emit.OutputAssembly,
		Core:   mod,
	})
	if err != nil {
		t.Fatalf("emit.Run: %v", err)
	}
	if art.Output != emit.OutputAssembly || art.AssemblyDialect != emit.DialectIntel {
		t.Fatalf("artifact header = %+v", art)
	}
	if !strings.Contains(art.Text, "section .text") || !strings.Contains(art.Text, "main:") {
		t.Fatalf("assembly missing expected sections/labels:\n%s", art.Text)
	}
	if art.EntrySymbol != "_start" {
		t.Fatalf("entry symbol = %q", art.EntrySymbol)
	}
	syms := map[string]emit.Symbol{}
	for _, s := range art.Symbols {
		syms[s.Name] = s
	}
	if s, ok := syms["_start"]; !ok || s.Kind != emit.SymbolFunction || s.Section != ".text" || !s.Entry {
		t.Fatalf("_start symbol = %+v", s)
	}
	if s, ok := syms["main"]; !ok || s.Kind != emit.SymbolFunction || s.Visibility != emit.VisibilityExternal || !s.Entry {
		t.Fatalf("main symbol = %+v", s)
	}
	if s, ok := syms["helper"]; !ok || s.Visibility != emit.VisibilityInternal {
		t.Fatalf("helper symbol = %+v", s)
	}
	if s, ok := syms["G_g"]; !ok || s.Kind != emit.SymbolObject || s.Section != ".data" || s.Size != 8 || s.Visibility != emit.VisibilityExternal {
		t.Fatalf("G_g symbol = %+v", s)
	}
	if s, ok := syms["g"]; !ok || s.AliasOf != "G_g" || s.Section != ".data" || s.Kind != emit.SymbolObject {
		t.Fatalf("g alias symbol = %+v", s)
	}
	if s, ok := syms["G_gp"]; !ok || s.Section != ".data" || s.Size != 8 {
		t.Fatalf("G_gp symbol = %+v", s)
	}
	if s, ok := syms["ExitProcess"]; !ok || s.Visibility != emit.VisibilityImport {
		t.Fatalf("ExitProcess import symbol = %+v", s)
	}

	foundDataReloc := false
	for _, r := range art.Relocations {
		if r.Section == ".data" && r.Kind == "x64_abs64" && r.Width == 64 && r.Symbol == "G_g" {
			foundDataReloc = true
		}
	}
	if !foundDataReloc {
		t.Fatalf("missing data relocation for gp -> G_g: %+v", art.Relocations)
	}
	foundCall := false
	for _, c := range art.Calls {
		if c.Target == "main" && c.Function == "_start" && c.Section == ".text" && c.Offset == -1 {
			foundCall = true
		}
	}
	if !foundCall {
		t.Fatalf("missing _start call main: %+v", art.Calls)
	}
	if art.Branches.Mode != emit.RelaxAssembler || !art.Branches.ShortBranches {
		t.Fatalf("branch relaxation = %+v", art.Branches)
	}
	if len(art.Branches.Fixups) == 0 {
		t.Fatalf("expected branch fixups from emitted control flow")
	}
	for _, br := range art.Branches.Fixups {
		if br.Section != ".text" || br.Offset != -1 || br.Target == "" {
			t.Fatalf("branch fixup = %+v", br)
		}
	}
	if len(art.Constants) == 0 {
		t.Fatalf("expected x64 .rdata constant pool entries (d * 2.0)")
	}
	for _, c := range art.Constants {
		if c.Label == "" || c.Section != ".rdata" {
			t.Fatalf("constant = %+v", c)
		}
	}
	if len(art.Sections) == 0 || art.Sections[0].Name != ".text" {
		t.Fatalf("sections = %+v", art.Sections)
	}
}

func TestX64EmitterContractObjectAndLimits(t *testing.T) {
	src := `
int g = 5;
int main(void) { return g + 1; }`
	mod := genX64EmitModule(t, src)
	em := NewX64Emitter(X64EmitterOptions{NoPeephole: true})
	art, err := emit.Run(em, emit.Request{
		Output: emit.OutputObject,
		Format: emit.ObjectCOFF,
		Core:   mod,
	})
	if err != nil {
		t.Fatalf("emit.Run object: %v", err)
	}
	if art.Output != emit.OutputObject || art.ObjectFormat != emit.ObjectCOFF || len(art.Object) == 0 {
		t.Fatalf("object artifact = output=%s format=%s bytes=%d", art.Output, art.ObjectFormat, len(art.Object))
	}
	if art.Text == "" {
		t.Fatalf("object adapter should preserve source assembly text")
	}
	if art.EntrySymbol != "_start" {
		t.Fatalf("object entry symbol = %q", art.EntrySymbol)
	}
	foundMain := false
	for _, s := range art.Symbols {
		if s.Name == "main" && s.Kind == emit.SymbolFunction && s.Section == ".text" {
			foundMain = true
		}
	}
	if !foundMain {
		t.Fatalf("object symbols missing main: %+v", art.Symbols)
	}

	// MachineIR input is explicitly rejected until P2 parity.
	mod2 := genX64EmitModule(t, src)
	if _, err := em.Emit(emit.Request{Output: emit.OutputAssembly, Machine: &machine.Module{}}); err == nil ||
		!strings.Contains(err.Error(), "MachineIR") {
		t.Fatalf("machine input error = %v", err)
	}
	// Unsupported object format and bad options are explicit errors.
	if _, err := em.Emit(emit.Request{Output: emit.OutputObject, Format: emit.ObjectELF64, Core: mod2}); err == nil ||
		!strings.Contains(err.Error(), "COFF") {
		t.Fatalf("ELF64 object error = %v", err)
	}
	if _, err := em.Emit(emit.Request{Output: emit.OutputAssembly, Core: mod2, TargetOptions: 42}); err == nil ||
		!strings.Contains(err.Error(), "TargetOptions") {
		t.Fatalf("bad target options error = %v", err)
	}
	if _, err := emit.Run(em, emit.Request{Output: emit.OutputObject, Format: emit.ObjectELF64, Core: mod2}); err == nil ||
		!strings.Contains(err.Error(), "not supported") {
		t.Fatalf("Run unsupported format error = %v", err)
	}
}
