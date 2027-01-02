package goa

import (
	"bytes"
	"debug/elf"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAssembleATTObjectELF(t *testing.T) {
	attSrc := "\t.text\n" +
		"\t.globl add\n" +
		"add:\n" +
		"\tleaq\t(%rdi,%rsi), %rax\n" +
		"\tretq\n" +
		"\t.globl helper\n" +
		"helper:\n" +
		"\tmovq\t%rdi, %rax\n" +
		"\tretq\n"
	dir := t.TempDir()
	obj := filepath.Join(dir, "att.o")
	n, err := AssembleATTObject(attSrc, obj, true, AssembleOpts{
		InternalSyms: map[string]bool{"helper": true},
	})
	if err != nil {
		t.Fatalf("AssembleATTObject: %v", err)
	}
	if n == 0 {
		t.Fatal("empty object written")
	}
	f, err := elf.Open(obj)
	if err != nil {
		t.Fatalf("open ELF object: %v", err)
	}
	defer f.Close()
	if f.Type != elf.ET_REL {
		t.Fatalf("ELF type = %v, want ET_REL", f.Type)
	}
	syms, err := f.Symbols()
	if err != nil {
		t.Fatalf("read symbols: %v", err)
	}
	found := map[string]bool{}
	for _, s := range syms {
		found[s.Name] = true
	}
	// Internal symbols are renamed with the object basename prefix (att +
	// helper) so two objects' statics remain distinct.
	if !found["add"] || !found["atthelper"] {
		t.Fatalf("missing symbols in AT&T object: %v", found)
	}
	text := f.Section(".text")
	if text == nil || text.Size == 0 {
		t.Fatalf("missing/empty .text section")
	}
	// lea (%rdi,%rsi), %rax = 48 8d 04 37 ; ret = c3; helper mov = 48 8b c7 c3.
	data, err := text.Data()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte{0x48, 0x8d, 0x04, 0x37, 0xc3}) ||
		!bytes.Contains(data, []byte{0x48, 0x8b, 0xc7, 0xc3}) {
		t.Fatalf("unexpected .text bytes: % x", data)
	}
}

func TestAssembleATTELFLocalDirective(t *testing.T) {
	src := "\t.text\n\t.local helper\nhelper:\n\tmovq\t%rdi, %rax\n\tretq\n"
	dir := t.TempDir()
	obj := filepath.Join(dir, "loc.o")
	if _, err := AssembleATTObject(src, obj, true, AssembleOpts{}); err != nil {
		t.Fatalf("AssembleATTObject: %v", err)
	}
	f, err := elf.Open(obj)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	syms, err := f.Symbols()
	if err != nil {
		t.Fatal(err)
	}
	found := ""
	for _, s := range syms {
		if strings.HasSuffix(s.Name, "helper") {
			found = s.Name
			if s.Info>>4 != byte(elf.STB_LOCAL) {
				t.Fatalf(".local symbol %q bind = %d, want STB_LOCAL", s.Name, s.Info>>4)
			}
		}
		if s.Name == "helper" {
			t.Fatalf(".local helper was written as a global symbol")
		}
	}
	if found != "lochelper" {
		t.Fatalf(".local helper symbol = %q, want lochelper (syms=%v)", found, syms)
	}
}

func TestAssembleATTObjectCOFF(t *testing.T) {
	attSrc := "\t.text\n\t.globl main\nmain:\n\tmovl\t$7, %eax\n\tretq\n"
	dir := t.TempDir()
	obj := filepath.Join(dir, "att.obj")
	n, err := AssembleATTObject(attSrc, obj, false, AssembleOpts{InternalSyms: map[string]bool{}})
	if err != nil {
		t.Fatalf("AssembleATTObject COFF: %v", err)
	}
	if n == 0 {
		t.Fatal("empty COFF object")
	}
	data, err := os.ReadFile(obj)
	if err != nil {
		t.Fatal(err)
	}
	// COFF object machine field (AMD64 = 0x8664) at offset 0.
	if len(data) < 20 || data[0] != 0x64 || data[1] != 0x86 {
		t.Fatalf("not a COFF AMD64 object: % x", data[:min(20, len(data))])
	}
}

func TestAssembleATTShortBranchRelax(t *testing.T) {
	src := "\t.text\n" +
		"f:\n" +
		"\tjmp\t.Ldone\n" +
		"\tmovl\t$1, %eax\n" +
		".Ldone:\n" +
		"\tretq\n"
	long := NewAssembler()
	if err := long.AssembleATT(src); err != nil {
		t.Fatalf("long ATT: %v", err)
	}
	short := NewAssembler()
	short.autoRelax = true
	if err := short.AssembleATT(src); err != nil {
		t.Fatalf("relaxed ATT: %v", err)
	}
	lt := long.sectionByName(".text")
	st := short.sectionByName(".text")
	if lt == nil || st == nil {
		t.Fatal("missing .text")
	}
	if len(st.Data) >= len(lt.Data) {
		t.Fatalf("ATT relaxation did not shrink branch: long=%d short=%d (% x vs % x)", len(lt.Data), len(st.Data), lt.Data, st.Data)
	}
}
