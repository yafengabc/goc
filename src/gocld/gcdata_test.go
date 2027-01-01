package gocld

import (
	"bytes"
	"path/filepath"
	"testing"
)

func TestGCDataDropsDeadAndDuplicateData(t *testing.T) {
	liveMarker := []byte("LIVE_MRK")
	deadMarker := []byte("DEAD_MRK")
	targetMarker := []byte("TARG_MRK")
	deadTargetMarker := []byte("DTTG_MRK")
	dupMarkerA := []byte("DUP1_MRK")
	dupMarkerB := []byte("DUP2_MRK")

	objA := gcObject("a.o", nil, map[string]int{"main": 0}, func(img *Image) {
		text := img.Sections[0]
		for i := range text.Data {
			text.Data[i] = 0
		}
		text.Data[0] = 0xE8
		text.Data[6] = 0xE8
		text.Data[15] = 0xC3
		data := newSection(img, ".data", true, false)
		data.Data = make([]byte, 56)
		copy(data.Data[0:], liveMarker)
		copy(data.Data[8:], deadMarker)
		copy(data.Data[24:], targetMarker)
		copy(data.Data[40:], deadTargetMarker)
		copy(data.Data[48:], dupMarkerA)
		data.VSize = len(data.Data)
		img.Syms["live_data"] = SymLoc{Sect: 1, Off: 0}
		img.Syms["dead_data"] = SymLoc{Sect: 1, Off: 8}
		img.Syms["raw_ptr"] = SymLoc{Sect: 1, Off: 16}
		img.Syms["target_data"] = SymLoc{Sect: 1, Off: 24}
		img.Syms["dead_ptr"] = SymLoc{Sect: 1, Off: 32}
		img.Syms["dead_target"] = SymLoc{Sect: 1, Off: 40}
		img.Syms["G_dup"] = SymLoc{Sect: 1, Off: 48}
		img.Fixups = append(img.Fixups,
			// main references live_data and raw_ptr; raw_ptr references
			// target_data, keeping target_data alive through the data graph.
			Fixup{Sect: 0, Off: 1, Sym: "live_data"},
			Fixup{Sect: 0, Off: 7, Sym: "raw_ptr"},
			Fixup{Sect: 1, Off: 16, Sym: "target_data", Absolute: true, Wide: true, Virtual: true},
			// dead_ptr is not referenced from code; its edge must not keep
			// dead_target alive.
			Fixup{Sect: 1, Off: 32, Sym: "dead_target", Absolute: true, Wide: true, Virtual: true},
		)
	})
	objB := gcObject("b.o", []string{"G_dup"}, map[string]int{"other": 0}, func(img *Image) {
		data := newSection(img, ".data", true, false)
		data.Data = append([]byte(nil), dupMarkerB...)
		data.VSize = len(data.Data)
		img.Syms["G_dup"] = SymLoc{Sect: 1, Off: 0}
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
	if err := img.BuildPE(filepath.Join(t.TempDir(), "gcdata.exe")); err != nil {
		t.Fatalf("BuildPE: %v", err)
	}

	data := sectionByName(img, ".data")
	if data == nil {
		t.Fatal("no .data after link")
	}
	for name, marker := range map[string][]byte{"live_data": liveMarker, "target_data": targetMarker} {
		if !bytes.Contains(data.Data, marker) {
			t.Errorf("%s data missing after link", name)
		}
		loc, ok := img.Syms[name]
		if !ok {
			t.Errorf("live data symbol %s disappeared", name)
			continue
		}
		if loc.Off+len(marker) > len(data.Data) || !bytes.Equal(data.Data[loc.Off:loc.Off+len(marker)], marker) {
			t.Errorf("live data symbol %s at %d does not point at its bytes", name, loc.Off)
		}
	}
	for _, marker := range [][]byte{deadMarker, deadTargetMarker, dupMarkerA, dupMarkerB} {
		if bytes.Contains(data.Data, marker) {
			t.Errorf("dead or duplicate data %q survived in .data", marker)
		}
	}
	for _, name := range []string{"dead_data", "dead_ptr", "dead_target", "G_dup"} {
		if _, ok := img.Syms[name]; ok {
			t.Errorf("dead data symbol %s survived in symbol table", name)
		}
	}
	if _, ok := img.Syms["raw_ptr"]; !ok {
		t.Error("live raw_ptr symbol missing")
	}
}

func TestGCDataPreservesChunkAlignment(t *testing.T) {
	img := NewImage(TargetPE)
	img.Entry = "main"
	text := newSection(img, ".text", false, true)
	text.Data = make([]byte, 16)
	text.VSize = len(text.Data)
	img.Syms["main"] = SymLoc{Sect: 0, Off: 0}

	rdata := newSection(img, ".rdata", false, false)
	rdata.Data = make([]byte, 32)
	copy(rdata.Data[0:], []byte("AAA"))
	copy(rdata.Data[16:], []byte("ALIGNED_B"))
	rdata.VSize = len(rdata.Data)
	img.Syms["first"] = SymLoc{Sect: 1, Off: 0}
	img.Syms["aligned"] = SymLoc{Sect: 1, Off: 16}
	img.Fixups = []Fixup{
		{Sect: 0, Off: 1, Sym: "first"},
		{Sect: 0, Off: 7, Sym: "aligned"},
	}
	// [0,3) is live, [3,16) is a dead chunk, [16,32) is a live chunk whose
	// original offset is 16-byte aligned. After compaction it must still start
	// at a 16-byte boundary (padding is inserted after the 3-byte prefix).
	img.dataChunks = []dataChunk{
		{sect: 1, start: 0, end: 3},
		{sect: 1, start: 3, end: 16},
		{sect: 1, start: 16, end: 32},
	}
	if err := img.gcData(); err != nil {
		t.Fatalf("gcData: %v", err)
	}
	loc, ok := img.Syms["aligned"]
	if !ok {
		t.Fatal("aligned symbol disappeared")
	}
	if loc.Off%16 != 0 {
		t.Fatalf("aligned chunk moved to offset %d, want 16-byte aligned", loc.Off)
	}
	if loc.Off+len("ALIGNED_B") > len(rdata.Data) || !bytes.Equal(rdata.Data[loc.Off:loc.Off+len("ALIGNED_B")], []byte("ALIGNED_B")) {
		t.Fatalf("aligned bytes not at mapped offset %d", loc.Off)
	}
	if len(rdata.Data) != loc.Off+16 {
		t.Fatalf("unexpected compacted .rdata length %d (aligned at %d)", len(rdata.Data), loc.Off)
	}
}
