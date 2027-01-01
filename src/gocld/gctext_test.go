package gocld

import (
	"bytes"
	"path/filepath"
	"testing"
)

func gcObject(file string, libs []string, syms map[string]int, sections func(*Image)) []byte {
	img := NewImage(TargetPE)
	img.FileName = file
	text := newSection(img, ".text", false, true)
	width := 16
	maxOff := 0
	for _, off := range syms {
		if off+width > maxOff {
			maxOff = off + width
		}
	}
	text.Data = make([]byte, maxOff)
	for i := range text.Data {
		text.Data[i] = 0xCC
	}
	text.VSize = len(text.Data)
	for name, off := range syms {
		img.Syms[name] = SymLoc{Sect: 0, Off: off}
	}
	if sections != nil {
		sections(img)
	}
	if len(libs) > 0 {
		img.LibSyms = map[string]bool{}
		for _, n := range libs {
			img.LibSyms[n] = true
		}
	}
	return WriteCOFFObject(img)
}

func TestGCTextIgnoresDotPrefixedLocalLabels(t *testing.T) {
	marker := []byte{0xB8, 0x11, 0x22, 0x33, 0x44, 0xC3}
	obj := gcObject("inline.o", nil, map[string]int{
		"main":          0,
		"main.next_arg": 16,
	}, func(img *Image) {
		text := img.Sections[0]
		copy(text.Data[0:], []byte{0x90, 0x90, 0xC3})
		copy(text.Data[16:], marker)
	})
	img := NewImage(TargetPE)
	if err := img.IngestCOFFBytes(obj); err != nil {
		t.Fatalf("ingest inline.o: %v", err)
	}
	if err := img.Resolve(); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	img.Entry = "main"
	if err := img.BuildPE(filepath.Join(t.TempDir(), "inline.exe")); err != nil {
		t.Fatalf("BuildPE: %v", err)
	}
	text := sectionByName(img, ".text")
	if text == nil || !bytes.Contains(text.Data, marker) {
		t.Fatalf("code after dot-prefixed inline-asm label was dropped")
	}
}

func TestGCTextDropsUnreachableAndDuplicateLibraryCode(t *testing.T) {
	libMarker := []byte{0x90, 0xB8, 0x11, 0x22, 0x33, 0x44, 0x90, 0xC3}
	extraMarker := []byte{0xB8, 0x55, 0x66, 0x77, 0x88, 0xC3}
	deadMarker := []byte{0xB8, 0x99, 0xAA, 0xBB, 0xCC, 0xC3}
	unusedMarker := []byte{0xB8, 0x01, 0x02, 0x03, 0x04, 0xC3}
	dupLibMarker := []byte{0xB8, 0xDE, 0xAD, 0xBE, 0xEF, 0xC3}

	mkChunk := func(marker []byte) []byte {
		b := make([]byte, 16)
		for i := range b {
			b[i] = 0xCC
		}
		copy(b, marker)
		return b
	}

	objA := gcObject("a.o", []string{"lib"}, map[string]int{
		"main":  0,
		"lib":   16,
		"extra": 32,
		"dead":  48,
	}, func(img *Image) {
		text := img.Sections[0]
		// main: call lib (rel32 at offset 1); ret
		mainCode := []byte{0xE8, 0, 0, 0, 0, 0xC3}
		copy(text.Data[0:], mainCode)
		copy(text.Data[16:], mkChunk(libMarker))
		copy(text.Data[32:], mkChunk(extraMarker))
		copy(text.Data[48:], mkChunk(deadMarker))
		// A data pointer to extra keeps extra alive even though main never calls it.
		data := newSection(img, ".data", true, false)
		data.Data = make([]byte, 8)
		data.VSize = 8
		img.Syms["global_fp"] = SymLoc{Sect: 1, Off: 0}
		img.Fixups = append(img.Fixups,
			Fixup{Sect: 0, Off: 1, Sym: "lib"},
			Fixup{Sect: 1, Off: 0, Sym: "extra", Absolute: true, Wide: true, Virtual: true},
		)
	})

	objB := gcObject("b.o", []string{"lib"}, map[string]int{
		"unused": 0,
		"lib":    16,
	}, func(img *Image) {
		text := img.Sections[0]
		copy(text.Data[0:], mkChunk(unusedMarker))
		copy(text.Data[16:], mkChunk(dupLibMarker))
	})

	img := NewImage(TargetPE)
	img.DeferUndefined(true)
	if err := img.IngestCOFFBytes(objA); err != nil {
		t.Fatalf("ingest a.o: %v", err)
	}
	if err := img.IngestCOFFBytes(objB); err != nil {
		t.Fatalf("ingest b.o: %v", err)
	}
	if err := img.Resolve(); err != nil {
		t.Fatalf("Resolve: %v", err)
	}
	img.Entry = "main"
	if err := img.BuildPE(filepath.Join(t.TempDir(), "gc.exe")); err != nil {
		t.Fatalf("BuildPE: %v", err)
	}

	text := sectionByName(img, ".text")
	if text == nil {
		t.Fatal("no .text after link")
	}
	for name, marker := range map[string][]byte{"lib": libMarker, "extra": extraMarker} {
		if !bytes.Contains(text.Data, marker) {
			t.Errorf("%s code missing after link", name)
		}
		if loc, ok := img.Syms[name]; !ok {
			t.Errorf("live symbol %s disappeared", name)
		} else if loc.Off+len(marker) > len(text.Data) || !bytes.Equal(text.Data[loc.Off:loc.Off+len(marker)], marker) {
			t.Errorf("live symbol %s at %d does not point at its code", name, loc.Off)
		}
	}
	for _, marker := range [][]byte{deadMarker, unusedMarker, dupLibMarker} {
		if bytes.Contains(text.Data, marker) {
			t.Errorf("dead or duplicate code % x survived in .text", marker)
		}
	}
	for _, name := range []string{"dead", "unused"} {
		if _, ok := img.Syms[name]; ok {
			t.Errorf("dead symbol %s survived in symbol table", name)
		}
	}
	if _, ok := img.Syms["main"]; !ok {
		t.Error("entry symbol main missing")
	}
	if loc, ok := img.Syms["lib"]; !ok || loc.Off+len(libMarker) > len(text.Data) {
		t.Fatalf("bad lib location: %+v ok=%v", loc, ok)
	}
}
