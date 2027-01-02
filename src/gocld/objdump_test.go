package gocld

import (
	"strings"
	"testing"
)

func TestDumpObjectCOFF(t *testing.T) {
	data := WriteCOFFObject(testImage())
	out, err := DumpObjectBytes(data, DumpOptions{})
	if err != nil {
		t.Fatalf("DumpObjectBytes(COFF): %v", err)
	}
	for _, want := range []string{
		"format: coff", "sections:", ".text", "symbols:", "main", "helper", "relocations:", "sym=helper",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("COFF dump missing %q:\n%s", want, out)
		}
	}
	again, err := DumpObjectBytes(data, DumpOptions{})
	if err != nil || again != out {
		t.Fatalf("COFF dump not deterministic: err=%v equal=%v", err, again == out)
	}
	filtered, err := DumpObjectBytes(data, DumpOptions{Relocs: true})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(filtered, "sections:") || strings.Contains(filtered, "symbols:") {
		t.Fatalf("DumpOptions filter ignored:\n%s", filtered)
	}
	if !strings.Contains(filtered, "relocations:") {
		t.Fatalf("expected relocations only:\n%s", filtered)
	}
}

func TestDumpObjectELF(t *testing.T) {
	img := NewImage(TargetELF)
	text := newSection(img, ".text", false, true)
	text.Data = []byte{0xe8, 0, 0, 0, 0}
	text.VSize = len(text.Data)
	ti := sectionIndexOf(img, text)
	img.Syms["main"] = SymLoc{Sect: ti, Off: 0}
	img.Syms["helper"] = SymLoc{Sect: ti, Off: 4}
	img.Fixups = append(img.Fixups, Fixup{Sect: ti, Off: 1, Sym: "helper"})
	data := WriteELFObject(img)

	out, err := DumpObjectBytes(data, DumpOptions{})
	if err != nil {
		t.Fatalf("DumpObjectBytes(ELF): %v", err)
	}
	for _, want := range []string{
		"format: elf", "sections:", ".text", "symbols:", "main", "helper",
		"relocations:", ".rela.text", "type=", "sym=main",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("ELF dump missing %q:\n%s", want, out)
		}
	}
	again, err := DumpObjectBytes(data, DumpOptions{})
	if err != nil || again != out {
		t.Fatalf("ELF dump not deterministic: err=%v equal=%v", err, again == out)
	}
}

func TestDumpObjectRejectsUnknownFormat(t *testing.T) {
	if _, err := DumpObjectBytes([]byte("not an object"), DumpOptions{}); err == nil {
		t.Fatal("expected unsupported format error")
	}
}
