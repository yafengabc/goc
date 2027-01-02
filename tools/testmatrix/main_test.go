package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestParseCategories(t *testing.T) {
	got, err := parseCategories("snapshot, unit,smoke,unit,abi")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"unit", "smoke", "abi", "snapshot"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseCategories = %v, want %v", got, want)
	}
	if gotQ, err := parseCategories("qemu,snapshot"); err != nil {
		t.Fatal(err)
	} else if !reflect.DeepEqual(gotQ, []string{"snapshot", "qemu"}) {
		t.Fatalf("parseCategories qemu = %v", gotQ)
	}
	for _, bad := range []string{"", "unit,nope", " , "} {
		if _, err := parseCategories(bad); err == nil {
			t.Errorf("parseCategories(%q) succeeded, want error", bad)
		}
	}
}

func TestParseTargets(t *testing.T) {
	got, err := parseTargets("rv32,x64,rv32")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"rv32", "x64"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseTargets = %v, want %v", got, want)
	}
	if _, err := parseTargets("x64,arm64"); err == nil {
		t.Fatal("parseTargets accepted arm64")
	}
}

func TestParseVerifyLevels(t *testing.T) {
	got, err := parseVerifyLevels("full,off,light,off")
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"off", "light", "full"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("parseVerifyLevels = %v, want %v", got, want)
	}
	if _, err := parseVerifyLevels("strong"); err == nil {
		t.Fatal("parseVerifyLevels accepted strong")
	}
}

func TestIsTextSectionTrimsCOFFPadding(t *testing.T) {
	for _, name := range []string{".text", ".text   ", ".text\x00\x00", ".text$mn", ".text.unlikely"} {
		if !isTextSection(name) {
			t.Errorf("isTextSection(%q) = false, want true", name)
		}
	}
	for _, name := range []string{".data   ", ".rdata  ", "text", ""} {
		if isTextSection(name) {
			t.Errorf("isTextSection(%q) = true, want false", name)
		}
	}
}

func TestCompareSnapshotsSizeRegressions(t *testing.T) {
	b0, c0 := int64(100), int64(200)
	base := Snapshot{Schema: 1, X64Target: "win64", Cases: []CaseSnap{
		{Name: "a", X64FileBytes: 1000, X64TextBytes: 200, RV32AsmBytes: 300, X64CompileMS: 10, RV32CompileMS: 10},
		{Name: "b", X64FileBytes: 1000, X64TextBytes: 200, RV32AsmBytes: 300},
		{Name: "c", BytecodeBytes: &b0},
		{Name: "pad", X64FileBytes: 1000, X64TextBytes: 200, RV32AsmBytes: 300},
	}}
	cur := Snapshot{Schema: 1, X64Target: "win64", Cases: []CaseSnap{
		{Name: "a", X64FileBytes: 1000, X64TextBytes: 200, RV32AsmBytes: 300, X64CompileMS: 10, RV32CompileMS: 10},
		{Name: "b", X64FileBytes: 1001, X64TextBytes: 204, RV32AsmBytes: 299},
		{Name: "c", BytecodeBytes: &c0},
		// "pad" intentionally has zero current metrics (e.g. target not selected)
		// and must not be reported as a regression.
		{Name: "new-case", X64TextBytes: 9999},
	}}
	got := compareSnapshots(base, cur, 0)
	var wantRegs []Regression
	wantRegs = append(wantRegs,
		Regression{Case: "b", Metric: "x64_file_bytes", Baseline: 1000, Current: 1001, Growth: 1},
		Regression{Case: "b", Metric: "x64_text_bytes", Baseline: 200, Current: 204, Growth: 4},
		Regression{Case: "c", Metric: "bytecode_bytes", Baseline: 100, Current: 200, Growth: 100},
	)
	if !reflect.DeepEqual(got, wantRegs) {
		t.Fatalf("regressions = %#v, want %#v", got, wantRegs)
	}
}

func TestCompareSnapshotsTimeGate(t *testing.T) {
	base := Snapshot{Schema: 1, Cases: []CaseSnap{{Name: "a", X64CompileMS: 100, RV32CompileMS: 100}}}
	cur := Snapshot{Schema: 1, Cases: []CaseSnap{{Name: "a", X64CompileMS: 250, RV32CompileMS: 150}}}

	if regs := compareSnapshots(base, cur, 0); len(regs) != 0 {
		t.Fatalf("timeSlack=0 reported %v", regs)
	}
	// slack 1.0: x64 threshold 100*1+100=200 -> 250 fails; rv32 threshold 200
	// -> 150 passes.
	regs := compareSnapshots(base, cur, 1.0)
	if len(regs) != 1 || regs[0].Metric != "x64_compile_ms" || regs[0].Case != "a" {
		t.Fatalf("time regressions = %#v", regs)
	}
	// slack 2.0: x64 threshold 300 -> 250 passes.
	if regs := compareSnapshots(base, cur, 2.0); len(regs) != 0 {
		t.Fatalf("timeSlack=2.0 reported %v", regs)
	}
}

func TestMergeSnapshotPreservesUnselectedTargetAndSorts(t *testing.T) {
	base := Snapshot{Schema: 1, GOOS: "windows", GOARCH: "amd64", X64Target: "win64", Cases: []CaseSnap{
		{Name: "b", Source: "bench/old.c", X64Format: "pe", X64FileBytes: 100, X64TextBytes: 40, X64CompileMS: 5, RV32AsmBytes: 20, RV32CompileMS: 6},
		{Name: "a", X64FileBytes: 50, X64TextBytes: 10},
	}}
	cur := Snapshot{Schema: 1, GOOS: "windows", GOARCH: "amd64", X64Target: "win64", Cases: []CaseSnap{
		{Name: "c", Source: "bench/new.c", RV32AsmBytes: 77, RV32CompileMS: 7},
		{Name: "b", Source: "bench/b.c", RV32AsmBytes: 55, RV32CompileMS: 8},
	}}
	merged := mergeSnapshot(base, cur)
	var names []string
	for _, c := range merged.Cases {
		names = append(names, c.Name)
	}
	if want := []string{"a", "b", "c"}; !reflect.DeepEqual(names, want) {
		t.Fatalf("merged order = %v, want %v", names, want)
	}
	b := merged.Cases[1]
	if b.X64FileBytes != 100 || b.X64TextBytes != 40 || b.X64CompileMS != 5 {
		t.Fatalf("x64 fields lost when not selected: %+v", b)
	}
	if b.RV32AsmBytes != 55 || b.RV32CompileMS != 8 || b.Source != "bench/b.c" {
		t.Fatalf("rv32 fields not refreshed: %+v", b)
	}
}

func TestMergeSnapshotReplacesBothTargets(t *testing.T) {
	base := Snapshot{Schema: 1, Cases: []CaseSnap{{Name: "a", X64FileBytes: 1, X64TextBytes: 1, RV32AsmBytes: 1}}}
	cur := Snapshot{Schema: 1, Cases: []CaseSnap{{Name: "a", X64Format: "elf", X64FileBytes: 2, X64TextBytes: 2, RV32AsmBytes: 2}}}
	merged := mergeSnapshot(base, cur)
	c := merged.Cases[0]
	if c.X64Format != "elf" || c.X64FileBytes != 2 || c.X64TextBytes != 2 || c.RV32AsmBytes != 2 {
		t.Fatalf("merge did not replace fields: %+v", c)
	}
}

func TestSummarizeSnapshot(t *testing.T) {
	base := Snapshot{Schema: 1, Cases: []CaseSnap{{Name: "a", X64TextBytes: 100, X64FileBytes: 1000, RV32AsmBytes: 50}}}
	cur := Snapshot{Schema: 1, X64Target: "win64", Cases: []CaseSnap{
		{Name: "a", X64TextBytes: 90, X64FileBytes: 1000, RV32AsmBytes: 60},
		{Name: "b", X64TextBytes: 10, X64FileBytes: 500, RV32AsmBytes: 40},
	}}
	rep := summarizeSnapshot("x.json", base, cur, nil)
	if rep.Cases != 2 || rep.X64TextBaseline != 100 || rep.X64TextCurrent != 100 || rep.X64FileCurrent != 1500 || rep.RV32AsmCurrent != 100 {
		t.Fatalf("summary = %+v", rep)
	}
	if rep.Detail != "" {
		t.Fatalf("equal x64 text delta unexpectedly reported %q", rep.Detail)
	}
	cur.Cases[1].X64TextBytes = 20
	rep = summarizeSnapshot("x.json", base, cur, nil)
	if rep.Detail != "x64_text_delta=+10" {
		t.Fatalf("detail = %q", rep.Detail)
	}
	missing := summarizeSnapshot("x.json", Snapshot{}, cur, nil)
	if missing.X64TextBaseline != 0 || missing.X64TextCurrent != 110 {
		t.Fatalf("missing baseline summary = %+v", missing)
	}
}

func TestSnapshotJSONRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "snap.json")
	in := Snapshot{Schema: 1, GOOS: "windows", GOARCH: "amd64", X64Target: "win64", Cases: []CaseSnap{
		{Name: "a", Source: "bench/a.c", X64Format: "pe", X64FileBytes: 10, X64TextBytes: 4, X64CompileMS: 1.5, RV32AsmBytes: 8, RV32CompileMS: 2.5},
	}}
	data, err := json.MarshalIndent(in, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(data, '\n'), 0644); err != nil {
		t.Fatal(err)
	}
	got, err := loadSnapshot(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, in) {
		t.Fatalf("round trip = %+v, want %+v", got, in)
	}
	raw, _ := os.ReadFile(path)
	if !strings.Contains(string(raw), `"bytecode_bytes": null`) {
		t.Fatalf("bytecode_bytes must serialize as null for P3 placeholder:\n%s", raw)
	}

	if err := os.WriteFile(path, []byte(`{"schema":2}`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSnapshot(path); err == nil {
		t.Fatal("loadSnapshot accepted schema 2")
	}
	if err := os.WriteFile(path, []byte(`not json`), 0644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSnapshot(path); err == nil {
		t.Fatal("loadSnapshot accepted malformed JSON")
	}
	if _, err := loadSnapshot(filepath.Join(dir, "missing.json")); err == nil {
		t.Fatal("loadSnapshot accepted missing file")
	}
}

func TestObjectTextBytesRejectsGarbage(t *testing.T) {
	if _, _, err := objectTextBytes([]byte("not an object")); err == nil {
		t.Fatal("objectTextBytes accepted garbage")
	}
}
